package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"medusa2/tcl"
)

type dupFile struct {
	path  string
	size  int64
	mtime time.Time
	side  int // 0 = linke/aktive Spalte, 1 = rechte
}

var mediaKinds = []struct {
	name string
	ext  []string
}{
	{"Alle Dateien", nil},
	{"Bilder", []string{"jpg", "jpeg", "png", "gif", "bmp", "webp", "tif", "tiff", "heic", "raw", "cr2", "nef"}},
	{"Videos", []string{"mp4", "mkv", "avi", "mov", "wmv", "flv", "m4v", "mpg", "mpeg", "webm", "ts"}},
	{"Audio", []string{"mp3", "flac", "wav", "aac", "ogg", "m4a", "wma", "opus"}},
	{"Dokumente", []string{"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "odt", "rtf", "csv"}},
	{"Archive", []string{"zip", "rar", "7z", "tar", "gz", "bz2", "xz", "iso"}},
}

func extAllowed(name string, exts map[string]bool) bool {
	if len(exts) == 0 {
		return true
	}
	return exts[strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))]
}

// dupeFind ist der Zusatzmodus "Datenquellen vergleichen / Duplikate finden".
func (a *app) dupeFind() {
	bothPossible := a.p[0].path != a.p[1].path
	scope := 0 // 0 aktive Spalte, 1 beide Spalten
	kind := 0
	mode := 0 // 0 manuell, 1 automatisch
	rule := 0
	custom := ""
	fs := []field{
		{"Suchbereich", func() string {
			if scope == 1 && bothPossible {
				return "beide Spalten vergleichen"
			}
			scope = 0
			return "nur aktive Spalte"
		}, func(int) {
			if bothPossible {
				scope = 1 - scope
			}
		}, "Nur im Ordner der aktiven Spalte suchen, oder die Ordner beider Spalten miteinander vergleichen (jeweils mit Unterordnern)."},
		{"Dateityp", func() string { return mediaKinds[kind].name }, func(d int) { kind = (kind + d + len(mediaKinds)) % len(mediaKinds) },
			"Nur Dateien dieses Medientyps vergleichen. \"Alle\" vergleicht jede Datei."},
		{"Eigene Endungen (optional)", func() string {
			if custom == "" {
				return "—"
			}
			return custom
		}, nil, "Erweitert: eigene Liste von Endungen, z. B. \"psd,ai,indd\". Überschreibt den Dateityp oben."},
		{"Entscheidung", func() string {
			if mode == 1 {
				return "automatisch nach Regel"
			}
			return "manuell je Fund"
		}, func(int) { mode = 1 - mode }, "Manuell: bei jedem Fund selbst wählen, welche Kopie bleibt. Automatisch: eine Regel entscheidet für alle."},
		{"Regel (bei automatisch)", func() string { return dupRules[rule] }, func(d int) { rule = (rule + d + len(dupRules)) % len(dupRules) },
			"Welche Kopie bei \"automatisch\" behalten wird; alle anderen wandern in den Papierkorb."},
	}
	fs[2].change = func(int) {
		if v, ok := a.input("Eigene Endungen", "Endungen mit Komma trennen (leer = Dateityp verwenden):", custom); ok {
			custom = strings.TrimSpace(v)
		}
	}
	if !a.form("Duplikate finden", []string{"Sucht gleiche Dateien: erst nach exakter Größe, dann per Prüfsumme (SHA-256) bestätigt."}, fs, "suchen") {
		return
	}

	exts := map[string]bool{}
	if custom != "" {
		for _, e := range strings.Split(custom, ",") {
			if e = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(e), ".")); e != "" {
				exts[e] = true
			}
		}
	} else {
		for _, e := range mediaKinds[kind].ext {
			exts[e] = true
		}
	}

	roots := []string{a.p[a.act].path}
	if scope == 1 && bothPossible {
		roots = []string{a.p[0].path, a.p[1].path}
	}
	sets, err := a.scanDupes(roots, exts)
	if err != nil {
		a.fault(err)
		return
	}
	if len(sets) == 0 {
		a.message("Duplikate finden", "Keine Duplikate gefunden.")
		return
	}
	var waste int64
	for _, s := range sets {
		waste += s[0].size * int64(len(s)-1)
	}
	head := fmt.Sprintf("%d Gruppen gleicher Dateien gefunden.\nFreigebbar durch Entfernen der Kopien: %s.", len(sets), human(waste))
	if a.choose("Duplikate gefunden", head, false, "Weiter", "Abbrechen") != 0 {
		return
	}
	if mode == 1 {
		a.dupesAuto(sets, rule)
	} else {
		a.dupesManual(sets)
	}
	a.reload()
}

// scanDupes zeigt Fortschritt und ruft die eigentliche Suche auf.
func (a *app) scanDupes(roots []string, exts map[string]bool) (dupeGroups, error) {
	var sets dupeGroups
	err := a.busy("Suche gleiche Dateien ...", func(stop func() bool, show func(string)) error {
		var e error
		sets, e = findDupes(roots, exts, stop, show)
		return e
	})
	return sets, err
}

