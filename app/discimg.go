package app

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// CD-/DVD-/Blu-ray-Images wie Ordner öffnen – nur lesen, auch auf Linux-Partitionen.
// Festplatten virtueller Rechner und Disketten: vmdisk.go, vmfs.go.
// Erkannt werden ISO-Images (2048 Byte je Sektor) und rohe Images (2352 bzw.
// 2448 Byte je Sektor, z. B. CloneCD-.img, .bin, .mdf), auch mit Nero-Vorspann.
// Liegt der Anfang woanders (DiscJuggler, BlindWrite ...), wird er gesucht.
// Dateisystem: ISO 9660, lange Namen über Joliet, und UDF. VCD/SVCD-Filme liegen in
// „Mode 2 Form 2“-Sektoren (2324 statt 2048 Nutzbyte) und werden vollständig
// gelesen.

var discExt = map[string]bool{".iso": true, ".img": true, ".bin": true, ".nrg": true,
	".mdf": true, ".cue": true, ".ccd": true, ".mds": true, ".toast": true, ".udf": true, ".cdi": true,
	".bwt": true, ".bwi": true, ".b5t": true, ".b5i": true, ".b6t": true, ".b6i": true, ".pdi": true, ".cif": true, ".c2d": true, ".gi": true,
	".ima": true, ".vfd": true, ".flp": true} // Disketten

func isDiscName(name string) bool {
	x := strings.ToLower(filepath.Ext(name))
	return discExt[x] || vmExt[x]
}

type discRec struct {
	name   string
	lba    uint32
	size   int64 // logische Größe (Form-2-Dateien: Sektoren × 2324)
	dir    bool
	hidden bool
	form2  bool
	mtime  time.Time
	udf    bool     // aus einem UDF-Dateisystem, dann zählen runs und data
	runs   []udfRun // wo der Inhalt liegt
	data   []byte   // kleine Dateien ganz
	vol    volume   // aus einer virtuellen Festplatte, dann zählt nur node
	node   any
	link   bool  // Linux: eine Verknüpfung, gezeigt wird das Ziel
	lost   error // darum ist nichts darüber bekannt
}

type discImg struct {
	mu     sync.Mutex
	f      rdFile
	mod    time.Time
	udf    *udfVol
	ss     int64  // Sektorgröße in der Datei: 2048, 2352, 2448 oder 2336
	base   int64  // Byte-Versatz von Sektor 0 (Nero-Images: Vorspann)
	moved  uint32 // so viele Sektoren fehlen davor
	joliet bool
	root   discRec
	label  string
	vm     []io.Closer // eine virtuelle Festplatte
}

func (d *discImg) close() {
	if d.f != nil {
		d.f.Close()
	}
	for _, c := range d.vm {
		c.Close()
	}
}

// discResolve: zur Steuerdatei (.cue, .ccd, .mds) die eigentliche Datendatei.
func discResolve(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	base := strings.TrimSuffix(path, filepath.Ext(path))
	switch ext {
	case ".ccd":
		return firstOf(base+".img", base+".bin")
	case ".mds":
		return firstOf(base+".mdf", base+".iso")
	case ".bwt", ".b5t", ".b6t":
		return base + ext[:3] + "i"
	case ".cue":
		for _, n := range cueFiles(path) {
			if n = filepath.Join(filepath.Dir(path), n); there(n) {
				return n
			}
		}
		return firstOf(base+".bin", base+".img") // umbenannt, das Blatt nennt noch den alten Namen
	}
	return path
}

func there(path string) bool { _, err := rdStat(path); return err == nil }

// firstOf: die erste vorhandene Datei, sonst die erste.
func firstOf(l ...string) string {
	for _, p := range l {
		if there(p) {
			return p
		}
	}
	return l[0]
}

