package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Schritt 1 legt alle Zielordner an, bevor eine Datei kommt; Schritt 2 geht
// Ordner für Ordner, jeden nur einmal.
func TestAdbPlan(t *testing.T) {
	old := planShow
	planShow = 10 * time.Millisecond
	defer func() { planShow = old }()
	d := t.TempDir()
	var fs []adbFile
	for i := range 30 {
		sub := []string{"Bilder/Kamera", "Videos", "Audio"}[i%3]
		n := string(rune('a'+i)) + ".x"
		fs = append(fs, adbFile{"/sdcard/" + n, filepath.Join(d, sub, n), 1, time.Time{}})
	}
	out, dirs := byFolder(fs)
	if len(out) != 30 || len(dirs) != 3 || dirs[0] != filepath.Join(d, "Bilder", "Kamera") {
		t.Fatal(len(out), dirs)
	}
	if b := adbBatches(out, func(adbFile) int { return 200 }); len(b) != 3 && filepath.Separator == '/' {
		t.Error("Ordner mehrfach angefasst:", len(b))
	}
	r := newMtpRun("t", "s")
	shown := 0
	if err := adbPlan("t", r, out, dirs, func() bool { return false }, func(string, []string) { shown++ }); err != nil || shown == 0 {
		t.Fatal(err, shown)
	}
	for _, x := range dirs {
		if st, err := os.Stat(x); err != nil || !st.IsDir() {
			t.Error("fehlt:", x)
		}
	}
	if adbPlan("t", r, out, dirs, func() bool { return true }, func(string, []string) {}) != errCancelled {
		t.Error("lässt sich nicht abbrechen")
	}
	if got := shortTo(d, dirs[0]); got != filepath.Join("Bilder", "Kamera") {
		t.Error(got)
	}
}

// Ein beschäftigtes Handy antwortet manchmal nicht: Speicher und Kapazität
// bleiben dann stehen, statt aus der Anzeige zu verschwinden.
func TestAdbCapKnown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht ein nachgemachtes adb")
	}
	d := t.TempDir()
	os.WriteFile(d+"/adb", []byte(`#!/bin/sh
[ -e "`+d+`/stumm" ] && exit 1
case "$*" in *df*) printf 'Filesystem 1024-blocks Used Available Capacity Mounted\n/dev/fuse 1000 400 600 40%% /storage/emulated\n';; *storage*) echo emulated;; esac
`), 0o755)
	useAdb(t, d+"/adb")
	for i := range 3 {
		if i == 1 {
			os.WriteFile(d+"/stumm", nil, 0o644)
		} else {
			os.Remove(d + "/stumm")
		}
		if st := adbStoragesKnown("CAP1"); len(st) != 1 {
			t.Error(i, st)
		}
		if tot, free := adbCapKnown("CAP1", "/sdcard"); tot != 1000<<10 || free != 600<<10 {
			t.Error(i, tot, free)
		}
	}
}

// „Dateien gleichzeitig“ gilt auch hier: Standard ist eine nach der anderen.
func TestAdbBatchSize(t *testing.T) {
	var fs []adbFile
	for i := range 700 {
		n := fmt.Sprintf("%03d.jpg", i)
		fs = append(fs, adbFile{"/sdcard/DCIM/" + n, filepath.Join("Z", n), 1, time.Time{}})
	}
	for most, want := range map[int]int{(&config{}).mtpFilesFor("neu"): 700, 10: 70, 300: 3} {
		n := 0
		b := adbBatches(fs, func(adbFile) int { return most })
		for _, x := range b {
			n += len(x)
			if len(x) > most {
				t.Error(most, len(x))
			}
		}
		if len(b) != want || n != 700 {
			t.Error(most, len(b), n)
		}
	}
	c := config{MtpFiles: 999}
	if c.fixMtp(); c.MtpFiles != 300 {
		t.Error(c.MtpFiles)
	}
}

// Eine Datei, von der nichts kommt, hält die Kopie nicht für immer auf.
func TestAdbStuck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht ein nachgemachtes adb")
	}
	d := t.TempDir()
	os.WriteFile(d+"/adb", []byte(`#!/bin/sh
case "$*" in
*devices*) printf 'List of devices attached\nS1 device\n';;
*haengt*) exec sleep 60;;
*pull*) for x; do :; done; printf 12345 > "$x";;
esac
`), 0o755)
	useAdb(t, d+"/adb")
	a := &app{}
	r := newMtpRun("t", "S1")
	r.adb, r.resp = true, time.Second
	no := func() bool { return false }
	view := func(string, []string) {}
	good, bad := adbFile{"/sdcard/gut.jpg", d + "/z/gut.jpg", 5, time.Time{}}, adbFile{"/sdcard/haengt.jpg", d + "/z/haengt.jpg", 5, time.Time{}}
	if rest, err := a.adbPullBatch(r, "S1", []adbFile{good}, no, view); err != nil || len(rest) != 0 || r.files != 1 {
		t.Fatal(rest, err, r.files)
	}
	for i := 1; i <= adbTries; i++ {
		r.act = time.Now()
		rest, err := a.adbPullBatch(r, "S1", []adbFile{bad}, no, view)
		if err != nil || (len(rest) == 0) != (i == adbTries) {
			t.Fatal(i, rest, err)
		}
	}
	if len(r.failed) != 1 {
		t.Error(r.failed)
	}
}

// useAdb: für diesen Test dieses adb nehmen.
func useAdb(t *testing.T, path string) {
	old := adbKits
	adbKits = func() []adbKit { return []adbKit{{"Test", path}} }
	t.Cleanup(func() { adbKits = old })
}
