package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Nimmt der Autopilot (oder der Einbruchschutz) eine Datei weg, während ein
// Kopierer auf das Ende des Ordners wartet, muss die angefangene Datei trotzdem
// fertig werden. Früher hielt der Wartende den letzten freien Platz fest, und die
// Kopie stand für immer.
func TestByDirNoDeadlock(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for i := range 6 {
		d := filepath.Join(src, fmt.Sprint("o", i))
		os.MkdirAll(d, 0o777)
		os.WriteFile(filepath.Join(d, "gross"), make([]byte, 6<<20), 0o644)
		os.WriteFile(filepath.Join(d, "klein"), make([]byte, 100), 0o644)
	}
	var sc scanner
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	j := newJob(p, options{Workers: 4, AutoMax: 4, BlockMB: 1, ByDir: true})
	j.simulate = func(int) { time.Sleep(4 * time.Millisecond) }
	go j.run()
	stop := time.After(20 * time.Second)
	for n := 0; ; n++ {
		select {
		case <-j.finished:
			if len(j.errs) > 0 || int(j.filesOK.Load()) != 12 {
				t.Error(j.errs, j.filesOK.Load())
			}
			return
		case <-stop:
			j.cancel()
			t.Fatalf("hängt bei %d von %d Dateien", j.filesOK.Load(), len(p.files))
		case <-time.After(9 * time.Millisecond):
			j.setWorkers([]int{4, 1, 3, 2, 1}[n%5])
			if j.filesOK.Load() > 8 {
				j.setWorkers(1) // so bleibt es: genau der Fall aus der Praxis
			}
		}
	}
}