// cueFiles: welche Dateien ein CUE-Blatt nennt, ohne Ordner davor.
func cueFiles(path string) (out []string) {
	f, err := rdOpen(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 256<<10))
	for sc.Scan() {
		l := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if !utf8.ValidString(l) { // alte Blätter: Windows-Zeichensatz
			r := make([]rune, len(l))
			for i := range len(l) {
				r[i] = rune(l[i])
			}
			l = string(r)
		}
		if len(l) < 6 || !strings.EqualFold(l[:5], "FILE ") {
			continue
		}
		name := strings.TrimSpace(l[5:])
		if q, ok := strings.CutPrefix(name, `"`); ok {
			name, _, _ = strings.Cut(q, `"`)
		} else if i := strings.LastIndex(name, " "); i > 0 {
			name = strings.TrimSpace(name[:i])
		}
		if name = name[strings.LastIndexAny(name, `\/`)+1:]; name != "" {
			out = append(out, name)
		}
	}
	return out
}

var errNotDisc = errors.New("kein CD-/DVD-Image (kein ISO-9660-Dateisystem gefunden)")

func discOpen(path string) (*discImg, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if vmExt[ext] {
		return vmOpen(path)
	}
	d, err := cdOpen(path)
	if err == errNotDisc && (ext == ".img" || ext == ".ima" || ext == ".vfd" || ext == ".flp" || ext == ".bin") {
		if v, bad := vmOpen(path); bad == nil { // Diskette oder Abbild einer Festplatte
			return v, nil
		}
	}
	return d, err
}

func cdOpen(path string) (*discImg, error) {
	data := discResolve(path)
	st, err := rdStat(data)
	if err != nil {
		return nil, err
	}
	f, err := rdOpen(data)
	if err != nil {
		return nil, err
	}
	d := &discImg{f: f, mod: st.ModTime()}
	b := make([]byte, 6)
	found := false
probe:
	for _, base := range []int64{0, 150 * 2048, 150 * 2352} { // Nero: 150 Sektoren Vorspann
		for _, ss := range []int64{2048, 2352, 2448, 2336} {
			offs := []int64{0}
			switch ss {
			case 2352, 2448:
				offs = []int64{16, 24}
			case 2336:
				offs = []int64{8}
			}
			for _, off := range offs {
				if n, _ := f.ReadAt(b, base+16*ss+off); n == 6 && (b[0] == 1 && string(b[1:6]) == "CD001" || b[0] == 0 && string(b[1:6]) == "BEA01") {
					d.ss, d.base, found = ss, base, true
					break probe
				}
			}
		}
	}
	if !found && !d.seek(st.Size()) {
		f.Close()
		return nil, errNotDisc
	}
	var pvd, jol *discRec
	for lba := 16 + d.moved; lba < 16+d.moved+32; lba++ {
		s, _, err := d.sector(lba)
		if err != nil || string(s[1:6]) != "CD001" {
			break
		}
		switch s[0] {
		case 1:
			if r, n := d.parseRec(s[156:190], false); n > 0 {
				pvd = &r
			}
			d.label = strings.TrimSpace(string(s[40:72]))
		case 2:
			if s[88] == '%' && s[89] == '/' && (s[90] == '@' || s[90] == 'C' || s[90] == 'E') {
				if r, n := d.parseRec(s[156:190], true); n > 0 {
					jol = &r
					if l := strings.TrimSpace(ucs2(s[40:72])); l != "" {
						d.label = l
					}
				}
			}
		}
		if s[0] == 255 {
			break
		}
	}
	switch {
	case jol != nil:
		d.root, d.joliet = *jol, true
	case pvd != nil:
		d.root = *pvd
	}
	d.root.dir = true
	if u, label, err := d.udfOpen(); err == nil { // steht beides darauf, zählt das mit mehr Inhalt
		ul, err := d.udfList(u)
		var il []discRec
		if pvd != nil {
			il, _ = d.readDir(d.root)
		}
		if err == nil && len(ul) >= len(il) {
			if d.root = u; label != "" {
				d.label = label
			}
		}
	}
	if !d.root.udf && pvd == nil && jol == nil {
		f.Close()
		return nil, errNotDisc
	}
	return d, nil
}

