package app

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"medusa2/tcl"
)

// Ton in der Voransicht. Audiodateien spielen von vorn, solange der Zeiger darauf
// ruht. Videos laufen mit Ton, auf Windows über einen zweiten Leser, der nur die
// Tonspur holt und sich nach dem Takt des Bilds richtet. Beides hat im Menü einen
// eigenen Schalter, der Ton der Videos dazu einen Knopf in der Voransicht.

var soundExt = map[string]bool{
	".mp3": true, ".flac": true, ".m4a": true, ".m4b": true, ".ogg": true, ".oga": true, ".opus": true, ".wav": true,
	".aac": true, ".wma": true, ".aif": true, ".aiff": true, ".amr": true, ".awb": true, ".mka": true, ".ac3": true,
	".mp2": true, ".ape": true, ".3ga": true,
}

func isAudio(path string) bool { return soundExt[strings.ToLower(filepath.Ext(path))] }

// soundOff: Videos ohne Ton (Schalter im Menü und Knopf in der Voransicht).
var soundOff atomic.Bool

// videoClock: der Takt des laufenden Videos, nach dem sich der Ton richtet.
type videoClock struct {
	mu   sync.Mutex
	at   time.Time     // zu dieser Uhrzeit ...
	pos  time.Duration // ... war das Bild an dieser Stelle
	gen  int           // zählt jeden Sprung
	ok   bool
	none bool // keine Tonspur oder kein Decoder dafür
}

func (c *videoClock) set(at time.Time, pos time.Duration) {
	c.mu.Lock()
	c.at, c.pos, c.ok = at, pos, true
	c.gen++
	c.mu.Unlock()
}

// stop: Bild springt gerade, der Ton wartet.
func (c *videoClock) stop() {
	c.mu.Lock()
	c.ok = false
	c.mu.Unlock()
}

func (c *videoClock) now() (pos time.Duration, gen int, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pos + time.Since(c.at), c.gen, c.ok
}

func (c *videoClock) silent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.none
}

func (c *videoClock) setNone() {
	c.mu.Lock()
	c.none = true
	c.mu.Unlock()
	wake()
}

// runAudio spielt eine Audiodatei für die Voransicht, einmal von vorn bis hinten.
func (p *player) runAudio() error {
	last := time.Time{}
	err := playAudio(p.path, p.stop, func(pos, dur time.Duration) {
		p.mu.Lock()
		p.pos, p.dur, p.live = pos, dur, true
		p.mu.Unlock()
		if time.Since(last) > 250*time.Millisecond { // nur die Anzeige der Voransicht, nicht den ganzen Schirm
			last = time.Now()
			if a := instance; a != nil && a.s != nil {
				a.s.PostEvent(tcl.NewEventInterrupt(nil))
			}
		}
	})
	p.mu.Lock()
	p.ended = err == nil
	p.mu.Unlock()
	wake()
	return err
}

// drawAudio: Kasten mit Name und Laufbalken statt eines Bilds.
func (a *app) drawAudio(side int, path string) {
	p := videoPlay(path)
	p.mu.Lock()
	pos, dur, live, ended, err := p.pos, p.dur, p.live, p.ended, p.err
	p.mu.Unlock()
	if err != nil {
		a.previewNote(side, err.Error())
		return
	}
	clearPreview()
	x0, pw := a.panelX(side)
	w := min(max(pw-2, 30), 60, a.w-2)
	x, y := clamp(x0, 0, max(a.w-w, 0)), clamp(bodyY+a.rows()/2-2, 1, max(a.h-6, 1))
	a.boxAt("", x, y, w, 5, colBlack)
	a.prevBox = [4]int{x, y, w, 5}
	a.solid(x+2, y+1, fit("♪ "+filepath.Base(path), w-4), colTitle, colBlack)
	if ended {
		pos = dur
	}
	t := fmtDur(pos)
	if dur > 0 {
		t += " / " + fmtDur(dur)
	}
	if !live {
		t = "wird geladen ..."
	} else if ended {
		t += "  Ende"
	}
	line := "  " + t
	if n := w - 4 - len(t) - 2; n > 5 && dur > 0 {
		k := clamp(int(float64(n)*pos.Seconds()/dur.Seconds()), 0, n)
		line = strings.Repeat("█", k) + strings.Repeat("░", n-k) + "  " + t
	}
	a.solid(x+2, y+3, fit(line, w-4), colText, colBlack)
}

func (a *app) toggleSound() {
	a.cfg.NoVideoSound = !a.cfg.NoVideoSound
	soundOff.Store(a.cfg.NoVideoSound)
	a.cfg.save()
}

// inPrevBox: Liegt die Maus auf der gezeigten Voransicht?
func (a *app) inPrevBox(x, y int) bool {
	b := a.prevBox
	return a.shown != "" && x >= b[0] && x < b[0]+b[2] && y >= b[1] && y < b[1]+b[3]
}

// toBox: Abstand der Maus zur Voransicht in Zellen (Zeilen zählen doppelt, sie sind
// doppelt so hoch).
func (a *app) toBox() int {
	b := a.prevBox
	dx := max(b[0]-a.mouseX, a.mouseX-(b[0]+b[2]-1), 0)
	dy := max(b[1]-a.mouseY, a.mouseY-(b[1]+b[3]-1), 0)
	return dx + 2*dy
}

const leaveMax = 1400 * time.Millisecond

// stays: Videos haben einen Knopf in der Voransicht, und in Dokumente kann man hineinzoomen.
func stays(path string) bool { return isVideoPath(path) || isDoc(path) }

// keepPreview: Damit man sie erreicht, bleibt eine solche Voransicht stehen, solange die
// Maus darauf liegt oder gerade darauf zufährt.
func (a *app) keepPreview() bool {
	if a.shown == "" || !stays(a.shown) || a.kbMode {
		return false
	}
	if a.inPrevBox(a.mouseX, a.mouseY) {
		a.leaveAt = time.Time{}
		return true
	}
	if a.leaveAt.IsZero() {
		a.leaveAt = time.Now()
	}
	d := a.toBox()
	at := [2]int{a.mouseX, a.mouseY}
	side, down := at[0]-a.rested[0], at[1]-a.rested[1] // seit der Ruhestelle auf der Datei
	near := at == a.leftFrom && a.leaving || d < a.boxDist && max(side, -side) >= max(down, -down)
	a.leaving, a.boxDist, a.leftFrom = near, d, at
	return near && time.Since(a.leaveAt) < leaveMax
}
