package app

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"medusa2/tcl"

	"github.com/mattn/go-runewidth"
)

// Lauftext: Ruht die Maus auf einer Zeile mit zu langem Namen, steht er kurz, läuft ganz durch,
// springt zurück und beginnt von vorn. Medusa sagt
// der Grafik nur, welcher Text läuft; bewegt wird er dort, Bild für Bild.

const (
	runRest = 350 * time.Millisecond // so lange muss die Maus ruhen
)

// runSteps: so viele Zeichen rückt der Text je Schritt weiter. smooth: gleitend,
// Bildpunkt für Bildpunkt.
var runSteps = []struct {
	cells  float64
	smooth bool
	text   string
}{{1, true, "fließend"}, {2, true, "fließend, doppelt so schnell"}, {4, true, "fließend, viermal so schnell"},
	{0.5, false, "1/2 Zeichen"}, {1, false, "1 Zeichen"}, {2, false, "2 Zeichen"}, {4, false, "4 Zeichen"}}

type runner struct {
	p    *panel
	k    int
	name string
}

var runNow struct { // für die Grafik
	sync.Mutex
	from        time.Time
	total       float64 // Länge einer Runde in Zeichen
	hold, every float64 // Sekunden: Halt am Anfang, je Schritt
	step        float64 // Zeichen je Schritt
	smooth      bool
}

// runTime: Zehntelsekunden je Schritt. runHold: so lange steht der Name vor jeder Runde.
func (c *config) runTime() int { return tenths(c.RunTime, 1) }
func (c *config) runHold() int { return tenths(c.RunHold, 8) }

func tenths(n, std int) int {
	if n <= 0 {
		return std
	}
	return min(n, 50)
}

func secText(n int) string { return fmt.Sprintf("%d,%d Sekunden", n/10, n%10) }

func (c *config) runStep() int { return clamp(c.RunStep, 0, len(runSteps)-1) }

func runStart(c *config, name string) {
	runNow.Lock()
	defer runNow.Unlock()
	runNow.from = time.Now().Add(-runRest) // die Maus hat ja schon geruht
	runNow.total = float64(runewidth.StringWidth(name))
	runNow.hold, runNow.every = float64(c.runHold())/10, float64(c.runTime())/10
	runNow.step, runNow.smooth = runSteps[c.runStep()].cells, runSteps[c.runStep()].smooth
}

// RunOffset: so viele Zeichen ist der Lauftext gerade nach links gerückt.
func RunOffset() float64 { return runOffset(time.Now()) }

func runOffset(now time.Time) float64 {
	runNow.Lock()
	defer runNow.Unlock()
	r := &runNow
	if r.total == 0 {
		return 0
	}
	steps := r.total / r.step
	if !r.smooth {
		steps = math.Ceil(steps)
	}
	round := r.hold + steps*r.every
	t := math.Mod(now.Sub(r.from).Seconds(), round) - r.hold
	if t <= 0 {
		return 0
	}
	n := t / r.every
	if !r.smooth {
		n = math.Floor(n + 1e-9)
	}
	return n * r.step
}

// updateRun stellt fest, welcher Name laufen soll. changed = neu zeichnen.
func (a *app) updateRun() (changed bool) {
	var want runner
	p, e := a.entryAt(a.mouseX, a.mouseY)
	if e != nil && !p.thumbs && !a.cfg.SquashNames && !a.kbMode && !a.hidden && a.drag.kind == 0 {
		i := a.paneAt(a.mouseX)
		name := shownName(p, *e)
		if runewidth.StringWidth(name) > a.nameRoom(i, a.mouseX) {
			k := 0
			for k = range p.entries {
				if &p.entries[k] == e {
					break
				}
			}
			want = runner{p, k, name}
		}
	}
	if want == a.run {
		return false
	}
	if want.p != nil {
		if time.Since(a.mouseAt) < runRest {
			want = runner{}
		} else {
			runStart(&a.cfg, want.name)
		}
	}
	changed = want != a.run
	a.run = want
	return changed
}

// nameRoom: so viele Zeichen fasst die Namensspalte in Fenster i, an der Stelle mx.
func (a *app) nameRoom(i, mx int) int {
	for _, c := range a.columns(i) {
		if c.id == 0 {
			return c.v
		}
	}
	x0, pw := a.panelX(i)
	n := a.p[i].cols(pw)
	cw := (pw - 1) / n
	if c := (mx - x0 - 1) / cw; c >= n-1 {
		return pw - 2 - (n-1)*cw
	}
	return cw - 1
}

var gripOn atomic.Bool

