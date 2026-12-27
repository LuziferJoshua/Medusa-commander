package app

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Linux-Partitionen: Windows kennt sie nicht und bietet nur an, sie zu formatieren.
// Medusa liest sie direkt von der Platte (extfs.go) und zeigt sie wie ein Laufwerk.
// Schreiben geht nur nach ausdrücklicher Freigabe (lxwrite.go).
//
// Die Pfade sehen aus wie eine Netzwerkfreigabe (\\Linux-Platte\Daten\home\anna),
// damit alles, was Pfade zerlegt, weiter funktioniert.

const lxName = "Linux-Platte"

var lxHead = map[bool]string{true: `\\` + lxName + `\`, false: "/" + lxName + "/"}[runtime.GOOS == "windows"]

// lxDisk ist eine Platte, wie das System sie anbietet (lxdisk_*.go).
type lxDisk struct {
	number int
	sig    string // ändert sich mit jeder anderen Platte oder Aufteilung
	size   int64
	sector int64
	dev    io.ReaderAt            // liest ab Anfang der Platte, beliebig krumme Stellen
	rw     func() (extDev, error) // öffnet sie zum Schreiben, nil = geht nicht
}

type lxPart struct {
	name  string // im Pfad
	label string
	kind  string // ext4, btrfs …
	disk  lxDisk
	no    int // Nummer der Partition, 0 = Platte ohne Aufteilung
	size  int64
	fs    *extFS
	err   error         // warum sie nicht lesbar ist
	off   int64         // wo sie auf der Platte beginnt
	read  *atomic.Int64 // wird noch gelesen, so weit ist sie. nil = fertig
	sys   int           // 1 = darauf liegt ein Linux-System, 2 = nicht, 0 = noch nicht nachgesehen
}

var lx struct {
	mu      sync.Mutex // nur kurz halten
	parts   []*lxPart
	at      time.Time
	plugged string     // lxPlugged beim letzten Nachfragen
	since   time.Time  // seitdem unverändert
	busy    sync.Mutex // während die Platten gelesen werden
	sigs    map[int]string
	found   map[int][]*lxPart
	again   time.Time           // dann nach einem Lesefehler noch einmal versuchen
	tries   map[int]int         // so oft schon, je Platte
	members map[int][]*lxMember // Teile von etwas Größerem, je Platte
	teams   map[string]*lxTeam  // was sich daraus ergab
	pubMu   sync.Mutex          // für half und lxPublish daraus
	half    *lxPart             // wird gerade gelesen
	news    func()              // eine Partition ist dazugekommen oder fertig gelesen
}

var lxPlugged = lxDevices // im Test ersetzt

var lxDisks = lxList // im Test: Image-Dateien statt Platten

func lxIs(path string) bool {
	return len(path) >= len(lxHead)-1 && strings.EqualFold(path[:len(lxHead)-1], lxHead[:len(lxHead)-1]) &&
		(len(path) == len(lxHead)-1 || path[len(lxHead)-1] == filepath.Separator)
}

func (p *lxPart) root() string { return lxHead + p.name + string(filepath.Separator) }

// lxRoot: die Wurzel der Partition, auf der path liegt.
func lxRoot(path string) string {
	n, _, _ := strings.Cut(strings.TrimLeft(path[min(len(lxHead), len(path)):], string(filepath.Separator)), string(filepath.Separator))
	return lxHead + n + string(filepath.Separator)
}

func lxIsRoot(path string) bool {
	sep := string(filepath.Separator)
	return lxIs(path) && strings.EqualFold(strings.TrimRight(path, sep), strings.TrimRight(lxRoot(path), sep))
}

// lxParts: die gefundenen Partitionen. Neue Platten werden nebenher gelesen, damit eine
// langsame oder kranke Platte nichts aufhält.
func lxParts() []*lxPart { return lxLook(true) }

// lxLook: quiet = nur dann bei den Platten nachfragen, wenn sich an den angeschlossenen
// Geräten etwas geändert hat. Schon die Frage nach der Aufteilung kann eine schlafende
// Platte wecken.
func lxLook(quiet bool) []*lxPart {
	lx.mu.Lock()
	defer lx.mu.Unlock()
	if time.Since(lx.at) > 2*time.Second {
		lx.at = time.Now()
		now := lxPlugged()
		if now != lx.plugged {
			lx.plugged, lx.since = now, time.Now()
		}
		if !quiet || now == "" || time.Since(lx.since) < plugReady || !lx.again.IsZero() && time.Now().After(lx.again) {
			lx.again = time.Time{}
			go func() {
				if lx.busy.TryLock() {
					lxRescan()
					lx.busy.Unlock()
				}
			}()
		}
	}
	return slices.Clone(lx.parts)
}

// lxPlug sieht sofort nach und wartet darauf.
func lxPlug() {
	lx.busy.Lock()
	lxRescan()
	lx.busy.Unlock()
}

func lxRescan() { // lx.busy gehalten
	lxScanAt.Store(time.Now().UnixNano())
	defer lxScanAt.Store(0)
	lxScan(lxDisks()) // schon das Öffnen einer schlafenden Platte dauert
}

func lxScan(disks []lxDisk) {
	if lx.sigs == nil {
		lx.sigs, lx.found, lx.tries = map[int]string{}, map[int][]*lxPart{}, map[int]int{}
		lx.members = map[int][]*lxMember{}
	}
	here := map[int]bool{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	t0 := time.Now()
	for _, d := range disks {
		here[d.number] = true
		mu.Lock()
		fresh := lx.sigs[d.number] != d.sig
		lx.sigs[d.number] = d.sig
		mu.Unlock()
		if fresh {
			wg.Go(func() { // zugleich: Eine schlafende Platte hält die anderen nicht auf
				seen := &lxFaults{r: d.dev}
				d.dev = seen
				l, team := lxRead(d, func(l []*lxPart) { // schon einmal zeigen, was gerade gelesen wird
					mu.Lock()
					lx.found[d.number] = l
					lxPublish()
					mu.Unlock()
				})
				slowDrive("Aufteilung Platte", fmt.Sprint(d.number), t0)
				mu.Lock()
				defer mu.Unlock()
				lx.found[d.number], lx.members[d.number] = l, team
				if !seen.bad.Load() || !slices.ContainsFunc(l, func(p *lxPart) bool { return p.fs == nil }) && len(l) > 0 {
					delete(lx.tries, d.number)
				} else if lx.tries[d.number]++; lx.tries[d.number] <= 5 { // läuft vielleicht noch an, oder das USB-Kabel wackelt
					devLog("Platte %d: Aufteilung nicht lesbar, Versuch %d: %v", d.number, lx.tries[d.number], seen.err())
					delete(lx.sigs, d.number)
					lx.mu.Lock()
					lx.again = time.Now().Add(time.Duration(lx.tries[d.number]) * 10 * time.Second)
					lx.mu.Unlock()
				}
			})
		}
	}
	wg.Wait()
	for n := range lx.found {
		if !here[n] {
			delete(lx.found, n)
			delete(lx.members, n)
			delete(lx.sigs, n)
			delete(lx.tries, n)
		}
	}
	lxJoin()
	lx.pubMu.Lock()
	lxPublish()
	lx.pubMu.Unlock()
}

// lxFaults merkt sich, ob beim Lesen ein Fehler auftrat.
type lxFaults struct {
	r   io.ReaderAt
	bad atomic.Bool
	e   atomic.Value
}

func (f *lxFaults) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.r.ReadAt(p, off)
	if err != nil && err != io.EOF {
		f.e.Store(err.Error())
		f.bad.Store(true)
	}
	return n, err
}

func (f *lxFaults) err() string { s, _ := f.e.Load().(string); return s }

// lxPublish macht aus dem, was auf den Platten gefunden wurde, die Liste der Partitionen.
func lxPublish() {
	var all []*lxPart
	inside := map[*lxPart]bool{}
	for _, t := range lx.teams {
		all = append(all, t.parts...)
		for _, p := range t.in {
			inside[p] = true
		}
	}
	for _, l := range lx.found {
		for _, p := range l {
			if !inside[p] {
				all = append(all, p)
			}
		}
	}
	if lx.half != nil {
		all = append(all, lx.half)
	}
	slices.SortFunc(all, func(a, b *lxPart) int {
		return cmp.Or((a.disk.number-b.disk.number)*1000+a.no-b.no, strings.Compare(a.label, b.label))
	})
	used := map[string]bool{}
	for i, p := range all {
		q := *p // die Namen hängen davon ab, was sonst noch da ist
		q.name = safeName(q.label)
		if q.label == "" {
			q.name = fmt.Sprintf("Platte%d-Teil%d", q.disk.number, q.no)
		}
		for base, k := q.name, 2; used[strings.ToLower(q.name)]; k++ {
			q.name = fmt.Sprintf("%s-%d", base, k)
		}
		used[strings.ToLower(q.name)] = true
		all[i] = &q
	}
	lx.mu.Lock()
	what := func(l []*lxPart) (s string) {
		for _, p := range l {
			s += fmt.Sprint(p.name, p.read != nil, "|")
		}
		return s
	}
	news := what(all) != what(lx.parts)
	lx.parts = all
	tell := lx.news
	lx.mu.Unlock()
	if news && tell != nil {
		tell()
	}
}

type lxSlice struct {
	no        int
	off, size int64
}

// lxTable liest die Aufteilung der Platte (GPT oder MBR mit erweiterter Partition).
func lxTable(d lxDisk) (out []lxSlice) {
	le := binary.LittleEndian
	b := make([]byte, 512)
	if readAll(d.dev, b, 0) != nil || b[510] != 0x55 || b[511] != 0xAA {
		return nil
	}
	add := func(no int, off, size int64) {
		if off > 0 && size > 0 && off < d.size {
			out = append(out, lxSlice{no, off, min(size, d.size-off)})
		}
	}
	for i := range 4 {
		if b[446+16*i+4] != 0xEE {
			continue
		}
		for _, ss := range []int64{d.sector, 512, 4096} {
			h := make([]byte, 512)
			if readAll(d.dev, h, ss) != nil || string(h[:8]) != "EFI PART" {
				continue
			}
			n, step := int64(le.Uint32(h[80:])), int64(le.Uint32(h[84:]))
			if n > 1024 || step < 128 || step > 4096 {
				return nil
			}
			t := make([]byte, n*step)
			if readAll(d.dev, t, int64(le.Uint64(h[72:]))*ss) != nil {
				return nil
			}
			for k := range n {
				e := t[k*step:]
				if string(e[:16]) != string(make([]byte, 16)) {
					add(int(k)+1, int64(le.Uint64(e[32:]))*ss, int64(le.Uint64(e[40:])-le.Uint64(e[32:])+1)*ss)
				}
			}
			return out
		}
		return nil
	}
	ext := func(t byte) bool { return t == 5 || t == 0xF || t == 0x85 }
	for i := range 4 {
		e := b[446+16*i:]
		off, size := int64(le.Uint32(e[8:]))*d.sector, int64(le.Uint32(e[12:]))*d.sector
		if !ext(e[4]) {
			if e[4] != 0 {
				add(i+1, off, size)
			}
			continue
		}
		for at, no := off, 5; no < 200; no++ { // Kette in der erweiterten Partition
			t := make([]byte, 512)
			if readAll(d.dev, t, at) != nil || t[510] != 0x55 || t[511] != 0xAA {
				break
			}
			if t[450] != 0 {
				add(no, at+int64(le.Uint32(t[454:]))*d.sector, int64(le.Uint32(t[458:]))*d.sector)
			}
			if !ext(t[466]) {
				break
			}
			at = off + int64(le.Uint32(t[470:]))*d.sector
		}
	}
	return out
}

var lxShow = time.Second // dauert es länger, erscheint die Partition schon vorher in der Liste

// lxReading: Die Partition ist erkannt, ihr Journal wird noch gelesen.
type lxReading struct{ n *atomic.Int64 }

func (r lxReading) Error() string {
	return fmt.Sprintf("Diese Linux-Partition wird noch eingelesen (%s bisher). Sie wurde zuletzt nicht sauber abgemeldet, darum geht Medusa zuerst ihr Änderungsprotokoll durch. Gleich ist sie da.", human(r.n.Load()))
}

var lxVolume = volumeAt // im Test ersetzt

// lxLetter: Zeigt dieser Laufwerksbuchstabe auf eine Linux-Partition? Windows vergibt
// manchmal einen, kann sie aber nicht lesen und bietet dann an, sie zu formatieren.
func lxLetter(root string) *lxPart {
	disk, off, ok := lxVolume(root)
	if !ok {
		return nil
	}
	lx.mu.Lock()
	defer lx.mu.Unlock()
	for _, p := range lx.parts {
		if p.disk.number == disk && p.off == off {
			return p
		}
	}
	return nil
}

const notFormatted = "(nicht formatiert)"

// lxLetters nennt solche Buchstaben beim richtigen Namen.
func lxLetters(l []driveInfo) {
	for i := range l {
		if d := &l[i]; d.label == notFormatted {
			if p := lxLetter(d.root); p != nil {
				d.label = "Linux: " + cmp.Or(p.label, p.kind)
			}
		}
	}
}

// lxRead sucht auf einer Platte nach Linux-Partitionen.
func lxRead(d lxDisk, show func([]*lxPart)) (out []*lxPart, team []*lxMember) {
	list := lxTable(d)
	for _, x := range lostOf(d.sig) {
		if !slices.ContainsFunc(list, func(s lxSlice) bool { return s.off == x.off && s.size >= x.size }) && x.off < d.size {
			x.size = min(x.size, d.size-x.off)
			list = append(list, x)
		}
	}
	if len(list) == 0 {
		list = []lxSlice{{0, 0, d.size}}
	}
	for _, s := range list {
		p := &lxPart{disk: d, no: s.no, size: s.size, off: s.off}
		r := io.NewSectionReader(d.dev, s.off, s.size)
		base, room, md := s.off, s.size, mdLook(r, s.size)
		if md != nil && md.tail && md.level != 1 { // Reste eines alten Verbunds hinter einem gewöhnlichen Dateisystem?
			if n := extSize(r); n > 0 && n <= s.size {
				md = nil
			}
		}
		if md != nil {
			m := &lxMember{part: p, r: r, size: s.size, md: md, key: fmt.Sprint(d.sig, d.number, "/", s.no)}
			if md.level != 1 {
				p.kind, p.err = "RAID", errNasPart
				if md.level == 0 || md.level == -1 {
					team = append(team, m)
				} else {
					p.err = fmt.Errorf("Diese Partition gehört zu einem Linux-Verbund der Art RAID %d. Den kann Medusa nicht lesen, nur RAID 0, RAID 1 und aneinandergehängte Platten. Bitte nicht formatieren!", md.level)
				}
				out = append(out, p)
				continue
			}
			team = append(team, m)
			base, room = s.off+md.off, md.size
			r = io.NewSectionReader(d.dev, base, room)
		}
		kind, why, _ := lxOther(r)
		var whole io.ReaderAt // ext, dessen Kopf überschrieben ist
		if _, ok := extPeek(r); !ok && s.no >= lostNo {
			if whole = extBackup(r); whole != nil {
				kind, why = "", ""
			}
		}
		if kind == "Windows" || kind == "" && why != "" {
			continue
		}
		if kind == "" {
			dev := io.ReaderAt(io.NewSectionReader(d.dev, base, room))
			if whole != nil {
				dev = whole
			}
			label, ok := extPeek(dev)
			n := new(atomic.Int64)
			var mu sync.Mutex
			over := false
			t := time.AfterFunc(lxShow, func() {
				mu.Lock()
				defer mu.Unlock()
				if q := *p; ok && !over {
					q.kind, q.label, q.read, q.err = "ext", label, n, lxReading{n}
					show(append(slices.Clone(out), &q))
				}
			})
			e, err := extOpenShow(dev, n)
			mu.Lock()
			over = true
			mu.Unlock()
			t.Stop()
			if errors.Is(err, errNoExt) || err != nil && !ok {
				continue
			}
			if p.kind, p.err = "ext", err; err == nil {
				p.fs, p.kind, p.label = e, e.kind(), e.label
				// Bei einem Spiegel (md) wüsste die andere Hälfte nichts von der Änderung.
				if d.rw != nil && md == nil && s.no < lostNo && e.total <= s.size && e.bs >= d.sector {
					e.rw = func() (extDev, error) {
						dev, err := d.rw()
						return lxBound{dev, s.off, e.total}, err
					}
					e.w.onFail = func(err error, lost bool) { lxFailed(d.number, e.label, err, lost) }
				}
				p.size = e.total
			}
		} else {
			if p.kind, p.err = kind, errors.New(why); kind == "LVM" {
				p.err = errNasPart
				if md == nil {
					team = append(team, &lxMember{part: p, r: r, size: room, key: fmt.Sprint(d.sig, d.number, "/", s.no)})
				}
			}
		}
		dbg("Linux-Partition: Platte %d, Teil %d, %s, %q, %s: %v", d.number, s.no, p.kind, p.label, human(p.size), p.err)
		out = append(out, p)
	}
	return out, team
}

// lxOther erkennt, was kein ext ist. Verbünde: nasraid.go.
func lxOther(r io.ReaderAt) (kind, why string, off int64) {
	at := func(off int64, want string) bool {
		b := make([]byte, len(want))
		return readAll(r, b, off) == nil && string(b) == want
	}
	const not = "Medusa kann bisher nur ext2, ext3 und ext4 lesen. Diese Partition ist in Ordnung, bitte nicht formatieren!"
	switch {
	case at(3, "NTFS    "), at(3, "EXFAT   "), at(3, "-FVE-FS-"), at(82, "FAT32"), at(54, "FAT1"):
		return "Windows", "", 0
	case at(0, "LUKS\xba\xbe"):
		return "LUKS", "Diese Linux-Partition ist verschlüsselt (LUKS). Ohne Linux und das Passwort kommt man nicht an die Dateien. Bitte nicht formatieren!", 0
	case at(0, "XFSB"):
		return "XFS", "Das ist eine Linux-Partition mit dem Dateisystem XFS. " + not, 0
	case at(0x10040, "_BHRfS_M"):
		return "btrfs", "Das ist eine Linux-Partition mit dem Dateisystem btrfs. " + not, 0
	case at(512, "LABELONE"):
		return "LVM", "Hier liegen mehrere Linux-Partitionen in einem Verbund (LVM). " + not, 0
	case at(1024, "\x10\x20\xf5\xf2"):
		return "F2FS", "Das ist eine Linux-Partition mit dem Dateisystem F2FS. " + not, 0
	case at(0x10034, "ReIsEr"):
		return "ReiserFS", "Das ist eine Linux-Partition mit dem alten Dateisystem ReiserFS. " + not, 0
	case at(0x8000, "JFS1"):
		return "JFS", "Das ist eine Linux-Partition mit dem Dateisystem JFS. " + not, 0
	case at(4086, "SWAPSPACE2"), at(65526, "SWAPSPACE2"):
		return "", "Auslagerung", 0 // enthält nie Dateien
	}
	return "", "", 0
}

// lxDrives: die Partitionen für die Laufwerksliste.
func lxDrives(quiet bool) (out []driveInfo) {
	for _, p := range lxLook(quiet) {
		d := driveInfo{root: p.root(), label: p.label, kind: "Linux " + p.kind, total: p.size}
		if d.label == "" {
			d.label = fmt.Sprintf("Platte %d, Teil %d", p.disk.number, p.no)
		}
		if p.fs != nil {
			d.free = p.fs.free.Load()
		}
		if p.read != nil {
			d.label += " (wird gelesen)"
		}
		out = append(out, d)
	}
	return out
}

func lxFind(path string) (*lxPart, []string, error) {
	rest := strings.TrimLeft(path[min(len(lxHead), len(path)):], string(filepath.Separator))
	l := strings.FieldsFunc(rest, func(r rune) bool { return r == filepath.Separator })
	if len(l) == 0 {
		return nil, nil, fs.ErrNotExist
	}
	for try := range 2 {
		for _, p := range lxParts() {
			if strings.EqualFold(p.name, l[0]) {
				if p.err != nil {
					return p, l[1:], p.err
				}
				return p, l[1:], nil
			}
		}
		if try == 0 {
			lxPlug()
		}
	}
	return nil, nil, fmt.Errorf("Die Linux-Partition „%s“ ist nicht angeschlossen. %w", l[0], fs.ErrNotExist)
}

func lxInode(path string, follow bool) (*lxPart, *extInode, error) {
	p, parts, err := lxFind(path)
	if err != nil {
		return p, nil, err
	}
	in, err := p.fs.find(parts, follow)
	if err != nil {
		return p, nil, &fs.PathError{Op: "lesen", Path: path, Err: err}
	}
	return p, in, nil
}

// lxInfo ist Dateiinfo und Ordnereintrag zugleich.
type lxInfo struct {
	name string
	in   *extInode
}

func (i lxInfo) Name() string       { return i.name }
func (i lxInfo) Size() int64        { return i.in.size }
func (i lxInfo) Mode() fs.FileMode  { return i.in.fsMode() }
func (i lxInfo) ModTime() time.Time { return i.in.mtime }
func (i lxInfo) IsDir() bool        { return i.in.dir() }
func (i lxInfo) Sys() any           { return nil }

type lxEntry struct {
	extEnt
	fs *extFS
}

func (e lxEntry) Name() string { return e.name }
func (e lxEntry) IsDir() bool  { return e.Type().IsDir() }
func (e lxEntry) Info() (fs.FileInfo, error) {
	in, err := e.fs.inode(e.ino)
	if err != nil {
		return nil, err
	}
	return lxInfo{e.name, in}, nil
}
func (e lxEntry) Type() fs.FileMode {
	switch e.typ {
	case 0: // steht bei sehr alten Dateisystemen nur bei der Datei selbst
		if in, err := e.fs.inode(e.ino); err == nil {
			return in.fsMode().Type()
		}
		return fs.ModeIrregular
	case 1:
		return 0
	case 2:
		return fs.ModeDir
	case 7:
		return fs.ModeSymlink
	}
	return fs.ModeIrregular
}

// ---- Lesen, egal woher: vom Laufwerk oder von einer Linux-Partition ----

func rdDir(path string) ([]fs.DirEntry, error) {
	if !lxIs(path) {
		return os.ReadDir(lp(path))
	}
	p, in, err := lxInode(path, true)
	if err != nil {
		return nil, err
	}
	l, err := p.fs.readDir(in)
	out := make([]fs.DirEntry, len(l))
	for i, e := range l {
		out[i] = lxEntry{e, p.fs}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out, err
}

func rdStat(path string) (fs.FileInfo, error)  { return rdInfo(path, true) }
func rdLstat(path string) (fs.FileInfo, error) { return rdInfo(path, false) }
func rdInfo(path string, follow bool) (fs.FileInfo, error) {
	if !lxIs(path) {
		if follow {
			return os.Stat(lp(path))
		}
		return os.Lstat(lp(path))
	}
	_, in, err := lxInode(path, follow)
	if err != nil {
		return nil, err
	}
	return lxInfo{filepath.Base(path), in}, nil
}

// lxDirNo: Nummer eines Ordners auf seiner Linux-Partition, 0 = keiner von dort.
func lxDirNo(d fs.DirEntry) uint32 {
	if e, ok := d.(lxEntry); ok && e.IsDir() {
		return e.ino
	}
	return 0
}

// rdWalk geht durch alle Unterordner, wie filepath.WalkDir. Verweisen folgt es nicht. Zeigt auf
// einer beschädigten Linux-Partition ein Ordner im Kreis, ist beim zweiten Mal Schluss.
func rdWalk(root string, fn fs.WalkDirFunc) error {
	if !lxIs(root) {
		return filepath.WalkDir(lp(root), fn)
	}
	st, err := rdLstat(root)
	if err != nil {
		return fn(root, nil, err)
	}
	seen := map[uint32]bool{}
	if in, ok := st.(lxInfo); ok {
		seen[in.in.no] = true
	}
	var walk func(path string, d fs.DirEntry) error
	walk = func(path string, d fs.DirEntry) error {
		if no := lxDirNo(d); no != 0 {
			if seen[no] {
				return nil
			}
			seen[no] = true
		}
		if err := fn(path, d, nil); err != nil || !d.IsDir() {
			if err == fs.SkipDir && d.IsDir() {
				err = nil
			}
			return err
		}
		l, err := rdDir(path)
		if err != nil {
			if err = fn(path, d, err); err != nil {
				if err == fs.SkipDir {
					err = nil
				}
				return err
			}
		}
		for _, e := range l {
			if err := walk(filepath.Join(path, e.Name()), e); err != nil {
				if err == fs.SkipDir {
					break
				}
				return err
			}
		}
		return nil
	}
	err = walk(root, fs.FileInfoToDirEntry(st))
	if err == fs.SkipDir || err == fs.SkipAll {
		return nil
	}
	return err
}

// lxFile ist eine geöffnete Datei auf einer Linux-Partition.
type lxFile struct {
	fs  *extFS
	in  *extInode
	pos int64
}

func lxOpen(path string) (*lxFile, error) {
	p, in, err := lxInode(path, true)
	if err != nil {
		return nil, err
	}
	if in.dir() {
		return nil, errors.New("ist ein Ordner")
	}
	if !in.fsMode().IsRegular() {
		return nil, errors.New("ist keine normale Datei")
	}
	if in.flags&extFlCrypt != 0 {
		return nil, fmt.Errorf("Die Datei %w", errExtCrypt)
	}
	return &lxFile{fs: p.fs, in: in}, nil
}

func (f *lxFile) ReadAt(b []byte, off int64) (int, error) { return f.fs.readAt(f.in, b, off) }
func (f *lxFile) Read(b []byte) (int, error) {
	n, err := f.ReadAt(b, f.pos)
	f.pos += int64(n)
	return n, err
}
func (f *lxFile) Close() error { return nil }
func (f *lxFile) readFull(b []byte) (int, error) {
	n, err := f.Read(b)
	if err == io.EOF {
		err = nil
	}
	return n, err
}

func (f *lxFile) Stat() (fs.FileInfo, error) { return lxInfo{"", f.in}, nil }

// rdFile ist eine Datei zum Hineinsehen, egal wo sie liegt.
type rdFile interface {
	io.ReadSeekCloser
	io.ReaderAt
	Stat() (fs.FileInfo, error)
}

func rdOpen(path string) (rdFile, error) {
	if !lxIs(path) {
		return os.Open(lp(path)) // bei einem Fehler sehen die Aufrufer nur auf err
	}
	f, err := lxOpen(path)
	if err != nil {
		return nil, err
	}
	return &lxPeek{lxFile: f, size: f.in.size}, nil
}

// lxPeek hält ein Stück der Datei im Speicher: Wer Kopfdaten liest, holt sie in
// winzigen Häppchen, und die Platte wird hier ohne den Puffer von Windows gelesen.
type lxPeek struct {
	*lxFile
	size, at int64 // at: hier beginnt buf
	buf      []byte
}

const lxPeekStep = 64 << 10

func (f *lxPeek) ReadAt(p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, fs.ErrInvalid
	}
	for n < len(p) {
		at := off + int64(n)
		if at >= f.size {
			return n, io.EOF
		}
		if at < f.at || at >= f.at+int64(len(f.buf)) {
			if len(p)-n >= lxPeekStep {
				k, err := f.lxFile.ReadAt(p[n:], at)
				if n += k; err == nil && k == 0 {
					err = io.ErrUnexpectedEOF
				}
				if err != nil {
					return n, err
				}
				continue
			}
			from := at / lxPeekStep * lxPeekStep
			b := f.buf[:cap(f.buf)]
			if len(b) == 0 {
				b = make([]byte, lxPeekStep)
			}
			f.buf = nil
			k, err := f.lxFile.ReadAt(b, from)
			if f.at, f.buf = from, b[:k]; at >= from+int64(k) {
				if err == nil {
					err = io.ErrUnexpectedEOF
				}
				return n, err
			}
		}
		n += copy(p[n:], f.buf[at-f.at:])
	}
	return n, nil
}

func (f *lxPeek) Read(p []byte) (int, error) {
	n, err := f.ReadAt(p, f.pos)
	if f.pos += int64(n); n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

func (f *lxPeek) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += f.pos
	case io.SeekEnd:
		off += f.size
	}
	if off < 0 {
		return 0, fs.ErrInvalid
	}
	f.pos = off
	return off, nil
}

// lxRetry versucht eine Stelle noch einmal, bevor es einen Fehler meldet. Auf einem
// gewöhnlichen Laufwerk macht das der Treiber von Windows, hier liest Medusa die Platte
// selbst. Ein kurzer Aussetzer am USB-Anschluss kostet so keine Datei.
type lxRetry struct {
	r      io.ReaderAt
	number int
}

const lxSmall = 64 << 10 // so klein sind die Stücke beim zweiten Versuch

var lxWait = []time.Duration{200 * time.Millisecond, time.Second, 2 * time.Second}

func (d lxRetry) ReadAt(p []byte, off int64) (int, error) {
	t0 := time.Now()
	n, err := d.r.ReadAt(p, off)
	if w := time.Since(t0); w > 3*time.Second {
		devLog("Platte %d: Lesen bei %d dauerte %.1f s", d.number, off, w.Seconds())
	}
	if err == nil || err == io.EOF || isGone(err) {
		return n, err
	}
	devLog("Platte %d: Lesefehler bei %d (%d Byte): %v", d.number, off, len(p), err)
	time.Sleep(lxWait[0])
	for done := 0; done < len(p); { // in kleinen Stücken, manche USB-Gehäuse vertragen nur die
		part := p[done:min(done+lxSmall, len(p))]
		n, err := d.r.ReadAt(part, off+int64(done))
		for _, w := range lxWait[1:] {
			if err == nil || err == io.EOF || isGone(err) || isDefect(err) && !isShaky(err) {
				break
			}
			time.Sleep(w)
			n, err = d.r.ReadAt(part, off+int64(done))
		}
		if done += n; err != nil || n < len(part) {
			if err != nil && err != io.EOF {
				devLog("Platte %d: bei %d endgültig nicht lesbar: %v", d.number, off+int64(done), err)
			}
			return done, err
		}
	}
	devLog("Platte %d: im zweiten Anlauf gelesen", d.number)
	return len(p), nil
}

// lxAligned liest beliebige Stellen von einem Gerät, das nur ganze Sektoren hergibt.
type lxAligned struct {
	r  io.ReaderAt
	ss int64
}

const lxStep = 1 << 20 // mehr nehmen manche USB-Gehäuse nicht auf einmal

func (a lxAligned) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for done < len(p) {
		at, rest := off+int64(done), int64(len(p)-done)
		if skew := at % a.ss; skew != 0 || rest < a.ss {
			b := make([]byte, a.ss)
			n, err := a.r.ReadAt(b, at-skew)
			if int64(n) <= skew {
				if err == nil {
					err = io.EOF
				}
				return done, err
			}
			done += copy(p[done:], b[skew:n])
			continue
		}
		want := min(rest, lxStep) / a.ss * a.ss
		n, err := a.r.ReadAt(p[done:done+int(want)], at)
		if done += n; int64(n) < want {
			if err == nil {
				err = io.EOF
			}
			return done, err
		}
	}
	return done, nil
}

func lxOf(path string) *lxPart {
	if !lxIs(path) {
		return nil
	}
	p, _, _ := lxFind(path)
	return p
}

func lxSpace(path string) (free, total int64) {
	if p := lxOf(path); p != nil && p.fs != nil {
		return p.fs.free.Load(), p.size
	}
	return 0, 0
}

func lxReadable(path string) bool { p := lxOf(path); return p != nil && p.err == nil }

func lxRootOr(path string) string {
	if lxIs(path) {
		return lxRoot(path)
	}
	return ""
}

// shortRoot: „C:“ für die Laufwerkslisten, bei Linux-Partitionen ein Zeichen.
func shortRoot(root string) string {
	if lxIs(root) {
		return "»"
	}
	return root[:min(2, len(root))]
}

// ---- Übersicht ----

// lxSystem: Liegt auf der Partition ein Linux-System? Dann bleiben dessen Ordner bei
// der Mediensuche außen vor, dort liegen Zehntausende Symbole.
func lxSystem(root string) bool {
	p, _, err := lxFind(root)
	if err != nil {
		return false
	}
	lx.mu.Lock()
	s := p.sys
	lx.mu.Unlock()
	if s == 0 {
		if s = 2; exists(filepath.Join(root, "etc")) && exists(filepath.Join(root, "usr")) {
			s = 1
		}
		lx.mu.Lock()
		p.sys = s
		lx.mu.Unlock()
	}
	return s == 1
}

var lxSkipRoot = map[string]bool{"usr": true, "etc": true, "bin": true, "sbin": true, "lib": true, "lib32": true, "lib64": true,
	"libx32": true, "proc": true, "sys": true, "dev": true, "run": true, "boot": true, "snap": true, "tmp": true, "opt": true, "var": true,
	"nix": true, "gnu": true, "timeshift": true}

// lxTree: Liegt in dem Ordner ein ganzes Linux-System, etwa als Sicherung?
func lxTree(dir string) bool {
	if dir == "/" { // der Rechner selbst
		return false
	}
	for _, n := range []string{"etc", "usr", "var"} {
		if !exists(filepath.Join(dir, n)) {
			return false
		}
	}
	return true
}

func lxSkipDir(root, parent, name string) bool {
	return samePath(parent, lxRoot(root)) && (name == "lost+found" || lxSkipRoot[name] && lxSystem(root))
}

// lxFolders: die Ordner im Benutzerordner, die in die Übersicht gehören. key ist der
// Name in ~/.config/user-dirs.dirs, dort steht, wie sie wirklich heißen.
var lxFolders = []struct {
	label, key string
	subs       []string
}{
	{"Desktop", "DESKTOP", []string{"Schreibtisch", "Desktop", "Arbeitsfläche"}},
	{"Eigene Dateien", "DOCUMENTS", []string{"Dokumente", "Documents"}},
	{"Downloads", "DOWNLOAD", []string{"Downloads", "Heruntergeladen"}},
	{"Bilder", "PICTURES", []string{"Bilder", "Pictures"}},
	{"Videos", "VIDEOS", []string{"Videos"}},
	{"Musik", "MUSIC", []string{"Musik", "Music"}},
}

var lxDirLine = regexp.MustCompile(`(?m)^\s*XDG_([A-Z]+)_DIR="\$HOME/([^"]+)"`)

