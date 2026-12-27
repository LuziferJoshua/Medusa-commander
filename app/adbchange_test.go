package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Was sich am Handy während der Kopie ändert, verschwindet oder gesperrt ist, darf
// nicht zur Rückfrage „Wiederholen?“ führen. Was wirklich noch kommen könnte, schon.
func TestAdbChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht sh")
	}
	d := t.TempDir()
	// neu: inzwischen 8 statt 5 Byte. weg: gelöscht. zu: gesperrt. halb: Übertragung
	// kürzer als am Handy. gut: normal.
	os.WriteFile(d+"/adb", []byte(`#!/bin/sh
case "$*" in
*devices*) printf 'List of devices attached\nS1 device\n';;
*get-state*) echo device;;
*"ls -Al"*neu*) echo '-rw-rw---- 1 root sdcard_rw 8 2026-12-27 03:00 neu.db'; echo @@ENDE@@;;
*"ls -Al"*weg*) echo 'ls: /sdcard/weg.jpg: No such file or directory'; echo @@ENDE@@;;
*"ls -Al"*zu*) echo '-rw------- 1 root root 5 2026-12-27 03:00 zu.db'; echo @@ENDE@@;;
*"ls -Al"*halb*) echo '-rw-rw---- 1 root sdcard_rw 9 2026-12-27 03:00 halb.mp4'; echo @@ENDE@@;;
*pull*) shift 4; for x; do z=$x; done; e=0
 for x; do [ "$x" = "$z" ] && [ $# -gt 1 ] && continue; o=$z; [ -d "$z" ] && o="$z/$(basename "$x")"
  case "$x" in *neu*) printf 12345678 > "$o";; *weg*|*zu*) echo "adb: error: denied" >&2; e=1;; *halb*) printf 123 > "$o";; *gut*) printf 12345 > "$o";; esac; done; exit $e;;
esac
`), 0o755)
	useAdb(t, d+"/adb")
	a, r := &app{}, newMtpRun("t", "S1")
	r.adb, r.resp = true, 5*time.Second
	no, view := func() bool { return false }, func(string, []string) {}
	names := []string{"gut.jpg", "neu.db", "weg.jpg", "zu.db"}
	get := func(names ...string) {
		for _, n := range names {
			b := []adbFile{{"/sdcard/" + n, filepath.Join(d, "z", n), 5, time.Time{}}}
			r.total += 5
			for i := 0; len(b) > 0; i++ {
				rest, err := a.adbPullBatch(r, "S1", b, no, view)
				if err != nil || i > 6 {
					t.Fatal(n, i, rest, err)
				}
				b = rest
			}
		}
	}
	get(names...)
	if r.files != 2 || r.changed != 1 || r.vanished != 1 || !slices.Equal(r.failed, []string{"/sdcard/zu.db"}) || r.missing(false) != 0 {
		t.Fatal(r.files, r.changed, r.vanished, r.failed, r.missing(false))
	}
	if r.done != 13 || r.total != 18 { // 5 + 8 da, 5 gesperrt
		t.Error(r.done, r.total)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "z", "neu.db")); string(b) != "12345678" {
		t.Errorf("%s", b)
	}
	s := r.allHere(r.summary(false), nil)
	for _, want := range []string{"✔ Fertig. Alles, was das Handy herausgibt", "1 Datei änderte sich", "1 Datei wurde während", "zu.db"} {
		if !strings.Contains(s, want) {
			t.Error(want, "fehlt in", s)
		}
	}
	get("halb.mp4") // nie vollständig: das muss auffallen
	if r.files != 2 || r.missing(false)+len(r.final) != 2 || r.missing(false) == 0 {
		t.Error(r.files, r.failed, r.final)
	}
	if q := againText(r.missing(false), 0, r.misses()); !strings.Contains(q, "halb.mp4") {
		t.Error(q)
	}
	r = newMtpRun("t", "S1")
	if r.unread = []string{"data", "obb"}; r.missing(false) != 0 {
		t.Error("gesperrte Android-Ordner")
	}
	if r.unread = append(r.unread, "DCIM"); r.missing(false) != 1 || !strings.Contains(fmt.Sprint(r.misses()), "DCIM") {
		t.Error(r.misses())
	}
}
