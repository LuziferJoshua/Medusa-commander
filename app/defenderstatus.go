package app

// defenderInfo fasst zusammen, ob Medusas Ausnahmen beim Kopieren wirken
// können: Echtzeitschutz an? Manipulationsschutz an (blockiert Ausschlüsse)?
// Adminrechte? Und greift ein Test-Ausschluss wirklich?
type defenderInfo struct {
	present   bool
	realtime  bool
	tamper    bool
	admin     bool
	exclWorks bool
}

// defenderStatusView zeigt den Defender-Status und – wichtig – ob Medusas
// Ausschlüsse tatsächlich greifen, mit klarer Handlungsempfehlung.
func (a *app) defenderStatusView() {
	if slowEdition {
		return
	}
	var s defenderInfo
	a.busy("Windows-Defender", func(_ func() bool, show func(string)) error {
		show("Status wird gelesen ...")
		s = defenderStatus()
		return nil
	})
	if !s.present {
		a.message("Windows-Defender",
			"Kein aktiver Windows-Defender gefunden (oder es läuft ein anderes Schutzprogramm).\nDann kann Medusa auch nichts aussetzen.")
		return
	}
	yn := func(ok bool, yes, no string) string {
		if ok {
			return yes
		}
		return no
	}
	body := "Echtzeitschutz:             " + yn(s.realtime, "AN", "aus") + "\n" +
		"Manipulationsschutz:        " + yn(s.tamper, "AN  (blockiert Ausschlüsse!)", "aus") + "\n" +
		"Medusa als Administrator:   " + yn(s.admin, "ja", "NEIN") + "\n" +
		"Medusa-Ausschluss greift:   " + yn(s.exclWorks, "JA – Medusas Kopien werden nicht mitgeprüft", "NEIN") + "\n\n"
	switch {
	case !s.admin:
		body += "➜ Ohne Adminrechte kann Medusa keine Ausschlüsse setzen.\n" +
			"  F2 → Windows-Defender bietet den Neustart als Administrator."
	case s.exclWorks:
		body += "✔ Alles gut: Defender lässt Medusa und beim Kopieren Quelle + Ziel in\n" +
			"  Ruhe. Zum DAUERHAFTEN Behalten eines Tools trotzdem einen festen\n" +
			"  Ausschluss in Windows-Sicherheit → Ausschlüsse setzen (sonst löscht\n" +
			"  Defender es nach dem Kopieren beim nächsten Scan am Ziel wieder)."
	case s.tamper:
		body += "➜ Der MANIPULATIONSSCHUTZ blockiert Medusas Ausschlüsse – deshalb konnte\n" +
			"  der Defender die Datei löschen, obwohl die Option an war.\n" +
			"  Lösung: den Ordner MANUELL in Windows-Sicherheit → Ausschlüsse eintragen,\n" +
			"  oder den Manipulationsschutz vorübergehend ausschalten."
	default:
		body += "➜ Der Ausschluss hat nicht gegriffen. Bitte den Ordner manuell in\n" +
			"  Windows-Sicherheit → Ausschlüsse eintragen."
	}
	if s.admin && s.realtime && a.choose("Windows-Defender – Status", body, false, "OK", "Wirkung messen") == 1 {
		a.message("Windows-Defender – Messung", a.runDefProbe().text())
	} else if !s.admin || !s.realtime {
		a.message("Windows-Defender – Status", body)
	}
}
