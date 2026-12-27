package app

import (
	"os"
	"path/filepath"
)

// launchArgs liest Startargumente aus dem Explorer-Rechtsklick:
//
//	MedusaCommander2.exe /copy "C:\Ordner"
//	MedusaCommander2.exe /orchestrate "C:\Ordner"
//
// Zurück kommt der Zielordner und ob gleich das Einordnen-Modul geöffnet wird.
func launchArgs() (path string, orchestrate bool) {
	for _, a := range os.Args[1:] {
		switch a {
		case "/orchestrate", "/einordnen":
			orchestrate = true
		case "/copy", "/kopieren", "/defender", "/tray":
			// bekannte Schalter: kein Pfad
		default:
			if mtpIsPath(a) || adbIsPath(a) || idevIsPath(a) { // Gerätepfad direkt öffnen
				path = a
				continue
			}
			if a == "" || a[0] == '/' || a[0] == '-' {
				continue
			}
			if fi, err := os.Stat(a); err == nil {
				if fi.IsDir() {
					path = a
				} else {
					path = filepath.Dir(a)
				}
			}
		}
	}
	return
}
