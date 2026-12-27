package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestFatReal kopiert auf ein echtes FAT16-Laufwerk (MEDUSA_FAT = leerer Einhängepunkt).
func TestFatReal(t *testing.T) {
	root := os.Getenv("MEDUSA_FAT")
	if root == "" {
		t.Skip("kein FAT-Laufwerk")
	}
	src := t.TempDir()
	at := time.Date(2026, 7, 1, 12, 0, 1, 0, time.UTC)
	write := func(name string, size int64) {
		p := filepath.Join(src, name)
		os.MkdirAll(filepath.Dir(p), 0o777)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(name)
		f.Truncate(size)
		f.Close()
		os.Chtimes(p, at, at)
	}
	run := func(from, to string, files int) *job {
		var sc scanner
		sc.p.keepSkips = true
		p, err := sc.run([]source{{from, true}}, to)
		if err != nil {
			t.Fatal(err)
		}
		p.apply(policySkip)
		j := newJob(p, options{Workers: 1, AutoMax: 1, BlockMB: 4, Verify: true})
		j.run()
		l := newCopyLog(p, "x", false, j.dirErrs)
		l.sort(logState, false)
		sum := ""
		for _, s := range l.states()[1:] {
			sum += l.chip(s) + "|"
		}
		t.Log(strings.Join(p.volumeInfo(to), " / "), "→", sum)
		if len(j.errs) > 0 {
			t.Log(j.errs[0])
		}
		if int(j.filesOK.Load()) != files && files >= 0 {
			t.Error("kopiert:", j.filesOK.Load(), "soll:", files, j.fatal)
		}
		return j
	}
	long := strings.Repeat("Urlaub ", 34) + "Strand 1.mp4" // der Treiber hier kann keine Umlaute
	write("a/"+long, 5<<20)
	write("a/leer.txt", 0)
	for i := range 300 {
		write(fmt.Sprintf("a/viele/Bild_%04d.jpg", i), int64(i*700))
	}
	a := filepath.Join(src, "a")
	run(a, root+"/ziel", 302)
	stamp := func(at time.Time) {
		filepath.Walk(root+"/ziel", func(p string, i os.FileInfo, _ error) error {
			if !i.IsDir() {
				os.Chtimes(p, at, at)
			}
			return nil
		})
	}
	time.Sleep(500 * time.Millisecond)
	stamp(at) // der FUSE-Treiber setzt beim Schließen verspätet die aktuelle Zeit
	if j := run(a, root+"/ziel", 0); j.plan.identical != 302 {
		t.Error("zweiter Lauf: identisch", j.plan.identical)
	}
	stamp(at.Add(time.Hour)) // Zeitumstellung
	if j := run(a, root+"/ziel", 0); j.plan.identical != 302 {
		t.Error("nach Zeitumstellung: identisch", j.plan.identical)
	}
	write("b/zu gross.mkv", 5<<30)
	write("b/geht.txt", 10)
	run(filepath.Join(src, "b"), root+"/ziel2", 1)
	for i := range 700 { // Hauptordner von FAT16: 512 Einträge
		write(fmt.Sprintf("c/ein etwas langer Name %04d.txt", i), 5)
	}
	j := run(filepath.Join(src, "c"), root, -1)
	if j.fatal != nil || len(j.errs) == 0 || !strings.Contains(j.errs[0], errDirFull.Error()) || j.filesOK.Load() < 50 {
		t.Error("Hauptordner:", j.filesOK.Load(), j.fatal, len(j.errs))
	}
	filepath.Walk(root, func(p string, i os.FileInfo, _ error) error {
		if strings.HasSuffix(p, tmpSuffix) {
			t.Error("Rest:", p)
		}
		return nil
	})
}
