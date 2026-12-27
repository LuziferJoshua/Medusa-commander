package app

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"medusa2/tcl"
)

func sumInts(w []int) (n int) {
	for _, x := range w {
		n += x
	}
	return n
}

func TestColLayout(t *testing.T) {
	all := []int{0, 1, 2, 3, 4}
	if w := colLayout(all, [5]int{}, 50); !slices.Equal(w, []int{14, 4, 12, 8, 8}) {
		t.Error("Vorgabe", w)
	}
	if w := colLayout([]int{0}, [5]int{}, 50); !slices.Equal(w, []int{50}) {
		t.Error("nur Name", w)
	}
	r := rand.New(rand.NewSource(1))
	for range 3000 {
		ids := r.Perm(5)
		ids = slices.DeleteFunc(ids, func(id int) bool { return id != 0 && r.Intn(3) == 0 })
		var set [5]int
		for i := range set {
			set[i] = r.Intn(40)
		}
		n := 28 + r.Intn(150)
		w := colLayout(ids, set, n)
		check := func(what string, w []int) {
			t.Helper()
			for k, id := range ids {
				if w[k] < colLeast(id) {
					t.Fatal(what, "zu schmal", ids, w, n)
				}
			}
			if sumInts(w)+len(ids)-1 != n {
				t.Fatal(what, "passt nicht genau", ids, w, n)
			}
		}
		check("Aufteilung", w)
		if len(ids) < 2 {
			continue
		}
		j, d := r.Intn(len(ids)-1), r.Intn(160)-80
		v := colDrag(ids, w, j, d)
		check("Ziehen", v)
		if left := sumInts(v[:j+1]) - sumInts(w[:j+1]); d > 0 && (left < 0 || left > d) || d < 0 && (left > 0 || left < d) {
			t.Fatal("Linie falsch", w, v, j, d, left)
		}
		for k, id := range ids { // gespeichert und neu verteilt: bleibt genau so stehen
			set[id] = v[k]
		}
		if u := colLayout(ids, set, n); !slices.Equal(u, v) {
			t.Fatal("springt zurück", v, u)
		}
	}
}

func TestColDragShown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	a := &app{s: tcl.New(120, 40), w: 120, h: 40, queueRow: -1, p: [2]*panel{{}, {}}}
	a.cfg.ColHide[0][2] = true // Größe aus
	c := a.columns(0)
	if len(c) != 4 || c[3].x+c[3].w != 59 {
		t.Fatal(c)
	}
	for _, x := range a.columns(1) {
		if x.id == 2 {
			a.drawColumns(0, c, 38)
		}
	}
	// Kopf „Endung“ auf „Zeit“ ziehen: tauschen, die ausgeblendete bleibt an ihrem Platz
	if !a.dragStart(c[1].x, 2) || a.drag.kind != dragHead {
		t.Fatal(a.drag)
	}
	a.dragMove(c[3].x + 1)
	a.dragEnd()
	if o := a.cfg.ColOrder[0]; o != [5]int{0, 4, 2, 3, 1} {
		t.Error(o)
	}
	if o := a.cfg.ColOrder[1]; o != [5]int{} {
		t.Error("anderes Fenster verändert", o)
	}
	// Mittellinie: ziehen, an die Grenze, Doppelklick
	l, _ := a.panelX(1)
	for _, x := range []struct{ to, want int }{{l + 20, l + 20}, {500, 120 - paneMin}, {0, paneMin}} {
		at, _ := a.panelX(1)
		a.dragStart(at, 10)
		a.gripTime = time.Time{}
		a.dragMove(x.to)
		a.dragEnd()
		if g, _ := a.panelX(1); g != x.want {
			t.Error("Mitte", g, x)
		}
	}
	at, _ := a.panelX(1)
	for range 2 {
		a.dragStart(at, 10)
		a.dragEnd()
	}
	if g, w := a.panelX(1); g != 60 || w != 60 {
		t.Error("Doppelklick", g, w)
	}
	if colOrder([5]int{0, 1, 1, 3, 4}) != [5]int{0, 1, 2, 3, 4} || colOrder([5]int{9}) != [5]int{0, 1, 2, 3, 4} {
		t.Error("kaputte Reihenfolge")
	}
	if k, _, _ := a.gripAt(3, 10); k != 0 {
		t.Error("Griff im Namen")
	}
}

