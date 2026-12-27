package app

import "strings"

// Erklärungen zu Knöpfen, Eingabefeldern und Listen. Eine letzte Zeile mit ⚠
// nennt die Folgen, wenn etwas schiefgehen oder nicht rückgängig zu machen ist.

const (
	helpEsc  = "Schließt das Fenster. Es ändert sich nichts."
	helpTest = "Startet die Messung. Die Testdateien löscht Medusa danach wieder.\n⚠ Solange bitte nichts anderes am PC machen, sonst stimmen die Werte nicht. Der Test beansprucht das Laufwerk voll."
)

// btnHelps: „Knopf“ oder „Anfang des Fenstertitels|Knopf“. Endet ein Knopf mit
// „(“, folgt noch ein Wert.
var btnHelps = map[string]string{
	"Dateien zeigen": "Zeigt zu jeder Zeile der Zusammenfassung die Dateien. Ein Klick auf die Zeile selbst geht auch.",
	"Abbrechen":      helpEsc,
	"Schließen":      helpEsc,
	"Später":         "Jetzt nicht. Medusa bietet es ein andermal wieder an.",
	"OK":             "Schließt die Meldung.",
	"Start":          helpTest,
	"Testen":         helpTest,
	"Protokoll":      "Zeigt die Liste aller Fehler und Pausen dieser Kopie.",
	"Übertragen":     "Kopiert die Dateien vom PC auf das Handy.\n⚠ Das Handy solange nicht abziehen, sonst fehlt am Ende etwas.",

	"Vorschau-Speicher|Leeren":                         "Löscht alle gespeicherten Vorschaubilder. Deine eigenen Dateien bleiben unberührt, Medusa malt die Bilder bei Bedarf neu.",
	"Vorschau-Speicher|Ausschalten und leeren":         "Löscht alle gespeicherten Vorschaubilder und legt keine neuen mehr auf der Platte ab. Die Vorschau gibt es weiterhin, sie dauert nur beim nächsten Mal wieder länger.",
	"Vorschau-Speicher|Einschalten":                    "Fertige Vorschaubilder bleiben ab jetzt auf der Platte und sind beim nächsten Mal sofort da.",
	"Medusa Commander|Ja":                              "Beendet das Programm ganz, auch unten im Infobereich.\n⚠ Laufende und wartende Aufträge werden abgebrochen. Beim nächsten Start desselben Auftrags macht Medusa dort weiter.",
	"Medusa Commander|Nein":                            "Medusa bleibt offen, alles läuft weiter.",
	"Löschen|Löschen":                                  "Löscht das Markierte so, wie es darüber eingestellt ist.",
	"Löschen|Direkt löschen":                           delWipeHelp,
	"Abbrechen|Abbrechen":                              "Bricht den Auftrag ab. Fertig kopierte Dateien bleiben am Ziel, die angefangene wird entfernt.",
	"Abbrechen|Weiterlaufen":                           "Der Auftrag läuft weiter.",
	"Ganzes Medium kopieren|OK":                        "Schließt den Hinweis, kopiert wird noch nichts.",
	"Jetzt kopieren":                                   "Kopiert den ganzen Speicher in den Ordner der anderen Spalte.",
	"Zu lange Namen|Name ändern":                       "Öffnet das Feld für den neuen Namen der gewählten Datei.",
	"Linux-Partition|Nein, nur lesen":                  "Es ändert sich nichts. Ansehen und mit F5 herauskopieren geht weiterhin.",
	"Linux-Partition|Ja, schreiben":                    "Kopieren, Umbenennen, Ordner anlegen und Löschen gehen dann auch auf dieser Partition, bis du Medusa beendest.\n⚠ Medusa schreibt direkt auf die Platte. Geht dabei etwas schief, können alle Daten darauf verloren sein. Gelöschtes kommt nicht in den Papierkorb.",
	"Zu lange Namen|Alle automatisch kürzen":           "Schneidet bei jeder Datei hinten nur so viel ab wie nötig, die Endung bleibt. Entsteht zweimal derselbe Name, kommt eine Nummer dazu. Kopiert wird dabei noch nichts.",
	"Zu lange Namen|Alle kopieren":                     "Kopiert alle umbenannten Dateien, eine nach der anderen.\n⚠ Auch die Originale bekommen dabei den neuen Namen. Medusa merkt sich die alten nicht.",
	"Zielordner liegt zu tief|Alle automatisch kürzen": "Schneidet bei jeder Datei hinten so viel vom Namen ab, dass sie am Ziel hineinpasst. Du siehst die neuen Namen danach in der Liste, kopiert wird erst auf Knopfdruck.",
	"Zielordner liegt zu tief|Einzeln entscheiden":     "Öffnet die Liste. Dort kannst du jede Datei selbst umbenennen oder auslassen.",
	"Zielordner liegt zu tief|Alle überspringen":       "Diese Dateien werden nicht kopiert, die Originale bleiben unverändert. Du kannst später in einen Ordner kopieren, der weiter oben liegt.",
	"Zu lange Namen|Auslassen":                         "Lässt die gewählte Datei aus: Sie wird nicht umbenannt und nicht kopiert. Noch einmal drücken nimmt sie wieder dazu.",
	"Zu lange Namen|Doch nehmen":                       "Nimmt die ausgelassene Datei wieder in die Liste.",
	"Zu lange Namen|Schließen":                         "Schließt die Liste. Was schon läuft oder wartet, wird noch fertig kopiert.",
	"Zu lange Namen|Jetzt kopieren":                    "Kopiert diese Dateien jetzt im Hintergrund, eine nach der anderen.",
	"Zu lange Namen|Zurück zur Liste":                  "Die Liste bleibt offen.",
	"Zu lange Namen|Verwerfen":                         "Diese Dateien werden nicht umbenannt und nicht kopiert.",
	"Umbenennen":                                       "Gibt allen Dateien die gezeigten Namen.\n⚠ Medusa merkt sich die alten Namen nicht. Rückgängig machen geht nicht.",
	"Wiederholen":                                      "Holt nur die Dateien nach, die noch fehlen.",
	"Beenden":                                          "Belässt es dabei. Welche Dateien fehlen, steht in der Liste am Ziel.",
	"Alle Dateien":                                     "Sichert den ganzen Speicher so vollständig wie möglich, mit denselben Ordnern wie am Handy.",
	"Nur Medien":                                       "Sichert Bilder, Videos, Audio, Dokumente, Messenger und mehr. Was davon, wählst du im nächsten Fenster. Dort lässt sich auch „Dateien sortieren“ einschalten.",
	"Ordner auswählen":                                 "Zeigt die Ordner des Handys zum Anhaken.",
	"Umziehen":                                         "Verschiebt die Dateien von früher in die neuen Ordner. Gelöscht wird dabei nichts.",
	"So lassen":                                        "Es bleibt, wie es ist.",
	"Normal sichern":                                   "Kopiert direkt in den gewählten Ordner, ohne eigenes Archiv für dieses Gerät.",
	"Archiv anlegen":                                   "Legt einen Ordner mit dem Namen des Geräts an. Beim nächsten Mal kommt nur dazu, was neu ist.",
	"Archiv aktualisieren":                             "Kopiert nur neue und geänderte Dateien in das Archiv dieses Geräts.",
	"Dauerhaft aus":                                    "Medusa startet adb.exe nicht mehr. Handys gehen dann nur noch über das normale Handy-Laufwerk (MTP). Wieder einschalten: Medusa-Menü, MTP-Einstellungen.",
	"Neue Ordnung|Abbrechen":                           "Bricht ab, es wird nichts kopiert.",
	"Dieses Laufwerk":                                  "Testet nur das Laufwerk, das in der aktiven Spalte offen ist.",
	"Alle Laufwerke":                                   "Testet ein Laufwerk nach dem anderen.\n⚠ Bei mehreren großen Platten dauert das über eine Stunde.",
	"Jetzt optimieren":                                 "Misst einmal alle eingebauten Laufwerke, etwa 1 bis 2 Minuten je Platte.",
	"Schnell":                                          "Misst in etwa einer Minute, wie viele Dateien gleichzeitig am schnellsten sind.",
	"Ausführlich":                                      "Misst dazu, wann die Platte beim Schreiben einbricht. Das dauert bis zu 20 Minuten.\n⚠ Dabei werden bis zu 100 GB geschrieben und wieder gelöscht. USB-Sticks und Speicherkarten nutzt das unnötig ab.",
	"Neues Laufwerk|Nein":                              "Kein Test. Medusa kopiert auf dieses Gerät vorsichtig, eine Datei nach der anderen, und merkt sich das.",
	"Laufwerk angesteckt|Nein":                         "Kein neuer Test, die gemerkten Werte gelten weiter.",
	"Handy angesteckt|Nein":                            "Kein Test. Kopieren geht auch so.",
	"Datenmodus aktivieren":                            "Schaltet am Handy die Dateiübertragung ein, obwohl der Bildschirm nicht geht.\n⚠ Die Verbindung bricht dabei kurz ab. Meldet sich das Handy nicht zurück, einmal neu anstecken.",
	"Nur so lassen":                                    "Es bleibt bei USB-Debugging, Kopieren geht auch damit.",
	"Defekte retten":                                   "Liest die defekten Dateien noch einmal und nimmt alles, was die Platte noch hergibt. Unlesbare Stellen bleiben leer.\n⚠ Das strengt eine kranke Platte an. Zuerst alles Gesunde kopieren.",
	"Retten":                                           "Fängt an. Mit Esc hörst du auf, fertige Dateien bleiben.",
	"Kopie anlegen":                                    "Liest das Video durch und schreibt daneben eine neue Datei mit allem, was noch in Ordnung ist. Das Original bleibt unverändert.",
	"Vorbild auswählen":                                "Zeigt die heilen Videos aus diesem Ordner und aus der anderen Spalte.",
	"Überspringen":                                     "Dieses Video bleibt, wie es ist.",
	"Reparieren":                                       "Trennt die USB-Verbindung kurz und richtet, wenn nötig, den Windows-Treiber des Handys neu ein. Auf dem Handy wird nichts gelöscht.\n⚠ Nicht während einer anderen Kopie vom selben Handy.",
	"Nie fragen":                                       "Medusa zeigt diesen Hinweis nicht mehr. Reparieren geht weiter über das Medusa-Menü.",
	"Dateiübertragung|Ja,":                             "Nach einem Neustart der USB-Verbindung macht Medusa von selbst weiter.\n⚠ Stimmt das nicht, wartet Medusa nach einem Neustart vergeblich auf das Handy.",
	"Dateiübertragung|Nein":                            "Nach jedem Neustart der USB-Verbindung bittet Medusa dich, am Handy „Dateiübertragung“ zu wählen.",
	"Vergessen":                                        "Nimmt den Netzwerkordner aus der Liste und löscht die gespeicherte Anmeldung. Die Dateien dort bleiben.",
	"Behalten":                                         "Der Netzwerkordner bleibt in der Liste.",
	"Adresse selbst eingeben":                          "Für Computer, die sich nicht von selbst melden: IP-Adresse oder Name eintippen.",
	"Übernehmen (":                                     "Medusa gibt bei diesem Handy ab jetzt so viele Dateien auf einmal in Auftrag.",
	"Meine behalten (":                                 "Es bleibt bei deiner Zahl. Das Ergebnis des Tests merkt sich Medusa trotzdem.",
	"Kopieren":                                         "Kopiert ohne Test mit deinen Werten.",
	"Optimale Werte":                                   "Kopiert mit den Werten, die im Test am schnellsten waren, getrennt für kleine und große Dateien.",
	"Meine Einstellung":                                "Fragt nach deinen eigenen Werten und kopiert damit.",
	"START":                                            "Beginnt jetzt mit dem Einsortieren.",
	"Sortieren (verschieben)|START":                    "Verschiebt die Dateien jetzt in die neuen Ordner.\n⚠ Am alten Platz sind sie danach weg. Die alte Ordnung lässt sich nicht wiederherstellen.",

	"Weiter":          "Zeigt den nächsten Schritt. Gelöscht wird noch nichts.",
	"Einzeln wählen":  "Zeigt eine Gruppe nach der anderen, und du bestimmst, welche Datei bleibt. Mit Esc kannst du jederzeit aufhören.",
	"Liste ansehen":   "Zeigt alle gefundenen Gruppen mit Datum und Ort. Danach geht es hier weiter.",
	"Alle nach Regel": "Die Regel entscheidet für alle Gruppen. Vor dem Löschen fragt Medusa noch einmal.",
	"In Papierkorb":   "Verschiebt die Kopien in den Papierkorb. Die Datei, die bleiben soll, wird vorher noch einmal geprüft.\n⚠ Passen sie nicht in den Papierkorb, fragt Windows, ob endgültig gelöscht werden soll. Dann besser Nein wählen.",

	"⚠ Windows-Defender|Einschalten":             "Defender prüft beim Kopieren mit Medusa nicht mehr mit. Das ist deutlich schneller.\n⚠ Auch Schadprogramme in den kopierten Dateien fallen dann nicht auf. Nur für eigene Dateien.",
	"⚠ Windows-Defender|Ohne weiter":             "Kopiert mit voller Prüfung durch Defender. Sicherer bei fremden Dateien, aber langsamer.",
	"⚠ Windows-Defender|Nicht mehr fragen":       "Kopiert mit Prüfung und zeigt diese Frage nie wieder. Einschalten geht weiter über das Medusa-Menü.",
	"⚠ Windows-Defender|Abbrechen":               "Bricht ab, es wird nichts kopiert.",
	"Windows-Defender beschleunigen|Einschalten": "Trägt Medusa bei Defender als Ausnahme ein. Quelle und Ziel sind nur während einer Kopie ausgenommen.\n⚠ Schadprogramme fallen beim Kopieren mit Medusa dann nicht auf. Beim Öffnen einer Datei prüft Defender normalerweise trotzdem.",
	"Windows-Defender|Ausschalten":               "Entfernt alle Ausnahmen wieder. Defender prüft dann auch bei Medusa jede Datei, das Kopieren wird langsamer.",
	"Windows-Defender|Anlassen":                  "Die Beschleunigung bleibt eingeschaltet.\n⚠ Vor dem Kopieren fremder Dateien besser ausschalten.",
	"Wirkung messen":                             "Misst etwa eine Minute lang, ob die Ausnahme wirklich wirkt.",
	"Neu starten":                                "Schließt Medusa und startet es mit Administratorrechten neu. Windows fragt dabei nach deiner Zustimmung.",
	"Eintragen":                                  "Gibt dir und den Administratoren Leserecht auf diese Dateien. Der Inhalt ändert sich nicht.\n⚠ Medusa nimmt das später nicht zurück. Bei Dateien, die absichtlich vor anderen geschützt sind, besser lassen.",
	"Künftig automatisch":                        "Trägt fehlende Leserechte ab jetzt ohne Nachfrage ein. Abschalten: Kopier-Einstellungen, Leserechte freischalten.\n⚠ Windows- und Programmordner bleiben geschützt, alle anderen Dateien nicht.",
}