const discSeek = 32 << 20 // so weit vorn muss die Datenspur anfangen

// seek sucht den Anfang des Dateisystems, wenn er nicht an einer der üblichen
// Stellen liegt: andere Brennprogramme, Tonspuren oder eigene Daten davor.
func (d *discImg) seek(size int64) bool {
	mark := []byte("\x01CD001\x01")
	const step, over = 1 << 20, 4096
	buf := make([]byte, step+over)
	for at := int64(0); at < min(size, discSeek); at += step {
		n, _ := d.f.ReadAt(buf, at)
		for i := 0; i < min(n, step); {
			k := bytes.Index(buf[i:n], mark)
			if k < 0 || i+k >= step {
				break
			}
			i += k
			for _, ss := range []int64{2048, 2336, 2352, 2448} {
				if j := int64(i) + ss; j+6 > int64(n) || string(buf[j+1:j+6]) != "CD001" {
					continue
				}
				pos, off := at+int64(i), map[int64]int64{2336: 8}[ss]
				if ss > 2336 { // wo beginnt der Sektor? 00 FF FF ...
					var h [24]byte
					if pos < 24 {
						continue
					}
					d.f.ReadAt(h[:], pos-24)
					if off = 24; string(h[:12]) != cdSync {
						if off = 16; string(h[8:20]) != cdSync {
							continue
						}
					}
				}
				d.ss, d.base = ss, pos-off-16*ss
				d.shift()
				return true
			}
			i++
		}
	}
	return false
}

const cdSync = "\x00\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\x00"

// shift: Beginnt die Datenspur nicht am Anfang der CD, zählen die Adressen darin
// trotzdem von dort. Der oberste Ordner nennt seine eigene, daran zeigt es sich.
func (d *discImg) shift() {
	s, _, err := d.sector(16)
	if err != nil {
		return
	}
	root, n := d.parseRec(s[156:190], false)
	if n == 0 {
		return
	}
	for lba := uint32(17); lba < 16+300; lba++ {
		if s, _, err := d.sector(lba); err != nil {
			return
		} else if r, n := d.parseRec(s, false); n > 0 && r.name == "." && r.dir && r.lba == root.lba {
			d.base -= (int64(root.lba) - int64(lba)) * d.ss
			d.moved = (root.lba - lba)
			return
		}
	}
}

func ucs2(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[2*i:])
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00")
}

// sector liest die Nutzdaten eines Sektors (2048 Byte, bei Form 2: 2324).
func (d *discImg) sector(lba uint32) ([]byte, bool, error) {
	out, f2, err := d.sectors(lba, 1)
	return out, len(f2) > 0 && f2[0], err
}

// sectors liest n Sektoren am Stück und liefert die aneinandergehängten
// Nutzdaten sowie je Sektor, ob er Form 2 war.
func (d *discImg) sectors(lba uint32, n int) ([]byte, []bool, error) {
	raw := make([]byte, int64(n)*d.ss)
	d.mu.Lock()
	got, err := d.f.ReadAt(raw, d.base+int64(lba)*d.ss)
	d.mu.Unlock()
	if got == 0 && err != nil {
		return nil, nil, err
	}
	n = got / int(d.ss)
	if n == 0 {
		return nil, nil, io.ErrUnexpectedEOF
	}
	if d.ss == 2048 {
		return raw[:n*2048], make([]bool, n), nil
	}
	out := make([]byte, 0, n*2324)
	f2 := make([]bool, n)
	for i := 0; i < n; i++ {
		s := raw[int64(i)*d.ss : int64(i+1)*d.ss]
		switch {
		case d.ss == 2336: // Mode 2 ohne Sync/Kopf: 8 Byte Unterkopf
			if s[2]&0x20 != 0 {
				out, f2[i] = append(out, s[8:8+2324]...), true
			} else {
				out = append(out, s[8:8+2048]...)
			}
		case s[15] == 2: // Mode 2 (XA): Unterkopf, Bit 5 = Form 2
			if s[18]&0x20 != 0 {
				out, f2[i] = append(out, s[24:24+2324]...), true
			} else {
				out = append(out, s[24:24+2048]...)
			}
		default: // Mode 1
			out = append(out, s[16:16+2048]...)
		}
	}
	return out, f2, nil
}

