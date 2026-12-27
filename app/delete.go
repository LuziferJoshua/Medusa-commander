package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var deleteWait = 3 * time.Second // so lange darf Windows brauchen, bis Gelöschtes verschwindet

func still(paths []string) (l []string) {
	for _, p := range paths {
		if _, err := rdLstat(p); !os.IsNotExist(err) {
			l = append(l, p)
		}
	}
	return l
}

// deleteChecked löscht mit del und sieht danach nach, was wirklich weg ist. Was es
// schon vorher nicht mehr gab, stört nicht. Benutzt ein Programm einen Ordner noch,
// verschwindet er erst etwas später oder gar nicht.
func deleteChecked(paths []string, del func([]string) error) (gone []string, err error) {
	todo := still(paths)
	if len(todo) > 0 {
		err = del(todo)
	}
	wait := func(l []string) []string {
		left := still(l)
		for t := time.Now(); err == nil && len(left) > 0 && time.Since(t) < deleteWait; left = still(l) {
			time.Sleep(100 * time.Millisecond)
		}
		return left
	}
	left := wait(todo)
	is := map[string]bool{}
	for _, p := range left {
		is[p] = true
	}
	if len(left) > 0 && err != errCancelled {
		now := slices.Clone(left)
		if n := fixNames(now); n > 0 { // daran ist der Papierkorb gescheitert
			devLog("Löschen: %d Namen berichtigt, neuer Versuch", n)
			err = del(slices.Clone(now))
			rest := wait(now)
			for i, p := range left {
				is[p] = slices.Contains(rest, now[i])
			}
			left = rest
		}
	}
	for _, p := range paths {
		if !is[p] {
			gone = append(gone, p)
		}
	}
	devLog("Löschen: %d gewünscht, %d davon gab es, %d noch da: %v", len(paths), len(todo), len(left), err)
	if len(left) == 0 || len(left) == len(todo) && err == errCancelled { // alles weg, oder gleich abgelehnt
		if err == errCancelled {
			return gone, err
		}
		return gone, nil
	}
	s := fmt.Sprintf("%d von %d gelöscht. Noch da:\n", len(todo)-len(left), len(todo))
	for _, p := range left[:min(len(left), 6)] {
		s += "\n  " + filepath.Base(p)
	}
	if len(left) > 6 {
		s += fmt.Sprintf("\n  und %d weitere", len(left)-6)
	}
	if err != nil && err != errCancelled {
		s += "\n\n" + strings.TrimSpace(err.Error())
	}
	return gone, fmt.Errorf("%s\n\nMeist benutzt gerade ein Programm eine Datei darin, zum Beispiel\nder Explorer, ein Player oder der Virenscanner. Schließen und noch\neinmal löschen.", s)
}

// fixNames gibt Dateien und Ordnern in paths, mit deren Namen Windows nicht umgehen
// kann, einen brauchbaren. Die Pfade in paths selbst bleiben, wie sie sind, außer
// ihr eigener Name ist der falsche: Dann steht der neue danach in paths.
func fixNames(paths []string) (n int) {
	if len(paths) > 0 && lxIs(paths[0]) { // dort liegt es nie am Namen
		return 0
	}
	var fix func(p string) string
	fix = func(p string) string {
		if st, err := os.Lstat(lp(p)); err == nil && st.IsDir() {
			es, _ := os.ReadDir(lp(p))
			for _, e := range es {
				if e.IsDir() || safeName(e.Name()) != e.Name() {
					fix(p + string(filepath.Separator) + e.Name())
				}
			}
		}
		dir, name := filepath.Split(p)
		good := safeName(name)
		if good == name {
			return p
		}
		for i := 1; i < 1000; i++ {
			to := dir + good
			if i > 1 {
				to = dir + numbered(dir, good, i)
			}
			if _, err := os.Lstat(lp(to)); os.IsNotExist(err) {
				if err := os.Rename(lp(p), lp(to)); err != nil {
					devLog("Löschen: Name %q: %v", p, err)
					return p
				}
				n++
				return to
			}
		}
		return p
	}
	for i, p := range paths {
		paths[i] = fix(p)
	}
	return n
}

// deleteReady wartet, bis Medusa in den Ordnern selbst nichts mehr tut: Nach einer
// Kopie liest sie die neuen Ordner im Hintergrund für das Verzeichnis ein, und ein
// Kopierauftrag kann noch laufen. Solange ist dort etwas offen, und Windows kann
// nicht löschen. Bei true ist idxPatchMu gesperrt, damit nichts Neues anfängt.
func (a *app) deleteReady(paths []string, stop func() bool, show func(string)) bool {
	clearPreview() // auch die Voransicht hält eine Datei offen
	videoStop()
	t0 := time.Now()
	said := ""
	for !stop() {
		why := "Bitte warten, Medusa liest noch die neuen Ordner ein"
		if a.jobUses(paths) {
			why = "Bitte warten, hier läuft noch ein Kopierauftrag"
		} else if !idxReading(paths) && idxPatchMu.TryLock() {
			if said != "" {
				devLog("Löschen: gewartet %v", time.Since(t0).Round(100*time.Millisecond))
			}
			return true
		}
		if said != why {
			said = why
			devLog("Löschen: %s", why)
		}
		show(why + " (" + humanDur(time.Since(t0)) + ")")
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// jobUses: Liest oder schreibt ein Kopierauftrag in einem dieser Ordner?
func (a *app) jobUses(paths []string) bool {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	for _, t := range a.jobs {
		if t.done {
			continue
		}
		used := []string{t.dst}
		for _, s := range t.src {
			used = append(used, s.path)
		}
		for _, u := range used {
			for _, p := range paths {
				if u != "" && (samePath(u, p) || isInside(u, p) || isInside(p, u)) {
					return true
				}
			}
		}
	}
	return false
}

// idxReading: Liest die Suche im Hintergrund gerade einen dieser Ordner? Weiter
// geht sie erst nach dem Löschen, siehe indexScan.
func idxReading(paths []string) bool {
	idxMu.Lock()
	defer idxMu.Unlock()
	for _, r := range idxRuns {
		r.mu.Lock()
		busy, dir := r.busy > 0, r.last
		r.mu.Unlock()
		for _, p := range paths {
			if busy && (samePath(dir, p) || isInside(dir, p)) {
				return true
			}
		}
	}
	return false
}
