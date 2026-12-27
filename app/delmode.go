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
	delModes
)

func delModeText(m int) string {
	switch m {
	case delAskWipe:
		return "fragen, „Direkt löschen“ vorgewählt"
	case delWindows:
		return "Windows automatisch, ohne Nachfrage"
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
	if a.cfg.DelMode == delWindows {
		return false, true
	}
	if a.cfg.DelMode == delAskWipe {
		n := a.choose("Löschen", what+" löschen?", true, "Direkt löschen", "In den Papierkorb", "Abbrechen")
		return n == 0, n == 0 || n == 1
	}
	n := a.choose("Löschen", what+" löschen?", true, "In den Papierkorb", "Direkt löschen", "Abbrechen")
	return n == 1, n == 0 || n == 1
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