// parseRec liest einen Verzeichniseintrag; n = seine Länge (0 = keiner mehr).
func (d *discImg) parseRec(b []byte, joliet bool) (discRec, int) {
	if len(b) < 34 || b[0] < 34 || int(b[0]) > len(b) {
		return discRec{}, 0
	}
	n := int(b[0])
	r := discRec{
		lba:    binary.LittleEndian.Uint32(b[2:6]),
		size:   int64(binary.LittleEndian.Uint32(b[10:14])),
		dir:    b[25]&0x02 != 0,
		hidden: b[25]&0x01 != 0,
	}
	if t := b[18:25]; t[1] >= 1 && t[1] <= 12 && t[2] >= 1 {
		r.mtime = time.Date(1900+int(t[0]), time.Month(t[1]), int(t[2]), int(t[3]), int(t[4]), int(t[5]), 0,
			time.FixedZone("", int(int8(t[6]))*15*60)).Local()
	}
	nl := int(b[32])
	if 33+nl > n {
		return discRec{}, 0
	}
	name := b[33 : 33+nl]
	switch {
	case nl == 1 && name[0] == 0:
		r.name = "."
	case nl == 1 && name[0] == 1:
		r.name = ".."
	case joliet:
		r.name = ucs2(name)
	default:
		r.name = string(name)
	}
	if i := strings.LastIndex(r.name, ";"); i > 0 { // Versionsnummer „;1“
		r.name = r.name[:i]
	}
	if !r.dir {
		r.name = strings.TrimSuffix(r.name, ".")
	}
	// XA-Erweiterung (CD-ROM XA): sagt, ob die Datei in Form-2-Sektoren liegt
	su := 33 + nl
	if nl%2 == 0 {
		su++
	}
	if su+14 <= n && b[su+6] == 'X' && b[su+7] == 'A' {
		attr := binary.BigEndian.Uint16(b[su+4 : su+6])
		r.form2 = attr&0x1000 != 0
	}
	if r.form2 && d.ss != 2048 { // Nutzdaten: 2324 statt 2048 Byte je Sektor
		r.size = (r.size + 2047) / 2048 * 2324
	}
	return r, n
}

