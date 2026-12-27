package app

import (
	"math"
	"sync/atomic"
	"time"
)

// Notfall-Schaltung: Ist der Prozessor voll ausgelastet, gibt der 3D-Hintergrund nach:
// erst wenig Details, dann Standbild. Hat der PC wieder Luft, geht es zurück bis zur
// eingestellten Stufe. Die Einstellung selbst bleibt dabei unverändert.
//
// Auf schwachen Rechnern macht der Hintergrund die Last selbst. Dann ginge es endlos
// auf und ab. Fällt eine Stufe gleich nach dem Hochschalten wieder durch und liegt das
// an Medusa selbst, gilt sie als zu schwer für diesen PC und wird gemerkt.

const (
	bgEvery = 2 * time.Second
	bgDown  = 20 * time.Second // so lange voll ausgelastet: eine Stufe runter
	bgUp    = 30 * time.Second // so lange wieder Luft: rauf
	bgHot   = 95.0             // Prozent im Schnitt; genau 100 zeigt Windows selten durchgehend
	bgCool  = 60.0             // darunter eine Stufe rauf
	bgFree  = 50.0             // darunter gleich ganz rauf
	bgAgain = time.Minute      // so kurz nach dem Hochschalten wieder voll: Stufe zu schwer
	bgOwn   = 40.0             // so viel davon braucht Medusa dann selbst
	bgSlow  = 12.0             // Bilder je Sekunde: darunter ist die Grafikkarte zu schwach
)

var (
	bgAuto    int32 // Stufe wegen Volllast, 0 = keine
	bgAutoOff atomic.Bool
	bgFresh   atomic.Bool // von Hand umgestellt: neu anfangen
	bgWeak    int32       // leichteste nötige Stufe für diesen PC, 0 = alle gehen
	bgFPS     atomic.Uint64
)

// BgReduced: Das Standbild kommt nur von der Volllast oder einer KI, die Würmer laufen gleich weiter.
// Auf einem zu schwachen PC bleibt es dagegen dabei.
func BgReduced() bool {
	if bgAIName() != "" {
		return atomic.LoadInt32(&bgQuality) < BgStill
	}
	auto := atomic.LoadInt32(&bgAuto)
	return auto > atomic.LoadInt32(&bgQuality) && auto != atomic.LoadInt32(&bgWeak)
}

// BgFrames meldet das Bildtempo der Animation, 0 = läuft nicht oder ist verdeckt.
func BgFrames(fps float64) { bgFPS.Store(math.Float64bits(fps)) }

type bgLoad struct {
	at     time.Time
	v, own float64
}

// bgKeeper entscheidet über die Stufe.
type bgKeeper struct {
	auto   int
	weak   int       // nie höher als diese Stufe
	from   time.Time // Beginn der Messung
	s      []bgLoad
	raised time.Time
}

func (k *bgKeeper) clear(now time.Time) { k.s, k.from = k.s[:0], now }

// mean: Schnitt über die letzte Zeit d, ok = so lange wurde schon gemessen.
func (k *bgKeeper) mean(now time.Time, d time.Duration) (load, own float64, ok bool) {
	n := 0.0
	for _, l := range k.s {
		if now.Sub(l.at) < d {
			load, own, n = load+l.v, own+l.own, n+1
		}
	}
	n = max(n, 1)
	return load / n, own / n, now.Sub(k.from) >= d
}

// add nimmt einen Messwert auf und liefert die Stufe, 0 = wie eingestellt.
func (k *bgKeeper) add(now time.Time, load, own float64, want int) int {
	if n := len(k.s); k.from.IsZero() || n > 0 && now.Sub(k.s[n-1].at) > 5*bgEvery { // Standby
		k.clear(now)
	}
	k.s = append(k.s, bgLoad{now, load, own})
	for now.Sub(k.s[0].at) > bgUp {
		k.s = k.s[1:]
	}
	cur := max(want, k.auto)
	low := max(want, k.weak)
	if v, own, ok := k.mean(now, bgDown); ok && v >= bgHot && cur < BgStill {
		if own >= bgOwn && !k.raised.IsZero() && now.Sub(k.raised) < bgAgain {
			k.weak = cur + 1
		}
		k.auto = cur + 1
		k.clear(now)
	} else if v, _, ok := k.mean(now, bgUp); ok && v < bgCool && k.auto > low {
		if k.auto--; v < bgFree {
			k.auto = low
		}
		k.raised = now
		k.clear(now)
	}
	if k.auto <= want {
		k.auto = 0
	}
	return k.auto
}

func (a *app) watchBgLoad() {
	k := bgKeeper{auto: a.cfg.BgWeak, weak: a.cfg.BgWeak}
	old, ok := cpuLoad()
	for ok {
		time.Sleep(bgEvery)
		n, good := cpuLoad()
		u, some := n.since(old)
		if !good || !some {
			continue
		}
		old = n
		if bgFresh.Swap(false) || bgAutoOff.Load() {
			k = bgKeeper{}
			atomic.StoreInt32(&bgAuto, 0)
			atomic.StoreInt32(&bgWeak, 0)
			continue
		}
		if fps := math.Float64frombits(bgFPS.Load()); fps > 0 && fps < bgSlow && Active() == 0 {
			u.all, u.own = 100, 100
		}
		if Active() > 0 {
			u.own = 0 // beim Kopieren sagt die eigene Last nichts über den Hintergrund
		}
		was, weak, want := k.auto, k.weak, int(atomic.LoadInt32(&bgQuality))
		k.add(time.Now(), u.all, u.own, want)
		if k.weak != weak {
			atomic.StoreInt32(&bgWeak, int32(k.weak))
			a.cfg.BgWeak = k.weak
			a.cfg.save()
			devLog("Hintergrund: mehr als „%s“ ist für diesen PC zu schwer", bgNames[k.weak])
		}
		if k.auto != was {
			atomic.StoreInt32(&bgAuto, int32(k.auto))
			devLog("Hintergrund: %s (PC %.0f %% ausgelastet, davon Medusa %.0f %%)", bgNames[max(want, k.auto)], u.all, u.own)
		}
	}
}

// bgText: die eingestellte Stufe, bei Volllast mit der gerade gezeigten.
func (a *app) bgText() string {
	s := bgNames[a.cfg.BgQuality]
	if BgQuality() > a.cfg.BgQuality {
		why := "PC ausgelastet"
		if atomic.LoadInt32(&bgWeak) == atomic.LoadInt32(&bgAuto) {
			why = "zu schwer für diesen PC"
		}
		if n := bgAIName(); n != "" {
			why = n + " rechnet"
		}
		s += " (" + why + ": " + bgNames[BgQuality()] + ")"
	}
	return s
}
