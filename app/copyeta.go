package app

import (
	"fmt"
	"sync"
	"time"
)

// Dauer einer Kopie von Laufwerk zu Laufwerk. Nach dem Einlesen steht fest, wie viel
// wirklich fehlt. Vor dem Start schätzt Medusa nach der letzten Kopie zwischen
// denselben beiden Laufwerken, während der Kopie nach dem wirklichen Verlauf.

// copyCost: So lange dauerten zuletzt ein Byte und eine Datei, in Sekunden.
type copyCost struct{ Byte, File float64 }

const copyCostMin = 30.0 // kürzere Kopien landen oft nur im Zwischenspeicher von Windows

type jobEta struct {
	mu   sync.Mutex
	est  etaEst
	last time.Time
}

// etaTick nimmt den Stand der Kopie auf, zweimal je Sekunde.
func (j *job) etaTick(now time.Time) {
	j.mu.Lock()
	paused, bad := j.paused, len(j.errs)
	j.mu.Unlock()
	done, files := j.done.Load(), int(j.filesOK.Load())
	e := &j.eta
	e.mu.Lock()
	defer e.mu.Unlock()
	last := e.last
	e.last = now
	switch {
	case e.est.start.IsZero() && done == 0 && files == 0: // es werden noch Ordner angelegt
	case paused && !e.est.start.IsZero():
		e.est.pause(now.Sub(last))
	case !paused:
		e.est.add(now, done, files, max(j.plan.bytes-done, 0), max(len(j.plan.files)-files-bad, 0))
	}
}

// etaText: „noch ~12 min“, "" = noch nicht bekannt.
func (j *job) etaText() string {
	j.eta.mu.Lock()
	defer j.eta.mu.Unlock()
	return j.eta.est.text()
}

// cost: was Byte und Datei in dieser Kopie gekostet haben. ok = lang genug dafür.
func (j *job) cost() (c copyCost, ok bool) {
	j.eta.mu.Lock()
	defer j.eta.mu.Unlock()
	e := &j.eta.est
	if len(e.pts) < 2 || j.cancelled.Load() || j.fatal != nil {
		return c, false
	}
	first, last := e.pts[0], e.pts[len(e.pts)-1]
	took := last.t - first.t
	perByte, perFile := e.costs()
	sum := perByte*(last.bytes-first.bytes) + perFile*(last.files-first.files)
	if took < copyCostMin || sum <= 0 {
		return c, false
	}
	return copyCost{perByte * took / sum, perFile * took / sum}, true
}

func copyCostKey(from, to diskInfo) string {
	if from.key == "" || to.key == "" {
		return ""
	}
	return from.key + " > " + to.key
}

// copyGuess: die Zeile zur voraussichtlichen Dauer im Startfenster.
func (c *config) copyGuess(from, to diskInfo, files int, bytes int64) string {
	if files == 0 {
		return "Dauer: nichts zu kopieren, am Ziel ist schon alles da"
	}
	if k, ok := c.CopyCost[copyCostKey(from, to)]; ok {
		return "Dauer: etwa " + roughDur(k.Byte*float64(bytes)+k.File*float64(files)) + " (Tempo wie beim letzten Mal)"
	}
	pr := c.Profiles[to.key]
	rate := pr.SustainRate
	if rate <= 0 {
		rate = pr.SingleRate
	}
	if rate > 0 {
		return "Dauer: mindestens " + roughDur(float64(bytes)/rate) + " (grob, nach dem Autotest vom Ziel)"
	}
	return "Dauer: steht unten rechts, kurz nachdem die Kopie läuft"
}

// roughDur: gerundet, eine Schätzung soll nicht genauer aussehen, als sie ist.
func roughDur(sec float64) string {
	switch m := int(sec/60 + 0.5); {
	case sec < 60:
		return "1 min"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	default:
		m = (m + 2) / 5 * 5
		return fmt.Sprintf("%d:%02d h", m/60, m%60)
	}
}

// need: so viel wird bei dieser Auswahl wirklich kopiert.
func (p *plan) need(po policy) (files int, bytes int64) {
	for _, f := range p.files {
		if !f.conflict || po == policyOverwrite || po == policyDuplicate || po == policyLarger && f.larger || po == policyNewer && f.newer {
			files++
			bytes += f.size
		}
	}
	return files, bytes
}
