package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Leserechte: Als Administrator liest Medusa über das Sicherungsrecht auch
// Dateien, für die das Konto kein Leserecht hat (enableReadAll) – Suchen und
// Kopieren brauchen also keine Änderung an den Dateien. Andere Programme (VLC,
// Word …) können das nicht; für sie lässt sich das Leserecht eintragen.

// rightsProtected: Windows- und Programmordner des laufenden Systems fasst
// Medusa nicht an.
func rightsProtected(path string) bool {
	for _, env := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		if d := os.Getenv(env); d != "" && (samePath(path, d) || isInside(path, d)) {
			return true
		}
	}
	return false
}

// ensureRead sorgt dafür, dass andere Programme path lesen dürfen (je nach
// Einstellung ohne oder mit Rückfrage). false = nicht möglich oder nicht gewollt.
func (a *app) ensureRead(path string) bool {
	if !lacksRead(path) {
		return true
	}
	if rightsProtected(path) {
		a.message("Keine Leserechte", "Diese Datei gehört zu Windows oder einem Programm. Daran ändert Medusa keine Rechte.")
		return false
	}
	if !a.cfg.AutoRights {
		switch a.choose("Keine Leserechte", "Für „"+filepath.Base(path)+"“ fehlt das Leserecht\n(oft bei Dateien von einem anderen Windows).\n\nSoll Medusa es eintragen?", false, "Eintragen", "Künftig automatisch", "Abbrechen") {
		case 0:
		case 1:
			a.cfg.AutoRights = true
			a.cfg.save()
		default:
			return false
		}
	}
	if err := grantRead(path); err != nil {
		a.fault(fmt.Errorf("Leserecht ließ sich nicht eintragen:\n%w", err))
		return false
	}
	return true
}

// openFile öffnet eine Datei mit dem passenden Programm: Videos mit VLC, wenn es
// installiert ist (der Media Player spielt bei MPEG-2 oft nur den Ton), alles
// andere mit dem Standardprogramm.
func (a *app) openFile(path string) {
	if a.onDevice(path) {
		return
	}
	if !a.ensureRead(path) {
		return
	}
	if !a.cfg.KeepMark {
		if err := unmark(path); err != nil {
			dbg("Download-Markierung von %s ließ sich nicht entfernen: %v", path, err)
		}
	}
	if isVideoPath(path) {
		if v := vlcExe(); v != "" {
			if err := runProgram(v, path); err == nil {
				return
			}
		}
	}
	if programExt[strings.ToLower(filepath.Ext(path))] && runAsUser(path) {
		return
	}
	a.fault(openWith(path, false))
}

// programExt: Dateien, die selbst laufen. Medusa ist Administrator und würde das
// vererben – darum startet sie runAsUser mit normalen Rechten.
var programExt = map[string]bool{".exe": true, ".msi": true, ".bat": true, ".cmd": true, ".com": true,
	".scr": true, ".vbs": true, ".js": true, ".lnk": true}

// unmark entfernt die Markierung „aus dem Internet“, die Windows an Downloads
// hängt (Zusatzstrom Zone.Identifier). Der Inhalt, das Datum und ein
// Schreibschutz der Datei bleiben, wie sie sind.
func unmark(path string) error {
	mark := lp(path) + ":Zone.Identifier"
	if _, err := os.Stat(mark); err != nil {
		return nil // keine Markierung
	}
	st, err := os.Stat(lp(path))
	if err != nil {
		return err
	}
	if ro, h, s, e := getAttr(path); e == nil && ro {
		setAttr(path, false, h, s)
		defer setAttr(path, true, h, s)
	}
	if err := os.Remove(mark); err != nil {
		return err
	}
	return os.Chtimes(lp(path), st.ModTime(), st.ModTime())
}

// rightsCheck prüft die markierten Einträge (oder alles in der Ansicht, auch in
// Sammelansichten) auf fehlende Leserechte und bietet an, sie einzutragen.
func (a *app) rightsCheck() {
	p := a.p[a.act]
	if isDevicePath(p.path) || p.path == computerPath || discView(p.path) {
		a.message("Leserechte", "Das geht nur bei Ordnern auf einem Laufwerk des PCs.")
		return
	}
	var es []entry
	for _, e := range p.entries {
		if e.mark && !e.up && !e.quick {
			es = append(es, e)
		}
	}
	what := fmt.Sprintf("%d markierte Einträge", len(es))
	if len(es) == 0 {
		for _, e := range p.entries {
			if !e.up && !e.quick {
				es = append(es, e)
			}
		}
		what = "alles in dieser Ansicht"
	}
	var bad []string
	n, skip := 0, 0
	err := a.busy("Leserechte prüfen: "+what, func(stop func() bool, show func(string)) error {
		check := func(path string) {
			if n++; n%50 == 0 {
				show(fmt.Sprintf("%d geprüft, %d ohne Leserecht", n, len(bad)))
			}
			if rightsProtected(path) {
				skip++
			} else if lacksRead(path) {
				bad = append(bad, path)
			}
		}
		for _, e := range es {
			if stop() {
				return errCancelled
			}
			full := p.full(e)
			if !e.dir {
				check(full)
				continue
			}
			filepath.WalkDir(lp(full), func(fp string, d fs.DirEntry, err error) error {
				if stop() {
					return filepath.SkipAll
				}
				if d != nil && d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
					return nil
				}
				check(filepath.Join(full, strings.TrimPrefix(fp, lp(full))))
				return nil
			})
		}
		if stop() {
			return errCancelled
		}
		return nil
	})
	if err != nil {
		a.fault(err)
		return
	}
	note := ""
	if skip > 0 {
		note = fmt.Sprintf("\n(%d aus Windows- und Programmordnern ausgelassen)", skip)
	}
	if len(bad) == 0 {
		a.message("Leserechte", fmt.Sprintf("%d Dateien und Ordner geprüft – alle lesbar.", n)+note)
		return
	}
	names := make([]string, 0, 6)
	for _, b := range bad[:min(len(bad), 6)] {
		names = append(names, tail(b, 60))
	}
	if a.choose("Leserechte", fmt.Sprintf("%d von %d geprüften Einträgen fehlt das Leserecht:\n\n%s\n%s\n\nLeserecht für dich und die Administratoren eintragen?",
		len(bad), n, strings.Join(names, "\n"), note), false, "Eintragen", "Abbrechen") != 0 {
		return
	}
	var failed []string
	err = a.busy("Leserechte eintragen", func(stop func() bool, show func(string)) error {
		for i, b := range bad {
			if stop() {
				return errCancelled
			}
			show(fmt.Sprintf("%d/%d  %s", i+1, len(bad), filepath.Base(b)))
			if grantRead(b) != nil {
				failed = append(failed, b)
			}
		}
		return nil
	})
	a.reload()
	msg := fmt.Sprintf("%d Einträge freigeschaltet.", len(bad)-len(failed))
	if len(failed) > 0 {
		msg = fmt.Sprintf("%d Einträge ließen sich nicht freischalten.", len(failed))
		if !isAdmin() {
			msg += "\nDafür braucht Medusa Administratorrechte."
		}
	}
	if err != nil {
		msg = "Abgebrochen."
	}
	a.message("Leserechte", msg)
}
