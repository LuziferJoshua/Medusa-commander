package app

import (
	"strings"
	"sync"
	"time"
)

// Im Leerlauf sollen Festplatten schlafen dürfen. Name, freier Platz und Aufteilung
// kommen von der Platte selbst: Wer das alle paar Sekunden abfragt, weckt sie jedes Mal
// wieder auf. Darum merkt sich Medusa, was es weiß, und achtet im Hintergrund nur
// darauf, ob ein Gerät dazukommt oder verschwindet. Das weiß Windows, ohne nachzusehen.

// driveMemo: was über die Laufwerke bekannt ist, nach Buchstabe.
type driveMemo struct {
	mu   sync.Mutex
	m    map[string]driveKnown
	asks map[string]*driveAsk // noch ohne Antwort
	wait time.Duration        // so lange auf eine Antwort warten, 0 = driveWait
	late func()               // eine Antwort kam zu spät und bringt etwas Neues
}

type driveAsk struct {
	at   time.Time
	done chan struct{}
	late bool // es wurde schon ohne sie weitergemacht
	d    driveInfo
	ok   bool
}

// onLate: Was zu tun ist, wenn eine verspätete Antwort etwas Neues bringt.
func (m *driveMemo) onLate(f func()) {
	m.mu.Lock()
	m.late = f
	m.mu.Unlock()
}

// driveWait: Eine Platte braucht zum Anlaufen bis zu 15 Sekunden, eine kranke noch viel
// länger. So lange darf sie die anderen Laufwerke und die Bedienung nicht aufhalten.
const driveWait = 3 * time.Second

const driveSlow = "(antwortet noch nicht)"

var driveSeen driveMemo

type driveKnown struct {
	dev string    // der Treiber dahinter, bei einem anderen Gerät ein anderer
	at  time.Time // seitdem
	d   driveInfo
	ok  bool // gehört in die Liste
}

// plugReady: So lange nach dem Anstecken kann eine Platte noch anlaufen.
const plugReady = 20 * time.Second

// get liefert das Laufwerk. quiet: nur fragen, wenn es neu ist. Wechselmedien und
// RAM-Disks werden immer gefragt: Eine Karte lässt sich tauschen, ohne dass sich der
// Treiber ändert, und beide haben keinen Motor.
func (m *driveMemo) get(root, dev string, quiet bool, ask func() (driveInfo, bool)) (driveInfo, bool) {
	m.mu.Lock()
	k, known := m.m[root]
	m.mu.Unlock()
	if !known || k.dev != dev {
		k = driveKnown{dev: dev, at: time.Now()}
		known = false
	}
	ready := k.d.total > 0 || time.Since(k.at) > plugReady
	if quiet && known && ready && dev != "" && k.d.kind != "Wechsel" && k.d.kind != ramDisk {
		return k.d, k.ok
	}
	m.mu.Lock()
	id := root + "|" + dev
	q := m.asks[id]
	if q == nil {
		if m.asks == nil {
			m.asks = map[string]*driveAsk{}
		}
		q = &driveAsk{at: time.Now(), done: make(chan struct{})}
		m.asks[id] = q
		go func() {
			d, ok := ask()
			slowDrive("Laufwerk", root, q.at)
			m.mu.Lock()
			if m.m == nil {
				m.m = map[string]driveKnown{}
			}
			old := m.m[root]
			m.m[root] = driveKnown{dev, k.at, d, ok}
			q.d, q.ok = d, ok
			news := q.late && (old.dev != dev || old.ok != ok || old.d.label != d.label || old.d.total != d.total)
			delete(m.asks, id)
			tell := m.late
			m.mu.Unlock()
			close(q.done)
			if news && tell != nil {
				tell()
			}
		}()
	}
	most := m.wait
	m.mu.Unlock()
	if most == 0 {
		most = driveWait
	}
	select {
	case <-q.done:
		return q.d, q.ok
	case <-time.After(time.Until(q.at.Add(most))): // wartet schon länger jemand: gleich weiter
	}
	m.mu.Lock()
	q.late = true
	m.mu.Unlock()
	select {
	case <-q.done: // gerade eben doch noch
		return q.d, q.ok
	default:
	}
	if known {
		return k.d, k.ok
	}
	return driveInfo{root: root, label: driveSlow, kind: driveKind(root)}, true
}

// phoneLook entscheidet, ob es sich lohnt, in „Dieser PC“ nach Handys zu suchen. Windows
// fasst dabei jedes Laufwerk an. Welche USB-Geräte da sind, weiß es dagegen so.
type phoneLook struct {
	sig string
	at  time.Time // seitdem unverändert
}

const phoneNew = 30 * time.Second // so lange braucht ein angestecktes Handy höchstens, bis es zu erkennen ist

// want: lohnt es sich? Ist die Liste der USB-Geräte nicht lesbar, lieber ja.
func (p *phoneLook) want(now time.Time, nodes []usbNode, shown int) bool {
	var b strings.Builder
	phone := false
	for _, n := range nodes {
		b.WriteString(n.id)
		b.WriteByte('|')
		phone = phone || n.mtp
	}
	if s := b.String(); s != p.sig || p.at.IsZero() {
		p.sig, p.at = s, now
	}
	return phone || len(nodes) == 0 || shown > 0 || now.Sub(p.at) < phoneNew
}

// healthMemo: der Gesundheitszustand jeder Platte (SMART). Gefragt wird sie einmal, beim
// Programmstart oder wenn sie neu dazukommt, egal wie viele Partitionen sie hat. Die Werte
// liegen auf der Platte selbst, manche Modelle klacken und piepsen bei jeder Abfrage.
type healthMemo struct {
	mu sync.Mutex
	m  map[string]*healthKnown
}

type healthKnown struct {
	mu     sync.Mutex // zwei Fragen zur selben Zeit: Die zweite wartet auf die Antwort
	asked  time.Time  // erste Abfrage
	health int
	note   string
}

var diskHealth healthMemo

func (m *healthMemo) get(disk string, now time.Time, ask func() (int, string)) (int, string) {
	m.mu.Lock()
	k := m.m[disk]
	if k == nil {
		if m.m == nil {
			m.m = map[string]*healthKnown{}
		}
		k = &healthKnown{health: healthUnknown}
		m.m[disk] = k
	}
	m.mu.Unlock()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.asked.IsZero() || k.health == healthUnknown && now.Sub(k.asked) < plugReady { // läuft vielleicht noch an
		if k.asked.IsZero() {
			k.asked = now
		}
		k.health, k.note = ask()
	}
	return k.health, k.note
}
