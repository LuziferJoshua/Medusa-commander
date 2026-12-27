package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Nach einem USB-Neustart kommt das Handy nicht immer von selbst und nicht immer
// unter demselben Namen zurück. Darum erkennt Medusa es an der USB-Kennung,
// startet es alle 30 s noch einmal neu, bis es da ist, und liest so lange die
// Spalte alle 5 s frisch ein.

var mtpBackWait = 30 * time.Second // so lange auf das Handy warten, dann der nächste Neustart

const (
	mtpLookWait = 5 * time.Second // Takt, in dem die Spalte aufgefrischt wird
	mtpHaltN    = 5               // so viele Neustarts ohne Lebenszeichen, dann anhalten: bitte neu einstecken
	mtpLockedN  = 3               // zeigt es sich, gibt aber nichts frei: höchstens so viele Neustarts
)

// mtpSeen: ein tragbares Gerät, wie Windows es gerade zeigt.
type mtpSeen struct{ name, path string }

var (
	mtpWhoMu sync.Mutex
	mtpIDs   = map[string]string{}          // Name -> USB-Kennung
	mtpPeers = map[string]map[string]bool{} // Name -> gleichzeitig gesehene andere Geräte
	mtpAlias = map[string]string{}          // früherer Name -> heutiger Name
)

var reShellUsb = regexp.MustCompile(`(?i)usb#(vid_[^#]+)#([^#]+)#`)

