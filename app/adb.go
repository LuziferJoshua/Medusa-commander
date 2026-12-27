package app

import (
	"slices"
	"strings"
)

// ADB-Pfade: "adb://<serial><unix-pfad>", z. B. adb://ABC123/sdcard/DCIM.
const adbPrefix = "adb://"

func adbIsPath(p string) bool { return strings.HasPrefix(p, adbPrefix) }

func adbSerial(p string) string {
	r := strings.TrimPrefix(p, adbPrefix)
	if i := strings.IndexByte(r, '/'); i >= 0 {
		return r[:i]
	}
	return r
}

func adbUnixPath(p string) string {
	r := strings.TrimPrefix(p, adbPrefix)
	if i := strings.IndexByte(r, '/'); i >= 0 {
		if u := r[i:]; u != "" {
			return u
		}
	}
	return "/"
}

func adbJoin(p, name string) string { return strings.TrimRight(p, "/") + "/" + name }

// adbIsTop: das Stammverzeichnis, über allen Speichern.
func adbIsTop(p string) bool {
	return adbIsPath(p) && strings.Trim(adbUnixPath(p), "/") == ""
}

// adbIsStorageRoot erkennt die Wurzel eines Datenträgers (/sdcard, /storage/XXXX).
func adbIsStorageRoot(p string) bool {
	u := strings.TrimRight(adbUnixPath(p), "/")
	if u == "/sdcard" {
		return true
	}
	return strings.HasPrefix(u, "/storage/") && strings.Count(u, "/") == 2
}

func adbParent(p string) (string, bool) {
	serial := adbSerial(p)
	u := strings.TrimRight(adbUnixPath(p), "/")
	if adbIsStorageRoot(p) || u == "" || u == "/" {
		return computerPath, true // Datenträger-Wurzel -> Computer-Ansicht
	}
	i := strings.LastIndexByte(u, '/')
	if i <= 0 {
		return adbPrefix + serial + "/", true
	}
	return adbPrefix + serial + u[:i], true
}

// aggType für ADB: letztes Segment ist ein Sammelordner-Name?
func adbAggType(path string) (scanRoot, id string) {
	u := strings.TrimRight(adbUnixPath(path), "/")
	i := strings.LastIndexByte(u, '/')
	if i < 0 {
		return "", ""
	}
	if id = aggIDof(u[i+1:]); id == "" {
		return "", ""
	}
	return adbPrefix + adbSerial(path) + u[:i], id
}

// loadAdb füllt das Panel mit dem Inhalt eines ADB-Ordners.
func (p *panel) loadAdb(path, focus string) error {
	if root, id := adbAggType(path); id != "" {
		files, err := adbAggregateReal(root, id)
		if err != nil {
			return err
		}
		p.path = path
		p.setSort("time")
		p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
		for _, m := range files {
			p.entries = append(p.entries, entry{name: m.name, size: m.size, mtime: m.mtime, path: m.path})
		}
		p.order()
		p.cur, p.top = 0, 0
		p.focus(focus)
		return nil
	}
	list, err := adbListReal(path)
	if err != nil {
		return adbExplain(path, err)
	}
	p.path = path
	p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
	for _, m := range list {
		e := entry{name: m.name, dir: m.dir, mtime: m.mtime, size: m.size}
		p.entries = append(p.entries, e)
	}
	p.order()
	if adbIsTop(path) { // Stammverzeichnis: interner Speicher und SD-Karte zusammen
		e := copyAllEntry()
		e.name = "★ ALLE SPEICHER KOPIEREN (intern und SD-Karte) ►"
		p.entries = slices.Insert(p.entries, 1, e)
	}
	if adbIsStorageRoot(path) {
		q := append([]entry{copyAllEntry()}, buildQuick(path, list, adbJoin)...)
		ins := 1
		p.entries = append(p.entries[:ins:ins], append(q, p.entries[ins:]...)...)
	}
	p.cur, p.top = min(p.cur, max(len(p.entries)-1, 0)), 0
	p.focus(focus)
	return nil
}
