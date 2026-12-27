package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func monthSorter(dst, dev string) *sorter {
	s := newSorter(dst, dev)
	s.deep = 1
	return s
}

// Nur nach Jahr, und der Umzug aus den Monatsordnern.
func TestSortYear(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	os.MkdirAll(appDir(), 0o755)
	dst := t.TempDir()
	never, quiet := func() bool { return false }, func(string) {}
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	copyTo := func(s *sorter, id, body string, mtime time.Time) (there bool) {
		p, there, ok := s.aim(filepath.Join(s.stage, filepath.FromSlash(id)), filepath.Base(id), int64(len(body)), mtime)
		if !ok || there {
			return there
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
		os.Chtimes(p, mtime, mtime)
		s.done(p, int64(len(body)))
		return false
	}
	files := []struct {
		id, body string
		at       time.Time
	}{
		{"IS/a/foto.jpg", "eins", at}, {"IS/b/foto.jpg", "zwei!", at}, {"IS/c/foto.jpg", "drei..", at.AddDate(0, 1, 0)},
		{"IS/d/foto.jpg", "eins", at.AddDate(0, 2, 0)}, {"IS/z/foto.jpg", "eins", at}, {"IS/d/IMG_20240503_120000.jpg", "x", at}, {"IS/m/lied.mp3", "la", time.Time{}},
	}
	tree := func() (l []string) {
		filepath.Walk(dst, func(p string, i os.FileInfo, _ error) error {
			r, _ := filepath.Rel(dst, p)
			if b, e := os.ReadFile(p); e == nil {
				l = append(l, filepath.ToSlash(r)+"="+string(b))
			} else if x, _ := os.ReadDir(p); len(x) == 0 {
				l = append(l, filepath.ToSlash(r)+" leer")
			}
			return nil
		})
		return l
	}
	run := func(deep int, flat bool) (s *sorter, had int) {
		s = newSorter(dst, "A")
		t.Cleanup(s.close)
		s.deep, s.flat = deep, flat
		if e := s.begin(never, quiet); e != nil {
			t.Fatal(e)
		}
		for _, f := range files {
			if s.has(filepath.Join(s.stage, filepath.FromSlash(f.id)), int64(len(f.body))) || copyTo(s, f.id, f.body, f.at) {
				had++
			}
		}
		if e := s.settle(never, quiet); e != nil {
			t.Fatal(e)
		}
		sweepT(s)
		s.close()
		return s, had
	}
	if s, had := run(1, false); had != 0 || s.elsewhere() != 0 {
		t.Fatal(had, s.elsewhere(), tree())
	}
	if g := tree(); !slices.Contains(g, "Bilder/2023/09 September/foto.jpg=eins") {
		t.Fatal(g)
	}
	before := tree()
	if s, had := run(0, false); had != len(files) || s.elsewhere() != 6 || !slices.Equal(tree(), before) { // so lassen: nichts doppelt
		t.Fatal(had, tree())
	}
	s, had := run(0, true)
	want := []string{"Audio/Ohne Datum/lied.mp3=la", "Bilder/2023/foto (2).jpg=zwei!", "Bilder/2023/foto (3).jpg=drei..", "Bilder/2023/foto.jpg=eins", "Bilder/2024/IMG_20240503_120000.jpg=x"}
	if g := tree(); had != len(files) || !slices.Equal(g, want) || s.elsewhere() != 0 {
		t.Fatal(had, s.elsewhere(), g)
	}
	if _, had = run(0, false); had != len(files) || !slices.Equal(tree(), want) { // alles bekannt
		t.Fatal(had, tree())
	}
	// Leeres Ziel: gleich nur nach Jahr.
	dst = t.TempDir()
	run(0, false)
	if g := tree(); !slices.Equal(g, want) {
		t.Error(g)
	}
	// Mit Tag, dann zurück auf Monat, dann auf Jahr.
	dst = t.TempDir()
	run(2, false)
	day := []string{"Audio/Ohne Datum/lied.mp3=la", "Bilder/2023/09 September/2023-09-01/foto (2).jpg=zwei!", "Bilder/2023/09 September/2023-09-01/foto.jpg=eins",
		"Bilder/2023/10 Oktober/2023-10-01/foto.jpg=drei..", "Bilder/2023/11 November/2023-11-01/foto.jpg=eins", "Bilder/2024/05 Mai/2024-05-03/IMG_20240503_120000.jpg=x"}
	if g := tree(); !slices.Equal(g, day) {
		t.Error(g)
	}
	if _, had = run(1, true); had != len(files) || !slices.Contains(tree(), "Bilder/2023/10 Oktober/foto.jpg=drei..") || len(tree()) != len(day) {
		t.Error(had, tree())
	}
	if _, had = run(0, true); had != len(files) || !slices.Equal(tree(), want) {
		t.Error(had, tree())
	}
	// Nur nach Typ: aus den Jahresordnern, und gleich beim Kopieren.
	kind := []string{"Audio/lied.mp3=la", "Bilder/IMG_20240503_120000.jpg=x", "Bilder/foto (2).jpg=zwei!", "Bilder/foto (3).jpg=drei..", "Bilder/foto.jpg=eins"}
	if _, had = run(-1, true); had != len(files) || !slices.Equal(tree(), kind) {
		t.Error(had, tree())
	}
	dst = t.TempDir()
	run(-1, false)
	if g := tree(); !slices.Equal(g, kind) {
		t.Error(g)
	}
	if s, had := run(0, true); had != len(files) || s.elsewhere() != 0 || !slices.Equal(tree(), kind) { // flacher als verlangt: bleibt
		t.Error(had, tree())
	}
	s = newSorter(dst, "A")
	s.note("x/y.jpg\t1\tBilder/2020/01 Januar/y.jpg")
	os.MkdirAll(filepath.Join(dst, "Bilder/2020/01 Januar"), 0o755)
	if s.elsewhere() != 1 {
		t.Error(s.elsewhere())
	}
	if s.note("L\t" + s.layout()); s.elsewhere() != 0 {
		t.Error("fragt noch einmal")
	}
	s.close()
}
