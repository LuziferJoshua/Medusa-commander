package app

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// powerState: was eine Festplatte auf die Frage nach ihrem Zustand antwortet (ATA-Befehl
// CHECK POWER MODE). Das beantwortet ihre Elektronik, die Scheiben bleiben unberührt,
// und sie wacht davon nicht auf. Mit SMART hat das nichts zu tun.
type powerState byte

const (
	powerStandby powerState = 0x00
	powerIdle    powerState = 0x80 // ohne nähere Angabe, bei älteren Platten
	powerIdleA   powerState = 0x81
	powerIdleB   powerState = 0x82
	powerIdleC   powerState = 0x83
	powerActive  powerState = 0xFF
)

func (p powerState) String() string {
	switch p {
	case powerStandby, 0x01:
		return "steht still"
	case powerIdleB:
		return "Köpfe geparkt"
	case powerIdleC:
		return "Drehzahl reduziert"
	}
	return "wach"
}

func (p powerState) asleep() bool { return p.String() != "wach" }

// known: Eine Antwort, die der Standard nicht kennt, zählt nicht.
func (p powerState) known() bool {
	switch p {
	case powerStandby, 0x01, 0x40, 0x41, powerIdle, powerIdleA, powerIdleB, powerIdleC, powerActive:
		return true
	}
	return false
}

var errNoPower = errors.New("Diese Platte verrät ihren Zustand nicht")

// powerCan: nur mechanische Platten direkt am Mainboard. Manche USB-Gehäuse hängen sich
// an unbekannten Befehlen auf, dort fragt Medusa lieber nicht.
func powerCan(d diskInfo) error {
	switch {
	case d.number < 0 || d.media() != "HDD":
		return errNoPower
	case d.bus == "USB":
		return errors.New("Über USB fragt Medusa den Zustand nicht ab")
	case d.bus != "SATA" && d.bus != "ATA":
		return errNoPower
	case !isAdmin():
		return errors.New("Den Zustand der Platte zeigt Medusa nur als Administrator")
	}
	return nil
}

func powerAsk(d diskInfo) (powerState, error) {
	if err := powerCan(d); err != nil {
		return 0, err
	}
	p, err := diskPower(d.number)
	if err == nil && !p.known() {
		err = errNoPower
	}
	return p, err
}

// powerWatch beobachtet beim Kopieren eine Platte.
type powerWatch struct {
	name string // zum Beispiel „Ziel D:“
	ask  func() (powerState, error)
	log  func(string, ...any)
	ops  func() (n int64, busy, ok bool) // Zugriffe bisher und ob welche offen sind, zählt Windows mit
	was  int64

	mu     sync.Mutex
	text   string // für das Kopierfenster
	last   powerState
	since  time.Time // seitdem eingeschlafen
	seen   bool      // hat schon geantwortet
	worked bool      // hat gearbeitet
	off    bool      // antwortet nicht
	times  map[string]int
	slept  time.Duration
}

const powerEvery = 2 * time.Second

// tick fragt die Platte nur, wenn sie gerade nichts zu tun hat: Sonst ist sie sowieso
// wach, und eine Frage würde stören. Hängt sie an einem langen Zugriff, könnte Windows
// sie wegen der wartenden Frage sogar zurücksetzen. Darum nie fragen, solange einer offen
// ist, und gar nicht, wenn das nicht bekannt ist.
func (w *powerWatch) tick(now time.Time) {
	n, busy, ok := w.ops()
	if !ok {
		return
	}
	w.step(now, busy || n != w.was)
	w.was = n
}

