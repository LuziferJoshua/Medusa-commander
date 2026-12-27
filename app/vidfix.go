package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Videos reparieren: Neben das Original kommt eine Kopie, in der alles Lesbare steht und
// das Inhaltsverzeichnis dazu passt. Am Original ändert sich nichts. Bild und Ton werden
// nicht neu berechnet, was fehlt, bleibt weg.

var (
	errNeedRef  = errors.New("Das Inhaltsverzeichnis fehlt")
	errNoFault  = errors.New("Kein Fehler im Aufbau gefunden")
	errFixNoFmt = errors.New("Für diese Art von Video hat Medusa keine Reparatur (möglich: MP4, MOV, 3GP, AVI, MKV, WEBM, TS, M2TS)")
)

var be = binary.BigEndian

type vidFix struct {
	src   io.ReaderAt
	size  int64
	out   *os.File
	at    int64 // so weit ist out geschrieben
	ref   string
	bad   int64 // unlesbare Bytes, durch Nullen ersetzt
	fails int   // am Stück
	stop  func() bool
	show  func(done int64)
	notes []string
	secs  float64 // so lang ist das Ergebnis
	of    float64 // so lang wäre es ganz, 0 = unbekannt
	slid  bool    // ein Stück fehlte
	any   bool    // es gab etwas zu reparieren
}

func (v *vidFix) note(f string, a ...any) {
	if s := fmt.Sprintf(f, a...); !slices.Contains(v.notes, s) {
		v.notes = append(v.notes, s)
	}
	v.any = true
}

// read liest ab off, so viel da ist. Unlesbare Stellen werden zu Nullen.
func (v *vidFix) read(b []byte, off int64) ([]byte, error) {
	if v.stop() {
		return nil, errCancelled
	}
	if off < 0 || off >= v.size {
		return nil, nil
	}
	b = b[:min(int64(len(b)), v.size-off)]
	n, err := v.src.ReadAt(b, off)
	if n == len(b) {
		v.fails = 0
		return b, nil
	}
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) { // kürzer, als sie vorgibt
		v.fails = 0
		return b[:n], nil
	}
	const step = 64 << 10
	if len(b) > step {
		for at := 0; at < len(b); at += step {
			if _, err := v.read(b[at:min(at+step, len(b))], off+int64(at)); err != nil {
				return nil, err
			}
		}
		return b, nil
	}
	clear(b)
	v.bad += int64(len(b))
	if v.fails++; v.fails > 300 {
		return nil, fmt.Errorf("Das Laufwerk lässt sich nicht mehr lesen: %w", err)
	}
	return b, nil
}

func (v *vidFix) part(off int64, n int) ([]byte, error) { return v.read(make([]byte, n), off) }

func (v *vidFix) write(b ...[]byte) error {
	for _, p := range b {
		if _, err := v.out.WriteAt(p, v.at); err != nil {
			return err
		}
		v.at += int64(len(p))
	}
	return nil
}

