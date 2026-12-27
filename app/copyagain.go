package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Nach der Abschlussmeldung einer Handy-Kopie: Fehlt etwas, fragt Medusa, ob
// wiederholt oder beendet werden soll. Ist alles da, ist einfach Schluss, ebenso
// wenn nur fehlt, was das Handy grundsätzlich nicht herausgibt. Beim Wiederholen
// vergleicht Medusa noch einmal alles mit dem Ziel und holt nur, was fehlt.

// Ergebnis eines Durchgangs, sonst die Zahl der Dateien und Ordner, die fehlen.
const (
	copyBroke = -1 // wegen eines Fehlers nicht bis zum Ende gekommen
	copyEnded = -2 // von Hand abgebrochen: keine Frage
)

func (r *mtpRun) missing(cancelled bool) int {
	if cancelled {
		return copyEnded
	}
	return len(r.again())
}

// again: was beim Wiederholen noch kommen könnte.
func (r *mtpRun) again() (l []string) {
	for _, f := range r.failed {
		if !r.final[f] {
			l = append(l, f)
		}
	}
	for _, d := range r.unread {
		if d != "data" && d != "obb" { // Android/data und Android/obb sperrt Android immer
			l = append(l, d)
		}
	}
	return l
}

// misses: die ersten davon mit Grund, für die Rückfrage.
func (r *mtpRun) misses() (s string) {
	l := r.again()
	for _, f := range l[:min(len(l), 4)] {
		s += "\n  " + tail(f, 66)
		if why := r.reason[f]; why != "" {
			s += "\n    " + why
		}
	}
	if len(l) > 4 {
		s += "\n  ..."
	}
	return s
}

// allHere: Fehlt nichts, steht das gleich am Anfang der Abschlussmeldung.
func (r *mtpRun) allHere(s string, err error) string {
	if rest, ok := strings.CutPrefix(s, "Fertig."); ok && err == nil && r.missing(false) == 0 && r.files+r.had > 0 {
		if len(r.failed)+len(r.unread) > 0 {
			return "✔ Fertig. Alles, was das Handy herausgibt, ist heruntergeladen." + rest
		}
		return "✔ Fertig. Alle Dateien sind vollständig heruntergeladen." + rest
	}
	return s
}

// againText: round = so oft wurde schon wiederholt.
func againText(miss, round int, what string) string {
	still := ""
	if round > 0 {
		still = "immer noch "
	}
	what = strings.TrimSuffix("\n"+what, "\n")
	const how = "\n\nBeim Wiederholen wird nur geholt, was am Ziel fehlt."
	switch {
	case miss == copyBroke:
		return "⚠ Nicht vollständig: Der Vorgang kam " + still + "nicht bis zum Ende.\n\nMöchten Sie wiederholen oder beenden?" + how
	case miss == 1:
		return "⚠ Nicht vollständig: 1 Datei wurde " + still + "nicht heruntergeladen." + what + "\n\nMöchten Sie wiederholen oder beenden?" + how
	case miss > 0:
		return fmt.Sprintf("⚠ Nicht vollständig: %s Dateien oder Ordner wurden %snicht\nheruntergeladen.", thousands(int64(miss)), still) + what + "\n\nMöchten Sie wiederholen oder beenden?" + how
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
		have := miss
		if list != "" { // die neueste Liste stimmt, auch wenn Wiederholen nichts bringt
			have = max(have, 1)
		}
		for _, l := range oldLists(lists, have) { // überholte Listen dieses Vorgangs
			os.Remove(lp(l))
		}
		a.reload()
		if miss == 0 { // alles da: Die Fertigmeldung genügt
			return
		}
		if a.choose(title, againText(miss, round, a.missWhat), false, "Wiederholen", "Beenden") != 0 {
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
