package app

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattn/go-runewidth"
)

// Statuszeile „Lädt noch“: Was fehlt in der Anzeige noch, weil eine Platte erst anläuft,
// eingelesen oder durchsucht wird? Ohne sie sähe es aus, als gäbe es das nicht.

const loadDone = "Alles geladen"

var loadText atomic.Pointer[string]

var lxScanAt atomic.Int64 // seitdem werden Platten nach Linux-Partitionen abgesucht, 0 = gerade nicht

// loadingNow zählt auf, was noch fehlt. Fragt kein Laufwerk.
func (a *app) loadingNow(now time.Time) (l []string) {
	name := func(root string) string { return strings.TrimRight(root, `\/`) }
	slow := map[string]bool{}
	driveSeen.mu.Lock()
	for id, q := range driveSeen.asks {
		if root, _, _ := strings.Cut(id, "|"); q.late || now.Sub(q.at) > driveWait {
			slow[name(root)] = true
		}
	}
	driveSeen.mu.Unlock()
	a.diskMu.Lock()
	for key, q := range a.diskLooks {
		if !lxIs(key) && now.Sub(q.at) > driveWait {
			slow[name(key)] = true
		}
	}
	a.diskMu.Unlock()
	for d := range slow {
		l = append(l, "Laufwerk "+d+" (antwortet noch nicht)")
	}
	slices.Sort(l)

	reading := false
	lx.mu.Lock()
	for _, p := range lx.parts {
		if p.read != nil {
			reading = true
			l = append(l, fmt.Sprintf("Linux „%s“ (%s gelesen)", p.name, human(p.read.Load())))
		}
	}
	lx.mu.Unlock()
	if at := lxScanAt.Load(); !reading && at != 0 && now.UnixNano()-at > int64(2*time.Second) {
		l = append(l, "Suche nach Linux-Partitionen")
	}

	n := len(l)
	idxMu.Lock()
	for key, r := range idxRuns {
		if idxDrives[key] != nil { // es gibt schon einen Stand, er wird nur aufgefrischt
			continue
		}
		r.mu.Lock()
		l = append(l, fmt.Sprintf("★ %s (%s Ordner durchsucht)", name(r.d.root), thousands(int64(r.dirs))))
		r.mu.Unlock()
	}
	idxMu.Unlock()
	slices.Sort(l[n:])
	return l
}

// watchLoading hält die Statuszeile aktuell.
func (a *app) watchLoading() {
	var since, done time.Time
	for !a.quit {
		time.Sleep(time.Second)
		now := time.Now()
		s := strings.Join(a.loadingNow(now), " · ")
		switch {
		case s != "":
			if done = (time.Time{}); since.IsZero() {
				since = now
			}
		case !since.IsZero() && now.Sub(since) > 3*time.Second:
			since, done = time.Time{}, now
		default:
			since = time.Time{}
		}
		if s == "" && !done.IsZero() && now.Sub(done) < 4*time.Second {
			s = loadDone
		}
		if old := loadText.Load(); (old == nil && s != "") || old != nil && *old != s {
			loadText.Store(&s)
			previewDirty.Store(true)
			a.wakeUp()
		}
	}
}

// drawLoading zeigt sie an, bei laufenden Kopien über der Warteschlange.
func (a *app) drawLoading() {
	t := loadText.Load()
	if t == nil || *t == "" {
		return
	}
	s := " Lädt noch: " + *t + " "
	if *t == loadDone {
		s = " " + loadDone + " ✓ "
	}
	a.status(s)
}

// status schreibt die Zeile rechts neben die Eingabe, sonst in den unteren Rahmen.
func (a *app) status(s string) {
	x, y, w := a.statusAt(s)
	if at := int(stripY.Load()); at > 0 { // dort steht die Warteschlange
		y = min(y, at-1)
	}
	a.solid(x, y, runewidth.Truncate(s, w, "~ "), colBlack, colMark)
	a.tip(x, y, w, "Das fehlt in der Anzeige noch. Medusa liest es nebenher ein und zeigt es dann von selbst, du kannst solange weiterarbeiten. Eine schlafende Platte braucht 10 bis 15 Sekunden, eine große ★-Suche einige Minuten.")
}

func (a *app) statusAt(s string) (x, y, w int) {
	w, y = runewidth.StringWidth(s), a.h-2
	room := a.w - 4
	if a.p[a.act] != nil {
		if r := a.w - a.promptW() - len(a.cmd.r) - 3; r >= min(w, 60) {
			room = r
		} else {
			y--
		}
	}
	w = min(w, room)
	return a.w - w - 1, y, w
}
