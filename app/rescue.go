package app

import (
	"strings"
	"time"
)

// adbDevState: ein per ADB sichtbares Gerät samt Zustand.
type adbDevState struct{ serial, model, state string }

// adbDeviceStates liest `adb devices -l` und liefert ALLE Geräte mit Zustand –
// auch die noch nicht freigegebenen ("unauthorized") und "offline", die bei der
// normalen Geräteliste bewusst weggelassen werden.
func adbDeviceStates() []adbDevState {
	if adbIsOff() || !adbWanted(adbNodes()) {
		return nil
	}
	out, err := adbRunT(adbQuick, "devices", "-l")
	if err != nil {
		return nil
	}
	var res []adbDevState
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		d := adbDevState{serial: f[0], model: f[0], state: f[1]}
		for _, tok := range f[2:] {
			if strings.HasPrefix(tok, "model:") {
				d.model = strings.ReplaceAll(strings.TrimPrefix(tok, "model:"), "_", " ")
			}
		}
		res = append(res, d)
	}
	return res
}

// rescueStatus: „Defektes Display"-Helfer. Prüft, welcher Zustand am USB anliegt,
// und sagt in Klartext, was als Nächstes zu tun ist. Für den Fall „kaputtes
// Display": ein bereits freigegebenes Gerät ist sofort nutzbar; ein noch nicht
// bestätigtes braucht einmal eine Bestätigung am Handy (OTG-Maus/Monitor).
func (a *app) rescueStatus() {
	states := adbDeviceStates()
	var ready, waiting, offline []adbDevState
	for _, s := range states {
		switch s.state {
		case "device":
			ready = append(ready, s)
		case "unauthorized":
			waiting = append(waiting, s)
		default: // offline, no permissions …
			offline = append(offline, s)
		}
	}
	mtpSeen := len(mtpDevices()) > 0

	// Bereit: sofort nutzbar – optional in den Dateiübertragungs-Modus schalten.
	if len(ready) > 0 {
		names := deviceNames(ready)
		body := "✔ Bereit über ADB: " + names + "\n\n" +
			"Links das Gerät öffnen, rechts einen Zielordner auf dem PC,\n" +
			"dann oben „★ GANZES MEDIUM KOPIEREN (alles)“.\n\n" +
			"Soll ich das Handy zusätzlich in den Dateiübertragungs-Modus\n" +
			"schalten (damit es auch im Explorer/als MTP erscheint)?\n" +
			"Hinweis: Die ADB-Verbindung kann dabei kurz neu aufbauen."
		if a.choose("Defektes Display – Handy ist bereit", body, false, "Datenmodus aktivieren", "Nur so lassen") == 0 {
			a.adbForceData(ready[0].serial)
		}
		return
	}

	// Noch nicht freigegeben: Bestätigung am Handy nötig.
	if len(waiting) > 0 {
		a.message("Defektes Display – Handy wartet auf Freigabe",
			"⚠ Android erkannt ("+deviceNames(waiting)+"), aber NOCH NICHT freigegeben.\n\n"+
				"Auf dem Handy erscheint „USB-Debugging zulassen?“. Ohne Display:\n"+
				"• USB-Maus per OTG anschließen (wenn das Display noch Bild zeigt), oder\n"+
				"• Bild per USB-C→HDMI auf einen Monitor legen, dann mit Maus „Immer\n"+
				"  zulassen“ bestätigen.\n\n"+
				"War DIESER PC früher schon bestätigt, hilft oft: USB ab- und wieder\n"+
				"anstecken. Volle Anleitung: Befehle › Defektes Gerät sichern.")
		return
	}

	// Offline: reagiert nicht.
	if len(offline) > 0 {
		a.message("Defektes Display – Gerät offline",
			"Android erkannt ("+deviceNames(offline)+"), reagiert aber nicht (offline).\n\n"+
				"• USB ab- und wieder anstecken\n"+
				"• anderes Kabel / anderen USB-Port probieren (am besten direkt am PC,\n"+
				"  nicht über einen Hub)\n"+
				"• Handy neu starten (sofern möglich)")
		return
	}

	// Kein ADB-Gerät – evtl. nur MTP, sonst Hinweise.
	if mtpSeen {
		a.message("Defektes Display – Gerät als MTP sichtbar",
			"Kein ADB-Gerät, aber ein Gerät ist als MTP/Explorer sichtbar.\n\n"+
				"Du kannst es direkt in der Computer-Ansicht öffnen und mit\n"+
				"„★ GANZES MEDIUM KOPIEREN“ sichern.")
		return
	}
	a.message("Defektes Display – kein Gerät gefunden",
		"Es ist kein Handy erreichbar. Mögliche Ursachen/Schritte:\n\n"+
			"• Am Handy „Dateiübertragung (MTP)“ wählen – ODER USB-Debugging\n"+
			"  aktivieren und diesen PC „Immer zulassen“.\n"+
			"• Bei kaputtem Display: USB-Maus per OTG / Bild per USB-C→HDMI.\n"+
			"• Gesperrt + verschlüsselt ohne PIN: Daten leider nicht lesbar.\n\n"+
			"Volle Anleitung: Befehle › Defektes Gerät sichern.")
}

func deviceNames(d []adbDevState) string {
	var n []string
	for _, s := range d {
		n = append(n, s.model)
	}
	return strings.Join(n, ", ")
}

// adbForceData schaltet das Gerät per ADB in den Dateiübertragungs-Modus (MTP),
// damit es auch im Explorer erscheint. „best effort“: nicht jedes Gerät/Android
// erlaubt das, und die ADB-Verbindung kann dabei kurz neu aufbauen.
func (a *app) adbForceData(serial string) {
	_ = a.busy("Datenmodus aktivieren (ADB) ...", func(stop func() bool, show func(string)) error {
		show("Schalte Handy auf Dateiübertragung (MTP) ...")
		adbRun("-s", serial, "shell", "svc", "usb", "setFunctions", "mtp") // Fehler ignorieren (Verbindung reißt oft kurz ab)
		for i := 0; i < 3 && !stop(); i++ {
			time.Sleep(time.Second)
		}
		return nil
	})
	adbInvalidate("adb://" + serial)
	mtpInvalidate("")
	a.reload()
	a.message("Datenmodus aktivieren (ADB)",
		"Befehl gesendet. Falls das Handy jetzt auch als MTP/Explorer erscheint,\n"+
			"hat es geklappt. Über ADB kannst du es ohnehin bereits sichern.")
}
