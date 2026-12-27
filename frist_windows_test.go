package main

import (
	"os"
	"path/filepath"
	"testing"

	"medusa2/app"
)

// Die Deinstallation räumt die Einstellungen weg, lässt aber den Merker stehen: Sein
// Gegenstück in der Registry bleibt ja auch, und eine Neuinstallation wäre sonst gesperrt.
func TestPurgeKeepsFrist(t *testing.T) {
	d := t.TempDir()
	t.Setenv("AppData", d)
	d = filepath.Join(d, "MedusaCommander")
	os.MkdirAll(filepath.Join(d, "sub"), 0o755)
	for _, n := range []string{app.FristFile, "config.json", "sub/x"} {
		os.WriteFile(filepath.Join(d, n), []byte("{}"), 0o644)
	}
	purgeConfigData()
	l, _ := os.ReadDir(d)
	if len(l) != 1 || l[0].Name() != app.FristFile {
		t.Error(l)
	}
}
