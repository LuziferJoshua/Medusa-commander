package app

import (
	"fmt"
	"sync"
	"time"
)

// meter misst, was ein Laufwerk wirklich leistet: gezählt wird nur die Zeit,
// in der mindestens ein Zugriff läuft. Wartezeiten auf die andere Platte
// verfälschen den Wert deshalb nicht.
type meter struct {
	mu        sync.Mutex
	active    int
	busySince time.Time
	busy      time.Duration
	bytes     int64
	ops       int64
}

type reading struct {
	busy  time.Duration
	bytes int64
	ops   int64
	at    time.Time
}

func (m *meter) begin() {
	m.mu.Lock()
	if m.active == 0 {
		m.busySince = time.Now()
	}
	m.active++
	m.mu.Unlock()
}

func (m *meter) end(n int) {
	m.mu.Lock()
	m.active--
	if m.active == 0 {
		m.busy += time.Since(m.busySince)
	}
	m.bytes += int64(n)
	m.ops++
	m.mu.Unlock()
}

func (m *meter) read() reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	b := m.busy
	if m.active > 0 {
		b += now.Sub(m.busySince)
	}
	return reading{b, m.bytes, m.ops, now}
}

func (m *meter) idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active == 0
}

func (a reading) sub(b reading) reading {
	return reading{a.busy - b.busy, a.bytes - b.bytes, a.ops - b.ops, a.at}
}

// rate: Bytes pro Sekunde Laufwerkszeit.
func (d reading) rate() float64 {
	if d.busy < time.Millisecond {
		return 0
	}
	return float64(d.bytes) / d.busy.Seconds()
}

// window hält Messpunkte der letzten Sekunden.
type window struct {
	span time.Duration
	pts  []reading
}

func (w *window) add(r reading) {
	w.pts = append(w.pts, r)
	for len(w.pts) > 2 && r.at.Sub(w.pts[1].at) >= w.span {
		w.pts = w.pts[1:]
	}
}
func (w *window) reset() { w.pts = nil }
func (w *window) delta() reading {
	if len(w.pts) < 2 {
		return reading{}
	}
	return w.pts[len(w.pts)-1].sub(w.pts[0])
}

// collapsed erkennt den Einbruch. Viele kleine Dateien ergeben auch auf einer
// gesunden Platte wenig MB/s; deshalb muss zusätzlich der einzelne Zugriff
// ungewöhnlich lange dauern.
func collapsed(d reading, minBusy time.Duration, thresholdMB int) bool {
	if thresholdMB <= 0 || d.busy < minBusy {
		return false
	}
	if d.rate() >= float64(thresholdMB)*(1<<20) {
		return false
	}
	return d.busy/time.Duration(max(d.ops, 1)) > 250*time.Millisecond
}

// gate begrenzt die gleichzeitig arbeitenden Kopierer. Das Limit ist jederzeit
// änderbar und wirkt auch mitten in einer Datei (nach dem laufenden Block).
type gate struct {
	mu     sync.Mutex
	c      *sync.Cond
	held   int
	limit  int
	mid    int // geparkte, angefangene Dateien: haben Vorrang vor neuen
	closed bool
}

func newGate(limit int) *gate {
	g := &gate{limit: limit}
	g.c = sync.NewCond(&g.mu)
	return g
}

// kick gibt einen Platz mehr frei, wenn angefangene Dateien keinen bekommen.
func (g *gate) kick() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := fmt.Sprintf("%d Plätze, %d belegt, %d angefangene warten", g.limit, g.held, g.mid)
	if g.held >= g.limit {
		g.limit = g.held + 1
	}
	g.c.Broadcast()
	return s
}

func (g *gate) setLimit(n int) {
	g.mu.Lock()
	g.limit = n
	g.mu.Unlock()
	g.c.Broadcast()
}
func (g *gate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.c.Broadcast()
}
func (g *gate) acquire() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for !g.closed && (g.held >= g.limit || g.mid > 0) {
		g.c.Wait()
	}
	if g.closed {
		return false
	}
	g.held++
	return true
}
func (g *gate) release() {
	g.mu.Lock()
	g.held--
	g.mu.Unlock()
	g.c.Broadcast()
}

// checkpoint wird zwischen zwei Blöcken aufgerufen; false = abgebrochen.
// Der Platz bleibt aus Sicht des Aufrufers immer belegt (release folgt später).
func (g *gate) checkpoint(parked func(bool)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held > g.limit && !g.closed {
		g.held--
		g.mid++
		parked(true)
		g.c.Broadcast()
		for !g.closed && g.held >= g.limit {
			g.c.Wait()
		}
		g.mid--
		g.held++
		parked(false)
		g.c.Broadcast()
	}
	return !g.closed
}
