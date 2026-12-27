package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Vergleicht eine echte ext4-Partition Byte für Byte: MEDUSA_BIGIMG = Image, MEDUSA_BIGDIR = sie noch einmal, von Linux eingehängt.
func TestLinuxBig(t *testing.T) {
	img, dir := os.Getenv("MEDUSA_BIGIMG"), os.Getenv("MEDUSA_BIGDIR")
	if img == "" {
		t.Skip("nur auf Wunsch")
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
	sum := func(r io.Reader) string {
		h := sha256.New()
		n, _ := io.CopyBuffer(struct{ io.Writer }{h}, struct{ io.Reader }{r}, make([]byte, 7<<20+4096))
		return fmt.Sprintf("%d %x", n, h.Sum(nil)[:8])
	}
	l, _ := os.ReadDir(dir)
	n := 0
	for _, x := range l {
		if !x.Type().IsRegular() {
			continue
		}
		in, err := e.find([]string{x.Name()}, true)
		if err != nil {
			t.Error(x.Name(), err)
			continue
		}
		o, err := os.Open(filepath.Join(dir, x.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if a, b := sum(&lxFile{fs: e, in: in}), sum(o); a != b {
			t.Error("anders:", x.Name(), a, b)
		}
		o.Close()
		n++
	}
	t.Log(n, "Dateien gleich verglichen")
}
