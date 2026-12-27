package app

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Nachgetragen muss der Index genau dem entsprechen, was eine komplette neue
// Suche fände: nach Kopieren, Löschen, Umbenennen und Verschieben.
func TestIndexPatch(t *testing.T) {
	home, _ := os.MkdirTemp("", "medusa-test") // bleibt unter Windows evtl. liegen: Das Protokoll darin ist noch offen
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("AppData", home)
	idxOff.Store(false)
	base := t.TempDir()
	if runtime.GOOS == "windows" { // das Temp-Verzeichnis liegt in AppData, das die Suche auslässt
		var err error
		if base, err = os.MkdirTemp(`C:\`, "MedusaIndexTest"); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(base)
	}
	root := volumeRoot(base)
	r := rand.New(rand.NewSource(3))
	scan := func() []idxFile {
		var l []idxFile
		walkMedia(base, false, nil, func(full string, d fs.DirEntry) {
			if f, ok := idxEntry(root, full, d); ok {
				l = append(l, f)
			}
		})
		return l
	}
	names := func(l []idxFile) []string {
		var s []string
		for _, f := range l {
			s = append(s, fmt.Sprintf("%s %d %d %d", f.Rel, f.Size, f.Mod, f.Kind))
		}
		slices.Sort(s)
		return s
	}
	dirs := []string{"", "Filme", filepath.Join("Filme", "Alt"), "Ümläute", "AppData", ".versteckt", filepath.Join("Filme", "node_modules")}
	put := func(p string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, r.Intn(900)), 0o644)
	}
	file := func() string {
		return filepath.Join(base, dirs[r.Intn(len(dirs))], fmt.Sprintf("d%d%s", r.Intn(40), []string{".MP4", ".jpg", ".pdf", ".xyz"}[r.Intn(4)]))
	}
	for range 60 {
		put(file())
	}
	key := idxKey(root)
	idxMu.Lock()
	idxDrives[key] = &driveIdx{Root: root, When: time.Now(), Files: scan()}
	idxMu.Unlock()
	defer func() { idxMu.Lock(); delete(idxDrives, key); idxMu.Unlock() }()
	for n := range 300 {
		var c idxChange
		what := ""
		switch f := file(); r.Intn(5) {
		case 0, 1:
			put(f)
			c.files(f)
			what = "neu " + f
		case 2:
			os.Remove(f)
			c.removed(f)
			what = "weg " + f
		case 3:
			g := file()
			if _, err := os.Stat(f); err == nil && f != g {
				os.MkdirAll(filepath.Dir(g), 0o755)
				os.Rename(f, g)
				c.moved(f, g)
			}
			what = "umbenannt " + f + " -> " + g
		case 4:
			a, b := filepath.Join(base, "Filme"), filepath.Join(base, "Kino")
			if _, err := os.Stat(b); err == nil {
				a, b = b, a
			}
			if _, err := os.Stat(b); err != nil && os.Rename(a, b) == nil {
				c.moved(a, b)
			}
			what = "Ordner " + a + " -> " + b
		}
		c.now()
		idxMu.Lock()
		have := names(idxDrives[key].Files)
		idxMu.Unlock()
		if want := names(scan()); !slices.Equal(have, want) {
			t.Fatalf("Schritt %d (%s):\nhat  %s\nsoll %s", n, what, strings.Join(have, "\n     "), strings.Join(want, "\n     "))
		}
	}
	if l, ok := indexLookup(root, "vid", true); !ok || len(l) == 0 {
		t.Fatal("Index nicht benutzt", ok, len(l))
	}
}