// lxHomes: die Benutzerordner. Auf einer eigenen home-Partition liegen sie ganz oben.
func lxHomes(root string) (out []string) {
	for _, base := range []string{filepath.Join(root, "home"), root} {
		l, _ := rdDir(base)
		for _, e := range l {
			h := filepath.Join(base, e.Name())
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "lost+found" {
				continue
			}
			if base != root || exists(filepath.Join(h, ".config")) || exists(filepath.Join(h, ".profile")) || exists(filepath.Join(h, ".bashrc")) {
				out = append(out, h)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	if h := filepath.Join(root, "root"); lxSystem(root) { // der Verwalter, meist ohne eigene Dateien
		if lxHomeDir(h, 0, nil) != "" || lxHomeDir(h, 1, nil) != "" || lxHomeDir(h, 2, nil) != "" {
			out = append(out, h)
		}
	}
	return out
}

func lxNames(home string) map[string]string {
	m := map[string]string{}
	if f, err := lxOpen(filepath.Join(home, ".config", "user-dirs.dirs")); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, 1<<16))
		for _, x := range lxDirLine.FindAllStringSubmatch(string(b), -1) {
			m[x[1]] = filepath.FromSlash(strings.TrimRight(x[2], "/"))
		}
	}
	return m
}

func lxHomeDir(home string, i int, names map[string]string) string {
	subs := lxFolders[i].subs
	if n := names[lxFolders[i].key]; n != "" {
		subs = append([]string{n}, subs...)
	}
	return firstDir(home, subs)
}

