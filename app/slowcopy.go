package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Auffällig langsame Kopie über USB-Debugging: Bricht das Tempo bei großen Dateien
// ein, sieht Medusa einmal je Kopie nach, woran es liegt. Die laufende Datei wird
// noch fertig. Dann misst sie, wie schnell der Speicher am Handy selbst liest (ohne
// USB und ohne PC). Kommen mehrere große Dateien auf einmal, geht es zur Probe
// einzeln weiter; nur wenn das schneller ist, bleibt es dabei, auch beim nächsten Mal.
// Sonst startet sie die USB-Verbindung neu (abschaltbar). Hilft das, darf sie es beim
// nächsten Einbruch wieder, hilft es nicht, bleibt es bei dem einen Mal.

const (
	slowFor  = 20 * time.Second // so lange zu langsam
	slowRate = 8 << 20          // Byte je Sekunde; USB 2.0 schafft über 30
	slowFall = 3                // oder auf ein Drittel des besten Tempos gefallen
	slowGain = 1.3              // einzeln bleibt es, wenn das so viel bringt
	slowRead = 24 << 20         // so viel liest die Probe am Handy
	slowLeft = time.Minute      // dauert die laufende Datei noch länger, fängt sie nach dem Neustart von vorn an
)

// errCut: Die laufende Datei ist fertig, der Rest des Pakets kommt gleich neu.
var errCut = errors.New("Paket vorzeitig beendet")

type slowMark struct {
	at     time.Time
	sum    int64
	rd, wr time.Duration // auf Daten gewartet, geschrieben
}

type slowWatch struct {
	l       []slowMark
	best    float64
	due     bool    // jetzt nachsehen
	done    bool    // schon nachgesehen
	rate    float64 // Tempo vorher
	busy    float64 // Anteil der Zeit, in der das Ziellaufwerk schrieb
	one     bool    // große Dateien einzeln
	trial   int     // was gerade auf Probe läuft
	why     string  // woran es lag
	outcome float64 // Tempo der Probe, 0 = läuft noch
}

const (
	trialNone = iota
	trialOne  // große Dateien einzeln
	trialKick // USB neu gestartet
)

func (s *slowWatch) clear() { s.l = s.l[:0] }

// tick bekommt zweimal je Sekunde den Stand. size: Größe der laufenden Datei. Kleine
// Dateien zählen nicht, bei ihnen ist wenig Tempo normal. cut: Paket nach der
// laufenden Datei beenden.
func (s *slowWatch) tick(m slowMark, size int64) (cut bool) {
	if size < tuneSplt || len(s.l) > 0 && (m.at.Sub(s.l[len(s.l)-1].at) > 5*time.Second || m.sum < s.l[len(s.l)-1].sum) {
		s.clear()
	}
	if size < tuneSplt {
		return false
	}
	s.l = append(s.l, m)
	for len(s.l) > 1 && m.at.Sub(s.l[1].at) >= slowFor {
		s.l = s.l[1:]
	}
	first := s.l[0]
	d := m.at.Sub(first.at)
	if d < slowFor {
		return false
	}
	rate := float64(m.sum-first.sum) / d.Seconds()
	if s.trial != trialNone {
		s.outcome = rate
		return true
	}
	s.best = max(s.best, rate)
	mid := s.l[len(s.l)/2] // beide Hälften müssen langsam sein, sonst ist es erst eine kurze Delle
	half := func(a, b slowMark) float64 { return float64(b.sum-a.sum) / max(b.at.Sub(a.at).Seconds(), 1) }
	if s.done || max(half(first, mid), half(mid, m)) >= max(slowRate, s.best/slowFall) {
		return false
	}
	s.done, s.due, s.rate = true, true, rate
	if w := (m.wr - first.wr) + (m.rd - first.rd); w > 0 {
		s.busy = float64(m.wr-first.wr) / float64(w)
	}
	return true
}

// slowWhy: woran es liegt. card: Tempo des Speichers am Handy, 0 = unbekannt. busy:
// so viel der Zeit hielt das Schreiben am PC auf.
func slowWhy(rate, card, busy float64, store string) string {
	s := "Auffällig langsam (" + mbs(rate) + "): "
	switch {
	case busy > 0.5:
		return s + fmt.Sprintf("Das Ziellaufwerk bremst, es schreibt %.0f %% der Zeit", busy*100)
	case card > 0 && card < rate*2:
		return s + store + " im Handy liest selbst nur " + mbs(card)
	case card > 0:
		return s + store + " im Handy schafft " + mbs(card) + ", es liegt an USB, Kabel oder Buchse"
	}
	return s + "Das Handy liefert die Daten so langsam"
}

// storeName: der Speicher, in dem p am Handy liegt.
func storeName(p string) string {
	if adbStoreOf(p) != "/sdcard" {
		return "Die SD-Karte"
	}
	return "Der Speicher"
}

