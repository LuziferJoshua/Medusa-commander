package app

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lxTestDisk macht ein Image zur Platte und gibt den Pfad der Partition zurück.
func lxTestDisk(t *testing.T, img string) string {
	t.Helper()
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	d := lxDisk{number: 77, sig: img, size: st.Size(), sector: 512, dev: lxAligned{f, 512},
		rw: func() (extDev, error) { return os.OpenFile(img, os.O_RDWR, 0) }}
	set := func(f func() []lxDisk) (old func() []lxDisk) {
		lx.busy.Lock()
		defer lx.busy.Unlock()
		old, lxDisks = lxDisks, f
		return old
	}
	old := set(func() []lxDisk { return []lxDisk{d} })
	t.Cleanup(func() {
		set(func() []lxDisk { return nil })
		lxPlug()
		set(old)
		f.Close()
	})
	lxPlug()
	return lxHead + "Test"
}

func lxCopy(t *testing.T, src []source, dst string, po policy, o options) *job {
	t.Helper()
	var sc scanner
	p, err := sc.run(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	p.apply(po)
	j := newJob(p, o)
	go j.run()
	select {
	case <-j.finished:
	case <-time.After(60 * time.Second):
		t.Fatal("Kopie hängt")
	}
	return j
}

func sameTree(t *testing.T, a, b string) (n int) {
	t.Helper()
	read := func(p string) []byte {
		f, err := openAny(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	rdWalk(a, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		r, _ := filepath.Rel(a, p)
		q := filepath.Join(b, r)
		x, e1 := rdLstat(p)
		y, e2 := rdLstat(q)
		if e1 != nil || e2 != nil || x.IsDir() != y.IsDir() {
			t.Fatalf("%s: %v %v", r, e1, e2)
		}
		if n++; !d.IsDir() && (!bytes.Equal(read(p), read(q)) || !x.ModTime().Equal(y.ModTime())) {
			t.Fatalf("%s: anders", r)
		}
		return nil
	})
	return n
}

func TestLinuxWrite(t *testing.T) {
	for _, kind := range []string{"-t ext4", "-t ext3"} {
		t.Run(kind, func(t *testing.T) {
			img := extImage(t, 300, kind)
			root := lxTestDisk(t, img)
			src := t.TempDir()
			for i := range 300 {
				d := filepath.Join(src, "Fotos", fmt.Sprintf("Jahr %d", i%7), strings.Repeat("ü", i%5+1))
				os.MkdirAll(d, 0o755)
				b := bytes.Repeat([]byte{byte(i)}, i*i*7)
				p := filepath.Join(d, fmt.Sprintf("Bild %d.jpg", i))
				os.WriteFile(p, b, 0o644)
				os.Chtimes(p, time.Time{}, time.Unix(1e9+int64(i), 123456700))
			}
			os.WriteFile(filepath.Join(src, "Fotos", "film.mp4"), bytes.Repeat([]byte("film"), 10<<20), 0o644)
			from := []source{{path: filepath.Join(src, "Fotos")}}
			dst := filepath.Join(root, "Sicherung", "heute")

			// Ohne Freigabe geht nichts.
			before, _ := os.ReadFile(img)
			if j := lxCopy(t, from, dst, policySkip, options{Workers: 4}); len(j.errs) == 0 || j.filesOK.Load() > 0 {
				t.Fatal("ohne Freigabe geschrieben")
			}
			for _, err := range []error{fsMkdirAll(dst), fsRemoveAll(filepath.Join(root, "lost+found")), fsRename(filepath.Join(root, "lost+found"), filepath.Join(root, "x"))} {
				if err == nil {
					t.Fatal("ohne Freigabe geändert")
				}
			}
			if after, _ := os.ReadFile(img); !bytes.Equal(before, after) {
				t.Fatal("Image verändert")
			}
			p := lxOf(root)
			if err := p.fs.canWrite(); err != nil {
				t.Fatal(err)
			}
			p.allow(true)
			defer p.allow(false)
			free, _ := freeSpace(root)

			j := lxCopy(t, from, dst, policySkip, options{Workers: 12, BlockMB: 1, Verify: true, DirsFirst: true})
			if len(j.errs) > 0 || j.filesOK.Load() != 301 {
				t.Fatalf("%d kopiert, %q", j.filesOK.Load(), j.errs)
			}
			if err := fsck(img); err != nil { // muss ohne weiteres Zutun fertig sein
				t.Fatal(err)
			}
			n := sameTree(t, from[0].path, filepath.Join(dst, "Fotos"))
			if now, _ := freeSpace(root); free-now < 40<<20 {
				t.Errorf("frei: vorher %d, nachher %d", free, now)
			}
			var sc scanner // zweiter Lauf: alles gleich
			if pl, err := sc.run(from, dst); err != nil || len(pl.files) != 0 || pl.identical != 301 {
				t.Fatalf("zweiter Lauf: %d neu, %v", len(pl.files), err)
			}
			// geänderte Datei ersetzen, Schreibweise egal
			f := filepath.Join(src, "Fotos", "Jahr 1", "üü", "Bild 1.jpg")
			os.WriteFile(f, []byte("neu und anders"), 0o644)
			if j = lxCopy(t, from, dst, policyOverwrite, options{Workers: 2}); len(j.errs) > 0 || j.filesOK.Load() != 1 {
				t.Fatalf("ersetzen: %d %q", j.filesOK.Load(), j.errs)
			}
			sameTree(t, from[0].path, filepath.Join(dst, "Fotos"))
			// auf derselben Partition kopieren, umbenennen, verschieben
			if j = lxCopy(t, []source{{path: filepath.Join(dst, "Fotos")}}, filepath.Join(root, "zweite"), policySkip, options{Workers: 3}); len(j.errs) > 0 {
				t.Fatal(j.errs)
			}
			if err := fsRename(filepath.Join(root, "zweite", "Fotos"), filepath.Join(root, "Bilder")); err != nil {
				t.Fatal(err)
			}
			if k := sameTree(t, filepath.Join(root, "Bilder"), from[0].path); k != n {
				t.Errorf("%d statt %d", k, n)
			}
			if err := fsRename(filepath.Join(root, "Bilder"), filepath.Join(root, "BILDER")); err != nil {
				t.Fatal(err)
			}
			// löschen wie mit F8
			if gone, err := deleteChecked([]string{dst, filepath.Join(root, "zweite")}, wipeAll); err != nil || len(gone) != 2 {
				t.Fatal(gone, err)
			}
			if noBin([]string{dst}, 0) == "" {
				t.Error("Papierkorb auf Linux")
			}
			// zurück auf den PC verschieben
			back := t.TempDir()
			if j = lxCopy(t, []source{{path: filepath.Join(root, "BILDER")}}, back, policySkip, options{Workers: 4, Move: true}); len(j.errs) > 0 {
				t.Fatal(j.errs)
			}
			sameTree(t, from[0].path, filepath.Join(back, "BILDER"))
			if exists(filepath.Join(root, "BILDER")) {
				t.Error("Quelle noch da")
			}
			if err := fsck(img); err != nil {
				t.Fatal(err)
			}
			long := filepath.Join(root, strings.Repeat("ü", 128))
			if nameFits(long) || !nameFits(long[:len(long)-2]) {
				t.Error("Länge falsch geprüft")
			}

			// Die Platte verschwindet mitten in der Arbeit: Das muss gemeldet werden.
			if err := fsMkdirAll(filepath.Join(root, "verloren")); err != nil {
				t.Fatal(err)
			}
			q := lxOf(root)
			q.fs.w.mu.Lock()
			q.fs.w.dev.Close()
			q.fs.w.mu.Unlock()
			if err := lxSync(); err == nil {
				t.Error("verlorene Änderung nicht gemeldet")
			}
			if err := fsck(img); err != nil {
				t.Error(err)
			}
		})
	}
}