// Grip: Unter der Maus ist eine verschiebbare Linie (die Grafik zeigt dann ↔).
func Grip() bool { return gripOn.Load() && !menuOpen.Load() }

const runSample = "Das ist ein sehr langer Dateiname zum Ausprobieren, damit man das Tempo sieht (2026-12-26).jpeg"

// runSettings: Medusa > Lauftext und Spalten.
func (a *app) runSettings() {
	c := a.cfg
	custom := func() bool {
		return c.Split != 0 || c.ColW != [2][5]int{} || c.ColOrder != [2][5]int{} || c.ColHide != [2][5]bool{}
	}
	own := custom()
	old := c
	a.run = runner{}
	runStart(&c, runSample)
	a.formDraw = func(x, y, w int) {
		if c.SquashNames {
			a.cell(x, y, w, squeeze(w, len(runSample)), runSample, -1, colMark, colBlack)
			return
		}
		a.s.SetSpan(x, y, w, w, runSample, tcl.StyleDefault.Foreground(colMark).Background(colBlack), true)
	}
	defer func() { a.formDraw = nil }()
	fs := []field{
		{"Zu lange Namen", func() string { return map[bool]string{false: "Lauftext", true: "stauchen"}[c.SquashNames] },
			func(int) { c.SquashNames = !c.SquashNames; runStart(&c, runSample) },
			"Lauftext = Ruht die Maus auf der Zeile, läuft der Name durch. stauchen = Zu lange Namen werden schmaler geschrieben, bis sie in die Spalte passen, die anderen bleiben normal."},
		{"Tempo: ein Schritt alle", func() string { return secText(c.runTime()) },
			func(d int) { c.RunTime = clamp(c.runTime()+d, 1, 50); runStart(&c, runSample) },
			"In Schritten von 0,1 Sekunden. Kleiner = schneller. Noch schneller geht es mit einer größeren Schrittweite."},
		{"Schrittweite", func() string { return runSteps[c.runStep()].text },
			func(d int) { c.RunStep = clamp(c.runStep()+d, 0, len(runSteps)-1); runStart(&c, runSample) },
			"fließend = Der Text gleitet, ein Zeichen je Schritt. Sonst springt er immer um so viele Zeichen weiter, wie bei alten Laufschriften."},
		{"Halt am Anfang", func() string { return secText(c.runHold()) },
			func(d int) { c.RunHold = clamp(c.runHold()+d, 1, 50); runStart(&c, runSample) },
			"So lange steht der Name, bevor er losläuft. Vorgabe: 0,8 Sekunden."},
		{"Spalten und Fenster", func() string {
			if custom() {
				return "so wie eingestellt"
			}
			return "normal"
		}, func(int) {
			if custom() {
				c.Split, c.ColW, c.ColOrder, c.ColHide = 0, [2][5]int{}, [2][5]int{}, [2][5]bool{}
			} else if own {
				c.Split, c.ColW, c.ColOrder, c.ColHide = old.Split, old.ColW, old.ColOrder, old.ColHide
			}
		}, "normal = Breiten, Reihenfolge und Auswahl wie am Anfang. Einstellen geht mit der Maus: Trennlinie ziehen ändert die Breite, einen Spaltenkopf auf einen anderen ziehen tauscht die beiden."},
	}
	for id := 1; id < 5; id++ {
		where := []string{"in beiden Fenstern", "nur links", "nur rechts", "aus"}
		at := func() int {
			return map[[2]bool]int{{false, true}: 1, {true, false}: 2, {true, true}: 3}[[2]bool{c.ColHide[0][id], c.ColHide[1][id]}]
		}
		fs = append(fs, field{"  Spalte " + colDefs[id].title, func() string { return where[at()] }, func(d int) {
			n := (at() + d + 4) % 4
			c.ColHide[0][id], c.ColHide[1][id] = n >= 2, n%2 == 1
		}, "Wo diese Spalte zu sehen ist. Geht auch mit Rechtsklick auf die Spaltenköpfe. Der Name bleibt immer da."})
	}
	info := []string{"So sieht ein langer Name aus:", "", ""}
	if a.form("Lauftext und Spalten", info, fs, "OK") {
		a.cfg.SquashNames, a.cfg.RunTime, a.cfg.RunHold, a.cfg.RunStep = c.SquashNames, c.RunTime, c.RunHold, c.RunStep
		a.cfg.Split, a.cfg.ColW, a.cfg.ColOrder, a.cfg.ColHide = c.Split, c.ColW, c.ColOrder, c.ColHide
		a.cfg.save()
	}
}