// adbKey: Gemerktes gilt je Handy und Speicher. Eine SD-Karte ist viel langsamer als
// der interne Speicher.
func adbKey(serial, unix string) string {
	if v, ok := strings.CutPrefix(unix, "/storage/"); ok {
		if v, _, _ = strings.Cut(v, "/"); v != "" && v != "emulated" && v != "self" {
			return "adb " + serial + " " + v
		}
	}
	return "adb " + serial
}

func jobsKey(serial string, jobs []adbJob) string {
	k := adbKey(serial, jobs[0].remote)
	for _, j := range jobs[1:] {
		if adbKey(serial, j.remote) != k { // mehrere Speicher gemischt
			return "adb " + serial
		}
	}
	return k
}

// adbReadRate misst am Handy, wie schnell es f von seinem Speicher liest.
func adbReadRate(serial string, f adbFile) float64 {
	n := min(f.size, slowRead) >> 20
	t0 := time.Now()
	out, err := adbRunT(45*time.Second, "-s", serial, "shell", fmt.Sprintf("dd if=%s of=/dev/null bs=1048576 count=%d 2>&1", shq(f.remote), n))
	d := time.Since(t0) - 100*time.Millisecond // so lange braucht schon der Aufruf
	devLog("Lesetempo am Handy: %d MB in %v (%v) %s", n, d.Round(time.Millisecond), err, strings.Join(strings.Fields(out), " "))
	if err != nil || !strings.Contains(out, "copied") && !strings.Contains(out, "records") {
		return 0
	}
	return float64(n<<20) / max(d.Seconds(), 0.05)
}

// plugLog: wann das Handy nach einem Neustart wegen Tempo nicht von selbst wiederkam.
type plugLog []time.Time

const (
	plugMost = 2                // so oft ist in Ordnung
	plugSpan = 10 * time.Minute // in dieser Zeit
)

var plugWait = 30 * time.Second // kommt es bis dahin nicht wieder, war Handarbeit nötig

// add merkt sich einen Fall. true: Es sind zu viele geworden.
func (p *plugLog) add(now time.Time) bool {
	*p = append(slices.DeleteFunc(*p, func(t time.Time) bool { return now.Sub(t) > plugSpan }), now)
	return len(*p) > plugMost
}

// slowBack: Nach einem Neustart wegen Tempo war das Handy nach took wieder da.
func (r *mtpRun) slowBack(took time.Duration) {
	if took < plugWait || !r.plugs.add(time.Now()) || r.slowOff {
		return
	}
	devLog("%d-mal in %v kam das Handy nach einem Neustart wegen Tempo nicht von selbst wieder: ab jetzt nur noch bei Stillstand", len(r.plugs), plugSpan)
	r.set(func() {
		r.slowOff = true
		r.slowNote = "Neustarts wegen langsamen Tempos sind aus: Zu oft musste das Handy danach von Hand umgesteckt werden. Neu gestartet wird erst, wenn gar nichts mehr kommt"
	})
}

// slowCheck sieht nach, woran es liegt, und legt fest, was probiert wird. todo: alle
// Dateien dieser Kopie; gemessen wird an der letzten großen, damit die Probe die
// nächsten Dateien nicht vorab ins Gedächtnis des Handys holt. many: so viele große
// kamen bisher auf einmal.
func (a *app) slowCheck(r *mtpRun, serial string, todo []adbFile, many int, stop func() bool, show func(string, []string)) error {
	s := &r.slow
	s.due = false
	r.set(func() { r.stage = "Auffällig langsam: Medusa misst kurz, wie schnell das Handy selbst liest ..." })
	show(r.view(time.Now()))
	card, name := 0.0, "Der Speicher"
	for i := len(todo) - 1; i >= 0; i-- {
		if f := todo[i]; f.size >= tuneSplt && !exists(f.local) {
			card, name = adbReadRate(serial, f), storeName(f.remote)
			break
		}
	}
	s.why = slowWhy(s.rate, card, s.busy, name)
	devLog("%s (Lesen am Handy %s, Schreiben %.0f %% der Zeit, große auf einmal %d)", s.why, mbs(card), s.busy*100, many)
	s.clear()
	r.set(func() { r.stage, r.act, r.slowNote = "", time.Now(), s.why })
	switch {
	case len(todo) == 0: // nichts mehr zu kopieren
	case many > 1:
		s.one, s.trial = true, trialOne
		r.link.close()
	default:
		return a.slowKick(r, serial, stop, show)
	}
	return nil
}

// slowKick startet die USB-Verbindung neu, wenn das eingeschaltet ist und das Ziel
// nicht selbst bremst.
func (a *app) slowKick(r *mtpRun, serial string, stop func() bool, show func(string, []string)) error {
	s := &r.slow
	if a.cfg.NoAdbKick || r.slowOff || s.busy > 0.5 {
		return nil
	}
	t0 := time.Now()
	if err := a.kickWait(r, serial, "Tempo eingebrochen", stop, show); err != nil {
		return err
	}
	r.slowBack(time.Since(t0))
	s.trial, s.outcome = trialKick, 0
	return nil
}

