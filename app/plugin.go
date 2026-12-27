package app

import (
	"strings"
	"sync/atomic"
	"time"
)

// Beim Anstecken fragt Medusa jedes Mal, ob das Gerät getestet werden soll, auch
// bei schon bekannten. Einmal je Anstecken, und nie während kopiert wird: Dabei
// startet Medusa die USB-Verbindung auch selbst neu.

const (
	plugSettle = 6 * time.Second  // so lange muss ein Handy da sein (erst dann steht fest, über welchen Weg)
	plugGone   = 15 * time.Second // ohne USB-Kennung: so lange weg heißt abgezogen
	plugAllow  = 60 * time.Second // so lange auf „USB-Debugging zulassen“ warten, bevor MTP gefragt wird
	copyRest   = 15 * time.Second // gleich nach einer Kopie zählt noch dazu
)

type plugged struct {
	id          string // USB-Kennung
	since, last time.Time
	asked, away bool
}

// plugWatch merkt sich die angesteckten Handys.
type plugWatch map[string]*plugged

// step: live sind die Handys, die gerade Speicher zeigen, mit ihrer USB-Kennung
// (Seriennummer oder Geräte-Pfad, "" = unbekannt), nodes alles am USB. Zurück
// kommen die frisch angesteckten. Aussetzer, bei denen das Handy am USB bleibt
// (gesperrter Bildschirm, Pause von adb), zählen nicht als neu angesteckt.
func (w plugWatch) step(now time.Time, live map[string]string, nodes []usbNode, waiting bool) (fresh []string) {
	for k, id := range live {
		p := w[k]
		if p == nil {
			p = &plugged{since: now, last: now}
			w[k] = p
		}
		if id != "" {
			p.id = id
		}
	}
	for k, p := range w {
		_, here := live[k]
		if p.id != "" && len(nodes) > 0 {
			if !usbHas(nodes, p.id) {
				p.away = true
				continue
			}
		} else if now.Sub(p.last) > plugGone {
			p.away = true
		}
		if !here {
			continue
		}
		p.last = now
		if p.away {
			*p = plugged{id: p.id, since: now, last: now}
		}
		need := plugSettle
		if waiting && mtpIsPath(k) {
			need = plugAllow
		}
		if !p.asked && now.Sub(p.since) >= need {
			p.asked = true
			fresh = append(fresh, k)
		}
	}
	return fresh
}

func usbHas(nodes []usbNode, id string) bool {
	for _, n := range nodes {
		if strings.EqualFold(n.id, id) || len(n.id) > len(id) && strings.EqualFold(n.id[len(n.id)-len(id)-1:], `\`+id) {
			return true
		}
	}
	return false
}

// plugKeys: die Handys in der Laufwerksliste. waiting: Bei einem fehlt noch die
// Freigabe für USB-Debugging.
func plugKeys(ds []driveInfo) (live map[string]string, waiting bool) {
	live = map[string]string{}
	for _, d := range ds {
		if dev := phoneName(d); dev != "" {
			live[mtpPrefix+dev] = mtpUsbID(dev)
		} else if d.kind == "ADB" && adbIsStorage(d) {
			live[adbPrefix+adbSerial(d.root)] = adbSerial(d.root)
		} else if d.kind == "ADB" && strings.Contains(d.label, "zulassen") {
			waiting = true
		}
	}
	return live, waiting
}

// samePhoneAsked: Dieses MTP-Laufwerk gehört zu einem Handy, nach dem über
// USB-Debugging schon gefragt wurde (adb macht gerade Pause).
func (w plugWatch) samePhoneAsked(key string, nodes []usbNode) bool {
	if !mtpIsPath(key) {
		return false
	}
	var serials []string
	for k, p := range w {
		if strings.HasPrefix(k, adbPrefix) && p.asked && !p.away {
			serials = append(serials, strings.TrimPrefix(k, adbPrefix))
		}
	}
	dev := mtpDeviceName(key)
	return len(serials) > 0 && matchPhones([]string{dev}, serials, nodes, mtpUsbID)[dev] != ""
}

var adbCopying atomic.Bool // Kopie über USB-Debugging läuft

func (a *app) copying() bool {
	return mtpCopying.Load() || adbCopying.Load() || a.jobsActive() > 0
}

// plug ist ein vorgemerktes Handy. busy: Es erschien während einer Kopie.
type plug struct {
	key  string
	busy bool
}

func (a *app) queuePhoneTest(p plug) {
	a.driveMu.Lock()
	a.pendingPhones = append(a.pendingPhones, p)
	a.driveMu.Unlock()
	a.wakeUp()
}

var phoneAsked = map[string]bool{} // in diesem Programmlauf schon gefragt (nur Oberfläche)

// popPhoneTest liefert das nächste Handy, nach dem gefragt werden soll, aber nur,
// wenn gerade nichts läuft. Ein schon bekanntes, das während einer Kopie wieder
// auftauchte, fällt weg.
func (a *app) popPhoneTest() (string, bool) {
	if a.copying() || mtpSetup.Load() || a.hidden {
		return "", false
	}
	a.driveMu.Lock()
	defer a.driveMu.Unlock()
	for len(a.pendingPhones) > 0 {
		p := a.pendingPhones[0]
		a.pendingPhones = a.pendingPhones[1:]
		if p.busy && (phoneAsked[p.key] || a.lastTest(p.key) != "") {
			continue
		}
		phoneAsked[p.key] = true
		return p.key, true
	}
	return "", false
}

// lastTest: Ergebnis des letzten Tests, "" = nie getestet.
func (a *app) lastTest(key string) string {
	if mtpIsPath(key) {
		if t, ok := a.cfg.MtpTest[mtpDeviceName(key)]; ok {
			return "am " + t.Date + ", verträgt " + filesText(t.Files)
		}
		return ""
	}
	if t, ok := a.cfg.AdbTest[adbSerial(key)]; ok {
		return "am " + t.Date + ", " + t.short()
	}
	return ""
}

// phonePlugged fragt nach dem Anstecken.
func (a *app) phonePlugged(key string) {
	live, _ := plugKeys(listDrives())
	if _, here := live[key]; !here {
		return // schon wieder weg
	}
	name, how := mtpDeviceName(key), "normales Handy-Laufwerk (MTP)"
	if !mtpIsPath(key) {
		name, how = adbLabel(adbSerial(key)), "USB-Debugging (ADB)"
	}
	last := a.lastTest(key)
	if last == "" {
		last = "noch nie"
	}
	if a.choose("Handy angesteckt", name+"\nVerbindung:      "+how+"\nZuletzt getestet: "+last+
		"\n\nJetzt einen Geschwindigkeitstest machen? Meist unter einer Minute.\n"+
		"Vom Handy wird nur gelesen, Testdateien löscht Medusa wieder.\n"+
		"Ab "+mbs100+" gibt es danach auch die Medienvorschau.\n"+
		"Bitte das Handy dabei entsperrt lassen.", false, "Testen", "Nein") != 0 {
		return
	}
	if mtpIsPath(key) {
		a.phoneTestAsk(name)
	} else {
		a.adbTestShow(adbSerial(key), name)
	}
}
