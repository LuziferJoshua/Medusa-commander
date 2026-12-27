package app

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	enchex "encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/draw"
)

// Vorschaubilder auf der Platte. Jede Quelldatei hat je Größe genau eine Datei, ihr Name
// kommt vom Pfad. Vorne stehen Zeit und Größe der Quelle: Wurde sie überschrieben, passt
// das nicht mehr, Medusa malt neu und überschreibt auch das Vorschaubild.
//
//	Vorschau\f-<Laufwerk>\ab\ab12….mv   feste Laufwerke, zusammen höchstens 1 GB
//	Vorschau\w-<Laufwerk>\…             Wechselmedien, zusammen höchstens 100 MB, weg nach dem Abziehen
//	Vorschau\liste.gob                  was da ist und wie oft es gebraucht wurde
//	Vorschau\offen                      die Liste ist nicht auf dem letzten Stand

const (
	thumbMagic   = "MVC1"
	thumbHead    = 4 + 8 + 8 + 4 + 4
	thumbSmall   = 64 << 10 // kleinere Quellen sind so schnell gelesen wie ihr Vorschaubild
	thumbVolKeep = 5 * time.Second
	thumbGone    = 5 * time.Second // so lange muss ein Wechselmedium fehlen
)

type thumbRec struct {
	Size int64
	Last int64  // zuletzt gebraucht (Unix-Sekunden)
	Uses uint16 // so oft, höchstens einmal je Stunde gezählt
	Src  string // Quelle ab Laufwerk, klein geschrieben
}

type thumbVol struct {
	group string // "" = hier nichts ablegen
	at    time.Time
	gone  time.Time // seitdem abgezogen
}

type thumbStore struct {
	mu     sync.Mutex
	dir    string
	limF   int64 // für feste Laufwerke
	limW   int64 // für Wechselmedien
	volOf  func(root string) (id string, removable, ok bool)
	free   func(string) (int64, int64)
	recs   map[string]*thumbRec // "gruppe/hash", nil = Liste noch nicht gelesen
	sum    [2]int64             // fest, Wechsel
	vols   map[string]*thumbVol
	dirty  bool
	saveAt *time.Timer
	freeAt time.Time
	full   bool // kaum noch Platz auf der Platte
}

const thumbReserve = 3 << 30 // so viel bleibt auf dem Systemlaufwerk immer frei

var (
	thumbs   = &thumbStore{limF: 1 << 30, limW: 100 << 20, volOf: thumbVolume, free: freeSpace}
	thumbOff atomic.Bool
)

// thumbVolume: Kennung des Laufwerks und ob man es abziehen kann. ok=false: Von dort
// nichts ablegen. Eine RAM-Disk ist selbst flüchtig und schneller, und aus einem
// verschlüsselten Laufwerk darf nichts unverschlüsselt auf C: landen.
func thumbVolume(root string) (id string, removable, ok bool) {
	d := inspectDisk(root)
	kind := ""
	if !lxIs(root) {
		if isVault(root) {
			return "", false, false
		}
		kind = driveKind(root)
	}
	if d.ram || d.media() == ramDisk || kind == ramDisk || d.key == "" {
		return "", false, false
	}
	return d.key, d.bus == "USB" || d.bus == "SD" || d.bus == "MMC" || kind == "Wechsel" || kind == "CD/DVD", true
}

func (t *thumbStore) base() string {
	if t.dir == "" {
		t.dir = filepath.Join(appDir(), "Vorschau")
	}
	return t.dir
}

func thumbWeg(group string) int { // 1 = Wechselmedium
	if strings.HasPrefix(group, "w-") {
		return 1
	}
	return 0
}

func (t *thumbStore) limit(i int) int64 { return []int64{t.limF, t.limW}[i] }

