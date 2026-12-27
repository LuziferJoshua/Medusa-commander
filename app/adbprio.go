package app

import (
	"sync/atomic"
	"time"
)

// Priorität von adb.exe unter Windows. „Echtzeit“ gibt Windows nur her, wenn
// Medusa als Administrator läuft, sonst macht es von sich aus „Hoch“ daraus.
const (
	prioReal = iota // Standard
	prioHigh
	prioNormal
)

var (
	adbPrioNames = []string{"Echtzeit", "Hoch", "Normal"}
	adbPrioWant  atomic.Int32
	adbPrioIs    atomic.Value // was Windows zuletzt wirklich eingestellt hat
)

const adbPrioEvery = 30 * time.Second

// watchAdbPrio sieht alle 30 Sekunden nach, ob die Priorität noch stimmt, und
// setzt sie sonst neu.
func watchAdbPrio() {
	for {
		if !adbIsOff() {
			adbBoost()
		}
		time.Sleep(adbPrioEvery)
	}
}

func (c *config) adbPrio() int { return min(max(c.AdbPrio, prioReal), prioNormal) }

func (c *config) adbPrioText() string {
	s := adbPrioNames[c.adbPrio()]
	if is, _ := adbPrioIs.Load().(string); is != "" && c.adbPrio() == int(adbPrioWant.Load()) && is != s {
		s += "  – Windows erlaubt gerade nur „" + is + "“"
	}
	return s
}
