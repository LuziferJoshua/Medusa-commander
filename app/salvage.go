package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Defekte Dateien retten: Die Platte kann einzelne Stellen nicht mehr lesen. Medusa kopiert
// alles andere und lässt dort Nullen stehen. Jede kaputte Stelle kostet die Platte Zeit und
// Kraft, darum kommt zuerst alles, was sich leicht lesen lässt.

const (
	salvBlock = 1 << 20
	salvStep  = 64 << 10
	salvMin   = 4 << 10
)

type salvSpan struct{ off, n int64 }

type salvage struct {
	r     io.ReaderAt
	w     io.WriterAt
	size  int64
	todo  []salvSpan // noch nicht gelesen
	dead  []salvSpan // auch einzeln nicht lesbar
	stop  func() bool
	quick func() bool // genug versucht, nächste Datei
	show  func(phase string, done, bad int64)
	last  error
	exact bool // r liefert bei einem Fehler, was davor steht
}

func spanSum(l []salvSpan) (n int64) {
	for _, s := range l {
		n += s.n
	}
	return n
}

func spanAdd(l []salvSpan, off, n int64) []salvSpan {
	if n <= 0 {
		return l
	}
	if k := len(l) - 1; k >= 0 && l[k].off+l[k].n == off {
		l[k].n += n
		return l
	}
	return append(l, salvSpan{off, n})
}

