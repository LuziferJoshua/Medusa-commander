package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Nach jeder Kopie vom Handy: Stehen am Ziel leere Ordner, die Medusa angelegt
// hat? Sie entstehen, wenn schon der Fahrplan alle Ordner anlegt und dann
// abgebrochen wird, wenn eine Datei nicht lesbar war oder wenn der Ordner am
// Handy selbst leer ist. Entfernt wird nur, was wirklich leer ist, und nur:
//   - was dieser Vorgang als Zielordner benutzt hat, samt den Ordnern darüber
//   - beim Sortieren auch Reste von früher, in Medusas eigenen Ordnern
// Andere leere Ordner am Ziel bleiben stehen.

// sortKinds: Medusas Ordner der ersten Ebene.
func sortKinds() (l []string) {
	for _, h := range mediaHomes {
		l = append(l, h.dir)
	}
	return append(l, "Chat-Sicherungen", "Kontakte", "Sticker", sortApps, sortOther, phoneDir, msgDir)
}

// made: Dieser Vorgang legt den Zielordner d an.
func (r *mtpRun) made(d string) {
	if r.sort == nil && d != "" { // beim Sortieren kennt der sorter die Ordner
		if r.dirs == nil {
			r.dirs = map[string]bool{}
		}
		r.dirs[filepath.Clean(d)] = true
	}
}

// inside: d liegt unterhalb von dst (nicht dst selbst).
func inside(dst, d string) bool {
	rel, err := filepath.Rel(dst, d)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// dropEmpty entfernt die leeren unter dirs und danach leere Ordner darüber, nie
// dst selbst.
func dropEmpty(dst string, dirs []string, stop func() bool) (n int) {
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) }) // die tiefsten zuerst
	for _, d := range dirs {
		if stop() {
			return n
		}
		for ; inside(dst, d); d = filepath.Dir(d) {
			st, err := os.Lstat(lp(d))
			if err != nil {
				if os.IsNotExist(err) {
					continue // schon weg, vielleicht ist der darüber jetzt leer
				}
				break
			}
			if !st.IsDir() || os.Remove(lp(d)) != nil { // Remove geht nur, wenn er leer ist
				break
			}
			n++
		}
	}
	return n
}

// dirsUnder: alle Ordner in root samt root.
func dirsUnder(root string, stop func() bool) (l []string) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if stop() {
			return filepath.SkipAll
		}
		if err == nil && d.IsDir() {
			l = append(l, p)
		}
		return nil
	})
	return l
}

// emptyDirs prüft das Ziel und liefert die Zeile für die Abschlussmeldung.
func (a *app) emptyDirs(r *mtpRun, dst string) string {
	n, stopped := 0, false
	if dst == "" {
		return ""
	}
	a.busy("Leere Ordner werden gesucht", func(stop func() bool, show func(string)) error {
		show("Am Ziel: " + tail(dst, 50))
		t0 := time.Now()
		halt := func() bool {
			stopped = stopped || stop() || time.Since(t0) > 2*time.Minute
			return stopped
		}
		var l []string
		for d := range r.dirs {
			l = append(l, d)
		}
		for _, f := range r.failed {
			if r.sort == nil && filepath.IsAbs(f) {
				l = append(l, filepath.Dir(f))
			}
		}
		if r.sort != nil {
			for d := range r.sort.used {
				l = append(l, filepath.Join(dst, d))
			}
			for _, k := range sortKinds() {
				l = append(l, dirsUnder(filepath.Join(dst, k), halt)...)
			}
		}
		n = dropEmpty(dst, l, halt)
		return nil
	})
	devLog("Leere Ordner am Ziel: %d entfernt, vollständig geprüft: %v", n, !stopped)
	switch {
	case stopped:
		return fmt.Sprintf("\n\nLeere Ordner: %d entfernt, die Prüfung wurde nicht ganz fertig.", n)
	case n == 1:
		return "\n\nLeere Ordner geprüft: 1 entfernt."
	case n > 0:
		return fmt.Sprintf("\n\nLeere Ordner geprüft: %s entfernt.", thousands(int64(n)))
	}
	return "\n\nLeere Ordner geprüft: keine da."
}
