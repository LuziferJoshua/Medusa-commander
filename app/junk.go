package app

import (
	gopath "path"
	"path/filepath"
	"strings"
)

// Was in den ★-Ansichten nichts zu suchen hat: Dateien des Systems und der
// Programme. Kopiert „Ganzes Medium“, kommen sie trotzdem mit.

// driveSkipAny: Systemordner in jeder Tiefe, etwa in einer alten Sicherung.
var driveSkipAny = map[string]bool{"program files": true, "program files (x86)": true, "programdata": true,
	"system volume information": true, "recycler": true}

// sysDir: ein Windows- oder Programmordner, egal wo er liegt. Heißt ein Ordner
// nur so („Windows“, „Programme“), muss auch das Typische darin liegen.
func sysDir(parent, name string) bool {
	l := strings.ToLower(name)
	switch {
	case driveSkipAny[l]:
		return true
	case strings.HasPrefix(name, "$"): // $Recycle.Bin, $WinREAgent ..., aber nicht „$ Rechnungen“
		return driveSkipRoot[l]
	case l == "windows" || l == "winnt":
		return exists(filepath.Join(parent, name, "System32"))
	case l == "programme":
		return exists(filepath.Join(parent, name, "Gemeinsame Dateien")) || exists(filepath.Join(parent, name, "Common Files"))
	}
	return false
}

// sysFile: Begleitdateien vom Mac (._Bild.jpg) und versteckte Albumcover des
// Media Players. Andere Systemdateien bleiben sichtbar: Manche Viren setzen das
// Kennzeichen auf eigene Fotos.
func sysFile(name string, system bool) bool {
	l := strings.ToLower(name)
	return strings.HasPrefix(l, "._") || strings.HasSuffix(l, ".ico") ||
		system && (strings.HasPrefix(l, "albumart") || l == "folder.jpg" || l == "desktop.jpg")
}

// phoneSys: am Handy versteckte Dateien und Ordner (Vorschaubilder, Papierkorb,
// Zwischenspeicher). Der Status-Ordner von WhatsApp bleibt.
func phoneSys(name string, dir bool) bool {
	if dir {
		return strings.HasPrefix(name, ".") && !strings.EqualFold(name, ".Statuses")
	}
	return strings.HasPrefix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".ico")
}

// phoneSysPath: Liegt der Ordner rel (ab dem Speicher, mit „/“) in einem
// Systembereich? Dieselben Regeln wie bei „Nur Medien“.
func phoneSysPath(plan mediaPlan, rel string) bool {
	mode, at := rune(mediaPick), ""
	for _, n := range strings.Split(strings.Trim(rel, "/"), "/") {
		if n == "" {
			continue
		}
		at = gopath.Join(at, n)
		if mode = plan.sub(mode, at); mode == mediaSkip || phoneSys(n, true) {
			return true
		}
	}
	return false
}

// adbRel: Pfad ab dem Speicher („/storage/emulated/0/DCIM“ → „DCIM“).
func adbRel(unix string) string {
	for _, p := range []string{"/storage/emulated/0", "/storage/self/primary", "/sdcard", "/mnt/sdcard"} {
		if unix == p || strings.HasPrefix(unix, p+"/") {
			return strings.TrimPrefix(unix[len(p):], "/")
		}
	}
	if r, ok := strings.CutPrefix(unix, "/storage/"); ok { // Speicherkarte: /storage/1234-5678/...
		_, r, _ = strings.Cut(r, "/")
		return r
	}
	return strings.TrimPrefix(unix, "/")
}

// adbMedia: aus der Liste des ganzen Speichers die Dateien der Art id.
func adbMedia(list []mtpEntry, id string) (res []mtpEntry) {
	plan, seen := newMediaPlan(nil), map[string]bool{}
	for _, e := range list {
		if !aggExt[id][strings.ToLower(adbExt(e.name))] || phoneSys(e.name, false) {
			continue
		}
		dir := gopath.Dir(adbUnixPath(e.path))
		skip, ok := seen[dir]
		if !ok {
			skip = phoneSysPath(plan, adbRel(dir))
			seen[dir] = skip
		}
		if !skip {
			res = append(res, e)
		}
	}
	return res
}