func (w *powerWatch) step(now time.Time, working bool) {
	w.mu.Lock()
	off, seen := w.off, w.seen
	w.mu.Unlock()
	if off {
		return
	}
	if working && !seen { // erst fragen, wenn sie einmal Ruhe hat
		w.mu.Lock()
		w.text, w.worked = w.name+" arbeitet", true
		w.mu.Unlock()
		return
	}
	p := powerActive
	if !working {
		var err error
		if p, err = w.ask(); err != nil {
			w.mu.Lock()
			w.off, w.text = !seen, "" // sonst war sie nur beschäftigt
			w.mu.Unlock()
			if !seen {
				w.log("%s %v", w.name, err)
			}
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = true
	was := w.last
	w.last = p
	if w.text = w.name + " " + p.String(); working {
		w.text = w.name + " arbeitet"
	}
	switch wasOff := !w.since.IsZero(); {
	case p.asleep() && (!wasOff || p.String() != was.String()):
		if !wasOff {
			w.since = now
		}
		if w.times == nil {
			w.times = map[string]int{}
		}
		w.times[p.String()]++
		w.log("%s %s, weil nichts zu tun war", w.name, p)
	case !p.asleep() && wasOff:
		w.slept += now.Sub(w.since)
		w.log("%s wieder wach nach %s", w.name, dur(now.Sub(w.since)))
		w.since = time.Time{}
	}
}

// result: eine Zeile für die Fertig-Meldung, "" = nicht bekannt.
func (w *powerWatch) result(now time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.off || !w.seen && !w.worked {
		return ""
	}
	if len(w.times) == 0 {
		return w.name + " durchgehend wach"
	}
	slept := w.slept
	if !w.since.IsZero() {
		slept += now.Sub(w.since)
	}
	var l []string
	for _, p := range []powerState{powerIdleB, powerIdleC, powerStandby} {
		if n := w.times[p.String()]; n > 0 {
			l = append(l, fmt.Sprintf("%d-mal %s", n, p))
		}
	}
	return w.name + " " + strings.Join(l, ", ") + ", zusammen " + dur(slept)
}

// powerSet: Quelle und Ziel einer Kopie, soweit sie mechanisch sind.
type powerSet struct {
	mu   sync.Mutex
	list []*powerWatch
}

func (s *powerSet) each(f func(*powerWatch) string) (out []string) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.list {
		if t := f(w); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (s *powerSet) show() string {
	return strings.Join(s.each(func(w *powerWatch) string {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.text
	}), " · ")
}

func (s *powerSet) result() string {
	l := s.each(func(w *powerWatch) string { return w.result(time.Now()) })
	if len(l) == 0 {
		return ""
	}
	return "Festplatten: " + strings.Join(l, "\n")
}

// watchPower beobachtet Quelle und Ziel, bis done zu ist.
func watchPower(src, dst []string, log func(string, ...any), done <-chan struct{}) *powerSet {
	s := &powerSet{}
	go func() {
		seen := map[int]bool{}
		add := func(what string, paths []string) {
			roots := map[string]bool{}
			for _, p := range paths {
				root := volumeRoot(p)
				if p == "" || roots[root] || isDevicePath(p) || !lxIs(p) && !isLocalDisk(root) {
					continue
				}
				roots[root] = true
				d := inspectDisk(root)
				if d.media() != "HDD" || d.number < 0 || seen[d.number] {
					continue
				}
				seen[d.number] = true
				name := what + " " + strings.TrimSuffix(root, `\`)
				if lxIs(p) {
					name = what + " Linux"
				}
				if err := powerCan(d); err != nil {
					log("%s %v", name, err)
					continue
				}
				s.mu.Lock()
				s.list = append(s.list, &powerWatch{name: name, log: log,
					ask: func() (powerState, error) { return powerAsk(d) }, ops: func() (int64, bool, bool) { return diskOps(d.number) }})
				s.mu.Unlock()
			}
		}
		add("Ziel", dst) // zuerst: Auf derselben Platte zählt das Ziel
		add("Quelle", src)
		if len(s.list) == 0 {
			return
		}
		t := time.NewTicker(powerEvery)
		defer t.Stop()
		for {
			for _, w := range s.list { // ändert sich ab hier nicht mehr
				w.tick(time.Now())
			}
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	}()
	return s
}

// powerCopy zeigt die Platten im Fenster von busyLive, bis stop gerufen wird. Das
// liefert einen Absatz für die Abschlussmeldung.
func (a *app) powerCopy(src, dst []string) (stop func() string) {
	done := make(chan struct{})
	s := watchPower(src, dst, dbg, done)
	a.power = s
	return sync.OnceValue(func() string {
		close(done)
		a.power = nil
		if t := s.result(); t != "" {
			return "\n\n" + t
		}
		return ""
	})
}

func sourcePaths(src []source) (l []string) {
	for _, s := range src {
		l = append(l, s.path)
	}
	return l
}
