package app

import (
	"strings"

	"github.com/mattn/go-runewidth"
)

// menuHelps erklärt die Menüpunkte. Endet ein Name mit „:“ oder „→“, folgt im
// Menü noch der eingestellte Wert, dann gilt nur der Anfang.
var menuHelps = map[string]string{
	// Menüzeile
	"Links":   "Ansicht, Sortierung und Laufwerk der linken Spalte.",
	"Rechts":  "Ansicht, Sortierung und Laufwerk der rechten Spalte.",
	"Dateien": "Kopieren, Löschen, Umbenennen und Markieren in der aktiven Spalte.",
	"Befehle": "Suchen, Vergleichen, Aufräumen und Handys sichern.",
	"Medusa":  "Laufwerke messen und alles einstellen: Kopieren, Handy, Defender, Töne und Hintergrund.",

	// Zeile „Größe“ oder „Auflösung“ in den ★-Ansichten
	"Alle Dateien (": "Zeigt wieder alles.",
	"Sehr klein:":    "Zeigt nur diese Dateien.",
	"Klein:":         "Zeigt nur diese Dateien.",
	"Mittel:":        "Zeigt nur diese Dateien.",
	"Groß:":          "Zeigt nur diese Dateien.",
	"Sehr groß:":     "Zeigt nur diese Dateien.",
	"Unbekannt:":     "Bei diesen Bildern konnte Medusa die Auflösung nicht lesen, zum Beispiel bei Vektorgrafiken oder beschädigten Dateien.",
	salvMenu:         "Liest Dateien mit Lesefehlern Stück für Stück und nimmt alles, was noch geht. Die Kopie kommt in den Ordner der anderen Spalte.",

	// Links und Rechts
	"Kurz (nur Namen)":              "Zeigt nur die Namen, dafür in mehreren Spalten nebeneinander. So passen mehr Dateien auf den Bildschirm.",
	"Große Symbole":                 "Zeigt Bilder und Dokumente als Vorschaubilder. Größe: Regler unter den Symbolen oder Strg+Scrollrad.",
	"Voll (Name, Typ, Größe ...)":   "Zeigt zu jeder Datei auch Typ, Größe, Datum und Uhrzeit.",
	"Verzeichnisbaum":               "Zeigt die Ordner als Baum zum Auf- und Zuklappen. Noch einmal wählen schaltet zurück.",
	"Info":                          "Zeigt in dieser Spalte Angaben zum Laufwerk statt der Dateien. Noch einmal wählen schaltet zurück.",
	"Name":                          "Sortiert die Liste nach dem Namen.",
	"Erweiterung":                   "Sortiert nach der Dateiendung. Gleiche Dateiarten stehen dann beieinander.",
	"Zeit":                          "Sortiert nach dem Änderungsdatum.",
	"Größe":                         "Sortiert nach der Dateigröße.",
	"Unsortiert":                    "Zeigt die Dateien in der Reihenfolge, in der das Laufwerk sie liefert.",
	"Neu einlesen":                  "Liest den Ordner neu ein, falls sich etwas geändert hat. Auch ein Handy wird dabei wirklich neu gelesen.",
	"Laufwerk ...":                  "Wählt ein anderes Laufwerk für diese Spalte.",
	"Laufwerksübersicht":            "Zeigt alle Laufwerke und angeschlossenen Handys mit Belegung und Tempo.",
	"Arbeitsverlauf ...":            "Die letzten 10 Ordner, in denen du etwas kopiert, verschoben, gelöscht oder sortiert hast. Auswählen springt dorthin.",
	"Netzwerk: Computer suchen ...": "Öffnet gemerkte Netzwerkordner oder sucht andere Computer im Heimnetz.",

	// Dateien
	"Hilfe":                      "Zeigt die Tasten und was sie tun.",
	"Ansehen":                    "Zeigt die Datei an. Bei einem Ordner berechnet Medusa die Größe.",
	"Bearbeiten":                 "Öffnet die Datei im Editor, um sie zu ändern.",
	"Kopieren":                   "Kopiert das Markierte in den Ordner der anderen Spalte. Das Original bleibt.",
	"Umbenennen/Verschieben":     "Verschiebt das Markierte in die andere Spalte. Am alten Ort ist es danach weg. Mit einem neuen Namen als Ziel wird umbenannt.",
	"Ordner anlegen":             "Legt in der aktiven Spalte einen neuen Ordner an.",
	"Löschen":                    "Löscht das Markierte. Medusa fragt vorher: Papierkorb oder direkt löschen. Umstellen lässt sich das im Medusa-Menü.\n⚠ Auf USB-Sticks, Speicherkarten und Netzlaufwerken gibt es keinen Papierkorb. Dort ist es endgültig weg.",
	"Umbenennen (ein Eintrag)":   "Gibt der Datei oder dem Ordner unter dem Cursor einen neuen Namen.",
	"Durchnummerieren ...":       "Hängt an die Namen der gewählten Dateien laufende Nummern an, zum Beispiel Bild1, Bild2. Die Reihenfolge wählst du vorher.\n⚠ Die alten Namen lassen sich nicht zurückholen.",
	"Attribute ändern ...":       "Macht Dateien schreibgeschützt oder versteckt, oder hebt das wieder auf.\n⚠ Bei Dateien von Windows bitte nichts ändern.",
	"Senden an ...":              "Schickt das Markierte als E-Mail-Anhang oder an ein Ziel aus dem Windows-Menü „Senden an“.",
	"Eigenschaften":              "Zeigt Größe, Datum und Attribute. Bei Ordnern auch, wie viele Dateien darin liegen.",
	"Alles markieren":            "Markiert alle Dateien und Ordner in dieser Spalte, zum Kopieren, Verschieben oder Löschen. Die Verknüpfungen von Medusa (mit » davor), Laufwerke und Verweise auf andere Ordner bleiben frei.",
	"Alle Markierungen aufheben": "Nimmt in dieser Spalte jede Markierung weg. An den Dateien ändert sich nichts.",
	"Gruppe markieren":           "Markiert alle Einträge, die zu einem Muster passen, zum Beispiel *.jpg für alle JPG-Bilder.",
	"Markierung aufheben":        "Nimmt die Markierung bei allen Einträgen weg, die zu einem Muster passen.",
	"Markierung umkehren":        "Markiertes wird frei und Freies wird markiert.",
	"Beenden":                    "Schließt den Medusa Commander.",

	// Befehle
	"Warteschlange":                             "Zeigt laufende und wartende Kopieraufträge. Dort kannst du sie ansehen oder abbrechen.",
	"Datei suchen":                              "Sucht im aktuellen Ordner samt Unterordnern nach Name, Größe und Datum.",
	"Ordner vergleichen (markieren)":            "Vergleicht die Dateien der beiden offenen Ordner und markiert, was drüben fehlt oder dort älter ist. Unterordner werden nicht verglichen.",
	"Gerät komplett sichern (ADB/MTP) ...":      "Kopiert alles vom geöffneten Handy oder Tablet auf den PC. Vorher das Gerät in einer Spalte öffnen, in der anderen den Zielordner.",
	"Defektes Display: Handy-Status prüfen ...": "Zeigt, ob der PC ein angeschlossenes Handy erkennt und was du als Nächstes tun kannst. Gedacht für Handys mit kaputtem Bildschirm.",
	"Defektes Gerät sichern (Anleitung) ...":    "Erklärt Schritt für Schritt, wie du Daten von einem beschädigten Handy rettest.",
	"Windows-Defender: Status prüfen ...":       "Zeigt, ob der Defender läuft und ob er Medusa wirklich in Ruhe lässt.",
	"Duplikate finden ...":                      "Sucht doppelte Dateien. Erst nach gleicher Größe, dann wird der Inhalt verglichen. Du entscheidest, was gelöscht wird, und alles kommt nur in den Papierkorb.",
	musicMenu:                                   "Sucht im offenen Ordner und allen Unterordnern nur nach Musik und ordnet sie in der anderen Spalte nach Genre, Künstler und Album, so wie es in den Dateien steht. Alles andere bleibt liegen.",
	filmMenu:                                    "Sucht im offenen Ordner und allen Unterordnern nur nach großen Videos ab 300 MB und legt sie in der anderen Spalte in den Ordner Filme. Serien, Aufnahmen von Kamera und Handy und alles andere bleiben liegen.",
	videoMenu:                                   "Sucht im offenen Ordner und allen Unterordnern nur nach Videos, egal wie groß, und ordnet sie in der anderen Spalte nach Jahr, Serien in eigene Ordner. Alles andere bleibt liegen.",
	onlyMenu:                                    "Öffnet eine Auswahl: nur Musik, Filme, Serien, Videos, Bilder oder Dokumente einsortieren. Alles andere bleibt liegen.",
	picMenu:                                     "Sucht im offenen Ordner und allen Unterordnern nur nach Bildern und ordnet sie in der anderen Spalte nach dem Jahr der Aufnahme. Alles andere bleibt liegen.",
	docMenu:                                     "Sucht im offenen Ordner und allen Unterordnern nur nach Dokumenten und PDFs und ordnet sie in der anderen Spalte nach Jahr. Alles andere bleibt liegen.",
	seriesMenu:                                  "Sucht im offenen Ordner und allen Unterordnern nur nach Serien und legt jede in der anderen Spalte in einen Ordner mit ihrem Namen. Alles andere bleibt liegen.",
	"Dateien sortieren ...":                     "Ordnet Bilder, Videos, Musik, Dokumente, Archive und mehr in Ordner nach Art und Jahr, auf Wunsch auch nach Herkunft wie WhatsApp oder Kamera. Vorher siehst du, was wohin kommt.",
	"Geschwindigkeit hochrechnen ...":           "Schätzt aus dem Autotest, wie lange eine Kopie mit Medusa und mit dem Windows-Explorer dauert.",
	"Fenster tauschen":                          "Tauscht die linke und die rechte Spalte.",
	"Fenster aus/ein":                           "Blendet beide Spalten aus, man sieht dann nur den Hintergrund. Noch einmal bringt sie zurück.",

	// Medusa
	"Autotest: Laufwerk kalibrieren":                                    "Misst in ein bis zwei Minuten, wie viele Dateien gleichzeitig auf diesem Laufwerk am schnellsten sind. Testdateien werden wieder gelöscht.",
	"Dauertest: Cache-Einbruch messen":                                  "Schreibt bis zu 100 GB am Stück und misst, wann die Platte langsam wird und wie lange sie sich erholen muss. Dauert 12 Minuten oder länger.\n⚠ Bitte nicht bei USB-Sticks und nicht ständig bei SSDs: So viel Schreiben nutzt sie ab.",
	"Vollständiger Test (Auto + Dauer): dieses oder alle Laufwerke ...": "Macht erst den Autotest und dann den Dauertest, für ein Laufwerk oder für alle.\n⚠ Schreibt bis zu 100 GB je Laufwerk und löscht sie wieder. Dauert je Platte bis zu 20 Minuten.",
	"Ganzes Laufwerk kopieren":                                          "Öffnet die Laufwerksliste. Dort Laufwerk auswählen und F5 drücken: Der ganze Inhalt kommt in den Ordner der anderen Spalte.",
	"Kopier-Einstellungen":                                              "Startwerte für neue Kopien, zum Beispiel Dateien gleichzeitig, Einbruchschutz, Tempolimit und Kopie prüfen. Zu jeder Zeile gibt es eine eigene Erklärung.",
	"Lauftext und Spalten: Tempo, Schrittweite ...":                     "Stellt ein, wie schnell lange Dateinamen durchlaufen und wie breit die Spalten sind.",
	"MTP-Einstellungen (Handy):":                                        "Regelt das Kopieren vom Handy: Dateien gleichzeitig, Wartezeiten und wann Medusa den USB-Anschluss neu startet.\n⚠ Falsche Werte machen das Kopieren langsam oder unsicher. Ist etwas verstellt: 1 Datei gleichzeitig und Abwarten AN sind immer richtig.",
	"Handy testen: Geschwindigkeit, Dateien gleichzeitig ...":           "Misst mit Dateien vom Handy, wie schnell es ist und wie viele Dateien auf einmal gut funktionieren.",
	"Handy-Laufwerk (MTP) fehlt? Suchen und reparieren ...":             "Hilft, wenn Windows das Handy nicht als Laufwerk zeigt. Medusa prüft der Reihe nach, woran es liegt, und versucht es zu beheben.\n⚠ Die USB-Verbindung wird dabei kurz getrennt. Nicht während einer Kopie vom Handy.",
	"Töne:":                                           "Die Medusa-Töne nach einer Kopie, bei einem Problem und wenn du am Handy etwas tun sollst. Ein Klick schaltet um.",
	"Kopieren:":                                       "Nachfragen: Vor jeder Kopie erscheint ein Fenster für Ziel und Optionen, auch für geänderte Dateien.\nAutomatik: Es geht sofort los. Gibt es am Ziel schon eine andere Datei mit gleichem Namen, bleibt die vorhandene.\nEin Klick schaltet um.",
	"Beim Löschen:":                                   "Öffnet eine Auswahl: vor dem Löschen immer fragen, ohne Nachfrage in den Papierkorb oder ohne Nachfrage endgültig löschen. Hier stellst du auch das Häkchen „Immer so“ wieder zurück.",
	"Hintergrund:":                                    "Der bewegte 3D-Hintergrund: volle Animation, wenig Details oder Standbild. Weniger Bewegung entlastet den PC. Ein Klick schaltet weiter.",
	"Medusa-Gesicht im Hintergrund:":                  "Zeigt das Gesicht der Medusa groß im Hintergrund. Ein Klick schaltet um. Wie weit vorn es steht, stellt der Regler „Gesicht“ ein: Maus unten rechts über die Fenster halten, dann erscheinen die Regler.",
	"Vorschau für Audiodateien:":                      "Spielt Musik und Sprachnachrichten kurz an, wenn die Maus auf der Datei stehen bleibt. Ein Klick schaltet um.",
	"Vorschau-Speicher auf der Platte ...":            "Fertige Vorschaubilder bleiben auf der Platte, dann sind sie beim nächsten Mal sofort da: höchstens 1 GB, von Wechselmedien höchstens 100 MB und nur, solange sie stecken. Hier kannst du den Speicher leeren oder ausschalten.",
	"Videovorschau mit Ton:":                          "Legt fest, ob die Videovorschau auch den Ton abspielt. Ein Klick schaltet um.",
	"Laufwerke vorab durchsuchen (★ Bilder …):":       "Merkt sich im Hintergrund, wo Bilder, Videos und Musik liegen. Die ★-Ansichten öffnen dann sofort. Ein Klick schaltet um, beim Ausschalten wird das Verzeichnis gelöscht.",
	"Festplatten im Leerlauf: Drehzahl und Köpfe ...": "Legt für jede mechanische Platte fest, ob sie in Ruhe sparen darf (Gerätestandard, empfohlen) oder wach bleibt. Wach antwortet sie sofort, auch wenn Medusa nur im Tray läuft. Gut für Videoschnitt, Spiele oder ein lokales Sprachmodell (LLM) auf der Platte. Sie braucht dann mehr Strom und wird wärmer.",
	"Windows-Defender beschleunigen ...":              "Der Defender prüft dann beim Kopieren mit Medusa nicht jede Datei mit, das macht große Kopien schneller.\n⚠ Schadprogramme fallen beim Kopieren dann nicht auf. Nur für eigene Dateien, bei fremden bitte aus lassen.",
	"Windows-Defender testen ...":                     "Misst etwa eine Minute lang, wie stark der Defender beim Kopieren bremst und ob die Ausnahme wirkt.",
	"Leserechte prüfen und freischalten ...":          "Sucht Dateien, die du nicht öffnen darfst, etwa von einem alten PC, und bietet an, sie freizuschalten.\n⚠ Eingetragene Rechte nimmt Medusa später nicht zurück. Windows- und Programmordner bleiben unberührt.",
	lostMenu:            "Sucht auf Platten aus einem NAS oder von Linux nach Bereichen, die nicht mehr angezeigt werden, zum Beispiel weil Windows die Platte initialisiert hat. Liest nur, schreibt nichts darauf.",
	"Laufwerk anzeigen": "Zeigt Modell, Art und Zustand der Platte, ob sie gerade wach ist oder die Köpfe geparkt hat (nur als Administrator) und ob sie beim Schreiben einbrechen kann (SMR).",
	"Duplikate finden (Datenquellen vergleichen) ...":      "Sucht doppelte Dateien. Erst nach gleicher Größe, dann wird der Inhalt verglichen. Du entscheidest, was gelöscht wird, und alles kommt nur in den Papierkorb.",
	"Geschwindigkeit hochrechnen (Explorer-Vergleich) ...": "Schätzt aus dem Autotest, wie lange eine Kopie mit Medusa und mit dem Windows-Explorer dauert.",

	// Rechtsklick
	"Neuer Ordner ...":                 "Legt hier einen neuen Ordner an.",
	"Aktualisieren":                    "Liest den Ordner neu ein, falls sich etwas geändert hat.",
	"Öffnen":                           "Öffnet dieses Laufwerk in der Spalte.",
	"Kopieren  →":                      "Kopiert das Markierte in den Ordner der anderen Spalte. Das Original bleibt.",
	"Verschieben →":                    "Verschiebt das Markierte in den Ordner der anderen Spalte. Am alten Ort ist es danach weg.",
	"Umbenennen":                       "Gibt der Datei oder dem Ordner einen neuen Namen.",
	"E-Mail-Anhang (Standardprogramm)": "Öffnet eine neue E-Mail im Standardprogramm und hängt die Dateien an.",
	"Alles wieder normal":              "Stellt Auswahl, Breite und Reihenfolge der Spalten auf den Anfang zurück.",
}

