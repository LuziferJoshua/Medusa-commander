package app

import (
	"strings"
	"sync/atomic"
	"time"
)

// Wird ein Handy angesteckt, richtet Medusa dessen MTP-Treiber in Windows einmal
// frisch ein und lädt danach die Laufwerke. Abschaltbar in den MTP-Einstellungen.
//
// War das Handy beim Start von Medusa schon da, geschieht das nur, wenn sein
// Laufwerk fehlt oder Windows einen Fehler meldet: Vielleicht kopiert gerade der
// Explorer davon.

const (
	drvSettle = 4 * time.Second  // so lange darf Windows das neue Gerät erst selbst anmelden
	drvGone   = 20 * time.Second // so lange weg = abgezogen (beim Einrichten verschwindet es nur kurz)
	drvStart  = 20 * time.Second // so lange darf das Laufwerk nach dem Start brauchen
)

type drvDev struct {
	first, last time.Time
	done, old   bool // old: war beim Start schon da
}

type drvWatch struct {
	dev     map[string]*drvDev
	running bool
}

// step liefert die Geräte, deren Treiber jetzt einzurichten ist. quiet: nichts
// anfassen (Kopie läuft oder abgeschaltet), Angestecktes gilt dann als erledigt.
// missing sagt, ob Windows gerade gar kein Handy-Laufwerk zeigt.
func (w *drvWatch) step(now time.Time, nodes []usbNode, quiet bool, missing func() bool) (due []usbNode) {
	if w.dev == nil {
		w.dev = map[string]*drvDev{}
	}
	for _, n := range nodes {
		if !n.mtp {
			continue
		}
		k := strings.ToUpper(n.id)
		d := w.dev[k]
		if d == nil {
			d = &drvDev{first: now, old: !w.running && n.problem == 0}
			w.dev[k] = d
		}
		d.last = now
		switch {
		case d.done:
		case quiet:
			d.done = true
		case d.old && (now.Sub(d.first) < drvStart || !missing()):
		case now.Sub(d.first) >= drvSettle:
			d.done = true
			due = append(due, n)
		}
	}
	for k, d := range w.dev {
		if now.Sub(d.last) > drvGone {
			delete(w.dev, k)
		}
	}
	w.running = true
	return due
}

var mtpSetup atomic.Bool // Treiber wird gerade eingerichtet

func (a *app) watchMtpDriver() {
	var w drvWatch
	for !a.quit {
		time.Sleep(2 * time.Second)
		nodes := usbNodes()
		viaAdb := !adbShowMtp.Load() && !adbIsOff() && len(nodes) > 0 && adbWanted(nodes) // Handy kommt über USB-Debugging: USB in Ruhe lassen
		quiet := viaAdb || a.cfg.NoMtpDriver || mtpCopying.Load() || atomic.LoadInt32(&busyCount) > 0
		due := w.step(time.Now(), nodes, quiet, func() bool { return len(mtpDevices()) == 0 && mtpMissing() })
		if len(due) == 0 {
			continue
		}
		mtpSetup.Store(true)
		a.queueDevRefresh()
		for _, n := range due {
			t0 := time.Now()
			err := usbReinstall(n.id)
			devLog("Handy erkannt (%s, Code %d), Treiber neu eingerichtet in %v: %v", n.name, n.problem, time.Since(t0).Round(100*time.Millisecond), err)
		}
		for t0 := time.Now(); time.Since(t0) < 45*time.Second && !a.quit; time.Sleep(time.Second) {
			if n, err := mtpEnumNow(); n > 0 && err == nil {
				break
			}
		}
		now := time.Now()
		for _, d := range w.dev { // nicht als abgezogen werten: so lange hat Medusa nicht hingesehen
			d.last = now
		}
		mtpSetup.Store(false)
		a.queueDevRefresh()
	}
}

// drawMtpSetup zeigt unten rechts, dass gerade ein Treiber eingerichtet wird.
func (a *app) drawMtpSetup() {
	if !mtpSetup.Load() {
		return
	}
	t := " Handy erkannt – Treiber wird neu eingerichtet, Laufwerk kommt gleich ... "
	y := int(stripY.Load())
	if y <= 0 {
		y = a.h - 1
	}
	n := len([]rune(t))
	a.solid(max(a.w-n, 0), y-1, t, colBlack, colMark)
}