// kickWait startet die USB-Verbindung neu und wartet, bis das Handy wieder antwortet.
func (a *app) kickWait(r *mtpRun, serial, why string, stop func() bool, show func(string, []string)) error {
	t0 := time.Now()
	r.set(func() { r.stage = why + ", USB-Verbindung wird neu gestartet ..." })
	show(r.view(t0))
	r.link.close()
	adbKick(serial)
	for time.Since(t0) < 20*time.Second && !adbAlive(serial) {
		if stop() {
			return errCancelled
		}
		time.Sleep(300 * time.Millisecond)
		show(r.view(time.Now()))
	}
	if err := a.adbWaitBack(r, serial, stop, show); err != nil {
		return err
	}
	devLog("USB-Neustart (%s), Handy wieder da nach %v", why, time.Since(t0).Round(100*time.Millisecond))
	r.slow.clear()
	r.set(func() {
		r.resets++
		r.last = t0.Format("15:04:05") + ", " + why
		r.stage, r.act = "", time.Now()
		r.left.pause(time.Since(t0))
	})
	return nil
}

// adbKick schaltet das Handy am USB kurz aus und wieder ein. Geht das nicht, baut
// wenigstens adb seine Verbindung neu auf.
func adbKick(serial string) {
	id := usbWhole(usbNodes(), serial)
	err := errUsbNotSeen
	if id != "" {
		if err = usbBounce(id); err != nil && err != errUsbBusy { // der ADB-Dienst hält es womöglich fest
			devLog("USB-Neustart abgelehnt: %v, noch einmal ohne ADB-Dienst", err)
			adbRunT(8*time.Second, "kill-server")
			err = usbBounce(id)
		}
	}
	devLog("USB-Neustart bei USB-Debugging (%s): %v", id, err)
	for _, n := range usbNodes() {
		if n.id == id && n.problem == usbDisabled { // darf auf keinen Fall ausgeschaltet bleiben
			devLog("Handy blieb ausgeschaltet, wieder ein: %v", usbEnable(id))
		}
	}
	if err != nil {
		adbRunT(adbQuick, "-s", serial, "reconnect")
	}
	time.Sleep(time.Second) // bis dahin steht es noch als verbunden in der Liste
}

// usbWhole: die Kennung des ganzen Handys, nicht einer seiner Schnittstellen.
func usbWhole(nodes []usbNode, serial string) string {
	for _, n := range nodes {
		if i := strings.LastIndex(n.id, `\`); serial != "" && i > 0 && strings.EqualFold(n.id[i+1:], serial) && !strings.Contains(strings.ToUpper(n.id), "&MI_") {
			return n.id
		}
	}
	return ""
}

// slowTrialDone: Hat die Probe etwas gebracht?
func (a *app) slowTrialDone(r *mtpRun, serial, key string, tune *phoneTune, stop func() bool, show func(string, []string)) error {
	s := &r.slow
	kind, now := s.trial, s.outcome
	good := now >= s.rate*slowGain
	s.trial, s.outcome = trialNone, 0
	s.clear()
	if kind == trialKick {
		devLog("USB-Neustart wegen Tempo: vorher %s, jetzt %s, hat geholfen: %v", mbs(s.rate), mbs(now), good)
		note := s.why + ". Ein USB-Neustart brachte nichts"
		if good {
			s.done = false // beim nächsten Einbruch wieder
			note = "Tempo war eingebrochen, der USB-Neustart half: vorher " + mbs(s.rate) + ", jetzt " + mbs(now)
		}
		r.set(func() { r.slowNote = note })
		return nil
	}
	s.one = good
	devLog("Große Dateien einzeln: vorher %s, jetzt %s, bleibt einzeln: %v", mbs(s.rate), mbs(now), good)
	if !good {
		return a.slowKick(r, serial, stop, show)
	}
	r.set(func() {
		r.slowNote = "Große Dateien kommen jetzt einzeln: vorher " + mbs(s.rate) + ", jetzt " + mbs(now)
	})
	if t, ok := a.cfg.Tune[key]; ok && tune != nil {
		t.Big.Files = 1
		m := maps.Clone(a.cfg.Tune)
		m[key] = t
		a.cfg.Tune = m
		a.cfg.save()
	}
	return nil
}

// kickField: der Schalter dafür, in allen Fenstern vor dem Kopieren gleich.
func kickField(off *bool) field {
	return field{"Neustart bei Tempoeinbruch", func() string {
		if *off {
			return "aus"
		}
		return "an (Standard)"
	}, func(int) { *off = !*off }, "Nur bei USB-Debugging. an = Bricht das Tempo bei großen Dateien (ab 8 MB) 20 Sekunden lang ein, startet Medusa die USB-Verbindung neu und misst nach. Half es, darf sie das beim nächsten Einbruch wieder. Half es nicht, lässt sie es. Musste das Handy danach öfter als zweimal in 10 Minuten von Hand umgesteckt werden, zählt langsames Tempo nicht mehr. Kommt gar nichts mehr, startet sie immer neu. Dauert die laufende Datei länger als eine Minute, wird sie dafür abgebrochen und neu geholt. Gilt auch beim Messen der Geschwindigkeit."}
}