// mtpPathID macht aus dem Pfad der Windows-Shell die Kennung im Geräte-Manager.
func mtpPathID(path string) string {
	if m := reShellUsb.FindStringSubmatch(path); m != nil {
		return strings.ToUpper(`USB\` + m[1] + `\` + m[2])
	}
	return ""
}

// usbSameDev: Dasselbe Handy? Der Hersteller muss stimmen, und die Seriennummer,
// sofern beide eine haben (Teilgeräte mit „&“ haben nur eine Platznummer).
func usbSameDev(a, b string) bool {
	x, y := strings.Split(strings.ToUpper(a), `\`), strings.Split(strings.ToUpper(b), `\`)
	if len(x) != 3 || len(y) != 3 || len(x[1]) < 8 || len(y[1]) < 8 || x[1][:8] != y[1][:8] {
		return false
	}
	return strings.Contains(x[2], "&") || strings.Contains(y[2], "&") || x[2] == y[2]
}

// mtpRemember merkt sich, was Windows gerade zeigt.
func mtpRemember(l []mtpSeen) {
	mtpWhoMu.Lock()
	defer mtpWhoMu.Unlock()
	for _, d := range l {
		delete(mtpAlias, d.name) // unter diesem Namen wieder da
		if id := mtpPathID(d.path); id != "" {
			mtpIDs[d.name] = id
		}
		if mtpPeers[d.name] == nil {
			mtpPeers[d.name] = map[string]bool{}
		}
		for _, o := range l {
			if o.name != d.name {
				mtpPeers[d.name][o.name] = true
			}
		}
	}
}

func mtpNowLocked(dev string) string {
	for i := 0; i < 8 && mtpAlias[dev] != ""; i++ {
		dev = mtpAlias[dev]
	}
	return dev
}

// mtpNow: der heutige Name eines Geräts.
func mtpNow(dev string) string {
	mtpWhoMu.Lock()
	defer mtpWhoMu.Unlock()
	return mtpNowLocked(dev)
}

func mtpUsbID(dev string) string {
	mtpWhoMu.Lock()
	defer mtpWhoMu.Unlock()
	return mtpIDs[mtpNowLocked(dev)]
}

// mtpMatch sucht das Gerät in der Liste, notfalls unter neuem Namen. Ein anderes
// Handy, das vorher schon daneben steckte, wird nie dafür gehalten.
func mtpMatch(l []mtpSeen, dev string) bool {
	mtpRemember(l)
	mtpWhoMu.Lock()
	defer mtpWhoMu.Unlock()
	now := mtpNowLocked(dev)
	for _, d := range l {
		if d.name == now {
			return true
		}
	}
	id, hit := mtpIDs[now], ""
	for _, d := range l {
		if id == "" || mtpPeers[now][d.name] || mtpPeers[dev][d.name] || !usbSameDev(id, mtpPathID(d.path)) {
			continue
		}
		if hit != "" {
			return false // nicht eindeutig
		}
		hit = d.name
	}
	if hit == "" {
		return false
	}
	devLog("Handy meldet sich jetzt als %q statt %q", hit, now)
	mtpAlias[now] = hit
	return true
}

// mtpDeviceAlive prüft frisch, ob das Gerät (nach einem Reset) wieder da ist.
func mtpDeviceAlive(dev string) bool {
	l, err := mtpSeenNow()
	return err == nil && mtpMatch(l, dev)
}

// mtpDeviceHasData meldet, ob das Gerät im Datenmodus ist (Speicher zugänglich).
func mtpDeviceHasData(dev string) bool {
	mtpForget(dev)
	l, err := mtpListQuick(mtpPrefix + dev)
	if err != nil {
		return false
	}
	for _, e := range l {
		if e.dir {
			return true
		}
	}
	return false
}

// mtpFixPath setzt den heutigen Gerätenamen in einen Pfad ein.
func mtpFixPath(path string) string {
	dev := mtpDeviceName(path)
	if now := mtpNow(dev); now != dev {
		return mtpPrefix + now + strings.TrimPrefix(path, mtpPrefix+dev)
	}
	return path
}

// backWatch entscheidet beim Warten, wann der nächste Neustart fällig ist.
type backWatch struct {
	due    time.Time
	n      int
	locked int // Neustarts, während es da war, aber nichts freigab
}

const (
	backNone = iota
	backRestart
	backDriver // Treiber frisch einrichten: hilft, wenn der einfache Neustart es nicht tut
)

func (b *backWatch) left(now time.Time) time.Duration { return max(b.due.Sub(now), 0) }

func (b *backWatch) step(now time.Time, alive bool) int {
	if b.due.IsZero() {
		b.due = now.Add(mtpBackWait)
	}
	if now.Before(b.due) || alive && b.locked >= mtpLockedN {
		return backNone
	}
	if alive {
		b.locked++
	}
	if b.n++; b.n%2 == 0 {
		return backDriver
	}
	return backRestart
}

// usbNodeOf sucht das Handy in der Geräteverwaltung. Meldet Windows es nur noch
// als „Unbekanntes USB-Gerät“ (Kennung 0000), dann dieses.
func usbNodeOf(nodes []usbNode, dev, id string) (hit usbNode, ok bool) {
	for _, n := range nodes {
		if id != "" && strings.EqualFold(n.id, id) {
			return n, true
		}
	}
	var same, lost []usbNode
	for _, n := range nodes {
		switch {
		case n.mtp && (n.name == dev || usbSameDev(n.id, id)):
			same = append(same, n)
		case strings.HasPrefix(strings.ToUpper(n.id), `USB\VID_0000&PID_`):
			lost = append(lost, n)
		}
	}
	if len(same) == 1 {
		return same[0], true
	}
	if len(same) == 0 && len(lost) == 1 {
		return lost[0], true
	}
	return hit, false
}

var errUsbBusy = errors.New("Der USB-Treiber reagiert nicht – Handy bitte kurz abziehen")

var errUsbNotSeen = errors.New("am USB nicht zu sehen")

// mtpRestart startet ein Handy neu, das nach dem Reset nicht zurückkam.
func mtpRestart(dev string, driver bool) error {
	now := mtpNow(dev)
	n, ok := usbNodeOf(usbNodes(), now, mtpUsbID(dev))
	if !ok {
		usbRescan() // Windows neu nach Geräten suchen lassen
		return errUsbNotSeen
	}
	devLog("Handy in der Geräteverwaltung: %s (%s), Code %d", n.name, n.id, n.problem)
	if driver && n.mtp {
		return usbReinstall(n.id)
	}
	if n.problem == usbDisabled {
		return usbEnable(n.id)
	}
	return usbBounce(n.id)
}

// usbWaitBack wartet geduldig, bis das Handy da ist und seinen Speicher zeigt,
// und startet es alle 30 s noch einmal neu. Nach mtpHaltN Neustarts ohne
// Lebenszeichen hält es an und bittet, das Handy neu einzustecken; danach geht es
// von selbst weiter. replug: Windows zeigt das Handy zwar, es antwortet aber nicht
// mehr – dann gilt es erst nach dem Abziehen wieder als da. Abbrechen kann nur Esc.
func (a *app) usbWaitBack(r *mtpRun, stop func() bool, stage func(string), replug bool) error {
	dev, t0 := r.dev, time.Now()
	b := backWatch{due: t0.Add(mtpBackWait)}
	logged, look := "", time.Now()
	var more time.Duration // so viel hat der Knopf „+ 1 Minute“ schon dazugegeben
	defer callSound(false)
	defer r.set(func() { r.backing, r.moreBack, r.halt, r.pick = false, 0, false, false })
	pick := !a.cfg.UsbTip[dev] // Dateiübertragung ist am Handy nicht als Standard eingestellt
	gone := false              // seit dem Anhalten abgezogen
	halt := func() {
		devLog("Angehalten nach %d Neustarts ohne Verbindung (noch zu sehen: %v), bitte Handy neu einstecken", r.noConn, replug)
		r.set(func() { r.halt, r.backing, r.moreBack = true, false, 0 })
		gone, more = false, 0
	}
	if replug {
		halt()
	}
	var fixed time.Time
	for {
		if stop() {
			return errCancelled
		}
		alive := mtpDeviceAlive(dev)
		if r.halt && !alive && !gone {
			gone = true
			devLog("Handy ist abgezogen")
		}
		if alive && (!replug || gone) && mtpDeviceHasData(dev) {
			if gone {
				r.set(func() { r.noConn = 0 })
			}
			a.mtpRefill()
			devLog("Handy wieder da nach %v, %d weitere Neustarts", time.Since(t0).Round(time.Second), b.n)
			return nil
		}
		if pick && !r.pick && time.Since(t0) > 3*time.Second {
			devLog("Bitte am Handy „Dateiübertragung“ wählen (nicht als Standard eingestellt)")
			r.set(func() { r.pick = true })
		}
		state := "Handy noch nicht da – Kabel prüfen"
		if alive {
			state = "Handy da, aber gesperrt – entsperren, „Dateiübertragung“ wählen"
		} else if time.Since(t0) < 5*time.Second {
			state = "warte auf das Handy" // kommt gerade erst wieder
		}
		if r.halt && alive && gone { // neu eingesteckt: wieder von vorn zählen
			devLog("Handy ist wieder eingesteckt")
			r.set(func() { r.halt, r.noConn = false, 0 })
			replug, b = false, backWatch{due: time.Now().Add(mtpBackWait)}
		}
		if state != logged && time.Since(t0) > 8*time.Second {
			devLog("%s", state)
			logged = state
		}
		if time.Since(t0) > 6*time.Second && time.Since(fixed) > 25*time.Second {
			fixed = time.Now()
			usbRepair([]string{dev, mtpNow(dev)}) // nach dem Reset womöglich ausgeschaltet geblieben
		}
		if time.Since(look) >= mtpLookWait {
			look = time.Now()
			a.mtpRefill()
		}
		r.mu.Lock()
		auto := r.mon.loss >= 0
		b.due, more = b.due.Add(r.moreBack-more), r.moreBack
		r.mu.Unlock()
		what := backNone
		if r.manual != nil && r.manual.Swap(false) && (r.halt || time.Since(t0) > 10*time.Second) { // Taste R: noch ein Versuch
			b.n++
			what, replug = backRestart, false
			r.set(func() { r.halt = false })
		} else if auto && !r.halt {
			if r.noConn >= mtpHaltN && b.left(time.Now()) == 0 {
				halt()
			} else {
				what = b.step(time.Now(), alive)
			}
		}
		if what != backNone {
			r.set(func() { r.backing, r.moreBack = false, 0; r.noConn++ })
			more = 0
			driver := what == backDriver && !a.cfg.NoMtpDriver
			if driver {
				stage(fmt.Sprintf("%d. Versuch: Treiber wird neu eingerichtet ...", b.n+1))
			} else {
				stage(fmt.Sprintf("%d. Versuch: USB wird neu gestartet ...", b.n+1))
			}
			err := mtpRestart(dev, driver)
			devLog("Handy nach %v nicht zurück, Versuch %d (Treiber neu: %v): %v", time.Since(t0).Round(time.Second), b.n+1, driver, err)
			if err != errUsbNotSeen {
				r.set(func() { r.resets++ })
			}
			b.due = time.Now().Add(mtpBackWait)
			continue
		}
		callSound(r.halt || r.pick)
		if r.halt {
			stage(map[bool]string{true: "ist noch angesteckt, bitte abziehen", false: "ist nicht verbunden, warte auf das Einstecken"}[alive])
		} else if auto && !(alive && b.locked >= mtpLockedN) {
			r.set(func() { r.backing = true })
			stage(fmt.Sprintf("%s. Nächster Neustart in %d s", state, int(b.left(time.Now()).Seconds())))
		} else {
			r.set(func() { r.backing = false })
			stage(fmt.Sprintf("%s (%s)", state, humanDur(time.Since(t0))))
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// ---- Spalten auffrischen ----

// mtpRefill liest die sichtbaren Handy-Ordner im Hintergrund frisch ein und legt
// das Ergebnis für die Oberfläche bereit. Leeres überschreibt nichts.
func (a *app) mtpRefill() {
	for _, p := range a.p {
		path := p.path
		if !mtpIsPath(path) {
			continue
		}
		if _, id := aggType(path); id != "" {
			continue
		}
		mtpForget(mtpDeviceName(path))
		if l, err := mtpListQuick(path); err == nil && len(l) > 0 {
			a.driveMu.Lock()
			if a.mtpFresh == nil {
				a.mtpFresh = map[string][]mtpEntry{}
			}
			a.mtpFresh[path] = l
			a.driveMu.Unlock()
		}
	}
	a.wakeUp()
}

// applyMtpFresh setzt frisch gelesene Handy-Ordner ein (nur Oberfläche).
func (a *app) applyMtpFresh() bool {
	a.driveMu.Lock()
	m := a.mtpFresh
	a.mtpFresh = nil
	a.driveMu.Unlock()
	done := false
	for _, p := range a.p {
		if l, ok := m[p.path]; ok {
			f := ""
			if e := p.current(); e != nil {
				f = e.name
			}
			p.fillMtp(mtpFixPath(p.path), l, f)
			done = true
		}
	}
	return done
}

// mtpBlank: Die Spalte zeigt einen Handy-Ordner, aber keinen echten Eintrag.
func mtpBlank(p *panel) bool {
	if !mtpIsPath(p.path) {
		return false
	}
	for _, e := range p.entries {
		if !e.up && !e.quick {
			return false
		}
	}
	return true
}

// mtpReady sieht vor einer Kopie frisch nach, ob das Handy da ist, und wartet
// sonst bis zu 30 s darauf.
func (a *app) mtpReady(dev string, stop func() bool, show func(string)) bool {
	if mtpSimOn() {
		return true
	}
	show("Handy wird gelesen ...")
	fixed := false
	for t0 := time.Now(); ; time.Sleep(time.Second) {
		if mtpDeviceAlive(dev) && mtpDeviceHasData(dev) {
			return true
		}
		left := mtpBackWait - time.Since(t0)
		if stop() || left <= 0 {
			return false
		}
		if !fixed && left < mtpBackWait-6*time.Second {
			fixed = true
			usbRepair([]string{dev, mtpNow(dev)})
		}
		show(fmt.Sprintf("Handy wird gesucht ... noch %d s", int(left.Seconds())))
	}
}

// mtpWakePanel: Kopieren aus einer leeren Handy-Spalte. Früher geschah da gar
// nichts; jetzt wird das Handy gesucht und die Spalte neu eingelesen.
func (a *app) mtpWakePanel(p *panel) {
	ok := false
	a.busy("Handy-Spalte wird neu eingelesen", func(stop func() bool, show func(string)) error {
		if ok = a.mtpReady(mtpDeviceName(p.path), stop, show); ok {
			a.mtpRefill()
		}
		return nil
	})
	a.applyMtpFresh()
	switch {
	case !ok:
		a.message("Kopieren", "Das Handy antwortet gerade nicht. Bitte entsperren, „Dateiübertragung“\nwählen oder das Kabel kurz umstecken. Die Spalte füllt sich dann von selbst.")
	case mtpBlank(p):
		a.message("Kopieren", "Dieser Ordner auf dem Handy ist leer.")
	default:
		a.message("Kopieren", "Die Handy-Spalte war veraltet und ist jetzt neu eingelesen.\nBitte noch einmal auswählen und kopieren.")
	}
}

// parseSeen liest die Geräteliste aus PowerShell (ein Eintrag oder mehrere).
func parseSeen(b []byte) (out []mtpSeen) {
	type raw struct{ N, P string }
	var l []raw
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '{' {
		b = append(append([]byte("["), b...), ']')
	}
	json.Unmarshal(b, &l)
	for _, r := range l {
		if r.N != "" {
			out = append(out, mtpSeen{r.N, r.P})
		}
	}
	return out
}

// mtpMu: Immer nur eine Abfrage zugleich ans Handy.
var mtpMu sync.Mutex

// mtpDrain wartet, bis eine noch laufende Abfrage (Spalte auffrischen,
// Laufwerksliste) zu Ende ist. Vor jedem Kopierskript nötig: Neue Abfragen hält
// mtpCopying auf, aber eine schon begonnene liefe sonst neben der Kopie weiter.
func mtpDrain() {
	t0 := time.Now()
	mtpMu.Lock()
	mtpMu.Unlock() //nolint:staticcheck // nur abwarten
	if d := time.Since(t0); d > 200*time.Millisecond {
		devLog("Erst eine laufende Handy-Abfrage abgewartet: %v", d.Round(100*time.Millisecond))
	}
}
