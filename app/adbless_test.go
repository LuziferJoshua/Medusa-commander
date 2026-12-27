package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAdbLess(t *testing.T) {
	for _, c := range []struct {
		n     int
		since time.Duration
		again bool
		want  int
	}{{50, 0, false, 25}, {25, time.Hour, true, 12}, {12, time.Hour, true, 0}, {12, time.Minute, true, 6}, {12, 0, false, 0}, {1, 0, true, 0}} {
		if g := adbLess(c.n, c.since, c.again); g != c.want {
			t.Error(c, g)
		}
	}
	if !adbNamed("ADB.EXE funktioniert nicht mehr") || adbNamed("word.exe funktioniert nicht mehr") {
		t.Error("adbNamed")
	}
}

// adb.exe stürzt mitten in einer Portion ab: Die Dateien gelten nicht als
// unlesbar, sie kommen zurück.
func TestAdbPullCrash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht ein nachgemachtes adb")
	}
	d := t.TempDir()
	os.WriteFile(d+"/adb", []byte(`#!/bin/sh
case "$*" in
*devices*) printf 'List of devices attached\nS1 device\n';;
*pull*) shift 4; for x; do z=$x; done
 if [ $# -gt 3 ]; then printf 12345 > "$z/f0.jpg"; kill -SEGV $$; fi
 [ -d "$z" ] || case "$1" in *f3*) echo "error: denied" >&2; exit 1;; *) printf 12345 > "$z"; exit 0;; esac
 for x; do case "$x" in *f3*) ;; /sdcard*) printf 12345 > "$z/$(basename $x)";; esac; done; exit 1;;
esac
`), 0o755)
	useAdb(t, d+"/adb")
	old := adbG.count()
	t.Cleanup(func() {
		adbG.mu.Lock()
		adbG.crashes, adbG.rounds, adbG.until, adbG.off = nil, nil, time.Time{}, false
		adbG.mu.Unlock()
	})
	a, r := &app{}, newMtpRun("t", "S1")
	r.adb, r.resp = true, 5*time.Second
	no, view := func() bool { return false }, func(string, []string) {}
	var b []adbFile
	for i := range 5 {
		b = append(b, adbFile{fmt.Sprintf("/sdcard/f%d.jpg", i), filepath.Join(d, "z", fmt.Sprintf("f%d.jpg", i)), 5, time.Time{}})
	}
	rest, err := a.adbPullBatch(r, "S1", b, no, view)
	if err != nil || len(rest) != 4 || r.files != 1 || len(r.failed) != 0 || adbG.count() != old+1 {
		t.Fatal(len(rest), err, r.files, r.failed, adbG.count()-old)
	}
	if len(r.alone) != 0 {
		t.Error(r.alone)
	}
	rest, err = a.adbPullBatch(r, "S1", rest[1:3], no, view) // eine davon gibt Android nicht heraus
	if err != nil || len(rest) != 1 || !r.alone[rest[0].remote] || len(r.failed) != 0 {
		t.Fatal(rest, err, r.failed)
	}
	if rest, err = a.adbPullBatch(r, "S1", rest, no, view); err != nil || len(rest) != 0 || len(r.failed) != 1 {
		t.Fatal(rest, err, r.failed)
	}
}
