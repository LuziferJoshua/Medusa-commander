package app

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// extCompare vergleicht, was der Leser sieht, mit dem, was Linux selbst zeigt
// (MEDUSA_EXT = Image, MEDUSA_EXTREF = dasselbe Image, von Linux eingehängt).
func TestExtReal(t *testing.T) {
	img, ref := os.Getenv("MEDUSA_EXT"), os.Getenv("MEDUSA_EXTREF")
	if img == "" || ref == "" {
		t.Skip("kein Image")
	}
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	e, err := extOpen(f)
	if err != nil {
		t.Fatal(err)
	}
	files, dirs, links := 0, 0, 0
	var bytesN int64
	var walk func(no uint32, dir string)
	walk = func(no uint32, dir string) {
		in, err := e.inode(no)
		if err != nil {
			t.Fatal(dir, err)
		}
		l, err := e.readDir(in)
		if err != nil {
			t.Fatal(dir, err)
		}
		want, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) != len(l) {
			t.Fatalf("%s: %d Einträge statt %d", dir, len(l), len(want))
		}
		for _, x := range l {
			p := filepath.Join(dir, x.raw)
			st, err := os.Lstat(p)
			if err != nil {
				t.Fatal(err)
			}
			in, err := e.inode(x.ino)
			if err != nil {
				t.Fatal(p, err)
			}
			if in.fsMode().Type() != st.Mode().Type() || !in.mtime.Equal(st.ModTime()) {
				t.Fatalf("%s: %v %v statt %v %v", p, in.fsMode(), in.mtime, st.Mode(), st.ModTime())
			}
			switch {
			case in.dir():
				dirs++
				walk(x.ino, p)
			case in.link():
				links++
				a, err := e.readlink(in)
				if b, _ := os.Readlink(p); a != b || err != nil {
					t.Fatalf("%s: Verknüpfung %q statt %q %v", p, a, b, err)
				}
			case st.Mode().IsRegular():
				files++
				bytesN += st.Size()
				if in.size != st.Size() {
					t.Fatalf("%s: %d statt %d Byte", p, in.size, st.Size())
				}
				g, _ := os.Open(p)
				a, b := sha256.New(), sha256.New()
				io.Copy(a, g)
				g.Close()
				buf := make([]byte, 300_007) // absichtlich krumm
				var at int64
				for at < in.size {
					n, err := e.readAt(in, buf, at)
					if n == 0 || err != nil && err != io.EOF {
						t.Fatalf("%s bei %d: %v", p, at, err)
					}
					b.Write(buf[:n])
					at += int64(n)
				}
				if !bytes.Equal(a.Sum(nil), b.Sum(nil)) {
					t.Fatalf("%s: Inhalt falsch", p)
				}
			}
		}
	}
	walk(extRoot, ref)
	t.Logf("%s %q: %d Dateien, %d Ordner, %d Verknüpfungen, %d MB gleich; %d Blöcke aus dem Journal", e.kind(), e.label, files, dirs, links, bytesN>>20, len(e.jrnl))
	if files == 0 {
		t.Fatal("nichts verglichen")
	}
}

func TestShowNames(t *testing.T) {
	l := []extEnt{{raw: "Bild.jpg"}, {raw: "bild.jpg"}, {raw: "a:b"}, {raw: "a_b"}, {raw: "gr\xfcn.txt"}, {raw: "aux"}, {raw: "x. "}}
	showNames(l)
	want := []string{"Bild.jpg", "bild (2).jpg", "a_b (2)", "a_b", "grün.txt", "_aux", "x_"}
	for i := range l {
		if l[i].name != want[i] {
			t.Errorf("%q: %q statt %q", l[i].raw, l[i].name, want[i])
		}
	}
}
