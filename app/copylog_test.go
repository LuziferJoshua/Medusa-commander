package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Jede Datei steht genau einmal im Protokoll, mit dem richtigen Ergebnis.
func TestCopyLog(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	put := func(dir, name, text string, at time.Time) {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
		os.Chtimes(p, at, at)
	}
	now := time.Now()
	for i := range 5 {
		put(src, fmt.Sprintf("b/neu%d.txt", i), strings.Repeat("x", i+1), now)
		put(src, fmt.Sprintf("a/gleich%d.txt", i), "g", now)
		put(dst, fmt.Sprintf("a/gleich%d.txt", i), "g", now)
	}
	put(src, "c/anders.txt", "neu", now)
	put(dst, "c/anders.txt", "alt!", now.Add(-time.Hour))
	put(src, "c/weg.txt", "verschwindet", now)
	put(src, "$RECYCLE.BIN/x", "x", now)
	if os.Symlink(filepath.Join(src, "a"), filepath.Join(src, "link")) != nil {
		os.Mkdir(filepath.Join(src, "link"), 0o755)
	}
	_, linkErr := os.Readlink(filepath.Join(src, "link"))
	run := func(po policy, topDown bool) *copyLog {
		var sc scanner
		sc.p.keepSkips = true
		p, err := sc.run([]source{{src, true}}, dst)
		if err != nil {
			t.Fatal(err)
		}
		p.apply(po)
		os.Remove(filepath.Join(src, "c/weg.txt"))
		j := newJob(p, options{Workers: 3, AutoMax: 3, BlockMB: 1, TopDown: topDown})
		j.run()
		put(src, "c/weg.txt", "verschwindet", now)
		if len(j.errs) != 1 {
			t.Error(j.errs)
		}
		return newCopyLog(p, "x", false, j.dirErrs)
	}
	first := run(policySkip, true)
	notes := 0
	if linkErr == nil {
		notes = 1
	}
	want := [stStates]int{stGone: 1, stSys: 1, stOut: notes, stKeepNew: 1, stNew: 5, stSame: 5}
	if first.count != want {
		t.Fatal(first.count, want)
	}
	seen := map[string]bool{}
	for _, i := range first.order {
		d, n := first.path(int(i))
		if q := filepath.Join(d, n); seen[q] || n == "" {
			t.Error("doppelt oder leer:", q)
		} else {
			seen[q] = true
		}
		if n != first.name(int(i)) {
			t.Error(n, first.name(int(i)))
		}
	}
	names := func(l *copyLog) (s []string) {
		for _, i := range l.order {
			s = append(s, l.name(int(i)))
		}
		return s
	}
	why, _ := first.why(int(first.order[0]))
	if n := names(first); n[0] != "weg.txt" || !strings.HasPrefix(n[len(n)-1], "gleich") || !strings.Contains(why, "Quelle") {
		t.Error("Fehler steht nicht oben:", n, why)
	}
	for _, s := range first.states()[1:] { // jeder Vermerk lässt sich nach oben holen
		first.first = s
		for col := range logCols {
			first.sort(col, true)
			for k, i := range first.order {
				if (int(first.state(int(i))) == s) != (k < first.count[s]) {
					t.Fatal("zuerst", s, col, k)
				}
			}
		}
	}
	first.first = -1
	for i := range first.n {
		if r, to := first.why(i); first.state(i) == stKeepNew && (!strings.Contains(r, "Quelle 3 B") || !strings.Contains(r, "Ziel 4 B") || !strings.HasSuffix(to, "anders.txt")) {
			t.Error(r, to)
		}
	}
	for _, down := range []bool{false, true} {
		for col := range logCols {
			first.sort(col, down)
			ok := slices.IsSortedFunc(first.order, func(a, b int32) int {
				if down {
					a, b = b, a
				}
				x, y := int(a), int(b)
				switch col {
				case logState:
					return int(first.state(x)) - int(first.state(y))
				case logSize:
					return int(first.size(x) - first.size(y))
				case logName:
					return strings.Compare(strings.ToLower(first.name(x)), strings.ToLower(first.name(y)))
				}
				dx, _ := first.path(x)
				dy, _ := first.path(y)
				if first.dirRank(x) < 0 || first.dirRank(y) < 0 {
					return 0
				}
				return strings.Compare(strings.ToLower(dx), strings.ToLower(dy))
			})
			if !ok {
				t.Error("Sortierung", col, down, names(first))
			}
		}
	}
	os.Remove(filepath.Join(dst, "c/weg.txt"))
	if l := run(policyDuplicate, false); l.count[stDup] != 1 || l.count[stSame] != 10 {
		t.Error(l.count)
	}
	if l := run(policyOverwrite, false); l.count[stOverNew] != 1 || !strings.Contains(l.chip(int(stOverNew)), "ersetzt, Quelle neuer 1") {
		t.Error(l.count)
	}
}