// menuHelp: die Erklärung zu einem Menüpunkt, "" = keine.
func menuHelp(text string) string {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "● "))
	if h := menuHelps[text]; h != "" {
		return h
	}
	for m, h := range delHelps {
		if text == delModeText(m) {
			return h
		}
	}
	best, help := 0, ""
	for k, h := range menuHelps {
		if len(k) > best && (strings.HasSuffix(k, ":") || strings.HasSuffix(k, "(") || strings.HasSuffix(k, "→")) && strings.HasPrefix(text, k) {
			best, help = len(k), h
		}
	}
	if help == "" && (strings.HasPrefix(text, "✓ ") || menuCols[text]) {
		return "Blendet diese Spalte aus oder wieder ein. ✓ = sichtbar."
	}
	return help
}

var menuCols = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range colDefs {
		m[d.title] = true
	}
	return m
}()

// rect ist ein Bereich des Bildschirms in Zeichen.
type rect struct{ x, y, w, h int }

func (r rect) hits(o rect) bool {
	return r.x < o.x+o.w && o.x < r.x+r.w && r.y < o.y+o.h && o.y < r.y+r.h
}

// bubbleWrap bricht den Text für eine Blase um, die höchstens w breit ist.
func bubbleWrap(text string, w int) (lines []string, size rect) {
	for _, para := range strings.Split(text, "\n") {
		lines = append(lines, wordWrap(para, w-4)...)
	}
	for _, l := range lines {
		size.w = max(size.w, runewidth.StringWidth(l)+4)
	}
	size.h = len(lines) + 2
	return lines, size
}

