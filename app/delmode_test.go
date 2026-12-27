package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteMode(t *testing.T) {
	d := t.TempDir()
	keep := filepath.Join(d, "bleibt")
	os.MkdirAll(keep, 0o755)
	os.WriteFile(filepath.Join(keep, "x"), []byte("1"), 0o644)
	dir := filepath.Join(d, "weg", "tief")
	os.MkdirAll(dir, 0o755)
	long := filepath.Join(dir, strings.Repeat("y", 250)+".mp4") // passt nicht in den Papierkorb
	os.WriteFile(long, []byte("1"), 0o644)
	os.WriteFile(filepath.Join(dir, "fest"), []byte("1"), 0o444) // schreibgeschützt
	os.Symlink(keep, filepath.Join(dir, "link"))
	if noBin([]string{long}, 1) == "" {
		t.Error("langer Pfad")
	}
	gone, err := deleteChecked([]string{filepath.Join(d, "weg")}, wipeAll)
	if err != nil || len(gone) != 1 {
		t.Fatal(gone, err)
	}
	if _, err := os.Stat(filepath.Join(keep, "x")); err != nil {
		t.Error("verknüpfter Ordner wurde mit geleert")
	}
	seen := map[string]bool{}
	for m := range delModes {
		seen[delModeText(m)] = true
	}
	if len(seen) != delModes || delModeText(0) != delModeText(delAskBin) {
		t.Error(seen)
	}
	t.Logf("%+v", binOf(d))
}

// Jede Einstellung hat eine Erklärung, und „Immer so“ gilt nur für ein Fenster.
func TestDeleteAlways(t *testing.T) {
	for m := range delModes {
		if menuHelp("● "+delModeText(m)) == "" {
			t.Error("Erklärung fehlt:", delModeText(m))
		}
	}
	a := &app{}
	for m, want := range map[int]bool{delWindows: false, delWipe: true} {
		a.cfg.DelMode = m
		p := filepath.Join(t.TempDir(), "x")
		if wipe, ok := a.askDelete("x", []string{p}, 1); noBin([]string{p}, 1) == "" && (!ok || wipe != want) {
			t.Error(delModeText(m), wipe, ok)
		}
	}
	if a.check != nil {
		t.Error("Häkchen blieb stehen")
	}
}
