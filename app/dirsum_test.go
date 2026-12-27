package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirSums(t *testing.T) {
	root := t.TempDir()
	put := func(rel string, n int) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a/x", 100)
	put("a/tief/y", 2000)
	put("a/tief/noch/z", 30000)
	put("b/q", 7)
	os.Symlink(root, filepath.Join(root, "a", "kreis")) // darf nicht im Kreis zählen
	s := &dirSums{m: map[string]dirSum{}}
	want := func(names ...string) (l []sumWant) {
		for _, n := range names {
			in, err := os.Stat(filepath.Join(root, n))
			if err != nil {
				t.Fatal(err)
			}
			l = append(l, sumWant{filepath.Join(root, n), in.ModTime()})
		}
		return l
	}
	wait := func() {
		t.Helper()
		for range 500 {
			s.mu.Lock()
			busy := s.busy
			s.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("hängt")
	}
	size := func(n string) int64 {
		s.mu.Lock()
		defer s.mu.Unlock()
		if d, ok := s.m[sumKey(filepath.Join(root, filepath.FromSlash(n)))]; ok {
			return d.size
		}
		return -1
	}
	s.ask(0, want("a", "b"), true)
	if wait(); size("a") != -1 {
		t.Error("während einer Kopie gezählt")
	}
	s.ask(0, want("a", "b"), false)
	if wait(); size("a") != 32100 || size("b") != 7 || size("a/tief") != 32000 {
		t.Error(size("a"), size("b"), size("a/tief"))
	}
	if g := s.show(filepath.Join(root, "a")); g != "31,3 KB" {
		t.Error(g)
	}
	put("a/tief/noch/neu", 1) // Medusa hat etwas kopiert
	s.drop(filepath.Join(root, "a", "tief", "noch"))
	if size("a") != -1 || size("b") != 7 {
		t.Error("drop", size("a"), size("b"))
	}
	s.ask(0, want("a", "b"), false)
	if wait(); size("a") != 32101 {
		t.Error(size("a"))
	}
	put("b/direkt", 3) // von außen: am Datum des Ordners zu sehen
	at := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(root, "b"), at, at)
	s.ask(1, want("b"), false)
	if wait(); size("b") != 10 {
		t.Error(size("b"))
	}
	s.want = [2][]sumWant{}
	if s.goOn(filepath.Join(root, "a")) {
		t.Error("nicht mehr zu sehen")
	}
}