// Abgebrochen: Der Rest steht als „nicht kopiert“ da.
func TestCopyLogCancel(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for i := range 50 {
		os.WriteFile(filepath.Join(src, fmt.Sprint(i)), []byte("x"), 0o644)
	}
	var sc scanner
	p, _ := sc.run([]source{{src, true}}, dst)
	j := newJob(p, options{Workers: 1, AutoMax: 1, BlockMB: 1})
	j.simulate = func(int) {
		if j.filesOK.Load() == 10 {
			j.cancel()
		}
	}
	j.run()
	l := newCopyLog(p, "x", false, nil)
	if l.count[stOpen] < 35 || l.count[stNew] < 10 || l.count[stOpen]+l.count[stNew] != 50 {
		t.Error(l.count)
	}
}

// So viele Dateien wie auf der großen Platte: Aufbau und Sortieren bleiben erträglich.
func TestCopyLogBig(t *testing.T) {
	p := &plan{keepSkips: true}
	for d := range 49000 {
		p.dirs = append(p.dirs, dirItem{src: fmt.Sprintf(`F:\Ordner %d\Unter %d`, d*7919%49000, d)})
		for k := range 17 {
			s := fmt.Sprintf(`F:/Ordner %d/Unter %d/Datei %d.jpg`, d*7919%49000, d, (k*d)%1000)
			if k < 4 {
				p.files = append(p.files, fileItem{src: s, dst: s, size: int64(k * d), dir: d})
			} else {
				p.skip(s, int64(k*d), d, stSame)
			}
		}
	}
	p.number()
	t0 := time.Now()
	l := newCopyLog(p, "x", false, nil)
	t.Log("Aufbau", l.n, time.Since(t0))
	for c := range logCols {
		t0 = time.Now()
		l.sort(c, false)
		if t.Log(c, time.Since(t0)); time.Since(t0) > 40*time.Second {
			t.Error("zu langsam")
		}
	}
}

func TestErrState(t *testing.T) {
	for _, x := range []struct {
		err  error
		want uint8
	}{{fmt.Errorf("%w: %w", errRead, os.ErrInvalid), stRead}, {errCheck, stBad}, {fmt.Errorf("%w: x", errSourceGone), stGone}, {os.ErrNotExist, stNoDst},
		{os.ErrPermission, stLock}, {fmt.Errorf("%w: %w", errWrite, os.ErrInvalid), stWrite}, {badName(&fileItem{dst: "x"}), stLong}, {os.ErrInvalid, stErr}} {
		if g := errState(x.err); g != x.want {
			t.Error(x.err, stText[g])
		}
	}
	for s := range stText {
		if stText[s] == "" || len([]rune(stText[s])) > 22 {
			t.Error(s, stText[s])
		}
	}
}

// Beim Rollen wird es schneller, aber nie mehr als eine Seite je Bild.
func TestPacer(t *testing.T) {
	var p pacer
	now, page, sum, biggest := time.Now(), 25, 0, 0
	for range 200 {
		now = now.Add(33 * time.Millisecond)
		n := p.step(1, 1, page, now)
		sum += n
		biggest = max(biggest, n)
	}
	if biggest != page || sum < 100*page || p.step(1, 1, page, now) != 0 {
		t.Error(biggest, sum)
	}
	if n := p.step(-1, 1, page, now.Add(time.Second)); n != -1 {
		t.Error("nach Richtungswechsel", n)
	}
	in := 0 // viele Ereignisse in einem Bild
	p = pacer{run: 200, dir: 1, last: now}
	for range 50 {
		in += p.step(1, 3, page, now)
	}
	if in > page {
		t.Error("übersprungen", in)
	}
}

// Auch „Dateien sortieren“ führt Buch über jede Datei.
func TestSortLog(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	src, dst := t.TempDir(), t.TempDir()
	day := time.Date(2020, 5, 4, 12, 0, 0, 0, time.Local)
	for name, text := range map[string]string{"a.txt": "eins", "b.txt": "eins", "c.txt": "zwei", "was.qqq": "?", "Thumbs.db": "x"} {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, day, day)
	}
	j := sortJob{target: dst, way: byKind, levels: sortWays[byKind].presets[0].levels, move: true, log: true, src: []source{{path: src}}, exts: map[string]bool{}, cat: catNone}
	p, found, err := j.plan(no, quiet)
	if err != nil {
		t.Fatal(err)
	}
	moveSorted(p, j.src, no, quiet)
	l := newCopyLog(p, "x", true, nil)
	l.sort(logState, false)
	if l.count[stKind] != found.other || l.count[stSys] != found.system || l.count[stTwin] != found.same || l.count[stNew]+l.count[stDup] != len(p.files) || l.n != 5 {
		t.Errorf("%v %+v %d", l.count, found, len(p.files))
	}
	for i := range l.n {
		dir, name := l.path(i)
		if why, _ := l.why(i); dir != src || name == "" || why == "" {
			t.Error(dir, name, why)
		}
	}
}
