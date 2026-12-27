package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Namen bis zur erlaubten Grenze müssen sich kopieren lassen, auch als Duplikat.
func TestLongNames(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	c := "ä"
	if runtime.GOOS == "windows" { // unter Wine zählt das Linux-Dateisystem Bytes
		c = "y"
	}
	long := cutName(strings.Repeat(c, maxName), maxName-5, nameLen)
	names := []string{long + "1.mp4", long + "2.mp4", "kurz.txt"}
	for i := range names[:2] {
		names[i] = cutName(long, maxName-6, nameLen) + names[i][len(long):]
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(src, n), []byte(n), 0o644); err != nil {
			t.Fatal(nameLen(n), err)
		}
	}
	for round := range 2 {
		var sc scanner
		p, err := sc.run([]source{{src, true}}, dst)
		if err != nil {
			t.Fatal(err)
		}
		p.apply(policyDuplicate)
		j := newJob(p, options{Workers: 4, AutoMax: 4, BlockMB: 1})
		j.run()
		if len(j.errs) > 0 || int(j.filesOK.Load()) != len(names) {
			t.Fatal(round, j.filesOK.Load(), j.errs)
		}
		for _, n := range names { // zweite Runde: am Ziel liegt etwas anderes
			f := p.files[0].dst
			os.WriteFile(filepath.Join(filepath.Dir(f), n), []byte("anders"+n), 0o644)
		}
	}
	n := 0
	filepath.Walk(dst, func(q string, i os.FileInfo, _ error) error {
		if !i.IsDir() {
			n++
			if b, _ := os.ReadFile(q); strings.HasSuffix(q, tmpSuffix) || len(b) == 0 {
				t.Error(q)
			}
		}
		return nil
	})
	if n != 2*len(names) {
		t.Error(n)
	}
	for in, want := range map[string]string{"a.txt": "a (2).txt", "b": "b (2)", "c.tar.gz": "c.tar (2).gz"} {
		if g := numbered("", in, 2); g != want {
			t.Error(g)
		}
	}
}
