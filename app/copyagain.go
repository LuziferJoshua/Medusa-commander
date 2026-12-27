package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Nach der Abschlussmeldung einer Handy-Kopie: Fehlt etwas, fragt Medusa, ob
// wiederholt oder beendet werden soll. Ist alles da, ist einfach Schluss. Beim Wiederholen vergleicht Medusa noch einmal alles mit dem Ziel und
// holt nur, was fehlt.

// Ergebnis eines Durchgangs, sonst die Zahl der Dateien und Ordner, die fehlen.
const (
	copyBroke = -1 // wegen eines Fehlers nicht bis zum Ende gekommen
	copyEnded = -2 // von Hand abgebrochen: keine Frage
)

func (r *mtpRun) missing(cancelled bool) int {
	if cancelled {
		return copyEnded
	}
	return len(r.failed) + len(r.unread)
}

// allHere: Fehlt nichts, steht das gleich am Anfang der Abschlussmeldung.
func (r *mtpRun) allHere(s string, err error) string {
	if rest, ok := strings.CutPrefix(s, "Fertig."); ok && err == nil && r.missing(false) == 0 && r.files+r.had > 0 {
		return "✔ Fertig. Alle Dateien sind vollständig heruntergeladen." + rest
	}
	return s
}

// againText: round = so oft wurde schon wiederholt.
func againText(miss, round int) string {
	still := ""
	if round > 0 {
		still = "immer noch "
	}
	const how = "\n\nBeim Wiederholen wird nur geholt, was am Ziel fehlt."
	switch {
	case miss == copyBroke:
		return "⚠ Nicht vollständig: Der Vorgang kam " + still + "nicht bis zum Ende.\n\nMöchten Sie wiederholen oder beenden?" + how
	case miss == 1:
		return "⚠ Nicht vollständig: 1 Datei wurde " + still + "nicht heruntergeladen.\n\nMöchten Sie wiederholen oder beenden?" + how
	case miss > 0:
		return fmt.Sprintf("⚠ Nicht vollständig: %s Dateien oder Ordner wurden %snicht\nheruntergeladen.\n\nMöchten Sie wiederholen oder beenden?", thousands(int64(miss)), still) + how
	}
	return ""
}

// copyLoop führt eine Kopie aus und danach auf Wunsch noch einmal. once liefert
// das Ergebnis und die Liste der Problemdateien ("" = keine).
func (a *app) copyLoop(title string, s *sorter, once func() (miss int, list string)) {
	var lists []string
	for round := 0; ; round++ {
		miss, list := once()
		if miss == copyEnded {
			return
		}
		if list != "" {
			lists = append(lists, list)
		}
		for _, l := range oldLists(lists, miss) { // überholte Listen dieses Vorgangs
			os.Remove(lp(l))
		}
		a.reload()
		if miss == 0 { // alles da: Die Fertigmeldung genügt
			return
		}
		if a.choose(title, againText(miss, round), false, "Wiederholen", "Beenden") != 0 {
			return
		}
		devLog("Handy-Kopie wird wiederholt, Durchgang %d, vorher fehlten %d", round+2, miss)
		s.fresh()
	}
}

// oldLists: Problemlisten, die nicht mehr stimmen. Fehlt nichts mehr, alle.
func oldLists(l []string, miss int) (old []string) {
	for i, p := range l {
		if miss == 0 || i < len(l)-1 && p != l[len(l)-1] {
			old = append(old, p)
		}
	}
	return old
}

func (r *mtpRun) listPath(dst string) string {
	if r.list == "" {
		return ""
	}
	return filepath.Join(dst, r.list)
}

// fresh macht den sorter bereit für einen neuen Durchgang.
func (s *sorter) fresh() {
	if s == nil {
		return
	}
	n := newSorter(s.dst, s.dev)
	n.rule, n.deep, n.cat = s.rule, s.deep, s.cat
	*s = *n
}
