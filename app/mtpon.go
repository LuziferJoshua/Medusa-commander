package app

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Das Handy ist über USB-Debugging da, aber nicht als normales Laufwerk (MTP).
// Medusa sucht die Ursache in der Windows-Geräteverwaltung und am Handy, holt
// das Laufwerk möglichst selbst zurück und sagt sonst, woran es liegt.

type usbNode struct {
	id, class, name string
	mtp             bool // der Teil des Handys, aus dem das normale Laufwerk entsteht
	adb             bool // Schnittstelle für USB-Debugging
	problem         int  // Problemcode des Geräte-Managers, 0 = in Ordnung
}

const usbDisabled = 22

func usbIsMtp(class string, compat []string) bool {
	if strings.EqualFold(class, "WPD") {
		return true
	}
	for _, c := range compat {
		c = strings.ToUpper(c)
		if strings.Contains(c, "MS_COMP_MTP") || strings.Contains(c, "CLASS_06&SUBCLASS_01") {
			return true
		}
	}
	return false
}

// usbMtpOf: die MTP-Teile des Handys mit dieser Seriennummer (die ist bei
// Android dieselbe wie bei USB-Debugging). "" = alle Handys. seen: Windows
// kennt das Handy überhaupt.
func usbMtpOf(nodes []usbNode, serial string) (out []usbNode, seen bool) {
	prefix := ""
	for _, n := range nodes {
		if i := strings.LastIndex(n.id, `\`); serial != "" && i > 0 && strings.EqualFold(n.id[i+1:], serial) {
			prefix, seen = strings.ToUpper(n.id[:i]), true
		}
	}
	if prefix == "" {
		serial = "" // Seriennummer in Windows unbekannt: alle Handys ansehen
	}
	for _, n := range nodes {
		if n.mtp && (serial == "" || prefix != "" && strings.HasPrefix(strings.ToUpper(n.id), prefix)) {
			out, seen = append(out, n), true
		}
	}
	return out, seen
}

func usbProblemText(p int) string {
	switch p {
	case usbDisabled:
		return "in Windows ausgeschaltet"
	case 14:
		return "Windows muss neu gestartet werden (Code 14)"
	case 1, 18, 28, 31, 37, 39, 52:
		return fmt.Sprintf("Windows hat keinen passenden Treiber geladen (Code %d)", p)
	}
	return fmt.Sprintf("Windows meldet Fehler Code %d", p)
}

var (
	noMtpHint = make(chan string, 4)
	noMtpMu   sync.Mutex
	noMtpSeen = map[string]*noMtp{}
	mtpNames  []string // bekannte Handys (für usbRepair)
)

type noMtp struct {
	since, fixed time.Time
	told         bool
}

// usbRepair schaltet Handys wieder ein, die nach einem Reset ausgeschaltet
// geblieben sind: das zuletzt notierte, die mit bekanntem Namen und die mit
// USB-Debugging angeschlossenen. Andere ausgeschaltete Geräte bleiben, wie sie sind.
func usbRepair(names []string, serials ...string) {
	nodes, noted := usbNodes(), usbOffNoted()
	mine := map[string]bool{}
	for _, s := range serials {
		l, _ := usbMtpOf(nodes, s)
		for _, n := range l {
			mine[n.id] = true
		}
	}
	for _, n := range nodes {
		if n.problem == usbDisabled && (n.id == noted || n.mtp && (mine[n.id] || slices.Contains(names, n.name))) {
			devLog("Handy war in Windows ausgeschaltet (%s, %s), wieder eingeschaltet: %v", n.name, n.id, usbEnable(n.id))
		}
	}
}

// usbHasMtp liest am Handy, ob die Dateiübertragung an ist.
func usbHasMtp(serial string) (on, known bool) {
	out, err := adbRunT(8*time.Second, "-s", serial, "shell", "getprop", "sys.usb.state")
	return parseUsbState(out, err)
}

func parseUsbState(out string, err error) (on, known bool) {
	s := strings.TrimSpace(out)
	if err != nil || s == "" || strings.ContainsAny(s, " \n") {
		return false, false
	}
	for _, f := range strings.Split(s, ",") {
		if f == "mtp" {
			return true, true
		}
	}
	return false, true
}

// adbNoteNoMtp läuft mit jeder Abfrage der USB-Debugging-Handys (alle paar
// Sekunden): Fehlt das normale Laufwerk, erst still reparieren, dann fragen.
func adbNoteNoMtp(ready []string) {
	noMtpMu.Lock()
	defer noMtpMu.Unlock()
	drive := len(mtpDevices()) > 0 || mtpSetup.Load() // wird gerade eingerichtet: abwarten
	for s := range noMtpSeen {
		if !slices.Contains(ready, s) {
			delete(noMtpSeen, s)
		}
	}
	for _, s := range ready {
		m := noMtpSeen[s]
		if m == nil {
			m = &noMtp{since: time.Now()}
			noMtpSeen[s] = m
		}
		if drive || !adbShowMtp.Load() { // ausgeblendet: Das Laufwerk fehlt niemandem
			m.since = time.Now()
			continue
		}
		if time.Since(m.fixed) > 30*time.Second {
			m.fixed = time.Now()
			usbRepair(mtpNames, s)
		}
		if m.told {
			continue
		}
		wait := 40 * time.Second // so lange darf Windows für das Laufwerk brauchen
		if on, known := usbHasMtp(s); known && !on {
			wait = 5 * time.Second
		}
		if time.Since(m.since) < wait || !mtpMissing() {
			continue
		}
		m.told = true
		devLog("Handy %s: normales Laufwerk fehlt. %s", s, strings.Join(mtpWhy(s), " / "))
		select {
		case noMtpHint <- s:
			wake()
		default:
		}
	}
}

// mtpMissing fragt noch einmal frisch nach, bevor Medusa Alarm schlägt: Im
// Hintergrund und während einer Kopie ruht die normale Abfrage.
func mtpMissing() bool {
	if !Focused.Load() || mtpCopying.Load() || mtpSetup.Load() {
		return false
	}
	n, _ := mtpEnumNow()
	return n == 0
}

var usbOnly noMtp // Handy steckt ohne USB-Debugging, Laufwerk fehlt

// noteNoDrive läuft alle paar Sekunden: Ein Handy ohne USB-Debugging ist
// angesteckt, aber Windows zeigt kein Laufwerk.
func noteNoDrive() {
	noMtpMu.Lock()
	defer noMtpMu.Unlock()
	parts, _ := usbMtpOf(usbNodes(), "")
	if len(parts) == 0 {
		usbOnly = noMtp{}
		return
	}
	if usbOnly.since.IsZero() || len(noMtpSeen) > 0 || len(mtpDevices()) > 0 || mtpCopying.Load() || mtpSetup.Load() {
		usbOnly.since = time.Now()
		return
	}
	if usbOnly.told || time.Since(usbOnly.since) < 40*time.Second || !mtpMissing() {
		return
	}
	usbOnly.told = true
	devLog("Handy ohne Laufwerk: %s", strings.Join(mtpWhy(""), " / "))
	select {
	case noMtpHint <- "":
		wake()
	default:
	}
}

func popNoMtp() (string, bool) {
	select {
	case s := <-noMtpHint:
		return s, true
	default:
		return "", false
	}
}

// mtpWhy nennt den Zustand am Handy und in Windows.
func mtpWhy(serial string) (l []string) {
	if serial != "" {
		switch on, known := usbHasMtp(serial); {
		case known && on:
			l = append(l, "Am Handy: Dateiübertragung ist an")
		case known:
			l = append(l, "Am Handy: Dateiübertragung ist AUS")
		default:
			l = append(l, "Am Handy: Einstellung nicht lesbar")
		}
	}
	parts, seen := usbMtpOf(usbNodes(), serial)
	switch {
	case !seen:
		l = append(l, "In Windows: kein Handy am USB zu sehen")
	case len(parts) == 0:
		l = append(l, "In Windows: Handy ist da, aber ohne Dateiübertragung")
	}
	for _, n := range parts {
		if n.problem == 0 {
			l = append(l, "In Windows: "+n.name+" ist eingeschaltet und in Ordnung")
		} else {
			l = append(l, "In Windows: "+n.name+" – "+usbProblemText(n.problem))
		}
	}
	return l
}

func (a *app) noMtpDialog(serial string) {
	if a.cfg.NoMtpHint {
		return
	}
	head, adb := "Das Handy ist angesteckt, aber Windows zeigt kein Laufwerk. Befund:", ""
	if serial != "" {
		head, adb = "Das Handy ist nur über USB-Debugging da. Befund:", "\n\nÜber „(ADB)“ kannst du auch so kopieren."
	}
	switch a.choose("Normales Handy-Laufwerk (MTP) fehlt",
		head+"\n\n"+
			strings.Join(mtpWhy(serial), "\n")+"\n\n"+
			"Soll Medusa das reparieren? Die USB-Verbindung wird dabei kurz\n"+
			"getrennt und, wenn nötig, der Treiber neu eingerichtet.\n"+
			"Auf dem Handy wird nichts gelöscht."+adb, false, "Reparieren", "So lassen", "Nie fragen") {
	case 0:
		a.mtpRepair(serial)
	case 2:
		a.cfg.NoMtpHint = true
		a.cfg.save()
	}
}

// mtpFind: Medusa > Handy-Laufwerk fehlt.
func (a *app) mtpFind() {
	serial := ""
	for _, s := range adbDeviceStates() {
		if s.state == "device" {
			serial = s.serial
			break
		}
	}
	a.mtpRepair(serial)
}

// mtpRepair geht der Reihe nach durch, was fehlen kann, und prüft nach jedem
// Schritt, ob Windows das Laufwerk zeigt.
func (a *app) mtpRepair(serial string) {
	if mtpCopying.Load() {
		a.message("Handy-Laufwerk", "Gerade läuft eine Kopie vom Handy. Bitte danach noch einmal versuchen.")
		return
	}
	if mtpSetup.Load() {
		a.message("Handy-Laufwerk", "Medusa richtet den Treiber gerade schon neu ein.\nDas Laufwerk sollte gleich erscheinen.")
		return
	}
	var did []string
	found, hang := 0, false
	err := a.busy("Handy-Laufwerk wird gesucht ...", func(stop func() bool, show func(string)) error {
		try := func(limit time.Duration) bool { // kommt das Laufwerk?
			for t0 := time.Now(); !stop(); time.Sleep(time.Second) {
				n, e := mtpEnumNow()
				found, hang = n, e != nil
				if n > 0 && e == nil {
					return true
				}
				if time.Since(t0) >= limit {
					return false
				}
			}
			return false
		}
		step := func(text string, e error) {
			if e != nil {
				text += " – ging nicht: " + firstLine(e.Error())
			}
			did = append(did, text)
			devLog("Reparatur: %s", text)
		}
		if try(0) || stop() {
			return nil
		}
		parts, _ := usbMtpOf(usbNodes(), serial)
		off := false
		for _, n := range parts {
			if n.problem == usbDisabled {
				off = true
				show("Wird in Windows eingeschaltet ...")
				step(n.name+" in Windows wieder eingeschaltet", usbEnable(n.id))
			}
		}
		if off && try(20*time.Second) || stop() {
			return nil
		}
		if serial != "" {
			if on, known := usbHasMtp(serial); known && !on {
				show("Dateiübertragung am Handy wird eingeschaltet ...")
				if mtpSwitchOn(serial, stop) {
					step("Dateiübertragung am Handy eingeschaltet", nil)
					if try(20 * time.Second) {
						return nil
					}
				} else {
					step("Dateiübertragung am Handy einschalten: Das Handy lässt es nicht zu", nil)
				}
			}
		}
		if stop() {
			return nil
		}
		parts, _ = usbMtpOf(usbNodes(), serial)
		for _, n := range parts {
			show("USB-Verbindung wird neu gestartet ...")
			step("USB-Verbindung von "+n.name+" neu gestartet", usbBounce(n.id))
		}
		if len(parts) == 0 || try(20*time.Second) || stop() {
			return nil
		}
		if serial != "" { // der ADB-Dienst startet von selbst wieder
			_, e := adbRunT(8*time.Second, "kill-server")
			step("USB-Debugging-Dienst neu gestartet", e)
		}
		for _, n := range parts {
			show("Treiber wird neu eingerichtet, das kann eine Minute dauern ...")
			step("Treiber von "+n.name+" neu eingerichtet", usbReinstall(n.id))
		}
		try(45 * time.Second)
		return nil
	})
	if err == errCancelled {
		return
	}
	a.drives = listDrives()
	a.reload()
	text := strings.Join(did, "\n")
	if text != "" {
		text = "Versucht:\n" + text + "\n\n"
	}
	if found > 0 && !hang {
		a.message("Handy-Laufwerk", "✔ Das normale Handy-Laufwerk ist da.\n\n"+strings.TrimSpace(text))
		return
	}
	why := mtpWhy(serial)
	devLog("Reparatur ohne Erfolg: %s", strings.Join(why, " / "))
	if hang {
		why = append(why, "Windows bekommt vom Handy keine Antwort")
	}
	a.message("Handy-Laufwerk", "Das normale Laufwerk ist noch nicht da.\n\n"+text+strings.Join(why, "\n")+"\n\n"+
		"Bitte der Reihe nach:\n"+
		"1. Handy abziehen, entsperren, wieder anstecken\n"+
		"2. Von oben nach unten wischen, auf die USB-Meldung tippen\n"+
		"   und „Dateiübertragung“ wählen\n"+
		"3. Hilft das nicht: Handy und Windows neu starten")
}

// mtpSwitchOn stellt die Dateiübertragung über USB-Debugging ein.
func mtpSwitchOn(serial string, stop func() bool) bool {
	for _, cmd := range [][]string{{"setFunctions", "mtp"}, {"setFunction", "mtp", "true"}} { // zweites: ältere Androids
		out, e := adbRunT(8*time.Second, append([]string{"-s", serial, "shell", "svc", "usb"}, cmd...)...)
		devLog("svc usb %v: %q %v", cmd, strings.TrimSpace(out), e) // die Verbindung reißt dabei kurz ab
		for i := 0; i < 8 && !stop(); i++ {
			time.Sleep(time.Second)
			if on, _ := usbHasMtp(serial); on {
				return true
			}
		}
	}
	return false
}
