package app

import (
	"fmt"
	"path/filepath"
	"time"
)

// stillFor: ab so langem Stillstand nennt Medusa den Grund.
const stillFor = 6 * time.Second

// lastMove merkt sich, wann zuletzt etwas voranging.
type lastMove struct {
	sum    int64
	at     time.Time
	logged bool
}

// moveTick gehört in den Takt der Warteschlange.
func (j *job) moveTick(now time.Time) {
	r, w := j.rd.read(), j.wr.read()
	sum := r.bytes + r.ops + w.bytes + w.ops + j.filesOK.Load() + j.dirAt.Load()
	j.mu.Lock()
	m := &j.move
	if m.at.IsZero() || sum != m.sum || j.paused || j.resting {
		*m = lastMove{sum: sum, at: now}
	}
	report := now.Sub(m.at) > time.Minute && !m.logged
	m.logged = m.logged || report
	j.mu.Unlock()
	if report {
		j.event("Kein Fortschritt seit einer Minute: %s", j.why(now))
	}
}

// why: warum gerade nichts oder wenig kopiert wird, "" = alles läuft.
func (j *job) why(now time.Time) string {
	reading, writing := !j.rd.idle(), !j.wr.idle()
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case j.cancelled.Load():
		return "bricht ab"
	case j.paused:
		return "angehalten, weiter mit Strg+W, Enter, P"
	case j.resting && j.restEnd.IsZero():
		return "Platte eingebrochen, wartet auf den letzten Block"
	case j.resting:
		return fmt.Sprintf("Platte erholt sich, weiter in %d s", max(int(j.restEnd.Sub(now).Seconds())+1, 1))
	}
	switch n := len(j.plan.dirs); j.dirStep.Load() {
	case 1:
		return fmt.Sprintf("legt Ordner an, %d von %d", j.dirAt.Load(), n)
	case 2:
		return fmt.Sprintf("gleich fertig, setzt noch das Datum der Ordner, %d von %d", j.dirAt.Load(), n)
	}
	if j.move.at.IsZero() || now.Sub(j.move.at) < stillFor {
		return ""
	}
	name, since, parked := "", humanDur(now.Sub(j.move.at)), true
	for _, s := range j.slots {
		if s == nil {
			continue
		}
		if s.phase.Load().(string) == "prüfe" {
			return "prüft " + tail(filepath.Base(s.name), 30)
		}
		parked = parked && s.parked.Load()
		if name == "" || !s.parked.Load() {
			name = tail(filepath.Base(s.name), 30)
		}
	}
	switch {
	case writing:
		return "wartet seit " + since + " auf das Ziel: " + name
	case reading:
		return "wartet seit " + since + " auf die Quelle: " + name
	}
	if name != "" && parked {
		return "wartet seit " + since + ", bis eine andere Datei fertig ist: " + name
	}
	return "steht seit " + since + ": " + name
}

// still: „ (seit 2 min)“ für die Zeile mit dem Tempo, solange nichts vorangeht.
func (j *job) still(now time.Time) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.move.at.IsZero() || now.Sub(j.move.at) < stillFor {
		return ""
	}
	return " (seit " + humanDur(now.Sub(j.move.at)) + ")"
}
