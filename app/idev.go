package app

import "strings"

// Apple-Pfade: "idev://<udid><afc-pfad>", z. B. idev://00008030.../DCIM.
// Der AFC-Zugriff zeigt die Medienpartition (DCIM, PhotoData, Recordings ...).
const idevPrefix = "idev://"

func idevIsPath(p string) bool { return strings.HasPrefix(p, idevPrefix) }

func idevUDID(p string) string {
	r := strings.TrimPrefix(p, idevPrefix)
	if i := strings.IndexByte(r, '/'); i >= 0 {
		return r[:i]
	}
	return r
}

func idevAfcPath(p string) string {
	r := strings.TrimPrefix(p, idevPrefix)
	if i := strings.IndexByte(r, '/'); i >= 0 {
		if u := r[i:]; u != "" {
			return u
		}
	}
	return "/"
}

func idevJoin(p, name string) string { return strings.TrimRight(p, "/") + "/" + name }

func idevIsRoot(p string) bool {
	u := strings.TrimRight(idevAfcPath(p), "/")
	return u == ""
}

func idevParent(p string) (string, bool) {
	udid := idevUDID(p)
	u := strings.TrimRight(idevAfcPath(p), "/")
	if u == "" || u == "/" {
		return computerPath, true // Geräte-Wurzel -> Computer-Ansicht
	}
	i := strings.LastIndexByte(u, '/')
	if i <= 0 {
		return idevPrefix + udid + "/", true
	}
	return idevPrefix + udid + u[:i], true
}

// idevQuick: Schnellzugriff auf die wichtigsten Apple-Medienordner.
func idevQuick(path string, list []mtpEntry) []entry {
	have := map[string]bool{}
	for _, e := range list {
		if e.dir {
			have[e.name] = true
		}
	}
	var q []entry
	add := func(label, folder string) {
		if have[folder] {
			q = append(q, entry{name: label, dir: true, size: -1, path: idevJoin(path, folder), quick: true})
		}
	}
	add("» Fotos & Videos (DCIM)", "DCIM")
	add("» Fotodaten (PhotoData)", "PhotoData")
	add("» Sprachmemos (Recordings)", "Recordings")
	add("» Downloads", "Downloads")
	add("» Bücher (Books)", "Books")
	return q
}

// loadIdev füllt das Panel mit dem Inhalt eines Apple-AFC-Ordners.
func (p *panel) loadIdev(path, focus string) error {
	list, err := idevListReal(path)
	if err != nil {
		return err
	}
	p.path = path
	p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
	for _, m := range list {
		p.entries = append(p.entries, entry{name: m.name, dir: m.dir, mtime: m.mtime, size: m.size})
	}
	p.order()
	if idevIsRoot(path) {
		q := append([]entry{copyAllEntry()}, idevQuick(path, list)...)
		ins := 1
		p.entries = append(p.entries[:ins:ins], append(q, p.entries[ins:]...)...)
	}
	p.cur, p.top = min(p.cur, max(len(p.entries)-1, 0)), 0
	p.focus(focus)
	return nil
}