// Alle Zeilen einer Spalte haben dieselbe Größe: in der Grundstellung normal, enger
// geschoben alle im selben Maß gestaucht.
func TestSqueezeUniform(t *testing.T) {
	g := tcl.New(120, 40)
	a := &app{s: g, w: 120, h: 40, queueRow: -1, p: [2]*panel{{}, {}}}
	for _, n := range []string{"kurz.py", "ein ziemlich langer Name, der nie ganz passt.jpeg", "IMG_20261224_183105.jpg"} {
		a.p[0].entries = append(a.p[0].entries, entry{name: n, size: 123456789, mtime: time.Now()})
	}
	look := func() (seen map[int]map[[2]int16]bool) {
		g.Clear()
		cols := a.columns(0)
		seen = map[int]map[[2]int16]bool{}
		for k := range a.p[0].entries {
			a.drawEntry(a.p[0], k, cols, 5+k, colText, colBlack, colFrame)
		}
		g.Show()
		var cells []tcl.Cell
		g.Snapshot2(&cells)
		for _, c := range cols {
			seen[c.id] = map[[2]int16]bool{}
			for k := range a.p[0].entries {
				z := cells[(5+k)*120+c.x]
				seen[c.id][[2]int16{z.N, z.V}] = true
			}
		}
		return seen
	}
	for id, m := range look() {
		if len(m) != 1 || !m[[2]int16{}] {
			t.Error("Grundstellung nicht normal groß", id, m)
		}
	}
	base := a.columns(0)
	a.cfg.ColW[0] = [5]int{0, 0, 6, 0, 0} // Größe enger, Name wird breiter
	for id, m := range look() {
		want := [2]int16{}
		if id == 2 {
			want = [2]int16{6, 12}
		}
		if len(m) != 1 || !m[want] {
			t.Error("Größe enger", id, m)
		}
	}
	a.cfg.ColW[0] = [5]int{0, 0, 16, 0, 0} // Größe breiter: der Name muss abgeben
	m := look()[0]
	if w := int16(base[0].w); len(m) != 1 || !m[[2]int16{w - 4, w}] {
		t.Error("Name enger", m, w)
	}
	a.cfg.ColW[0] = [5]int{}
	a.cfg.SquashNames = true // nur die zu langen werden schmal
	if m := look()[0]; len(m) < 2 || !m[[2]int16{}] {
		t.Error("stauchen erzwungen", m)
	}
	if v := squeeze(8, 60); v != 20 {
		t.Error("zu stark gestaucht", v)
	}
	if squeeze(30, 12) != 30 || squeeze(12, 12) != 12 {
		t.Error("breiter bleibt normal")
	}
}

func TestExtText(t *testing.T) {
	for n, want := range map[string]string{"Setup.EXE": "exe", "a.b.py": "py", "foto.jpeg": "jpeg", "ohne": "", "punkt.": "", ".profile": "profile"} {
		if g := extText(entry{name: n}); g != want {
			t.Error(n, g)
		}
	}
	if extText(entry{name: "ordner.alt", dir: true}) != "" {
		t.Error("Ordner")
	}
}