// group: der Ordner für ein Laufwerk, "" = nichts ablegen. Steckt in einem Kartenleser
// plötzlich eine andere Karte, ist die alte abgezogen.
func (t *thumbStore) group(root string) string {
	if !lxIs(root) {
		root = strings.ToUpper(root)
	}
	t.mu.Lock()
	v := t.vols[root]
	if v != nil && v.gone.IsZero() && time.Since(v.at) < thumbVolKeep {
		defer t.mu.Unlock()
		return v.group
	}
	t.mu.Unlock()
	id, removable, ok := t.volOf(root) // kann dauern, nicht gesperrt
	g := ""
	if ok {
		h := sha256.Sum256([]byte(id))
		g = map[bool]string{false: "f-", true: "w-"}[removable] + enchex.EncodeToString(h[:6])
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if v != nil && v.group != g && thumbWeg(v.group) == 1 {
		t.dropGroup(v.group)
	}
	if t.vols == nil {
		t.vols = map[string]*thumbVol{}
	}
	t.vols[root] = &thumbVol{group: g, at: time.Now()}
	return g
}

func thumbSrc(path string) string {
	return strings.ToLower(strings.TrimPrefix(path, volumeRoot(path)))
}

func thumbID(group, src string, edge int) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%d|%s", edge, src))
	return group + "/" + enchex.EncodeToString(h[:12])
}

func (t *thumbStore) file(key string) string {
	g, h, _ := strings.Cut(key, "/")
	return filepath.Join(t.base(), g, h[:2], h+".mv")
}

// load liest die Liste, einmal je Lauf. Gesperrt aufrufen.
func (t *thumbStore) load() {
	if t.recs != nil {
		return
	}
	t.recs = map[string]*thumbRec{}
	if f, err := os.Open(filepath.Join(t.base(), "liste.gob")); err == nil {
		if gob.NewDecoder(f).Decode(&t.recs) != nil {
			t.recs = map[string]*thumbRec{}
		}
		f.Close()
	}
	_, open := os.Stat(filepath.Join(t.base(), "offen"))
	if open == nil || len(t.recs) == 0 { // zuletzt nicht sauber beendet: nachsehen, was wirklich da ist
		old := t.recs
		t.recs = map[string]*thumbRec{}
		filepath.WalkDir(t.base(), func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil
			}
			st, err := e.Info()
			if err != nil {
				return nil
			}
			h, ok := strings.CutSuffix(e.Name(), ".mv")
			g := filepath.Base(filepath.Dir(filepath.Dir(p)))
			switch r := old[g+"/"+h]; {
			case strings.HasSuffix(e.Name(), ".neu"):
				os.Remove(p)
			case !ok || len(h) != 24:
			case r != nil:
				r.Size = st.Size()
				t.recs[g+"/"+h] = r
			default: // Quelle unbekannt: beim Löschen nicht zu finden, also lieber weg
				os.Remove(p)
			}
			return nil
		})
		t.touch()
	}
	t.sum = [2]int64{}
	for k, r := range t.recs {
		if r == nil || len(k) < 27 {
			delete(t.recs, k)
			continue
		}
		t.sum[thumbWeg(k)] += r.Size
	}
}

// touch: Die Liste hat sich geändert. Gespeichert wird höchstens alle 20 Sekunden.
func (t *thumbStore) touch() {
	if !t.dirty {
		t.dirty = true
		if os.MkdirAll(t.base(), 0o755) == nil {
			os.WriteFile(filepath.Join(t.base(), "offen"), nil, 0o644)
		}
	}
	if t.saveAt == nil {
		t.saveAt = time.AfterFunc(20*time.Second, t.save)
	}
}

func (t *thumbStore) save() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.saveAt != nil {
		t.saveAt.Stop()
		t.saveAt = nil
	}
	if !t.dirty {
		return
	}
	var b bytes.Buffer
	p := filepath.Join(t.base(), "liste.gob")
	if gob.NewEncoder(&b).Encode(t.recs) != nil || os.WriteFile(p+".neu", b.Bytes(), 0o644) != nil || replaceFile(p+".neu", p) != nil {
		return
	}
	os.Remove(filepath.Join(t.base(), "offen"))
	t.dirty = false
}

func (t *thumbStore) use(r *thumbRec) {
	now := time.Now().Unix()
	if now-r.Last > 3600 || r.Uses == 0 {
		r.Uses = min(r.Uses, 60000) + 1
		r.Last = now
		t.touch()
	}
}

