package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDropEmpty(t *testing.T) {
	dst := t.TempDir()
	at := func(p string) string { return filepath.Join(dst, filepath.FromSlash(p)) }
	for _, d := range []string{"IS/DCIM/a", "IS/DCIM/b/c", "IS/leer/tief", "meins/leer", "Bilder/2023/09 September", "Bilder/2024"} {
		os.MkdirAll(at(d), 0o755)
	}
	os.WriteFile(at("IS/DCIM/a/x.jpg"), []byte("x"), 0o644)
	os.WriteFile(at("Bilder/2024/x.jpg"), nil, 0o644) // auch eine leere Datei ist eine Datei
	never := func() bool { return false }
	l := append(dirsUnder(at("Bilder"), never), at("IS/DCIM/a"), at("IS/DCIM/b/c"), at("IS/leer/tief"), at("IS/gibtsnicht"), at("IS/DCIM/a/x.jpg"), dst, filepath.Dir(dst))
	if n := dropEmpty(dst, l, never); n != 6 { // b/c, b, leer/tief, leer, 2023/09 September, 2023
		t.Error(n)
	}
	for p, want := range map[string]bool{"IS/DCIM/a/x.jpg": true, "IS/DCIM/b": false, "IS/leer": false, "meins/leer": true, "Bilder/2023": false, "Bilder/2024/x.jpg": true, ".": true} {
		if exists(at(p)) != want {
			t.Error(p, !want)
		}
	}
	// Alles leer: Das Ziel selbst bleibt.
	dst = t.TempDir()
	os.MkdirAll(at("A/B"), 0o755)
	if n := dropEmpty(dst, []string{at("A/B")}, never); n != 2 || !exists(dst) {
		t.Error(n)
	}
	if inside(at("A"), at("AB/c")) || inside(at("A"), at("A")) || !inside(at("A"), at("A/..b")) {
		t.Error("inside")
	}
}

func sweepT(s *sorter) {
	var l []string
	for d := range s.used {
		l = append(l, filepath.Join(s.dst, d))
	}
	dropEmpty(s.dst, l, func() bool { return false })
}