func TestRunOffset(t *testing.T) {
	c := config{}
	name := "0123456789012345678901234567890123456789" // 40 Zeichen: 0,8 s Halt, 4 s Lauf
	for _, x := range []struct {
		step    int
		s, want float64
	}{{0, 0.4, 0}, {0, 0.79, 0}, {0, 1.8, 10}, {0, 4.75, 39.5}, {0, 4.9, 0}, {0, 5.5, 0}, {0, 6.6, 10}, {4, 1.57, 7}, {5, 1.57, 14}, {1, 1.8, 20}, {1, 3.0, 0}} {
		c.RunStep = x.step
		runStart(&c, name)
		if g := runOffset(runNow.from.Add(time.Duration(x.s * float64(time.Second)))); g < x.want-0.01 || g > x.want+0.01 {
			t.Error(x, g)
		}
	}
	c = config{RunTime: 3, RunHold: 5, RunStep: 4} // alle 0,3 s ein Zeichen, 0,5 s Halt
	runStart(&c, name)
	if g := runOffset(runNow.from.Add(1450 * time.Millisecond)); g != 3 {
		t.Error(g)
	}
}

// Schmaler gezogen: Erst verschwindet der leere Platz, dann wird die Schrift kleiner.
func TestFitCols(t *testing.T) {
	p := &panel{entries: []entry{{name: "..", up: true, dir: true}, {name: "a.jpg", size: 33_001}, {name: "b.pdf", size: 1_234_567}}}
	c := []colPos{{0, 1, 20, 30}, {2, 22, 10, 16}, {2, 22, 6, 15}, {1, 40, 3, 4}}
	p.fitCols(c)
	if c[0].v != 30 || c[1].v != 10 || c[2].v != 9 || c[3].v != 4 {
		t.Error(c)
	}
}

// Die Spalte „Typ“ richtet sich nach den Endungen im Ordner.
func TestExtWidth(t *testing.T) {
	for want, l := range map[int][]string{4: {"a.jpg", "Rechnung 1.2 final", "ordner"}, 5: {"a.jpg", "teil.gcode"}, 7: {"x.torrent", "a.blend"}, 8: {"film.crdownload"}} {
		a := &app{w: 200, h: 40}
		p := &panel{path: "/x"}
		for _, n := range l {
			p.entries = append(p.entries, entry{name: n})
		}
		a.p = [2]*panel{p, {path: "/x"}}
		if c := a.columns(0); c[1].id != 1 || c[1].w != want {
			t.Error(l, c, want)
		}
		if c := a.columns(1); c[1].w != 4 {
			t.Error("leerer Ordner", c)
		}
		low := 3 // von Hand schmaler: gilt überall, wo es reicht
		if want > 4 {
			low = want
		}
		if a.cfg.ColW[0][1] = 3; a.columns(0)[1].w != low {
			t.Error("Einstellung", a.columns(0))
		}
	}
	// Im Ordner selbst verstellt: Das gilt, anderswo wird wieder angepasst.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &app{w: 200, h: 40, queueRow: -1}
	p := &panel{path: "/x", entries: []entry{{name: "x.torrent"}}}
	a.p = [2]*panel{p, {path: "/x"}}
	c := a.columns(0)
	drag := func(j, by int) {
		a.dragStart(c[j].x+c[j].w, 2)
		a.dragMove(c[j].x + c[j].w + by)
		a.dragEnd()
	}
	if drag(2, 2); a.cfg.ColW[0][1] != 0 || a.columns(0)[1].w != 7 {
		t.Error("andere Spalte gezogen", a.cfg.ColW[0], a.columns(0))
	}
	c = a.columns(0)
	if drag(1, -2); a.columns(0)[1].w != 5 || a.cfg.ColW[0][1] != 5 {
		t.Error("selbst gezogen", a.cfg.ColW[0], a.columns(0))
	}
	if p.path, p.entries = "/y", []entry{{name: "a.jpg"}}; a.columns(0)[1].w != 5 {
		t.Error("nächster Ordner", a.columns(0))
	}
	if p.path, p.entries = "/z", []entry{{name: "b.torrent"}}; a.columns(0)[1].w != 7 {
		t.Error("wieder lange Endungen", a.columns(0))
	}
}
