package app

import (
	"bufio"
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
)

// CD-/DVD-Images (ISO, IMG, BIN/CUE, NRG, MDF) wie Ordner öffnen – nur lesen.
// Erkannt werden ISO-Images (2048 Byte je Sektor) und rohe Images (2352 bzw.
// 2448 Byte je Sektor, z. B. CloneCD-.img, .bin, .mdf), auch mit Nero-Vorspann.
// Dateisystem: ISO 9660, lange Namen über Joliet. VCD/SVCD-Filme liegen in
// „Mode 2 Form 2“-Sektoren (2324 statt 2048 Nutzbyte) und werden vollständig
// gelesen.

var discExt = map[string]bool{".iso": true, ".img": true, ".bin": true, ".nrg": true,
	".mdf": true, ".cue": true, ".ccd": true, ".mds": true}

func isDiscName(name string) bool { return discExt[strings.ToLower(filepath.Ext(name))] }

type discRec struct {
	name   string
	lba    uint32
	size   int64 // logische Größe (Form-2-Dateien: Sektoren × 2324)
	dir    bool
	hidden bool
	form2  bool
	mtime  time.Time
}

type discImg struct {
	mu     sync.Mutex
	f      *os.File
	mod    time.Time
	ss     int64 // Sektorgröße in der Datei: 2048, 2352, 2448 oder 2336
	base   int64 // Byte-Versatz von Sektor 0 (Nero-Images: Vorspann)
	joliet bool
	root   discRec
	label  string
}

// discResolve: zur Steuerdatei (.cue, .ccd, .mds) die eigentliche Datendatei.
func discResolve(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	base := strings.TrimSuffix(path, filepath.Ext(path))
	switch ext {
	case ".ccd":
		return base + ".img"
	case ".mds":
		return base + ".mdf"
	case ".cue":
		if f, err := os.Open(lp(path)); err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				l := strings.TrimSpace(sc.Text())
				if strings.HasPrefix(strings.ToUpper(l), "FILE ") {
					rest := strings.TrimSpace(l[5:])
					name := rest
					if strings.HasPrefix(rest, `"`) {
						if i := strings.Index(rest[1:], `"`); i >= 0 {
							name = rest[1 : 1+i]
						}
					} else if i := strings.LastIndex(rest, " "); i > 0 {
						name = rest[:i]
					}
					return filepath.Join(filepath.Dir(path), name)
				}
			}
		}
		return base + ".bin"
	}
	return path
}

var errNotDisc = errors.New("kein CD-/DVD-Image (kein ISO-9660-Dateisystem gefunden)")

func discOpen(path string) (*discImg, error) {
	data := discResolve(path)
	f, err := os.Open(lp(data))
	if err != nil {
		return nil, err
	}
	st, _ := f.Stat()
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
				if n, _ := f.ReadAt(b, base+16*ss+off); n == 6 && b[0] == 1 && string(b[1:6]) == "CD001" {
					d.ss, d.base, found = ss, base, true
					break probe
				}
			}
		}
	}
	if !found {
		f.Close()
		return nil, errNotDisc
	}
	var pvd, jol *discRec
	for lba := uint32(16); lba < 16+32; lba++ {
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
	default:
		f.Close()
		return nil, errNotDisc
	}
	d.root.dir = true
	return d, nil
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
		list, err := d.readDir(cur)
		if err != nil {
			return discRec{}, err
		}
		found := false
		for _, r := range list {
			if strings.EqualFold(r.name, part) {
				cur, found = r, true
				break
			}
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
	if path == "" || isDevicePath(path) || path == computerPath || lxIs(path) {
		return "", "", false
	}
	cur := filepath.Clean(path)
	var rest []string
	for {
		if isDiscName(cur) {
			if fi, err := os.Stat(lp(cur)); err == nil && fi.Mode().IsRegular() {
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

// inDisc: liegt der Pfad IN einem Image (die Image-Datei selbst zählt nicht)?
func inDisc(path string) bool {
	_, inner, ok := discSplit(path)
	return ok && inner != "" || lxIs(path)
}

// discView: zeigt die Spalte gerade den Inhalt eines Images (auch dessen Wurzel)?
func discView(path string) bool { _, _, ok := discSplit(path); return ok || lxIs(path) }

var (
	discMu    sync.Mutex
	discCache = map[string]*discImg{}
)

func discGet(img string) (*discImg, error) {
	st, err := os.Stat(lp(discResolve(img)))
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
			old.f.Close()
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
	if lxIs(path) {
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
	if lxIs(path) {
		return lxOpen(path)
	}
	if inDisc(path) {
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
	if inDisc(path) && !lxIs(path) {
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
		a.message("CD-Image", "Aus einem Image kann nur kopiert werden (es ist schreibgeschützt).\nEs wird kopiert.")
	}
	dst := a.abs(target)
	var files, skipped int
	var bytes int64
	start := time.Now()
	taken := map[string]bool{}
	err := a.busy("Aus dem CD-Image kopieren ...", func(stop func() bool, show func(string)) error {
		var copyRec func(d *discImg, r discRec, to string) error
		copyRec = func(d *discImg, r discRec, to string) error {
			if stop() {
				return errCancelled
			}
			if r.dir {
				if err := os.MkdirAll(lp(to), 0o777); err != nil {
					return err
				}
				list, err := d.readDir(r)
				if err != nil {
					return err
				}
				for _, c := range list {
					if err := copyRec(d, c, filepath.Join(to, c.name)); err != nil {
						return err
					}
				}
				return nil
			}
			if st, err := os.Stat(lp(to)); err == nil {
				if st.Size() == r.size {
					skipped++
					return nil
				}
				to = freeDupName(to, taken)
			}
			out, err := os.Create(lp(to))
			if err != nil {
				return err
			}
			buf := make([]byte, 1<<20)
			rd := d.open(r)
			var done int64
			for done < r.size {
				if stop() {
					out.Close()
					os.Remove(lp(to))
					return errCancelled
				}
				n, rerr := rd.ReadAt(buf[:min(int64(len(buf)), r.size-done)], done)
				if n > 0 {
					if _, werr := out.Write(buf[:n]); werr != nil {
						out.Close()
						return werr
					}
					done += int64(n)
					bytes += int64(n)
					show(fmt.Sprintf("%d Dateien · %s · %s", files+1, human(bytes), r.name))
				}
				if rerr != nil {
					break
				}
			}
			out.Close()
			if !r.mtime.IsZero() {
				os.Chtimes(lp(to), r.mtime, r.mtime)
			}
			files++
			return nil
		}
		for _, s := range src {
			d, r, err := discRecOf(s.path)
			if err != nil {
				return err
			}
			if err := copyRec(d, r, filepath.Join(dst, r.name)); err != nil {
				return err
			}
		}
		return nil
	})
	var ch idxChange
	ch.add(&ch.tree, dst)
	ch.apply()
	a.reload()
	if err != nil && err != errCancelled {
		a.fault(err)
		return
	}
	secs := max(time.Since(start).Seconds(), 0.001)
	what := fmt.Sprintf("%d Dateien", files)
	if files == 1 {
		what = "1 Datei"
	}
	msg := fmt.Sprintf("%s (%s) aus dem Image kopiert – %s/s.", what, human(bytes), human(int64(float64(bytes)/secs)))
	if skipped > 0 {
		msg += fmt.Sprintf("\n%d gleich große Dateien waren schon da und wurden übersprungen.", skipped)
	}
	if err == errCancelled {
		msg = "Abgebrochen. " + msg
	}
	a.message("CD-Image", msg)
}