func allZero(b []byte) bool {
	for len(b) >= 8 {
		if binary.LittleEndian.Uint64(b) != 0 {
			return false
		}
		b = b[8:]
	}
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// find sucht ab from die erste Stelle, an der ok zusagt. ok sieht höchstens look Bytes.
func (v *vidFix) find(from, to int64, look int, ok func(b []byte, at int64) bool) (int64, error) {
	buf := make([]byte, 1<<20+look)
	for at := from; at < to; at += 1 << 20 {
		b, err := v.read(buf, at)
		if err != nil {
			return -1, err
		}
		for i := 0; i < min(1<<20, len(b)) && at+int64(i) < to; i++ {
			if ok(b[i:min(i+look, len(b))], at+int64(i)) {
				return at + int64(i), nil
			}
		}
		if v.show != nil {
			v.show(at)
		}
	}
	return -1, nil
}

// vidKind sagt am Inhalt, was es ist.
func (v *vidFix) kind() (string, error) {
	h, err := v.part(0, 4096)
	if err != nil || len(h) < 16 {
		return "", err
	}
	at := func(i int, s string) bool { return i+len(s) <= len(h) && string(h[i:i+len(s)]) == s }
	switch {
	case at(0, "\x1a\x45\xdf\xa3"):
		if bytes.Contains(h[:64], []byte("webm")) {
			return ".webm", nil
		}
		return ".mkv", nil
	case at(0, "RIFF") && at(8, "AVI"):
		return ".avi", nil
	case mp4Atom(string(h[4:8])):
		switch {
		case at(4, "ftypqt"), !at(4, "ftyp"):
			return ".mov", nil
		case at(4, "ftyp3g"):
			return ".3gp", nil
		}
		return ".mp4", nil
	}
	if n, _ := tsGrid(h); n == 188 {
		return ".ts", nil
	} else if n == 192 {
		return ".m2ts", nil
	}
	if t := strings.ToLower(string(bytes.TrimLeft(h[:512], "\xef\xbb\xbf \t\r\n"))); strings.HasPrefix(t, "<!doctype") || strings.HasPrefix(t, "<html") {
		return "", errors.New("Das ist eine Webseite, kein Video. Da ist nichts zu retten")
	}
	if allZero(h) {
		return ".null", nil
	}
	return "", nil
}

// extGroup: Endungen, die zum selben Aufbau gehören.
func vidFamily(x string) string {
	switch x {
	case ".mp4", ".m4v", ".mov", ".3gp", ".3g2", ".f4v", ".qt":
		return "mp4"
	case ".mkv", ".webm":
		return "mkv"
	case ".ts", ".m2ts", ".mts", ".m2t", ".tod":
		return "ts"
	case ".avi", ".divx", ".xvid":
		return "avi"
	}
	return x
}

type fixDone struct {
	src, out string
	text     string
}

// fixVideo repariert path und legt die Kopie nach dir. ref: heiles Video vom selben Gerät.
func fixVideo(path, dir, ref string, stop func() bool, show func(done, size int64)) (d fixDone, err error) {
	d.src = path
	f, err := rdOpen(path)
	if err != nil {
		return d, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return d, err
	}
	v := &vidFix{src: f, size: st.Size(), ref: ref, stop: stop}
	last := time.Time{}
	v.show = func(done int64) {
		if time.Since(last) > 150*time.Millisecond {
			last = time.Now()
			show(done, v.size)
		}
	}
	if v.size == 0 {
		return d, errors.New("Die Datei ist leer (0 Byte). Da ist nichts drin, was man retten könnte")
	}
	x, err := v.kind()
	if err != nil {
		return d, err
	}
	have := strings.ToLower(filepath.Ext(path))
	if x == ".null" || x == "" && vidFamily(have) == "mp4" || x == "" && vidFamily(have) == "mkv" || x == "" && vidFamily(have) == "ts" { // der Anfang ist hin
		x = have
	}
	var run func() error
	switch vidFamily(x) {
	case "mp4":
		run = v.mp4
	case "mkv":
		run = v.mkv
	case "ts":
		run = v.ts
	case "avi":
		run = v.avi
	default:
		return d, errFixNoFmt
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) + " (repariert)"
	if vidFamily(have) == vidFamily(x) {
		name += filepath.Ext(path)
	} else {
		name += x
		v.note("Es ist in Wirklichkeit %s, die Kopie hat die richtige Endung.", strings.ToUpper(x[1:]))
	}
	free, _ := freeSpace(dir)
	if free > 0 && free < v.size {
		return d, fmt.Errorf("In %s fehlt der Platz für die Kopie (%s nötig, %s frei)", tail(dir, 40), human(v.size), human(free))
	}
	if d.out = filepath.Join(dir, cutName(name, 240, nameLen)); d.out != filepath.Join(dir, name) {
		d.out = filepath.Join(dir, cutName(strings.TrimSuffix(name, filepath.Ext(name)), 230, nameLen)+filepath.Ext(name))
	}
	if _, err := os.Lstat(lp(d.out)); err == nil {
		d.out = freeDupName(d.out, map[string]bool{})
	}
	tmp := filepath.Join(dir, fmt.Sprintf("medusa-reparatur-%d.medusa~", time.Now().UnixNano()))
	if v.out, err = os.OpenFile(lp(tmp), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644); err != nil {
		return d, err
	}
	err = guardFix(run)
	if err == nil && v.bad > 0 {
		v.note("%s waren auf dem Laufwerk nicht lesbar.", human(v.bad))
	}
	if err == nil && !v.any {
		err = errNoFault
	}
	if e := v.out.Close(); err == nil {
		err = e
	}
	if err == nil {
		os.Chtimes(lp(tmp), st.ModTime(), st.ModTime())
		err = os.Rename(lp(tmp), lp(d.out))
	}
	if err != nil {
		os.Remove(lp(tmp))
		d.out = ""
		return d, err
	}
	if v.secs > 0 {
		d.text = "Gerettet: " + clock(v.secs)
		if v.of > v.secs+0.5 {
			d.text = "Gerettet: " + strings.Fields(d.text)[1] + " von " + clock(v.of)
		}
		d.text += ". "
	}
	d.text = strings.TrimSpace(d.text + strings.Join(v.notes, " "))
	return d, nil
}

// guardFix: In einer kaputten Datei kann jede Zahl falsch sein.
func guardFix(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			dbg("Reparatur: %v", r)
			err = errors.New("Die Datei ist zu stark beschädigt")
		}
	}()
	return f()
}

