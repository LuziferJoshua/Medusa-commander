package app

import (
	"sync/atomic"
	"time"

	"medusa2/tcl"
)

// watchDeviceRefresh frischt Geräteordner im Hintergrund auf: langsam und mäßig,
// vor allem im Leerlauf (peu à peu). Aufgefrischt wird nur der SICHTBARE Ordner,
// und nur wenn sich wirklich etwas geändert hat (sonst kein Neuzeichnen). So
// werden externe Änderungen am Handy (woanders kopiert/gelöscht) sichtbar, ohne
// das Gerät zu überlasten.
func (a *app) watchDeviceRefresh() {
	lastSig := map[string]string{}
	mtpNext := map[string]time.Time{} // MTP: nur selten, jede Abfrage liest den ganzen Ordner
	for !a.quit {
		time.Sleep(5 * time.Second)
		if a.devSeen.Load() == nil || a.jobsActive() > 0 || a.hidden || atomic.LoadInt32(&busyCount) > 0 {
			continue // Transfers nicht stören; im versteckten Fenster nichts tun
		}
		changed := false
		for _, p := range a.devSeen.Load() {
			path := p.path
			if !isDevicePath(path) || atomic.LoadInt32(&busyCount) > 0 {
				continue
			}
			blank := p.blank // Handy war beim Lesen nicht da: im 5-Sekunden-Takt nachsehen
			if mtpIsPath(path) && (!Focused.Load() || !blank && time.Now().Before(mtpNext[path])) {
				continue // Medusa nicht im Vordergrund: Vielleicht kopiert gerade der Explorer
			}
			t0 := time.Now()
			if blank && !mtpDeviceAlive(mtpDeviceName(path)) { // auch unter neuem Namen suchen
				continue
			}
			if _, id := aggType(path); mtpIsPath(path) && id != "" {
				continue // ★-Ansicht: nur auf Wunsch neu
			}
			was, _ := phoneSeen(path)
			deviceInvalidate(path) // frisch abfragen (nicht aus dem Cache)
			list, err := deviceListing(path)
			mtpNext[path] = time.Now().Add(max(time.Minute, 30*time.Since(t0)))
			if err != nil {
				continue
			}
			sig := deviceSig(list)
			if now, ok := phoneSeen(path); ok && now != was { // Größen oder Dateien sind neu im Verzeichnis
				changed = true
			}
			if old, ok := lastSig[path]; ok && old != sig || blank && len(list) > 0 {
				changed = true
			}
			lastSig[path] = sig
		}
		if changed {
			a.queueDevRefresh()
		}
	}
}

// devView: was ein Fenster gerade zeigt.
type devView struct {
	path  string
	blank bool // Handy war beim Lesen nicht da
}

// shareDev gibt den Stand der beiden Fenster an watchDeviceRefresh weiter. Der
// Helfer darf nicht selbst in die Fenster sehen: Beim Start gibt es sie noch nicht,
// und später ändern sie sich währenddessen.
func (a *app) shareDev() {
	var v [2]devView
	for i, p := range a.p {
		v[i] = devView{p.path, mtpBlank(p)}
	}
	if old := a.devSeen.Load(); old == nil || *old != v {
		a.devSeen.Store(&v)
	}
}

// Focused: Medusa ist im Vordergrund (setzt das Fenster). Nur dann fragt Medusa
// ein Handy von sich aus ab.
var Focused atomic.Bool

func (a *app) queueDevRefresh() {
	a.driveMu.Lock()
	a.devRefresh = true
	a.driveMu.Unlock()
	a.wakeUp()
}

func (a *app) wakeUp() {
	if a.s != nil {
		a.s.PostEvent(tcl.NewEventInterrupt(nil))
	}
}

func (a *app) popDevRefresh() bool {
	a.driveMu.Lock()
	defer a.driveMu.Unlock()
	r := a.devRefresh
	a.devRefresh = false
	return r
}