// btnHelp: die Erklärung zum Knopf name im Fenster title.
func btnHelp(title, name string) string {
	best, help := -1, btnHelps[name]
	for k, h := range btnHelps {
		t, b, both := strings.Cut(k, "|")
		if !both {
			t, b = "", k
		}
		ok := b == name || (strings.HasSuffix(b, "(") || strings.HasSuffix(b, ",")) && strings.HasPrefix(name, b)
		if ok && len(t) > best && (t == "" || strings.HasPrefix(title, t) || strings.Contains(title, ": "+t)) {
			best, help = len(t), h
		}
	}
	return help
}

// inputHelps: Anfang der Beschriftung eines Eingabefelds.
var inputHelps = map[string]string{
	"Passwort vom Vertreiber:":   "Das Passwort bekommst du von dem, der dir Medusa gegeben hat. Es wird nur einmal gebraucht. Esc beendet Medusa.",
	"Master-Developer-Passwort:": "Nach zehn falschen Eingaben hilft nur noch dieses Passwort. Frag den Entwickler. Esc beendet Medusa.",
	"Neuer Name":                 "Der Name darf keines dieser Zeichen enthalten: \\ / : * ? \" < > |\n⚠ Die Endung (zum Beispiel .jpg) stehen lassen. Ohne sie weiß Windows nicht, womit die Datei geöffnet wird.",
	"Name des neuen Ordners":     "Der Ordner entsteht in der aktiven Spalte.",
	"Name oder Muster":           "* steht für beliebig viele Zeichen, ? für eines. Ohne * wird überall im Namen gesucht.",
	"Dateiname":                  "Name der neuen Textdatei mit Endung, zum Beispiel notiz.txt.",
	"Muster":                     "* steht für alles. Beispiel: *.jpg wählt alle JPG-Bilder.",
	"z. B. 100 MB":               "Zahl mit Einheit: K, MB oder GB. Leer lassen heißt, die Größe ist egal.",
	"TT.MM.JJJJ":                 "Zum Beispiel 24.12.2026. Leer lassen heißt, das Datum ist egal.",
	"Größe des Kopierauftrags":   "So viel willst du kopieren. Medusa rechnet daraus die Dauer aus.",
	"Endungen mit Komma":         "Nur Dateien mit diesen Endungen vergleichen, zum Beispiel psd,ai,indd.",
	"Einsortieren nach":          "Vollständiger Pfad, zum Beispiel F:\\Sortiert. Fehlt der Ordner, legt Medusa ihn an.",
	"Bausteine in {}":            "{art} {jahr} {quartal} {monat} {woche} {tag}, bei Musik {kuenstler} {album} {genre} {mjahr}. Beispiel: {jahr}/{art}",
	"IP-Adresse":                 "Zum Beispiel 192.168.1.20 oder der Name, den der andere Computer in den Windows-Einstellungen trägt.",
	"Benutzername":               "Der Name, mit dem du dich an dem anderen Computer anmeldest. Bei einem Microsoft-Konto die E-Mail-Adresse.",
	"Kennwort":                   "Medusa legt das Kennwort nur im geschützten Windows-Speicher für Anmeldungen ab, nie in einer eigenen Datei.\n⚠ Eine PIN genügt nicht, es muss das richtige Kennwort sein.",
	"Alles sichern":              "Ordner auf dem PC, in den alles vom Gerät kommt. Medusa legt darin die Ordner des Geräts an.",
	"Komplett-Backup":            "Ordner auf dem PC für das Backup des iPhones oder iPads.",
	"Gemeinsamer Name":           "Steht hier „Urlaub“, heißen die Dateien danach Urlaub1, Urlaub2 und so weiter. Leer lassen behält die Namen und hängt nur die Nummer an.",
	"Zielordner":                 "Ordner auf dem PC. Fehlt er, legt Medusa ihn an.",
}

