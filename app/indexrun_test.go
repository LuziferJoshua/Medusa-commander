package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

// Alle Threads zusammen, mit Abbruch und Fortsetzen, müssen genau das finden,
// was die einfache Suche findet, jede Datei einmal.
func TestIndexRun(t *testing.T) {
	base := t.TempDir()
	for i := range 40 {
		for _, sub := range []string{"", "tief/noch tiefer", "AppData/x", ".git", "Windows.old/Windows", "Windows.old/Users"} {
			d := filepath.Join(base, fmt.Sprintf("Ordner%d", i), filepath.FromSlash(sub))
			os.MkdirAll(d, 0o755)
			for _, n := range []string{"a.mp4", "b.JPG", "c.pdf", "d.zip", "e.xyz"} {
				os.WriteFile(filepath.Join(d, n), make([]byte, i), 0o644)
			}
		}
	}
	for _, n := range []string{"Windows", "Program Files", "ProgramData", "Eigenes"} {
		os.MkdirAll(filepath.Join(base, n), 0o755)
		os.WriteFile(filepath.Join(base, n, "x.mp3"), nil, 0o644)
	}
	names := func(l []idxFile) (s []string) {
		for _, f := range l {
			s = append(s, fmt.Sprint(f))
		}
		slices.Sort(s)
		return s
	}
	for _, wide := range []bool{true, false} {
		var want []idxFile
		walkMedia(base, wide, nil, func(full string, d fs.DirEntry) {
			if f, ok := idxEntry(base, full, d); ok {
				want = append(want, f)
			}
		})
		for range 20 {
			r := newIdxRun(driveInfo{root: base}, wide)
			var n atomic.Int32
			go r.work(func() bool { return false }, nil) // Hintergrund
			r.all(func() bool { return n.Add(1) > 30 })  // Esc
			r.all(func() bool { return false })
			if got := names(r.files); !slices.Equal(got, names(want)) || len(got) < 400 {
				t.Fatalf("wide %v: %d statt %d", wide, len(got), len(want))
			}
			r.work(func() bool { return false }, nil) // fertig: endet sofort
		}
	}
	r := newIdxRun(driveInfo{root: filepath.Join(base, "gibt es nicht")}, true)
	if r.all(func() bool { return false }); r.err == nil {
		t.Fatal("Fehler fehlt")
	}
}

func TestDriveStars(t *testing.T) {
	for _, d := range driveAggDefs {
		if root, id, wide := localAggType(filepath.Join(t.TempDir(), d.label)); id != d.id || !wide || root == "" || kindBit[id] == 0 {
			t.Error(d.label, id, wide)
		}
	}
	for _, d := range localAggDefs {
		if _, id, wide := localAggType(filepath.Join(t.TempDir(), d.label)); id != d.id || wide {
			t.Error(d.label, id, wide)
		}
	}
}
