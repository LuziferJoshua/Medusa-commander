package app

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ★-Ansichten: Was es auf dem Laufwerk nicht gibt, erscheint gar nicht erst. In der
// Ansicht wählt die oberste Zeile, welche Größen man sieht, bei Bildern die Auflösung.

const aggBandMark = "::groesse::"

type aggBand struct {
	name, text string
	upTo       int64 // bis einschließlich, 0 = nach oben offen
}

var sizeBands = []aggBand{
	{"sehr klein", "bis 500 KB", 500 << 10},
	{"klein", "500 KB bis 3 MB", 3 << 20},
	{"mittel", "3 bis 80 MB", 80 << 20},
	{"groß", "80 MB bis 1 GB", 1 << 30},
	{"sehr groß", "über 1 GB", 0},
}

var pixBands = []aggBand{ // Bildpunkte
	{"sehr klein", "bis 640 × 480", 640 * 480},
	{"klein", "bis Full HD, 1920 × 1080", 1920 * 1200},
	{"mittel", "bis 4K, etwa 8 Megapixel", 8_900_000},
	{"groß", "bis 25 Megapixel, normale Fotos", 25_500_000},
	{"sehr groß", "über 25 Megapixel", 0},
	{"unbekannt", "Auflösung nicht lesbar", 0},
}

func bandText(b aggBand) string { return strings.ToUpper(b.name[:1]) + b.name[1:] + ": " + b.text }

func inBand(l []aggBand, n int64) int {
	for i, b := range l {
		if n <= b.upTo || b.upTo == 0 {
			return i
		}
	}
	return 0
}

// bandsFor: Bilder auf einem Laufwerk nach Auflösung. Beim Handy müsste man dafür jedes
// Bild erst übertragen, dort zählt die Dateigröße.
func bandsFor(path, id string) (l []aggBand, pix bool) {
	if id == "img" && !isPhonePath(path) {
		return pixBands, true
	}
	return sizeBands, false
}

func (p *panel) bandID() string {
	if _, id, _ := localAggType(p.path); id != "" {
		return id
	}
	if mtpIsPath(p.path) {
		_, id := aggType(p.path)
		return id
	}
	return ""
}

func bandOf(e *entry, l []aggBand, pix bool) int {
	if !pix {
		return inBand(l, e.size)
	}
	d, _ := picSizes.get(picKey(e))
	if d.W == 0 {
		return len(l) - 1
	}
	return inBand(l, int64(d.W)*int64(d.H))
}

// band siebt die Liste einer ★-Ansicht (ohne „..“) und setzt die Zeile zum Umstellen davor.
func (p *panel) banded(id string, list []entry) (head entry, out []entry) {
	l, pix := bandsFor(p.path, id)
	what := map[bool]string{false: "★ Größe: ", true: "★ Auflösung: "}[pix]
	head = entry{dir: true, quick: true, size: -1, path: aggBandMark}
	if p.band <= 0 || p.band > len(l) {
		p.bandAll = nil
		head.name = fmt.Sprintf("%salle Dateien (%s) ►", what, thousands(int64(len(list))))
		return head, list
	}
	p.bandAll = list
	if pix {
		var miss []entry
		for i := range list {
			if _, ok := picSizes.get(picKey(&list[i])); !ok {
				miss = append(miss, list[i])
			}
		}
		if len(miss) <= 20 { // seit dem Umstellen dazugekommen
			for i := range miss {
				picSizes.put(picKey(&miss[i]), picDim(miss[i].path))
			}
		}
	}
	for i := range list {
		if bandOf(&list[i], l, pix) == p.band-1 {
			out = append(out, list[i])
		}
	}
	b := l[p.band-1]
	head.name = fmt.Sprintf("%s%s, %s (%s von %s) ►", what, b.name, b.text, thousands(int64(len(out))), thousands(int64(len(list))))
	return head, out
}

// bandMenu: Enter oder Klick auf die oberste Zeile.
func (a *app) bandMenu(p *panel) {
	id := p.bandID()
	if id == "" {
		return
	}
	l, pix := bandsFor(p.path, id)
	list := p.bandAll
	if list == nil {
		for _, e := range p.entries {
			if !e.up && !e.quick {
				list = append(list, e)
			}
		}
	}
	count, known := make([]int, len(l)), true
	for i := range list {
		if pix && known {
			_, known = picSizes.get(picKey(&list[i]))
		}
		if known {
			count[bandOf(&list[i], l, pix)]++
		}
	}
	mark := func(on bool) string { return map[bool]string{true: "● ", false: "  "}[on] }
	items, to := []string{mark(p.band == 0) + "Alle Dateien (" + thousands(int64(len(list))) + ")"}, []int{0}
	for i, b := range l {
		s := mark(p.band == i+1) + bandText(b)
		if known {
			s += " (" + thousands(int64(count[i])) + ")"
		}
		if pix && i == len(l)-1 && known && count[i] == 0 {
			continue
		}
		items, to = append(items, s), append(to, i+1)
	}
	x0, _ := a.panelX(a.act)
	n := a.popup(x0+3, bodyY+2, items)
	if n < 0 || n >= len(to) {
		return
	}
	if pix && to[n] > 0 && !known && !a.readPics(list, p.disk.rotating) {
		return
	}
	p.band, p.bandPath = to[n], p.path
	a.fault(p.load(p.path, ""))
	p.cur, p.top = min(1, len(p.entries)-1), 0
}