func inputHelp(label string) string {
	label = strings.TrimSpace(label)
	for k, h := range inputHelps {
		if strings.HasPrefix(label, k) {
			return h
		}
	}
	switch {
	case strings.Contains(label, "Gemeinsamer Name"):
		return inputHelps["Gemeinsamer Name"]
	case strings.HasSuffix(label, "nach:"):
		return inputHelps["Zielordner"]
	}
	return ""
}

// listHelps: Anfang des Titels einer Liste. Gilt für jede Zeile ohne eigene
// Erklärung.
var listHelps = map[string]string{
	"Laufwerk links":   "Doppelklick öffnet das Laufwerk in der linken Spalte. F5 kopiert seinen ganzen Inhalt in den Ordner der rechten Spalte.",
	"Laufwerk rechts":  "Doppelklick öffnet das Laufwerk in der rechten Spalte. F5 kopiert seinen ganzen Inhalt in den Ordner der linken Spalte.",
	"Arbeitsverlauf":   "Doppelklick öffnet diesen Ordner.",
	"Gruppe":           "Doppelklick: Diese Datei bleibt, die anderen der Gruppe merkt Medusa zum Löschen vor. Entf überspringt die Gruppe. Gelöscht wird erst am Ende nach einer Rückfrage.\n⚠ Vorsicht bei Sicherungen: Liegt eine der Dateien in deiner Sicherung, soll sie dort doppelt sein.",
	"Warteschlange":    "Doppelklick zeigt den Auftrag mit Fortschritt. Entf bricht ihn ab oder nimmt ihn aus der Liste.",
	"Netzwerk":         "Doppelklick öffnet diesen Computer oder gemerkten Ordner. ★ = schon einmal geöffnet, mit Entf vergessen.",
	"Zu lange Namen":   "Doppelklick auf den Namen öffnet das Feld für den neuen Namen. Danach erscheint daneben der Knopf Kopieren. Es wird immer nur eine Datei auf einmal kopiert, die nächsten warten.\n⚠ Beim Kopieren bekommt auch das Original den neuen Namen.",
	"Welche Dateien?":  "Doppelklick zeigt die Dateien dazu.",
	"Dateien: ":        "Diese Datei zählt zu der Zeile, die oben steht. Esc geht zurück.",
	"Durchnummerieren": "In dieser Reihenfolge bekommen die Dateien ihre Nummern.",
}

func listHelp(title, item string) string {
	if h := menuHelp(item); h != "" {
		return h
	}
	for k, h := range listHelps {
		if strings.HasPrefix(title, k) {
			return h
		}
	}
	switch {
	case strings.Contains(title, " Treffer"):
		return "Doppelklick springt zu dieser Datei."
	case title != "" && title != "Medusa":
		return "Doppelklick öffnet diesen freigegebenen Ordner."
	}
	return ""
}

// startHelp: Enter und Esc unter einem Formular oder Eingabefeld.
func startHelp(enter string) string {
	switch enter {
	case "speichern", "OK", "anwenden":
		return "Übernimmt die Werte und schließt das Fenster."
	case "START", "Test starten":
		return "Es geht sofort los."
	case "suchen":
		return "Beginnt mit der Suche. Dabei wird nur gelesen."
	}
	return "Übernimmt die Werte und zeigt den nächsten Schritt."
}