// bubbleBeside sucht Platz für die Erklärung neben dem Menü keep: rechts, links,
// darunter, darüber. Ist nirgends genug, kommt sie an den Rand, der von der Zeile
// my weiter weg ist. Die Zeile selbst bleibt immer frei.
func bubbleBeside(scrW, scrH int, keep rect, my int, text string) ([]string, rect) {
	const least = 26
	for _, side := range []struct{ x, w int }{{keep.x + keep.w + 1, scrW - keep.x - keep.w - 1}, {0, keep.x - 1}} {
		if side.w < least {
			continue
		}
		l, b := bubbleWrap(text, min(side.w, 52))
		if b.w > side.w || b.h > scrH-2 {
			continue
		}
		if b.x = side.x; side.x == 0 {
			b.x = side.w - b.w // dicht am Menü
		}
		b.y = clamp(my-1, 1, max(scrH-1-b.h, 1))
		return l, b
	}
	l, b := bubbleWrap(text, min(scrW, 100))
	b.x = clamp(keep.x+(keep.w-b.w)/2, 0, max(scrW-b.w, 0))
	low, top := scrH-1-b.h, 0
	switch {
	case low > keep.y+keep.h: // darunter, mit Platz für den Schatten
		b.y = keep.y + keep.h + 1
	case low == keep.y+keep.h:
		b.y = low
	case keep.y >= b.h:
		b.y = keep.y - b.h
	case my < scrH/2:
		b.y = max(scrH-b.h, my+1)
	default:
		b.y = min(top, my-b.h)
	}
	return l, b
}