// ---- Auflösung der Bilder ----

type picWH struct{ W, H uint32 } // 0 = nicht lesbar

type picStore struct {
	mu     sync.Mutex
	m      map[string]picWH
	loaded bool
	dirty  bool
}

var picSizes picStore

func picKey(e *entry) string { return fmt.Sprintf("%s|%d|%d", e.path, e.size, e.mtime.Unix()) }

func picFile() string { return filepath.Join(idxDir(), "aufloesungen.gob") }

func (s *picStore) load() { // mu gehalten
	if s.loaded {
		return
	}
	s.loaded, s.m = true, map[string]picWH{}
	if f, err := os.Open(picFile()); err == nil {
		defer f.Close()
		if gob.NewDecoder(bufio.NewReader(f)).Decode(&s.m) != nil || s.m == nil {
			s.m = map[string]picWH{}
		}
	}
}

func (s *picStore) get(k string) (picWH, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	d, ok := s.m[k]
	return d, ok
}

func (s *picStore) put(k string, d picWH) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if len(s.m) > 500_000 { // sonst wächst die Datei ewig
		s.m = map[string]picWH{}
	}
	s.m[k], s.dirty = d, true
}

func (s *picStore) save() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return
	}
	var b bytes.Buffer
	if gob.NewEncoder(&b).Encode(s.m) != nil || os.MkdirAll(idxDir(), 0o755) != nil {
		return
	}
	tmp := picFile() + ".neu"
	if os.WriteFile(tmp, b.Bytes(), 0o644) == nil && os.Rename(tmp, picFile()) == nil {
		s.dirty = false
	}
}

// readPics liest die Auflösung aller Bilder. Das geschieht nur einmal, danach weiß Medusa sie.
func (a *app) readPics(list []entry, slow bool) bool {
	var todo []*entry
	for i := range list {
		if _, ok := picSizes.get(picKey(&list[i])); !ok {
			todo = append(todo, &list[i])
		}
	}
	workers := 8
	if slow {
		workers = 2 // mehr ließen den Kopf der Platte nur hin und her springen
	}
	var next, done atomic.Int64
	err := a.busyLive("", "", 70, 3, nil, func(stop func() bool, show func(string, []string)) error {
		t0 := time.Now()
		tell := func() {
			n := done.Load()
			left := ""
			if d := time.Since(t0); n > 50 && d > 2*time.Second {
				left = ", noch etwa " + dur(time.Duration(float64(d)/float64(n)*float64(int64(len(todo))-n)))
			}
			show("Auflösung der Bilder lesen", []string{fmt.Sprintf("%s von %s Bildern%s", thousands(n), thousands(int64(len(todo))), left), "", "Nur beim ersten Mal, danach merkt Medusa sie sich."})
		}
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for !stop() {
					i := next.Add(1) - 1
					if i >= int64(len(todo)) {
						return
					}
					picSizes.put(picKey(todo[i]), picDim(todo[i].path))
					done.Add(1)
				}
			})
		}
		end := make(chan struct{})
		go func() { wg.Wait(); close(end) }()
		for {
			tell()
			select {
			case <-end:
				if stop() {
					return errCancelled
				}
				return nil
			case <-time.After(150 * time.Millisecond):
			}
		}
	})
	go picSizes.save()
	return err == nil
}

// picDim: Breite und Höhe aus den Kopfdaten, ohne das Bild zu entpacken.
func picDim(path string) (d picWH) {
	defer func() { _ = recover() }() // kaputte Bilder
	f, err := rdOpen(path)
	if err != nil {
		return
	}
	defer f.Close()
	set := func(w, h uint32) {
		if w > 0 && h > 0 && w < 1<<20 && h < 1<<20 && uint64(w)*uint64(h) > uint64(d.W)*uint64(d.H) {
			d = picWH{w, h}
		}
	}
	b := make([]byte, 64)
	n, _ := f.ReadAt(b, 0)
	b = b[:n]
	be := binary.BigEndian
	switch {
	case n < 26:
	case string(b[:4]) == "8BPS":
		set(be.Uint32(b[18:]), be.Uint32(b[14:]))
	case string(b[4:8]) == "ftyp": // HEIC, AVIF: die größte Angabe ist das ganze Bild
		t := make([]byte, 512<<10)
		k, _ := f.ReadAt(t, 0)
		t = t[:k]
		for i := 0; ; {
			x := bytes.Index(t[i:], []byte("ispe"))
			if x < 0 || i+x+16 > len(t) {
				break
			}
			i += x + 4
			set(be.Uint32(t[i+4:]), be.Uint32(t[i+8:]))
		}
	case string(b[:4]) == "II*\x00" || string(b[:4]) == "MM\x00*" || string(b[:4]) == "IIU\x00" || string(b[:2]) == "II" && string(b[2:4]) == "RO":
		tiffDims(f, b, set)
	default:
		if c, _, err := image.DecodeConfig(bufio.NewReaderSize(io.NewSectionReader(f, 0, 1<<40), 32<<10)); err == nil && c.Width > 0 && c.Height > 0 {
			set(uint32(c.Width), uint32(c.Height))
		}
	}
	return d
}

