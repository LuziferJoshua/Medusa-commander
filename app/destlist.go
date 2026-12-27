package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Fahrplan fürs Ziel: Eine mechanische Platte muss für jede Frage „Gibt es die
// Datei schon?“ den Kopf bewegen. Darum wird ein Zielordner einmal ganz gelesen
// und jede Datei daraus beantwortet. Fehlt ein Ordner am Ziel, ist auch alles
// darunter neu, ohne weitere Fragen. Ab planDirs Ordnern lohnt sich das.
const planDirs = 10

// byDirMin: Bei mehr Ordnern als so vielen legt Medusa auf mechanischen Platten
// erst die ganze Ordnerstruktur an und schließt dann Ordner für Ordner ab.
const byDirMin = 100

type destDir struct {
	path   string
	up     *destDir
	read   bool
	gone   bool // gibt es am Ziel nicht
	bad    bool // nicht lesbar: einzeln nachfragen
	names  map[string]fs.DirEntry
	lister *scanner
}

func destKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(name)
	}
	return name
}

// plainName: Bei solchen Namen sind sich Go und Windows über Groß- und
// Kleinschreibung sicher einig, und es ist kein 8.3-Kurzname (MEDUSA~1).
func plainName(name string) bool {
	for _, r := range name {
		if r > 0xFE || r == 'µ' || r == '~' {
			return false
		}
	}
	return !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ")
}

func (d *destDir) load() {
	if d.read {
		return
	}
	d.read = true
	if d.up != nil {
		if d.up.load(); d.up.lacks(filepath.Base(d.path)) {
			d.gone = true
			return
		}
	}
	d.lister.lists++
	l, err := os.ReadDir(lp(d.path))
	if d.gone = os.IsNotExist(err); err != nil {
		d.bad = !d.gone
		return
	}
	d.names = make(map[string]fs.DirEntry, len(l))
	for _, e := range l {
		d.names[destKey(e.Name())] = e
	}
}

// lacks: Den Eintrag gibt es am Ziel sicher nicht.
func (d *destDir) lacks(name string) bool {
	return d.gone || !d.bad && plainName(name) && d.names[destKey(name)] == nil
}

// same: Die Datei liegt sicher gleich am Ziel (Größe und Zeit).
func (d *destDir) same(it *fileItem) bool {
	name := filepath.Base(it.dst)
	e := d.names[destKey(name)]
	if e == nil || e.Name() != name || !e.Type().IsRegular() {
		return false
	}
	in, err := e.Info()
	return err == nil && in.Size() == it.size && it.mtime.Sub(in.ModTime()).Abs() <= 2*time.Second
}
