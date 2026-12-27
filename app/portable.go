package app

import (
	"path/filepath"
	"slices"
	"strings"
)

// Portable Programme: Ordner, deren Programm ohne Setup läuft. Sie wandern auf Wunsch beim
// Sortieren als Ganzes, mit allem, was darin liegt.

const kindPort = "Portable Programme"

// portWith: Liegt so etwas neben einem Programm, gehört der Ordner zusammen.
var portWith = setOf(".dll", ".ini", ".cfg", ".conf", ".config", ".pak", ".jar", ".lng", ".lang", ".json", ".xml", ".so", ".dat")

func setupName(l string) bool { return strings.Contains(l, "setup") || strings.Contains(l, "install") }

// isPortable: Ist path so ein Ordner? Was ein Setup eingerichtet hat (unins000.exe), ist an
// Windows angemeldet und liefe woanders nicht mehr.
func isPortable(path string, names []string) bool {
	l := strings.ToLower(filepath.Base(path))
	if mediaDowns[l] || slices.Contains([]string{"desktop", "schreibtisch", "eigene dateien", "my documents", "documents", "dokumente", "bin", "tools", "programme"}, l) ||
		filepath.Dir(path) == path || isDriveRoot(path) {
		return false
	}
	exe, with, app, data := false, false, false, false
	for _, e := range names {
		n := strings.ToLower(e)
		x := filepath.Ext(n)
		switch {
		case n == "app" || n == "data":
			app, data = app || n == "app", data || n == "data"
		case strings.HasPrefix(n, "unins") && x == ".exe" || n == "uninstall.exe" || projFiles[n] || projExt[x]:
			return false
		case x == ".exe" && !setupName(n):
			exe = true
		case portWith[x] && n != "desktop.ini":
			with = true
		}
	}
	return exe && (with || app && data) // App und Data: so bauen es die PortableApps
}