// thumbWorth: Lohnt sich ein Vorschaubild auf der Platte?
func thumbWorth(path string, size int64) bool {
	return !thumbOff.Load() && !isDevicePath(path) && (size >= thumbSmall || strings.EqualFold(filepath.Ext(path), ".pdf"))
}

type thumbInfo struct {
	pages int
	slow  bool // ließ sich nicht malen, weil es zu lange dauert
}

func (t *thumbStore) head(b []byte, mod time.Time, size int64) (thumbInfo, bool) {
	le := binary.LittleEndian
	if len(b) < thumbHead || string(b[:4]) != thumbMagic || int64(le.Uint64(b[4:])) != mod.UnixNano() || int64(le.Uint64(b[12:])) != size {
		return thumbInfo{}, false
	}
	return thumbInfo{int(le.Uint32(b[20:])), le.Uint32(b[24:]) == 1}, true
}

// get holt ein Vorschaubild. ok=false: keins da, oder die Quelle ist inzwischen anders.
func (t *thumbStore) get(path string, edge int, mod time.Time, size int64) (img *image.RGBA, in thumbInfo, ok bool) {
	if !thumbWorth(path, size) {
		return nil, in, false
	}
	g := t.group(volumeRoot(path))
	if g == "" {
		return nil, in, false
	}
	key := thumbID(g, thumbSrc(path), edge)
	t.mu.Lock()
	t.load()
	r := t.recs[key]
	t.mu.Unlock()
	if r == nil {
		return nil, in, false
	}
	b, err := os.ReadFile(t.file(key))
	if err == nil {
		if in, ok = t.head(b, mod, size); ok && !in.slow {
			src := decodeSafe(b[thumbHead:])
			if ok = src != nil; ok {
				img = image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
				draw.Draw(img, img.Rect, src, src.Bounds().Min, draw.Src)
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ok && in.slow && time.Now().Unix()-r.Last > 86400 { // vielleicht war der PC nur beschäftigt
		ok = false
	}
	if t.recs[key] != r {
		return img, in, ok
	}
	if ok && in.slow {
	} else if ok {
		t.use(r)
	} else { // überschrieben, beschädigt oder von Hand gelöscht
		t.drop(key)
	}
	return img, in, ok
}

// has: Ist ein gültiges Vorschaubild da? Ohne es zu entpacken.
func (t *thumbStore) has(path string, edge int, mod time.Time, size int64) bool {
	g := t.group(volumeRoot(path))
	if g == "" {
		return false
	}
	key := thumbID(g, thumbSrc(path), edge)
	t.mu.Lock()
	t.load()
	r := t.recs[key]
	t.mu.Unlock()
	if r == nil {
		return false
	}
	f, err := os.Open(t.file(key))
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, thumbHead)
	f.Read(b)
	_, ok := t.head(b, mod, size)
	return ok
}

// put legt ein Vorschaubild ab, img=nil: ließ sich nicht malen. Liefert die Größe.
func (t *thumbStore) put(path string, edge int, mod time.Time, size int64, img *image.RGBA, in thumbInfo) int64 {
	if !thumbWorth(path, size) || img == nil && !in.slow {
		return 0
	}
	root := volumeRoot(path)
	g := t.group(root)
	if g == "" {
		return 0
	}
	le := binary.LittleEndian
	b := bytes.NewBufferString(thumbMagic)
	h := le.AppendUint64(nil, uint64(mod.UnixNano()))
	h = le.AppendUint64(h, uint64(size))
	h = le.AppendUint32(h, uint32(in.pages))
	h = le.AppendUint32(h, map[bool]uint32{true: 1}[in.slow])
	b.Write(h)
	if img != nil {
		var err error
		if img.Opaque() {
			err = jpeg.Encode(b, img, &jpeg.Options{Quality: 84})
		} else {
			err = png.Encode(b, img)
		}
		if err != nil {
			return 0
		}
	}
	src := thumbSrc(path)
	key := thumbID(g, src, edge)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.load()
	if !lxIs(root) {
		root = strings.ToUpper(root)
	}
	if v := t.vols[root]; thumbOff.Load() || v == nil || v.group != g || !v.gone.IsZero() { // inzwischen abgezogen oder ausgeschaltet
		return 0
	}
	if time.Since(t.freeAt) > time.Minute {
		t.freeAt = time.Now()
		os.MkdirAll(t.base(), 0o755)
		free, total := t.free(t.base())
		t.full = total > 0 && free < thumbReserve
	}
	n := int64(b.Len())
	if t.full || n > t.limit(thumbWeg(g))/10 {
		return 0
	}
	t.trim(thumbWeg(g), n, filepath.Dir(g+"/"+src))
	p := t.file(key)
	if os.MkdirAll(filepath.Dir(p), 0o755) != nil || os.WriteFile(p+".neu", b.Bytes(), 0o644) != nil || replaceFile(p+".neu", p) != nil {
		os.Remove(p + ".neu")
		t.full, t.freeAt = true, time.Now()
		return 0
	}
	r := t.recs[key]
	if r == nil {
		r = &thumbRec{Src: src}
		t.recs[key] = r
	}
	t.sum[thumbWeg(g)] += n - r.Size
	r.Size, r.Last = n, time.Now().Unix()
	t.touch()
	return n
}

// drop löscht ein Vorschaubild. Gesperrt aufrufen.
func (t *thumbStore) drop(key string) {
	if r := t.recs[key]; r != nil {
		t.sum[thumbWeg(key)] -= r.Size
		delete(t.recs, key)
		os.Remove(t.file(key))
		t.touch()
	}
}

// trim macht Platz für need Bytes. Zuerst geht, was lange nicht und selten gebraucht
// wurde: Jeder Gebrauch zählt wie ein Tag. Der Ordner here kommt zuletzt dran,
// solange er höchstens drei Viertel des Platzes braucht.
func (t *thumbStore) trim(i int, need int64, here string) {
	most := t.limit(i)
	if t.sum[i]+need <= most {
		return
	}
	type old struct {
		key   string
		here  bool
		score int64
	}
	var l []old
	mine := need
	for k, r := range t.recs {
		if thumbWeg(k) == i {
			g, _, _ := strings.Cut(k, "/")
			at := filepath.Dir(g+"/"+r.Src) == here
			if at {
				mine += r.Size
			}
			l = append(l, old{k, at, r.Last + int64(min(r.Uses, 30))*86400})
		}
	}
	first := mine > most*3/4 // Ein riesiger Ordner darf nicht alles andere verdrängen
	slices.SortFunc(l, func(a, b old) int {
		if a.here != b.here {
			return map[bool]int{first: -1, !first: 1}[a.here]
		}
		return cmp.Compare(a.score, b.score)
	})
	for _, o := range l { // gleich ein Zehntel, sonst wäre bei jedem Bild aufzuräumen
		if t.sum[i]+need <= most*9/10 {
			return
		}
		t.drop(o.key)
	}
}

func (t *thumbStore) dropGroup(g string) {
	if g == "" {
		return
	}
	t.load()
	for k, r := range t.recs {
		if strings.HasPrefix(k, g+"/") {
			t.sum[thumbWeg(k)] -= r.Size
			delete(t.recs, k)
			t.touch()
		}
	}
	os.RemoveAll(filepath.Join(t.base(), g))
}

// present: diese Laufwerke sind gerade da. Vorschaubilder abgezogener Wechselmedien
// werden gelöscht. Fragt kein Laufwerk.
func (t *thumbStore) present(roots map[string]bool, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for root, v := range t.vols {
		switch {
		case thumbWeg(v.group) == 0:
		case roots[root]:
			v.gone = time.Time{}
		case v.gone.IsZero():
			v.gone = now
		case now.Sub(v.gone) >= thumbGone:
			t.dropGroup(v.group)
			delete(t.vols, root)
		}
	}
}

// sweep beim Start: Was wurde abgezogen, während Medusa nicht lief?
func (t *thumbStore) sweep(roots []string) {
	l, _ := filepath.Glob(filepath.Join(t.base(), "w-*"))
	if len(l) == 0 {
		return
	}
	live := map[string]bool{}
	for _, r := range roots {
		live[t.group(r)] = true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range l {
		if g := filepath.Base(p); !live[g] {
			t.dropGroup(g)
		}
	}
}

// forget: Diese Dateien und Ordner wurden gelöscht, ihre Vorschaubilder auch.
func (t *thumbStore) forget(paths []string) {
	gone := map[string]bool{}
	groups := map[string]string{}
	for _, p := range paths {
		if isDevicePath(p) {
			continue
		}
		root := volumeRoot(p)
		if _, ok := groups[root]; !ok {
			groups[root] = t.group(root)
		}
		gone[groups[root]+"/"+strings.TrimRight(thumbSrc(p), `\/`)] = true
	}
	if len(gone) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.load()
	for k, r := range t.recs {
		g, _, _ := strings.Cut(k, "/")
		for p := g + "/" + r.Src; len(p) > len(g)+1; {
			if gone[p] {
				t.drop(k)
				break
			}
			i := strings.LastIndexAny(p, `\/`)
			if i <= len(g) {
				break
			}
			p = p[:i]
		}
	}
}

// prune: In diesem Ordner gibt es nur noch diese Dateien. Vorschaubilder von anderswo
// gelöschten oder umbenannten räumt Medusa hier mit auf.
func (t *thumbStore) prune(dir string, names map[string]bool) {
	g := t.group(volumeRoot(dir))
	if g == "" {
		return
	}
	src := strings.TrimRight(thumbSrc(dir+string(filepath.Separator)), `\/`)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.load()
	for k, r := range t.recs {
		if !strings.HasPrefix(k, g+"/") {
			continue
		}
		if i := strings.LastIndexAny(r.Src, `\/`); strings.TrimRight(r.Src[:max(i, 0)], `\/`) == src && !names[r.Src[i+1:]] {
			t.drop(k)
		}
	}
}

// roomFor: Ist noch Platz, um den Rest eines Ordners auf Vorrat abzulegen?
func (t *thumbStore) roomFor(path string, used int64) bool {
	g := t.group(volumeRoot(path))
	return g != "" && !thumbOff.Load() && used < t.limit(thumbWeg(g))/2
}

func (t *thumbStore) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.saveAt != nil {
		t.saveAt.Stop()
		t.saveAt = nil
	}
	os.RemoveAll(t.base())
	t.recs, t.sum, t.dirty = map[string]*thumbRec{}, [2]int64{}, false
}

func (t *thumbStore) stat() (files int, fixed, removable int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.load()
	return len(t.recs), t.sum[0], t.sum[1]
}

func (a *app) thumbMenu() {
	set := func(off bool) {
		a.cfg.NoThumbDisk = off
		a.cfg.save()
		thumbOff.Store(off)
	}
	if a.cfg.NoThumbDisk {
		if a.choose("Vorschau-Speicher", "Der Vorschau-Speicher ist aus. Medusa malt Vorschaubilder jedes\nMal neu und legt nichts davon auf der Platte ab.", false, "Schließen", "Einschalten") == 1 {
			set(false)
		}
		return
	}
	n, f, w := thumbs.stat()
	text := fmt.Sprintf("Medusa merkt sich fertige Vorschaubilder auf der Platte, dann\nsind sie beim nächsten Mal sofort da.\n\nGerade: %d Bilder\n  feste Laufwerke:  %s von höchstens %s\n  Wechselmedien:    %s von höchstens %s\n\nIst es voll, geht zuerst, was lange nicht und selten gebraucht wurde.\nBilder von Wechselmedien löscht Medusa nach dem Abziehen.\n\nOrdner: %s",
		n, human(f), human(thumbs.limF), human(w), human(thumbs.limW), tail(thumbs.base(), 56))
	switch a.choose("Vorschau-Speicher", text, false, "Schließen", "Leeren", "Ausschalten und leeren") {
	case 1:
		thumbs.clear()
	case 2:
		set(true)
		thumbs.clear()
	}
}