func clock(secs float64) string {
	s := int(secs + 0.5)
	if s < 3600 {
		return fmt.Sprintf("%d:%02d Minuten", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d Stunden", s/3600, s/60%60, s%60)
}

const fixItem = "Video reparieren ..."

// fixVideos: Rechtsklick auf ein oder mehrere markierte Videos.
func (a *app) fixVideos(p *panel) {
	const title = "Video reparieren"
	var files []string
	for _, e := range p.chosen() {
		if path := p.full(e); !e.dir && !e.up && isVideo(path) {
			files = append(files, path)
		}
	}
	if len(files) == 0 {
		return
	}
	if isPhonePath(files[0]) || discView(files[0]) {
		a.message(title, "Bitte die Datei zuerst mit F5 auf die Festplatte kopieren und die Kopie reparieren.")
		return
	}
	dir := filepath.Dir(files[0])
	if other := a.p[1-a.act].path; lxIs(dir) { // Linux-Platten bleiben unangetastet
		if lxIs(other) || isPhonePath(other) || discView(other) || !filepath.IsAbs(other) {
			a.message(title, "Auf der Linux-Platte ändert Medusa dafür nichts. Bitte in der anderen Spalte einen Ordner auf einer Windows-Platte öffnen, dorthin kommt die reparierte Kopie.")
			return
		}
		dir = other
	}
	what := filepath.Base(files[0])
	if len(files) > 1 {
		what = fmt.Sprintf("%d Videos", len(files))
	}
	if a.choose(title, fmt.Sprintf("%s\n\nMedusa liest das Video durch, nimmt alles, was noch in Ordnung ist, und schreibt daraus eine neue Datei „… (repariert)“ nach:\n%s\n\nDas Original bleibt unverändert. Was in der Datei fehlt, kann niemand zurückholen, der Rest soll danach aber laufen.", what, tail(dir, 60)), false, "Kopie anlegen", "Abbrechen") != 0 {
		return
	}
	var ok, no []string
	last, ref := "", ""
	for i := 0; i < len(files); i++ {
		f := files[i]
		var d fixDone
		head := title
		if len(files) > 1 {
			head = fmt.Sprintf("%s (%d von %d)", title, i+1, len(files))
		}
		err := a.busy(head, func(stop func() bool, show func(string)) (err error) {
			d, err = fixVideo(f, dir, ref, stop, func(done, size int64) {
				show(fmt.Sprintf("%3d %%  %s", done*100/max(size, 1), tail(filepath.Base(f), 55)))
			})
			return err
		})
		name := shorten(filepath.Base(f), 60)
		switch {
		case err == errCancelled:
			i = len(files)
		case err == errNeedRef && ref == "":
			if ref = a.fixRef(f); ref != "" {
				i--
				continue
			}
			ref = "-"
			fallthrough
		case err == errNeedRef:
			no = append(no, name+"\n  Das Inhaltsverzeichnis fehlt. Ohne ein heiles Video vom selben Gerät weiß niemand, wie die Bilder zu lesen sind. Bei einem abgebrochenen Download hilft nur neu herunterladen.")
		case err == errNoFault:
			no = append(no, name+"\n  Kein Fehler im Aufbau gefunden, es wurde keine Kopie angelegt. Läuft es trotzdem nicht, fehlt vielleicht nur ein Decoder (VLC probieren).")
		case err != nil:
			no = append(no, name+"\n  "+err.Error()+".")
		default:
			ok = append(ok, shorten(filepath.Base(d.out), 60)+"\n  "+d.text)
			last = d.out
		}
	}
	a.reload()
	if last != "" && !lxIs(p.path) {
		p.focus(filepath.Base(last))
	}
	t := ""
	if len(ok) > 0 {
		t = "Neu angelegt:\n" + strings.Join(ok[:min(len(ok), 6)], "\n")
		if len(ok) > 6 {
			t += fmt.Sprintf("\n… und %d weitere", len(ok)-6)
		}
		t += "\n\nBitte ansehen, bevor du das Original löschst."
	}
	if len(no) > 0 {
		if t != "" {
			t += "\n\n"
		}
		t += "Nicht repariert:\n" + strings.Join(no[:min(len(no), 5)], "\n")
		if len(no) > 5 {
			t += fmt.Sprintf("\n… und %d weitere", len(no)-5)
		}
	}
	if t != "" {
		a.choose(title, t, len(ok) == 0, "OK")
	}
}

// fixRef lässt ein heiles Video vom selben Gerät aussuchen. "" = keins.
func (a *app) fixRef(broken string) string {
	var good, items []string
	a.busy("Suche heile Videos", func(stop func() bool, show func(string)) error {
		for _, dir := range []string{filepath.Dir(broken), a.p[1-a.act].path} {
			l, _ := rdDir(dir)
			for _, e := range l {
				p := filepath.Join(dir, e.Name())
				if stop() || len(good) >= 200 {
					return nil
				}
				if e.IsDir() || p == broken || slices.Contains(good, p) || vidFamily(strings.ToLower(filepath.Ext(p))) != "mp4" || strings.Contains(p, "(repariert)") {
					continue
				}
				show(e.Name())
				if s := refInfo(p); s != "" {
					good, items = append(good, p), append(items, fit(e.Name(), 44)+" "+s)
				}
			}
		}
		return nil
	})
	if len(good) == 0 {
		return ""
	}
	if a.choose("Video reparieren", shorten(filepath.Base(broken), 60)+"\n\nBei diesem Video fehlt das Inhaltsverzeichnis. Medusa kann es neu bauen, braucht dazu aber ein heiles Video vom SELBEN Gerät mit denselben Einstellungen. Dort sieht es nur nach, wie die Bilder aufgebaut sind.\n\nIst es eine eigene Aufnahme (Handy, Kamera, Dashcam)? Dann bitte gleich ein passendes Video auswählen. Ein abgebrochener Download lässt sich so nicht retten, den bitte neu herunterladen.", false, "Vorbild auswählen", "Überspringen") != 0 {
		return ""
	}
	i := a.list("Heiles Video vom selben Gerät", "Enter = als Vorbild nehmen, Esc = überspringen", items, 0, nil)
	if i < 0 {
		return ""
	}
	return good[i]
}