func (d *discImg) readDir(dir discRec) ([]discRec, error) {
	if dir.lost != nil {
		return nil, dir.lost
	}
	if dir.vol != nil {
		return dir.vol.list(dir.node)
	}
	if dir.udf {
		return d.udfList(dir)
	}
	nsec := int((dir.size + 2047) / 2048)
	if nsec > 4096 {
		nsec = 4096
	}
	var out []discRec
	for i := 0; i < nsec; i++ {
		s, _, err := d.sector(dir.lba + uint32(i))
		if err != nil {
			return out, err
		}
		s = s[:min(len(s), 2048)]
		for pos := 0; pos < len(s) && s[pos] != 0; {
			r, n := d.parseRec(s[pos:], d.joliet)
			if n == 0 {
				break
			}
			pos += n
			if r.name != "." && r.name != ".." && r.name != "" {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// lookup sucht den Eintrag zum inneren Pfad (Groß-/Kleinschreibung egal).
func (d *discImg) lookup(inner string) (discRec, error) {
	cur := d.root
	for _, part := range strings.FieldsFunc(inner, func(r rune) bool { return r == '\\' || r == '/' }) {
		list, bad := d.readDir(cur)
		if bad != nil && len(list) == 0 {
			return discRec{}, bad
		}
		found := false
		for _, r := range list {
			if strings.EqualFold(r.name, part) {
				cur, found = r, true
				break
			}
		}
		if !found && bad != nil {
			return discRec{}, bad
		}
		if !found {
			return discRec{}, fmt.Errorf("„%s“ nicht im Image gefunden", part)
		}
	}
	return cur, nil
}

// discReader liest eine Datei aus dem Image.
type discReader struct {
	d   *discImg
	r   discRec
	pos int64
}

func (d *discImg) open(r discRec) *discReader { return &discReader{d: d, r: r} }

func (fr *discReader) ReadAt(p []byte, off int64) (int, error) {
	if fr.r.lost != nil {
		return 0, fr.r.lost
	}
	if fr.r.vol != nil {
		return fr.r.vol.readAt(fr.r, p, off)
	}
	if fr.r.udf {
		return fr.d.udfRead(fr.r, p, off)
	}
	if off >= fr.r.size {
		return 0, io.EOF
	}
	per := int64(2048)
	if fr.r.form2 && fr.d.ss != 2048 {
		per = 2324
	}
	total := 0
	for total < len(p) && off < fr.r.size {
		sec := off / per
		in := off % per
		want := min(int64(len(p)-total), fr.r.size-off)
		n := int((in + want + per - 1) / per)
		n = min(n, 64)
		data, _, err := fr.d.sectors(fr.r.lba+uint32(sec), n)
		if err != nil {
			if total > 0 {
				return total, nil
			}
			return 0, err
		}
		chunk := data[min(int64(len(data)), in):]
		c := copy(p[total:], chunk[:min(int64(len(chunk)), want)])
		if c == 0 {
			break
		}
		total += c
		off += int64(c)
	}
	if total < len(p) {
		return total, io.EOF
	}
	return total, nil
}

func (fr *discReader) Read(p []byte) (int, error) {
	n, err := fr.ReadAt(p, fr.pos)
	fr.pos += int64(n)
	return n, err
}

func (fr *discReader) Close() error { return nil }

// ---- Pfade: „…\film.img\MPEGAV\AVSEQ01.DAT“ ----

// discSplit zerlegt einen Pfad in Image-Datei und inneren Pfad. ok=false: der
// Pfad liegt in keinem Image.
func discSplit(path string) (img, inner string, ok bool) {
	if path == "" || isDevicePath(path) || path == computerPath {
		return "", "", false
	}
	cur := filepath.Clean(path)
	var rest []string
	for {
		if isDiscName(cur) {
			if fi, err := rdStat(cur); err == nil && fi.Mode().IsRegular() {
				for i, j := 0, len(rest)-1; i < j; i, j = i+1, j-1 {
					rest[i], rest[j] = rest[j], rest[i]
				}
				return cur, strings.Join(rest, string(filepath.Separator)), true
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", false
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

// inImage: liegt der Pfad IN einem Image (die Image-Datei selbst zählt nicht)?
func inImage(path string) bool { _, inner, ok := discSplit(path); return ok && inner != "" }

// isDisc: ein Image oder etwas darin.
func isDisc(path string) bool { _, _, ok := discSplit(path); return ok }

// inDisc: Andere Programme kommen nicht heran, weder in ein Image noch auf eine
// Linux-Partition.
func inDisc(path string) bool { return lxIs(path) || inImage(path) }

// discView: zeigt die Spalte gerade so etwas (auch die Wurzel eines Images)?
func discView(path string) bool { return lxIs(path) || isDisc(path) }

var (
	discMu    sync.Mutex
	discCache = map[string]*discImg{}
)

func discGet(img string) (*discImg, error) {
	st, err := rdStat(discResolve(img))
	if err != nil {
		return nil, err
	}
	discMu.Lock()
	defer discMu.Unlock()
	if d, ok := discCache[img]; ok && d.mod.Equal(st.ModTime()) {
		return d, nil
	}
	d, err := discOpen(img)
	if err != nil {
		return nil, err
	}
	if len(discCache) >= 4 {
		for k, old := range discCache {
			old.close()
			delete(discCache, k)
		}
	}
	discCache[img] = d
	return d, nil
}

// discRecOf: Eintrag zu einem Pfad im Image.
func discRecOf(path string) (*discImg, discRec, error) {
	img, inner, ok := discSplit(path)
	if !ok {
		return nil, discRec{}, os.ErrNotExist
	}
	d, err := discGet(img)
	if err != nil {
		return nil, discRec{}, err
	}
	r, err := d.lookup(inner)
	return d, r, err
}

// innerFile: eine Datei aus einem CD-Image oder von einer Linux-Partition.
func innerFile(path string) (io.ReaderAt, int64, error) {
	if lxIs(path) && !inImage(path) {
		f, err := lxOpen(path)
		if err != nil {
			return nil, 0, err
		}
		return f, f.in.size, nil
	}
	d, r, err := discRecOf(path)
	if err != nil {
		return nil, 0, err
	}
	return d.open(r), r.size, nil
}

// openAny öffnet eine Datei zum Lesen – auch aus einem CD-Image.
func openAny(path string) (io.ReadCloser, error) {
	if lxIs(path) && !inImage(path) {
		return lxOpen(path)
	}
	if inImage(path) {
		d, r, err := discRecOf(path)
		if err != nil {
			return nil, err
		}
		if r.dir {
			return nil, errors.New("ist ein Ordner")
		}
		return d.open(r), nil
	}
	return os.Open(lp(path))
}

// OpenAny: für die GPU-Ebene (Bild-Voransicht auch aus CD-Images).
func OpenAny(path string) (io.ReadCloser, error) { return openAny(path) }

// loadDisc füllt die Spalte mit einem Ordner aus dem Image.
func (p *panel) loadDisc(path, img, inner, focus string) error {
	d, err := discGet(img)
	if err != nil {
		return err
	}
	dir, err := d.lookup(inner)
	if err != nil {
		return err
	}
	if !dir.dir {
		return errors.New("das ist eine Datei, kein Ordner")
	}
	list, err := d.readDir(dir)
	if err != nil && len(list) == 0 {
		return err
	}
	p.path = path
	p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
	for _, r := range list {
		e := entry{name: r.name, dir: r.dir, size: r.size, mtime: r.mtime, hidden: r.hidden, readonly: true}
		if r.dir {
			e.size = -1
		}
		p.entries = append(p.entries, e)
	}
	p.order()
	p.cur, p.top = min(p.cur, max(len(p.entries)-1, 0)), 0
	p.focus(focus)
	return nil
}

// discTemp holt eine Datei aus dem Image in einen Zwischenordner (zum Öffnen
// mit einem anderen Programm). Gleiche Datei = wiederverwendet.
func discTemp(path string, maxSize int64) (string, error) {
	r, size, err := innerFile(path)
	if err != nil {
		return "", err
	}
	if size > maxSize {
		return "", fmt.Errorf("zu groß (%s) – bitte mit F5 herauskopieren", human(size))
	}
	h := fnv.New64a()
	h.Write([]byte(path))
	dir := filepath.Join(os.TempDir(), "medusa-image")
	os.MkdirAll(dir, 0o755)
	out := filepath.Join(dir, fmt.Sprintf("%x_%s", h.Sum64(), filepath.Base(path)))
	if st, err := os.Stat(out); err == nil && st.Size() == size {
		return out, nil
	}
	f, err := os.Create(out)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, io.NewSectionReader(r, 0, size))
	f.Close()
	if err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
}

// discPreviewFile: Video aus dem Image für die Voransicht. MPEG-Programmströme
// (VCD/SVCD/DVD: .dat, .mpg, .vob …) lassen sich an jeder Stelle anfangen –
// darum wird nur ein Stück ab 10 % herausgeholt (schnell). Andere Formate
// werden bis 400 MB ganz herausgeholt.
func discPreviewFile(path string) (file string, chunk bool, err error) {
	r, size, err := innerFile(path)
	if err != nil {
		return "", false, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	ps := ext == ".dat" || ext == ".mpg" || ext == ".mpeg" || ext == ".vob" || ext == ".m2v" || ext == ".mpv"
	if !ps || size < 96<<20 {
		f, err := discTemp(path, 400<<20)
		return f, false, err
	}
	h := fnv.New64a()
	h.Write([]byte(path))
	dir := filepath.Join(os.TempDir(), "medusa-image")
	os.MkdirAll(dir, 0o755)
	out := filepath.Join(dir, fmt.Sprintf("%x_ausschnitt.mpg", h.Sum64()))
	const n = 48 << 20
	if st, err := os.Stat(out); err == nil && st.Size() == n {
		return out, true, nil
	}
	f, err := os.Create(out)
	if err != nil {
		return "", false, err
	}
	_, err = io.Copy(f, io.NewSectionReader(r, int64(float64(size)*videoAt), n))
	f.Close()
	if err != nil {
		os.Remove(out)
		return "", false, err
	}
	return out, true, nil
}

// isVCDTrack: Filmdatei einer VCD/SVCD (AVSEQ01.DAT in MPEGAV bzw. MPEG2).
func isVCDTrack(path string) bool {
	if strings.ToLower(filepath.Ext(path)) != ".dat" {
		return false
	}
	switch strings.ToUpper(filepath.Base(filepath.Dir(path))) {
	case "MPEGAV", "MPEG2", "SEGMENT":
		return true
	}
	return false
}

// statAny: Änderungszeit und Größe – auch für Dateien in einem Image.
func statAny(path string) (time.Time, int64, error) {
	if inImage(path) {
		d, r, err := discRecOf(path)
		if err != nil {
			return time.Time{}, 0, err
		}
		return d.mod, r.size, nil
	}
	st, err := rdStat(path)
	if err != nil {
		return time.Time{}, 0, err
	}
	return st.ModTime(), st.Size(), nil
}

// discPull kopiert Dateien und Ordner aus einem Image auf den PC. Gleich große
// vorhandene Dateien werden übersprungen, andere bekommen einen freien Namen
// („Name (1).ext“) – überschrieben wird nichts.
func (a *app) discPull(src []source, target string, move bool) {
	if move {
		a.message("Image", "Aus einem Image kann nur kopiert werden (es ist schreibgeschützt).\nEs wird kopiert.")
	}
	dst := a.abs(target)
	var c discCopy
	start := time.Now()
	power := a.powerCopy(sourcePaths(src), []string{dst})
	err := a.busy("Aus dem Image kopieren ...", func(stop func() bool, show func(string)) error {
		c.stop, c.show = stop, show
		return c.run(src, dst)
	})
	power()
	var ch idxChange
	ch.add(&ch.tree, dst)
	ch.apply()
	a.reload()
	if err != nil && err != errCancelled {
		a.fault(err)
		return
	}
	secs := max(time.Since(start).Seconds(), 0.001)
	what := fmt.Sprintf("%d Dateien", c.files)
	if c.files == 1 {
		what = "1 Datei"
	}
	msg := fmt.Sprintf("%s (%s) aus dem Image kopiert – %s/s.", what, human(c.bytes), human(int64(float64(c.bytes)/secs))) + c.notes()
	if err == errCancelled {
		msg = "Abgebrochen. " + msg
	}
	a.message("Image", msg)
}

// discCopy holt Dateien aus einem Image. Was sich nicht lesen lässt, hält den Rest nicht auf.
type discCopy struct {
	stop           func() bool
	show           func(string)
	files, skipped int
	short          int // angefangen, aber das Ende fehlt
	links          int // Verknüpfungen, ihr Ziel liegt woanders im Image
	bytes          int64
	failed         []string // „Name: Grund“
	lost           int
	taken          map[string]bool
	buf            []byte
}

func (c *discCopy) run(src []source, dst string) error {
	c.taken, c.buf = map[string]bool{}, make([]byte, 1<<20)
	for _, s := range src {
		d, r, err := discRecOf(s.path)
		if err != nil {
			return err
		}
		if err := c.copy(d, r, filepath.Join(dst, r.name), 0); err != nil {
			return err
		}
	}
	return nil
}

func (c *discCopy) fail(name string, err error) {
	if c.lost++; len(c.failed) < 3 {
		c.failed = append(c.failed, name+": "+err.Error())
	}
}

func (c *discCopy) copy(d *discImg, r discRec, to string, depth int) error {
	switch {
	case c.stop():
		return errCancelled
	case r.link && depth > 0: // sonst käme alles doppelt, oder es ginge im Kreis
		c.links++
		return nil
	case r.lost != nil:
		c.fail(r.name, r.lost)
		return nil
	case r.dir && depth > 200:
		c.fail(r.name, errVMBad) // ein beschädigter Ordner, der sich selbst enthält
		return nil
	case r.dir:
		if err := os.MkdirAll(lp(to), 0o777); err != nil {
			return err
		}
		list, err := d.readDir(r)
		if err != nil {
			c.fail(r.name, err)
		}
		for _, x := range list {
			if err := c.copy(d, x, filepath.Join(to, x.name), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if st, err := os.Stat(lp(to)); err == nil {
		if st.Size() == r.size {
			c.skipped++
			return nil
		}
		to = freeDupName(to, c.taken)
	}
	rd := d.open(r)
	var done int64
	var out *os.File
	for done < r.size || out == nil {
		if c.stop() {
			if out != nil {
				out.Close()
				os.Remove(lp(to))
			}
			return errCancelled
		}
		n, bad := rd.ReadAt(c.buf[:min(int64(len(c.buf)), r.size-done)], done)
		if n == 0 && done == 0 && r.size > 0 {
			if bad == nil || bad == io.EOF {
				bad = io.ErrUnexpectedEOF
			}
			c.fail(r.name, bad)
			return nil
		}
		if out == nil {
			var err error
			if out, err = os.Create(lp(to)); err != nil {
				return err
			}
		}
		if _, err := out.Write(c.buf[:n]); err != nil {
			out.Close()
			return err
		}
		done += int64(n)
		c.bytes += int64(n)
		c.show(fmt.Sprintf("%d Dateien · %s · %s", c.files+1, human(c.bytes), r.name))
		if bad != nil || n == 0 {
			break
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if done < r.size {
		c.short++
	}
	if !r.mtime.IsZero() {
		os.Chtimes(lp(to), r.mtime, r.mtime)
	}
	c.files++
	return nil
}

func (c *discCopy) notes() (msg string) {
	if c.skipped > 0 {
		msg += fmt.Sprintf("\n%d gleich große Dateien waren schon da und wurden übersprungen.", c.skipped)
	}
	if c.links > 0 {
		msg += fmt.Sprintf("\n%d Verknüpfungen wurden ausgelassen, sie zeigen nur auf andere Dateien.", c.links)
	}
	if c.short > 0 {
		msg += fmt.Sprintf("\n\n⚠ %d Dateien sind unvollständig: Das Image ist beschädigt oder abgeschnitten.", c.short)
	}
	if c.lost > 0 {
		msg += fmt.Sprintf("\n\n⚠ %d Dateien oder Ordner ließen sich nicht lesen:\n%s", c.lost, strings.Join(c.failed, "\n"))
		if c.lost > len(c.failed) {
			msg += "\n…"
		}
	}
	return msg
}
