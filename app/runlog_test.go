package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunDone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", t.TempDir())
	if d := appDir(); os.MkdirAll(d, 0o755) != nil {
		t.Fatal(d)
	}
	a := &app{}
	run := func(ok bool) string {
		r := newMtpRun("t", "d")
		r.adb, r.batSize = true, 50
		r.files, r.xfer = 7200, 12<<30
		r.start = time.Now().Add(-2 * time.Hour)
		r.plan.at = r.start.Add(10 * time.Minute)
		return a.runDone(r, "adb 1", "Redmi 9C", nil, ok)
	}
	s := run(true)
	for _, w := range []string{"Kopiervorgang Redmi 9C:", "12,0 GB (7.200 Dateien) in 2 h 0 min 0 s", "6,0 GB/h", "60 Dateien je Minute", "Einlesen 10 min 0 s, reines Kopieren 1 h 50 min 0 s", "USB-Debugging, 50 auf einmal"} {
		if !strings.Contains(s, w) {
			t.Errorf("%q fehlt in\n%s", w, s)
		}
	}
	if strings.Contains(s, "Vergleich") {
		t.Error(s)
	}
	run(false) // abgebrochen: zählt nicht
	if n := len(a.cfg.Runs["adb 1"]); n != 1 {
		t.Error(n)
	}
	for i := 0; i < 4; i++ {
		s = run(true)
	}
	if strings.Count(s, "12,0 GB in 2 h") != runKeep || len(a.cfg.Runs["adb 1"]) != runKeep {
		t.Error(s)
	}
	b, _ := os.ReadFile(filepath.Join(appDir(), "kopierzeiten.txt"))
	if strings.Count(string(b), "Durchschnitt") != 6 || strings.Count(string(b), "nicht bis zum Ende") != 1 {
		t.Error(string(b))
	}
	if s := a.runDone(newMtpRun("t", "d"), "x", "y", nil, true); s != "" {
		t.Error(s)
	}
}

func TestPlanSum(t *testing.T) {
	r := newMtpRun("t", "d")
	r.whole, r.spaceOK, r.used, r.cap = true, true, 15<<30, 32<<30
	line := func() string { _, l := r.view(time.Now()); return strings.Join(l, "\n") }
	if s := line(); !strings.Contains(s, "von 15,0 GB") { // ohne Fahrplan wie bisher
		t.Error(s)
	}
	r.plan = copyPlan{reading: true, since: time.Now()}
	r.line("Y 1", 0)
	if !r.sizing || r.stallAfter() > r.readWait() {
		t.Error(r.sizing)
	}
	r.line("Y 0 3221225472 1", 0)
	r.plan.files = 100
	if s := line(); r.sizing || strings.Contains(s, "von 15,0 GB  (") || !strings.Contains(s, "3,0 GB") {
		t.Error(s)
	}
	r.line("P 5 100 3221225472 0", 0)
	if s := line(); !strings.Contains(s, "Kopiert: 0 B von 3,0 GB  (0 %)") || !strings.Contains(s, "15,0 GB belegt von 32,0 GB, samt Apps und System") {
		t.Error(s)
	}
	if b, f := r.remain(); b != 3<<30 || f != 100 {
		t.Error(b, f)
	}
	r.line("P 5 100 3221225472 3", 0) // drei ohne Angabe: geschätzt
	if s := line(); !strings.Contains(s, "von etwa 3,1 GB") {
		t.Error(s)
	}
	r.line("P 5 100 3221225472 40", 0) // zu viele ohne Angabe: keine Menge behaupten
	if s := line(); strings.Contains(s, "Kopiert: 0 B von") {
		t.Error(s)
	}
}
