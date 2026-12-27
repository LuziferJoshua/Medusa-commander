package app

import (
	"fmt"
	"strings"
	"time"
)

const avgSpan = 30 * time.Second

// avgWin: Durchschnittsgröße der Dateien, die in den letzten 30 Sekunden fertig
// wurden. Gezählt werden nur ganze Dateien, nicht die laufende.
type avgWin struct {
	pts  []avgPoint
	span time.Duration // 0 = 30 s
}

type avgPoint struct {
	t     time.Time
	files int
	bytes int64
}

// add nimmt den Stand auf: insgesamt fertige Dateien und deren Bytes.
func (w *avgWin) add(now time.Time, files int, bytes int64) {
	w.pts = append(w.pts, avgPoint{now, files, bytes})
	span := w.span
	if span == 0 {
		span = avgSpan
	}
	for len(w.pts) > 1 && now.Sub(w.pts[1].t) >= span {
		w.pts = w.pts[1:]
	}
}

// perMin: fertige Dateien je Minute, gemessen über die letzte Minute. Pausen und
// Neustarts zählen mit – es ist das, was wirklich ankommt.
func (w *avgWin) perMin() (n float64, ok bool) {
	if len(w.pts) < 2 {
		return 0, false
	}
	a, b := w.pts[0], w.pts[len(w.pts)-1]
	dt := b.t.Sub(a.t)
	if dt < 5*time.Second || b.files < a.files {
		return 0, false
	}
	return float64(b.files-a.files) / dt.Minutes(), true
}

// rateText: „42 Dateien je Minute (0,7 je Sekunde), im Schnitt 1,4 s je Datei“
func (w *avgWin) rateText() string {
	n, ok := w.perMin()
	switch {
	case !ok:
		return "wird gemessen ..."
	case n == 0:
		return "0 Dateien je Minute"
	}
	s := fmt.Sprintf("%.0f Dateien je Minute (%s je Sekunde)", n, comma1(n/60))
	if n < 1.5 {
		s = comma1(n) + " Dateien je Minute"
	}
	if n < 120 {
		s += ", im Schnitt " + comma1(60/n) + " s je Datei"
	}
	return s
}

func comma1(f float64) string { return strings.Replace(fmt.Sprintf("%.1f", f), ".", ",", 1) }

func (w *avgWin) get() (avg int64, n int) {
	if len(w.pts) < 2 {
		return 0, 0
	}
	a, b := w.pts[0], w.pts[len(w.pts)-1]
	if n = b.files - a.files; n <= 0 || b.bytes < a.bytes {
		return 0, 0
	}
	return (b.bytes - a.bytes) / int64(n), n
}

// text beschreibt den Durchschnitt; live = Bytes der laufenden Datei, falls in den
// letzten 30 s keine fertig wurde.
func (w *avgWin) text(live int64) string {
	avg, n := w.get()
	switch n {
	case 0:
		if live > 0 {
			return "über " + human(live) + "  (letzte 30 s: nur eine große Datei, läuft noch)"
		}
		return "Ø –  (letzte 30 s: noch keine Datei fertig)"
	case 1:
		return "Ø " + human(avg) + "  (letzte 30 s: 1 Datei)"
	}
	return fmt.Sprintf("Ø %s je Datei  (letzte 30 s: %d Dateien)", human(avg), n)
}

// pace misst das wirkliche Tempo eines Auftrags der letzten 10 s: geschriebene
// Bytes je vergangener Zeit. Pausen und Erholungspausen zählen nicht mit.
type pace struct {
	win    window
	last   time.Time
	active time.Duration
}

func (p *pace) add(j *job, now time.Time) {
	j.mu.Lock()
	still := j.paused || j.resting
	j.mu.Unlock()
	if p.last.IsZero() {
		p.win.span = 10 * time.Second
	} else if now.Sub(p.last) < 200*time.Millisecond {
		return
	} else if !still {
		p.active += now.Sub(p.last)
	}
	p.last = now
	p.win.add(reading{bytes: j.wr.read().bytes, at: now, busy: p.active})
}

func (p *pace) rate() float64 { return p.win.delta().rate() }

// biggestLive: so viel ist von der größten laufenden Datei schon kopiert.
func (j *job) biggestLive() (n int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, s := range j.slots {
		if s != nil {
			n = max(n, s.done.Load())
		}
	}
	return n
}