// try liest ein Stück und schreibt, was kam. got < n: ab dort ist es unlesbar.
func (s *salvage) try(buf []byte, off, n int64) (got int64, err error) {
	k, err := s.r.ReadAt(buf[:n], off)
	if err != nil && k == 0 && n > salvStep && !s.exact {
		// Windows sagt nur, dass etwas nicht ging: in Stücken bis zur kaputten Stelle.
		for err = nil; int64(k) < n && err == nil; {
			var m int
			m, err = s.r.ReadAt(buf[k:min(n, int64(k)+salvStep)], off+int64(k))
			if k += m; m == 0 && err == nil {
				break
			}
		}
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	if err != nil && isGone(err) {
		return 0, fmt.Errorf("Die Platte ist nicht mehr da: %w", err)
	}
	if err != nil {
		s.last = err
	}
	if k > 0 {
		if _, err := s.w.WriteAt(buf[:k], off); err != nil {
			return 0, fmt.Errorf("%w: %w", errWrite, err)
		}
	}
	return int64(k), nil
}

func (s *salvage) run() error {
	buf := make([]byte, salvBlock)
	tell := func(phase string, at int64) error {
		if s.stop() {
			return errCancelled
		}
		s.show(phase, at, spanSum(s.todo)+spanSum(s.dead))
		return nil
	}
	// 1. Alles, was leicht geht. Nach einer kaputten Stelle ein Stück überspringen, bei
	// mehreren hintereinander immer weiter.
	jump := int64(salvStep)
	for at := int64(0); at < s.size; {
		if err := tell("Lesen", at); err != nil {
			return err
		}
		n := min(salvBlock, s.size-at)
		got, err := s.try(buf, at, n)
		if err != nil {
			return err
		}
		if at += got; got == n {
			jump = salvStep
			continue
		}
		if got > 0 {
			jump = salvStep
		}
		skip := min(jump-at%salvMin, s.size-at)
		s.todo = spanAdd(s.todo, at, skip)
		at += skip
		jump = min(jump*2, 8<<20)
	}
	// 2. Das Übersprungene in Stücken zu 64 KB, 3. davon den Rest von vorn und hinten in
	// Stücken zu 4 KB. Geht es zweimal nicht weiter, gilt die Mitte als kaputt.
	for _, step := range []int64{salvStep, salvMin} {
		phase := map[int64]string{salvStep: "Zweiter Versuch", salvMin: "Feinarbeit"}[step]
		list := s.todo
		s.todo = nil
		var rest []salvSpan
		for i, p := range list {
			s.todo = list[i:]
			keep := func(off, n int64) { rest = spanAdd(rest, off, n) }
			if step == salvStep {
				for p.n > 0 {
					if err := tell(phase, p.off); err != nil {
						return err
					}
					n := min(step-p.off%step, p.n)
					got := int64(0)
					if !s.quick() {
						var err error
						if got, err = s.try(buf, p.off, n); err != nil {
							return err
						}
					}
					keep(p.off+got, n-got)
					p.off, p.n = p.off+n, p.n-n
				}
				continue
			}
			for p.n > 0 { // je 64 KB von beiden Seiten
				q := salvSpan{p.off, min(salvStep-p.off%salvStep, p.n)}
				p.off, p.n = p.off+q.n, p.n-q.n
				for side := range 2 {
					for miss := 0; q.n > 0 && miss < 2 && !s.quick(); {
						if err := tell(phase, q.off); err != nil {
							return err
						}
						n, off := min(step, q.n), q.off
						if side == 1 {
							if n = (q.off + q.n) % step; n == 0 || n > q.n {
								n = min(step, q.n)
							}
							off = q.off + q.n - n
						}
						got, err := s.try(buf, off, n)
						if err != nil {
							return err
						}
						if got == n {
							miss = 0
						} else {
							miss++
							keep(off+got, n-got)
						}
						if q.n -= n; side == 0 {
							q.off += n
						}
					}
				}
				keep(q.off, q.n)
			}
		}
		s.todo = nil
		if step == salvStep {
			s.todo = rest
		} else {
			s.dead = rest
		}
	}
	return nil
}

// salvOpen wie rdOpen, aber ohne Puffer: Der läse um eine kaputte Stelle herum immer zu viel.
func salvOpen(path string) (f interface {
	io.ReaderAt
	io.Closer
	Stat() (fs.FileInfo, error)
}, exact bool, err error) {
	if lxIs(path) && !inImage(path) {
		x, err := lxOpen(path)
		if err != nil {
			return nil, true, err
		}
		return x, true, nil
	}
	x, err := rdOpen(path)
	return x, false, err
}

type salvDone struct {
	out  string
	size int64
	lost int64
	note string
}

// salvageFile rettet src nach dst. Bleiben Lücken, heißt die Kopie „… (gerettet)“.
func salvageFile(src, dst string, stop, quick func() bool, show func(phase string, done, bad, size int64)) (d salvDone, err error) {
	f, exact, err := salvOpen(src)
	if err != nil {
		return d, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return d, err
	}
	if d.size = st.Size(); d.size == 0 {
		return d, errors.New("Die Datei ist leer (0 Byte)")
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(lp(dir), 0o755); err != nil {
		return d, err
	}
	if free, _ := freeSpace(dir); free > 0 && free < d.size {
		return d, fmt.Errorf("Am Ziel fehlt der Platz (%s nötig, %s frei)", human(d.size), human(free))
	}
	tmp := filepath.Join(dir, fmt.Sprintf("medusa-rettung-%d%s", time.Now().UnixNano(), tmpSuffix))
	w, err := os.OpenFile(lp(tmp), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return d, err
	}
	s := &salvage{exact: exact, r: f, w: w, size: d.size, stop: stop, quick: quick, show: func(p string, done, bad int64) { show(p, done, bad, d.size) }}
	err = s.run()
	if err == nil {
		err = w.Truncate(d.size) // am Ende kann eine Lücke sein
	}
	if d.lost = spanSum(s.dead); err == nil && d.lost == d.size {
		err = fmt.Errorf("Keine einzige Stelle ist lesbar: %w", s.last)
	}
	if e := w.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(lp(tmp))
		return d, err
	}
	name := filepath.Base(dst)
	if d.lost > 0 {
		x := filepath.Ext(name)
		name = cutName(strings.TrimSuffix(name, x), 230-nameLen(x), nameLen) + " (gerettet)" + x
	}
	if d.out = filepath.Join(dir, name); exists(d.out) {
		d.out = freeDupName(d.out, map[string]bool{})
	}
	if d.lost > 0 && isVideo(src) { // damit es an den Lücken nicht hängen bleibt
		raw := strings.TrimSuffix(tmp, tmpSuffix) + filepath.Ext(name) // die Endung sagt, was es ist
		if os.Rename(lp(tmp), lp(raw)) == nil {
			tmp = raw
		}
		if r, err := fixVideo(tmp, dir, "", stop, func(done, size int64) { show("Video in Ordnung bringen", done, d.lost, size) }); err == nil {
			d.note = r.text
			os.Remove(lp(tmp))
			tmp = r.out
		} else if err == errCancelled {
			os.Remove(lp(tmp))
			return d, err
		} else if err == errNeedRef {
			d.note = "Dem Video fehlt jetzt das Inhaltsverzeichnis. Mit Rechtsklick, „Video reparieren“ geht es vielleicht noch."
		}
	}
	os.Chtimes(lp(tmp), st.ModTime(), st.ModTime())
	if err = os.Rename(lp(tmp), lp(d.out)); err != nil {
		os.Remove(lp(tmp))
	}
	return d, err
}

type salvItem struct{ src, dst string }

const (
	salvMenu = "Defekte Dateien retten ..."
	salvBtn  = "Defekte retten"
)

// salvageChosen: Rechtsklick auf markierte Dateien, sie kommen in die andere Spalte.
func (a *app) salvageChosen(p *panel) {
	const title = "Defekte Dateien retten"
	to := a.p[1-a.act].path
	var l []salvItem
	for _, e := range p.chosen() {
		if !e.dir && !e.up {
			l = append(l, salvItem{p.full(e), filepath.Join(to, e.name)})
		}
	}
	switch {
	case len(l) == 0:
		return
	case isPhonePath(l[0].src) || inImage(l[0].src):
		a.message(title, "Das geht nur bei Dateien auf einer Festplatte, einem Stick oder einer Linux-Platte.")
		return
	case lxIs(to) || isPhonePath(to) || discView(to) || to == computerPath || !filepath.IsAbs(to):
		a.message(title, "Bitte in der anderen Spalte einen Ordner auf einer gesunden Windows-Platte öffnen. Dorthin kommen die geretteten Dateien.")
		return
	}
	a.salvageAll(l, tail(to, 60))
}

// unreadable: nach einer Kopie die Dateien, die sich nicht lesen ließen. twins: so viele
// davon gibt es noch einmal, und die andere Fassung liegt heil am Ziel.
func (t *task) unreadable() (l []salvItem, twins int) {
	if t == nil || t.plan == nil || lxIs(t.dst) {
		return nil, 0
	}
	p := t.plan
	type key struct {
		name string
		size int64
	}
	good := map[key]bool{}
	of := func(path string, size int64) key { return key{strings.ToLower(filepath.Base(path)), size} }
	for i := range p.files {
		if f := &p.files[i]; int(f.id) < len(p.res) && p.res[f.id] == stNew {
			good[of(f.src, f.size)] = true
		}
	}
	for _, s := range p.skips {
		if s.state == stTwin || s.state == stPlaced {
			good[of(s.name, s.size)] = true
		}
	}
	for i := range p.files {
		f := &p.files[i]
		if int(f.id) >= len(p.res) || p.res[f.id] != stBad && p.res[f.id] != stRead || isPhonePath(f.src) {
			continue
		}
		if good[of(f.src, f.size)] {
			twins++
			continue
		}
		l = append(l, salvItem{f.src, f.dst})
	}
	return l, twins
}

// salvageAll liefert false, wenn man gar nicht erst anfangen wollte.
func (a *app) salvageAll(l []salvItem, where string) bool {
	const title = "Defekte Dateien retten"
	what := filepath.Base(l[0].src)
	if len(l) > 1 {
		what = fmt.Sprintf("%d Dateien", len(l))
	}
	if a.choose(title, what+"\nZiel: "+where+"\n\nMedusa kopiert alles, was die Platte noch lesen kann. Unlesbare Stellen bleiben leer, solche Dateien heißen danach „… (gerettet)“. Musik und Videos laufen meist weiter, mit kurzen Aussetzern. Programme können dadurch unbrauchbar sein.\n\n⚠ Das strengt eine kranke Platte an und kann je Datei Minuten dauern. Bitte zuerst alles Gesunde kopieren. Am Original ändert sich nichts.", false, "Retten", "Abbrechen") != 0 {
		return false
	}
	var ok, part, bad []string
	log := []string{title, time.Now().Format("02.01.2006 15:04"), ""}
	var skip atomic.Bool
	began, i := time.Now(), 0
	err := a.busyLive("", "", 74, 4, func(rune) { skip.Store(true) }, func(stop func() bool, show func(string, []string)) error {
		last := time.Time{}
		for ; i < len(l); i++ {
			skip.Store(false)
			d, err := salvageFile(l[i].src, l[i].dst, stop, skip.Load, func(phase string, done, miss, size int64) {
				if time.Since(last) < 150*time.Millisecond {
					return
				}
				last = time.Now()
				lines := []string{tail(l[i].src, 74), fmt.Sprintf("%s: bei %s von %s", phase, human(done), human(size)), fmt.Sprintf("Bisher unlesbar: %s", human(miss)), "", liveButton + " + Genug versucht, Datei fertigstellen "}
				show(fmt.Sprintf("%s (%d von %d)", title, i+1, len(l)), lines)
			})
			name := shorten(filepath.Base(l[i].src), 58)
			switch {
			case err == errCancelled:
				return err
			case err != nil:
				bad = append(bad, name+"\n  "+err.Error())
				log = append(log, "NICHT GERETTET  "+l[i].src, "  "+err.Error())
				if isGone(err) || errors.Is(err, errWrite) {
					return err
				}
			case d.lost == 0:
				ok = append(ok, name)
				log = append(log, "VOLLSTÄNDIG  "+l[i].src, "  → "+d.out)
			default:
				t := fmt.Sprintf("es fehlen %s von %s", human(d.lost), human(d.size))
				part = append(part, name+": "+t)
				log = append(log, "GERETTET  "+l[i].src, "  → "+d.out, "  "+strings.TrimSpace(t+". "+d.note))
			}
		}
		return nil
	})
	file := filepath.Join(appDir(), "rettung.txt")
	os.WriteFile(file, []byte("\ufeff"+strings.Join(log, "\r\n")), 0o644)
	a.reload()
	t := "Dauer: " + dur(time.Since(began))
	add := func(head string, l []string) {
		if len(l) > 0 {
			t += fmt.Sprintf("\n\n%s: %d\n%s", head, len(l), strings.Join(l[:min(len(l), 6)], "\n"))
			if len(l) > 6 {
				t += "\n…"
			}
		}
	}
	add("Vollständig gelesen", ok)
	add("Mit Lücken gerettet", part)
	add("Nicht zu retten", bad)
	if rest := len(l) - len(ok) - len(part) - len(bad); err != nil && rest > 0 {
		t += fmt.Sprintf("\n\nVorzeitig beendet, %d Dateien fehlen noch.", rest)
		if err != errCancelled {
			t += "\n" + err.Error()
		}
	}
	if a.choose(title, t, len(bad) > 0, "OK", "Protokoll") == 1 {
		a.view(file)
	}
	return true
}