// findDupes sammelt Dateien, gruppiert nach exakter Größe und bestätigt
// Gleichheit per SHA-256. Nur gleich große Dateien werden überhaupt gehasht.
func findDupes(roots []string, exts map[string]bool, stop func() bool, show func(string)) (dupeGroups, error) {
	bySize := map[int64][]dupFile{}
	n := 0
	for side, root := range roots {
		err := filepath.WalkDir(lp(root), func(p string, d os.DirEntry, err error) error {
			if stop() {
				return errCancelled
			}
			if err != nil || d.IsDir() || !d.Type().IsRegular() || !extAllowed(d.Name(), exts) {
				return nil
			}
			in, err := d.Info()
			if err != nil || in.Size() == 0 {
				return nil
			}
			bySize[in.Size()] = append(bySize[in.Size()], dupFile{p, in.Size(), in.ModTime(), side})
			if n++; n%200 == 0 {
				show(fmt.Sprintf("%d Dateien geprüft", n))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var candidates []dupFile
	for _, g := range bySize {
		if len(g) > 1 {
			candidates = append(candidates, g...)
		}
	}
	byHash := map[string][]dupFile{}
	for i, f := range candidates {
		if stop() {
			return nil, errCancelled
		}
		h, err := hashFile(f.path)
		if err != nil {
			continue
		}
		key := fmt.Sprintf("%d-%s", f.size, h)
		byHash[key] = append(byHash[key], f)
		if i%20 == 0 {
			show(fmt.Sprintf("%d von %d Dateien geprüft", i, len(candidates)))
		}
	}
	var sets dupeGroups
	for _, g := range byHash {
		if len(g) > 1 {
			sort.Slice(g, func(i, j int) bool { return g[i].path < g[j].path })
			sets = append(sets, g)
		}
	}
	sort.Slice(sets, func(i, j int) bool { return sets[i][0].size > sets[j][0].size })
	return sets, nil
}

type dupeGroups [][]dupFile

func hashFile(path string) (string, error) {
	f, err := os.Open(lp(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

var dupRules = []string{"neueste behalten", "älteste behalten", "in linker Spalte behalten",
	"in rechter Spalte behalten", "kürzesten Pfad behalten"}

// keeperByRule bestimmt, welche Datei einer Gruppe bleibt.
func keeperByRule(g []dupFile, rule int) int {
	best := 0
	for i := 1; i < len(g); i++ {
		switch rule {
		case 0:
			if g[i].mtime.After(g[best].mtime) {
				best = i
			}
		case 1:
			if g[i].mtime.Before(g[best].mtime) {
				best = i
			}
		case 2:
			if g[i].side < g[best].side {
				best = i
			}
		case 3:
			if g[i].side > g[best].side {
				best = i
			}
		case 4:
			if len(g[i].path) < len(g[best].path) {
				best = i
			}
		}
	}
	return best
}

func (a *app) dupesAuto(sets dupeGroups, rule int) {
	var del []string
	var freed int64
	for _, g := range sets {
		keep := keeperByRule(g, rule)
		for i, f := range g {
			if i != keep {
				del = append(del, f.path)
				freed += f.size
			}
		}
	}
	msg := fmt.Sprintf("Regel: %s\n\n%d Kopien werden in den Papierkorb verschoben, %s werden frei.\n\nIn jeder Gruppe bleibt genau eine Datei erhalten.",
		dupRules[rule], len(del), human(freed))
	if a.choose("Duplikate automatisch entfernen", msg, true, "In Papierkorb", "Abbrechen") != 0 {
		return
	}
	a.recycleList(del)
}

func (a *app) dupesManual(sets dupeGroups) {
	var del []string
	var freed int64
	for gi, g := range sets {
		items := make([]string, len(g))
		for i, f := range g {
			items[i] = fmt.Sprintf(" %s   %s   %s", fit(f.path, 60), f.mtime.Format("02.01.06 15:04"), human(f.size))
		}
		title := fmt.Sprintf("Gruppe %d/%d – welche Kopie BEHALTEN?", gi+1, len(sets))
		skip := false
		n := a.list(title, "Enter = behalten (Rest löschen)   Entf = diese Gruppe überspringen   Esc = fertig",
			items, 0, func(k *tcl.EventKey, s int) bool {
				if k.Key() == tcl.KeyDelete {
					skip = true
					return true
				}
				return false
			})
		if skip {
			continue
		}
		if n < 0 {
			break // Esc: Rest überspringen, bisher Gewähltes anwenden
		}
		for i, f := range g {
			if i != n {
				del = append(del, f.path)
				freed += f.size
			}
		}
	}
	if len(del) == 0 {
		return
	}
	if a.choose("Duplikate entfernen", fmt.Sprintf("%d Kopien in den Papierkorb verschieben (%s)?", len(del), human(freed)), true, "In Papierkorb", "Abbrechen") != 0 {
		return
	}
	a.recycleList(del)
}

func (a *app) recycleList(paths []string) {
	err := a.busy("Verschiebe in den Papierkorb ...", func(stop func() bool, show func(string)) error {
		show(fmt.Sprintf("%d Dateien", len(paths)))
		defer indexGone(paths)
		return recycle(paths)
	})
	a.fault(err)
}