// lxQuick: die Übersicht oben auf einer Linux-Partition.
func lxQuick(root string) (out []entry) {
	homes := lxHomes(root)
	add := func(label, home, path string) {
		if len(homes) > 1 && home != "" {
			label += " " + filepath.Base(home)
		}
		out = append(out, entry{name: label, dir: true, quick: true, path: path, size: -1})
	}
	for _, h := range homes {
		add("» Persönlicher Ordner", h, h)
	}
	names := make([]map[string]string, len(homes))
	for k, h := range homes {
		names[k] = lxNames(h)
	}
	for i, f := range lxFolders {
		for k, h := range homes {
			if d := lxHomeDir(h, i, names[k]); d != "" {
				add("» "+f.label, h, d)
			}
		}
	}
	for _, ag := range driveAggDefs {
		add(ag.label, "", filepath.Join(root, ag.label))
	}
	for _, ag := range localAggDefs {
		for _, h := range homes {
			add(ag.label, h, filepath.Join(h, ag.label))
		}
	}
	return out
}

// readOnly: Hier kann Medusa nur lesen (CD-Image) oder soll es (Linux-Partition ohne
// Freigabe). Sagt es auch.
func (a *app) readOnly(path string) bool {
	switch {
	case lxIs(path) && !isDisc(path):
		return !a.lxUnlock(path)
	case discView(path):
		a.message("Image", "Ein Image kann nur gelesen werden.\nDateien bitte mit F5 herauskopieren.")
	default:
		return false
	}
	return true
}
