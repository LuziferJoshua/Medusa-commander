package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Leere Videos werden nicht kopiert, sondern gemeldet. Leere Textdateien sind Absicht.
func TestCopyEmpty(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for n, s := range map[string]string{"film.mp4": "", "gut.mp4": "x", "notiz.txt": "", "sub/__init__.py": "", "sub/bild.JPG": ""} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	var sc scanner
	sc.p.keepSkips = true
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	j := newJob(p, options{Workers: 1, AutoMax: 1, BlockMB: 1, Move: true})
	j.run()
	for n, want := range map[string]bool{"film.mp4": false, "gut.mp4": true, "notiz.txt": true, "sub/__init__.py": true, "sub/bild.JPG": false} {
		if _, err := os.Stat(filepath.Join(dst, n)); (err == nil) != want {
			t.Error("Ziel", n)
		}
		if _, err := os.Stat(filepath.Join(src, n)); (err != nil) != want { // beim Verschieben bleibt das Leere da
			t.Error("Quelle", n)
		}
	}
	r := buildReport(j, 0, "x")
	if p.empty.n != 2 || !strings.Contains(r.text, "2 Dateien sind leer") || !strings.Contains(r.text, "film.mp4") {
		t.Error(p.empty, r.text)
	}
	if l := newCopyLog(p, "x", true, nil); l.count[stEmpty] != 2 {
		t.Error(l.count)
	}
}
