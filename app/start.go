package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/mattn/go-runewidth"
)

// Der Start wartet auf kein Laufwerk: Schläft eine Platte, läuft sie nebenher an, und
// Medusa zeigt so lange schon alles andere.

const startWait = 2 * time.Second // so lange dürfen die beiden Ordner vom letzten Mal brauchen

var errSlowDir = errors.New("Das Laufwerk antwortet noch nicht.")

// lateDir: Ein Ordner vom letzten Mal, der beim Start zu lange brauchte.
type lateDir struct {
	i       int
	p       *panel
	instead string // was das Fenster solange zeigt
	err     error
	want    string // der Ordner, der noch fehlt
}

// startOpen: So viele Ordner werden nach dem Start noch geöffnet. Bis dahin durchsucht
// Medusa keine Laufwerke, sonst bremst eins das andere.
var startOpen atomic.Int32

// waiting: Zeigt Fenster i nur etwas anderes, bis der gewünschte Ordner da ist?
func (a *app) waiting(i int) bool {
	l := a.lateWait[i]
	return l.want != "" && a.p[i].path == l.instead
}

// lastDir: der Ordner, den Medusa sich fürs nächste Mal merkt.
func (a *app) lastDir(i int) string {
	if a.waiting(i) {
		return a.lateWait[i].want
	}
	return a.p[i].path
}

func (a *app) drawLate() {
	for i := range a.p {
		if a.waiting(i) {
			x, w := a.panelX(i)
			a.solid(x+1, a.h-6, fit(" Öffnet noch: "+tail(a.lateWait[i].want, max(w-18, 8)), w-2), colBlack, colMark)
		}
	}
}

// slowDrive schreibt mit, welches Laufwerk lange braucht.
func slowDrive(what, root string, since time.Time) {
	if d := time.Since(since); d > time.Second {
		CrashStep(fmt.Sprintf("%s %s: Antwort nach %.1f s", what, root, d.Seconds()))
	}
}

// startNote zeigt nach kurzer Zeit, woran der Start gerade hängt. stop nimmt es weg.
func (a *app) startNote(text string) (stop func()) {
	done, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		t0 := time.Now()
		for wait := 300 * time.Millisecond; ; wait = 500 * time.Millisecond {
			select {
			case <-done:
				return
			case <-time.After(wait):
			}
			s := fmt.Sprintf(" %s (%s) ", text, humanDur(time.Since(t0)))
			w := min(runewidth.StringWidth(s), a.w-2) // eigene Rechnung: Der Rest ändert sich gerade
			a.solid(a.w-w-1, a.h-2, runewidth.Truncate(s, w, "~"), colBlack, colMark)
			a.s.Show()
		}
	}()
	return func() { close(done); <-gone }
}

// startDirs öffnet die beiden Ordner vom letzten Mal, beide zugleich. Was zu lange
// dauert, erscheint später von selbst.
func (a *app) startDirs(paths [2]string, wd string) {
	type got struct {
		p   *panel
		err error
	}
	var res [2]chan got
	for i, path := range paths {
		q := *a.p[i]
		c := make(chan got, 1)
		res[i] = c
		if path == "" || path == computerPath {
			c <- got{nil, errSlowDir}
			continue
		}
		go func() {
			t0 := time.Now()
			err := errSlowDir
			if a.netStart(path) {
				err = q.load(path, "")
			}
			slowDrive("Ordner", path, t0)
			c <- got{&q, err}
		}()
	}
	a.lateDirs = make(chan lateDir, 2)
	end := time.Now().Add(startWait)
	for i, path := range paths {
		if path == computerPath { // braucht die Laufwerke, kommt danach
			a.p[i].path = computerPath
			continue
		}
		var g got
		ok := false
		select {
		case g = <-res[i]:
			ok = true
		case <-time.After(max(time.Until(end), 0)):
		}
		if ok && g.err == nil {
			*a.p[i] = *g.p
			continue
		}
		a.startElse(i, wd)
		if ok {
			continue
		}
		instead := a.p[i].path
		a.lateWait[i] = lateDir{i: i, instead: instead, want: path}
		startOpen.Add(1)
		go func() {
			g := <-res[i]
			startOpen.Add(-1)
			a.lateDirs <- lateDir{i: i, p: g.p, instead: instead, err: g.err}
			a.wakeUp()
		}()
	}
}

// startElse: ein Ordner, der sicher gleich da ist: der eigene auf dem Systemlaufwerk.
func (a *app) startElse(i int, wd string) {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{home, wd, filepath.VolumeName(wd) + string(filepath.Separator)} {
		q := *a.p[i]
		c := make(chan error, 1)
		go func() { c <- q.load(cmp.Or(dir, "?"), "") }()
		select {
		case err := <-c:
			if err == nil {
				*a.p[i] = q
				return
			}
		case <-time.After(startWait):
		}
	}
	a.p[i].path = computerPath
}

// popLateDir setzt einen Ordner ein, der beim Start noch nicht da war. Wer inzwischen
// woanders hingegangen ist, bleibt dort.
func (a *app) popLateDir() bool {
	select {
	case l := <-a.lateDirs:
		p := a.p[l.i]
		a.lateWait[l.i] = lateDir{}
		if l.err != nil || p.path != l.instead {
			return true // der Hinweis verschwindet
		}
		if p.tree {
			p.loadTree(l.p.path)
			return true
		}
		l.p.brief, l.p.info, l.p.thumbs, l.p.sort, l.p.desc = p.brief, p.info, p.thumbs, p.sort, p.desc
		l.p.order()
		*p = *l.p
		return true
	default:
		return false
	}
}

// startDisks fragt alle Platten zugleich nach ihren Werten und wartet höchstens most.
func (a *app) startDisks(drives []driveInfo, most time.Duration) {
	c := make(chan bool, len(drives))
	n := 0
	for _, d := range drives {
		if isDevicePath(d.root) || d.kind == "Netz" || d.kind == "CD/DVD" || d.label == driveSlow {
			continue
		}
		n++
		go func() {
			a.driveDisk(d.root)
			c <- true
		}()
	}
	for end := time.After(most); n > 0; n-- {
		select {
		case <-c:
		case <-end:
			return
		}
	}
}