// tiffDims: TIFF und die meisten Kamera-Rohbilder. Die Vorschaubilder darin sind kleiner.
func tiffDims(r io.ReaderAt, head []byte, set func(w, h uint32)) {
	var o binary.ByteOrder = binary.LittleEndian
	if head[0] == 'M' {
		o = binary.BigEndian
	}
	todo, seen := []uint32{o.Uint32(head[4:])}, map[uint32]bool{}
	for len(todo) > 0 && len(seen) < 32 {
		at := todo[0]
		todo = todo[1:]
		if at == 0 || seen[at] {
			continue
		}
		seen[at] = true
		c := make([]byte, 2)
		if readAll(r, c, int64(at)) != nil {
			continue
		}
		t := make([]byte, 12*int(o.Uint16(c))+4)
		if readAll(r, t, int64(at)+2) != nil {
			continue
		}
		var w, h uint32
		for i := 0; i+12 < len(t); i += 12 {
			tag, typ, n := o.Uint16(t[i:]), o.Uint16(t[i+2:]), o.Uint32(t[i+4:])
			v := o.Uint32(t[i+8:])
			if typ == 3 {
				v = uint32(o.Uint16(t[i+8:]))
			}
			switch tag {
			case 256, 0xA002:
				w = max(w, v)
			case 257, 0xA003:
				h = max(h, v)
			case 0x8769:
				todo = append(todo, v)
			case 330: // weitere Bilder in derselben Datei
				if n == 1 {
					todo = append(todo, v)
				} else if n < 16 {
					l := make([]byte, 4*n)
					if readAll(r, l, int64(v)) == nil {
						for k := range n {
							todo = append(todo, o.Uint32(l[4*k:]))
						}
					}
				}
			}
		}
		set(w, h)
		todo = append(todo, o.Uint32(t[len(t)-4:]))
	}
}

// ---- Leere ★-Ordner ausblenden ----

// aggKinds: welche Arten es unter root gibt. known = false: noch nicht durchsucht.
func aggKinds(root string, wide bool) (have uint8, known bool) {
	if idxOff.Load() {
		return 0, false
	}
	vol := volumeRoot(root)
	idxMu.Lock()
	d := idxDrives[idxKey(vol)]
	idxMu.Unlock()
	if d == nil {
		return 0, false
	}
	pre := ""
	if !wide {
		pre = strings.Trim(strings.TrimPrefix(filepath.Clean(root), filepath.Clean(vol)), string(filepath.Separator))
		if pre != "" {
			pre += string(filepath.Separator)
		}
	}
	for i := range d.Files {
		f := &d.Files[i]
		if f.Kind&^have == 0 || len(f.Rel) < len(pre) || !strings.EqualFold(f.Rel[:len(pre)], pre) {
			continue
		}
		if have |= f.Kind; have&kAll == kAll {
			break
		}
	}
	return have, true
}

// aggEmpty: Von dieser Art gibt es dort sicher nichts.
func aggEmpty(root, id string, wide bool) bool {
	have, known := aggKinds(root, wide)
	return known && have&kindBit[id] == 0
}

// starsStale: Seit dem Anzeigen der Laufwerkswurzel kam eine Art dazu oder fiel weg.
func starsStale(p *panel) bool {
	if p.tree || p.path == computerPath || isDevicePath(p.path) || discView(p.path) && !lxIs(p.path) || !isDriveRoot(p.path) {
		return false
	}
	have, known := aggKinds(p.path, true)
	if !known {
		return false
	}
	show := map[string]bool{}
	for _, e := range p.entries {
		if e.quick {
			if _, id, wide := localAggType(e.path); id != "" {
				if wide {
					show[id] = true
				} else if root, _, _ := localAggType(e.path); aggEmpty(root, id, false) {
					return true
				}
			}
		}
	}
	for _, d := range driveAggDefs {
		if (have&kindBit[d.id] != 0) != show[d.id] {
			return true
		}
	}
	return false
}

// hideEmpty nimmt aus den Einträgen oben am Laufwerk die ★, zu denen es nichts gibt.
func hideEmpty(root string, l []entry) []entry {
	out := l[:0]
	hid := false
	kinds := map[string][2]uint8{}
	for _, e := range l {
		if at, id, wide := localAggType(cmp.Or(e.path, "?")); id != "" {
			k, ok := kinds[fmt.Sprint(at, wide)]
			if !ok {
				have, known := aggKinds(at, wide)
				if k[0] = have; known {
					k[1] = 1
				}
				kinds[fmt.Sprint(at, wide)] = k
			}
			if k[1] == 1 && k[0]&kindBit[id] == 0 {
				hid = true
				continue
			}
		}
		out = append(out, e)
	}
	if hid {
		indexRequest(root) // vielleicht ist inzwischen etwas dazugekommen
	}
	return out
}
