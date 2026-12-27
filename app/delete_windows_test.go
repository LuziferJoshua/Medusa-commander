package app

import (
	"os"
	"path/filepath"
	"testing"
)

// Echtes Löschen über Windows, einmal frei und einmal mit offener Datei.
func TestDeleteWindows(t *testing.T) {
	for _, open := range []bool{false, true} {
		d := t.TempDir()
		var l []string
		for _, n := range []string{"Audio", "Bilder", "Sonstiges"} {
			p := filepath.Join(d, n)
			os.MkdirAll(p, 0o777)
			os.WriteFile(filepath.Join(p, "a.txt"), []byte("x"), 0o666)
			l = append(l, p)
		}
		var f *os.File
		if open {
			f, _ = os.Open(filepath.Join(l[0], "a.txt"))
		}
		g, err := deleteChecked(l, recycle)
		es, _ := os.ReadDir(d)
		t.Logf("offen=%v weg=%d noch da=%d: %v", open, len(g), len(es), err)
		if len(g)+len(es) != 3 || (len(es) > 0) != (err != nil) {
			t.Error("Meldung passt nicht zum Ordner")
		}
		if f != nil {
			f.Close()
		}
	}
}

// Namen, die Windows anzeigt, aber nicht löschen kann.
func TestDeleteBadNamesWindows(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "Audio")
	if err := os.MkdirAll(lp(p)+`\Ordner.`, 0o777); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{`\Ordner.\Lied.`, `\Bild.jpg `, `\ok.txt`} {
		if err := os.WriteFile(lp(p)+n, []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("Papierkorb allein:", recycle([]string{p}))
	if _, err := os.Stat(lp(p)); err != nil {
		t.Log("hier geht es auch so")
		return
	}
	if g, err := deleteChecked([]string{p}, recycle); err != nil || len(g) != 1 {
		t.Error(g, err)
	}
}
