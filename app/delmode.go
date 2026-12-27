package app

import (
	"errors"
	"fmt"
	"unicode/utf16"
)

// Was die Entf-Taste und F8 tun (config.DelMode).
const (
	delAskBin  = iota // fragen, Papierkorb vorgewählt
	delAskWipe        // fragen, direkt löschen vorgewählt
	delWindows        // ohne Nachfrage in den Papierkorb, wie der Explorer
	delWipe           // ohne Nachfrage endgültig löschen
	delModes
)

func delModeText(m int) string {
	switch m {
	case delAskWipe:
		return "fragen, „Direkt löschen“ vorgewählt"
	case delWindows:
		return "ohne Nachfrage in den Papierkorb"
	case delWipe:
		return "ohne Nachfrage endgültig löschen"
	}
	return "fragen, „Papierkorb“ vorgewählt"
}

// maxShellPath: Längere Pfade nimmt der Papierkorb nicht an (mit Endzeichen 260).
const maxShellPath = 259

// noBin nennt den Grund, warum paths nicht in den Papierkorb passen, "" = passen.
// size ist die bekannte Größe, bei Ordnern fehlt sie.
func noBin(paths []string, size int64) string {
	if lxIs(paths[0]) {
		return "Auf einer Linux-Partition hat Medusa keinen Papierkorb."
	}
	for _, p := range paths {
		if len(utf16.Encode([]rune(p))) > maxShellPath {
			return "Name und Ordner sind zusammen zu lang für den Papierkorb."
		}
	}
	b := binOf(paths[0])
	switch {
	case b.none:
		return "Auf diesem Laufwerk gibt es keinen Papierkorb."
	case b.off:
		return "Der Papierkorb ist für dieses Laufwerk in Windows ausgeschaltet."
	case b.max > 0 && size > b.max:
		return fmt.Sprintf("Zu groß für den Papierkorb: %s, er fasst auf diesem Laufwerk höchstens %s.", human(size), human(b.max))
	}
	return ""
}

// binInfo beschreibt den Papierkorb eines Laufwerks.
type binInfo struct {
	none, off bool
	max       int64 // 0 = unbekannt
}

// askDelete fragt, wohin. ok false = abgebrochen, wipe = endgültig löschen.
func (a *app) askDelete(what string, paths []string, size int64) (wipe, ok bool) {
	why := noBin(paths, size)
	if why != "" {
		return true, a.choose("Löschen", what+" endgültig löschen?\n\n"+why, true, "Direkt löschen", "Abbrechen") == 0
	}
	switch a.cfg.DelMode {
	case delWindows:
		return false, true
	case delWipe:
		return true, true
	}
	how := &choiceCheck{label: "Immer so, nicht mehr fragen", help: delAlways,
		opts: []string{"In den Papierkorb", "Direkt löschen"}, optHelps: []string{delBinHelp, delWipeHelp}}
	if a.cfg.DelMode == delAskWipe {
		how.sel = 1
	}
	a.check = how
	if a.choose("Löschen", what+" löschen?", true, "Löschen", "Abbrechen") != 0 {
		return false, false
	}
	wipe = how.sel == 1
	if how.on {
		a.cfg.DelMode = map[bool]int{false: delWindows, true: delWipe}[wipe]
		a.cfg.save()
	}
	return wipe, true
}

const (
	delBinHelp  = "Verschiebt das Markierte in den Papierkorb, bei Ordnern mit allem darin. Von dort lässt es sich zurückholen. Der Platz wird erst frei, wenn du den Papierkorb leerst."
	delWipeHelp = "Löscht sofort, bei Ordnern mit allem darin. Der Platz ist gleich frei.\n⚠ Zurückholen geht dann nicht mehr."
	delAlways   = "Mit Häkchen merkt sich Medusa die Auswahl darüber und löscht beim nächsten Mal ohne dieses Fenster. Zurückstellen: Medusa-Menü (F2), „Beim Löschen“.\n⚠ Zusammen mit „Direkt löschen“ ist dann auch ein versehentlich Markiertes sofort und endgültig weg."
)

var delHelps = [delModes]string{
	delAskBin:  "Medusa fragt jedes Mal. Enter verschiebt in den Papierkorb.",
	delAskWipe: "Medusa fragt jedes Mal. Enter löscht endgültig.",
	delWindows: "Es geht ohne Nachfrage in den Papierkorb, wie im Explorer. Gefragt wird nur, wenn etwas nicht hineinpasst oder das Laufwerk keinen Papierkorb hat.",
	delWipe:    "Entf und F8 löschen sofort und für immer.\n⚠ Auch ein versehentlich Markiertes ist dann gleich weg. Zurückholen geht nicht.",
}

// delMenu stellt um, was Entf und F8 tun.
func (a *app) delMenu() {
	var l []string
	for m := range delModes {
		l = append(l, map[bool]string{true: "● ", false: "  "}[m == a.cfg.DelMode]+delModeText(m))
	}
	if n := a.list("Beim Löschen", "Enter = übernehmen", l, a.cfg.DelMode, nil); n >= 0 {
		a.cfg.DelMode = n
		a.cfg.save()
	}
}

// wipeAll löscht endgültig, am Papierkorb vorbei. Verknüpfte Ordner werden nur als
// Verknüpfung entfernt.
func wipeAll(paths []string) error {
	var errs []error
	for _, p := range paths {
		if err := fsRemoveAll(p); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(errs[0].Error())
}
