package app

import (
	"strings"
	"testing"
	"time"
)

func TestSlowWatch(t *testing.T) {
	const big, mb = 400 << 20, 1 << 20
	at, sum := time.Now(), int64(0)
	var rd, wr time.Duration
	run := func(s *slowWatch, sec int, rate float64, size int64, busy float64) (cuts int) {
		for range sec * 2 {
			at, sum = at.Add(500*time.Millisecond), sum+int64(rate*mb/2)
			wr, rd = wr+time.Duration(busy*5e8), rd+time.Duration((1-busy)*5e8)
			if s.tick(slowMark{at, sum, rd, wr}, size) {
				cuts++
			}
		}
		return cuts
	}
	var s slowWatch
	if run(&s, 60, 1, 100<<10, 0) != 0 || s.due {
		t.Error("kleine Dateien zählen nicht")
	}
	if run(&s, 60, 30, big, 0) != 0 || run(&s, 15, 2, big, 0) != 0 {
		t.Error("zu früh")
	}
	if run(&s, 10, 2, big, 0.1) == 0 || !s.due || s.rate/mb > 10 || s.busy > 0.2 {
		t.Error("Einbruch nicht erkannt", s.due, s.rate/mb, s.busy)
	}
	// Probe: einzeln, viel schneller. Danach wird nicht noch einmal nachgesehen.
	s.due, s.one, s.trial = false, true, trialOne
	s.clear()
	if run(&s, 25, 25, big, 0) == 0 || s.outcome < 20*mb {
		t.Error(s.outcome)
	}
	s.trial = trialNone
	s.clear()
	if run(&s, 60, 2, big, 0) != 0 || s.due {
		t.Error("mehr als einmal")
	}
	// Eine Pause (Neuverbinden) ist kein Einbruch.
	s = slowWatch{}
	run(&s, 15, 30, big, 0)
	at = at.Add(time.Minute)
	if run(&s, 15, 30, big, 0) != 0 {
		t.Error("Pause gezählt")
	}
}

func TestSlowWhy(t *testing.T) {
	const mb = 1 << 20
	for want, s := range map[string]string{
		"SD-Karte im Handy liest selbst nur 2,3 MB/s": slowWhy(2*mb, 2.3*mb, 0, storeName("/storage/1A2B-3C4D/DCIM/x.mp4")),
		"Ziellaufwerk bremst":                         slowWhy(2*mb, 40*mb, 0.9, "Der Speicher"),
		"schafft 40,0 MB/s, es liegt an USB":          slowWhy(2*mb, 40*mb, 0.1, storeName("/sdcard/x")),
		"Das Handy liefert":                           slowWhy(2*mb, 0, 0, "Der Speicher"),
	} {
		if !strings.Contains(s, want) {
			t.Error(want, "|", s)
		}
	}
	for u, want := range map[string]string{"/storage/1A2B-3C4D": "adb S 1A2B-3C4D", "/storage/1A2B-3C4D/DCIM/x": "adb S 1A2B-3C4D", "/sdcard": "adb S", "/storage/emulated/0/DCIM": "adb S", "/": "adb S", "": "adb S"} {
		if g := adbKey("S", u); g != want {
			t.Error(u, g)
		}
	}
	if adbStoreOf("/storage/1A2B-3C4D/DCIM") != "/storage/1A2B-3C4D" || adbStoreOf("/") != "/sdcard" || adbStoreOf("/sdcard/DCIM") != "/sdcard" {
		t.Error("Speicher")
	}
	if k := jobsKey("S", []adbJob{{remote: "/storage/1A"}, {remote: "/sdcard"}}); k != "adb S" {
		t.Error(k)
	}
	if k := jobsKey("S", []adbJob{{remote: "/storage/1A/DCIM"}}); k != "adb S 1A" {
		t.Error(k)
	}
}

// Jeder Speicher des Handys wird für sich gemessen und mit seinen Werten kopiert.
func TestTuneStores(t *testing.T) {
	if l := tuneStores("S", "/storage/1A2B-3C4D/DCIM"); len(l) != 1 || l[0].path != "/storage/1A2B-3C4D" || !strings.Contains(l[0].name, "SD-Karte") {
		t.Error(l)
	}
	if l := tuneStores("S", "/sdcard/DCIM"); len(l) != 1 || l[0].path != "/sdcard" {
		t.Error(l)
	}
	in, sd := phoneTune{Big: tuneSet{Files: 3}}, phoneTune{Big: tuneSet{Files: 1}}
	a := &app{}
	a.cfg.Tune = map[string]phoneTune{"adb S": in, "adb S 1A2B-3C4D": sd}
	if x := a.jobTune("S", "/storage/1A2B-3C4D", true, &in); x == nil || *x != sd {
		t.Error(x)
	}
	if x := a.jobTune("S", "/sdcard", true, &sd); x == nil || *x != in {
		t.Error(x)
	}
	if a.jobTune("S", "/storage/neu", true, &in) != nil || a.jobTune("S", "/sdcard", true, nil) != nil || a.jobTune("S", "/storage/neu", false, &in) != &in {
		t.Error("ohne Messung")
	}
	two := []tuneStore{{st: adbStorage{name: "Interner Speicher"}}, {st: adbStorage{name: "SD-Karte 1"}, r: tuneResult{big: []phoneLevel{{n: 1, want: 1, got: 1, bytes: 40 << 20, took: 20 * time.Second}}}}}
	if s := tuneText(two); !strings.Contains(s, "══ SD-Karte 1 ══") || !strings.Contains(s, "2,0 MB/s") || two[0].r.any() || !two[1].r.any() {
		t.Error(s)
	}
	if s := tuneText(two[1:]); strings.Contains(s, "══") {
		t.Error(s)
	}
}

func TestUsbWhole(t *testing.T) {
	l := []usbNode{{id: `USB\VID_04E8&PID_6860&MI_01\6&1`, adb: true}, {id: `USB\VID_0000&PID_0001\x`}, {id: `USB\VID_04E8&PID_6860\RZGL1`}}
	if g := usbWhole(l, "rzgl1"); g != l[2].id || usbWhole(l, "") != "" || usbWhole(l, "weg") != "" {
		t.Error(g)
	}
}

// Mehr als zweimal in 10 Minuten Handarbeit: Danach zählt nur noch Stillstand.
func TestSlowPlugs(t *testing.T) {
	var p plugLog
	at := time.Now()
	if p.add(at) || p.add(at.Add(6*time.Minute)) || p.add(at.Add(12*time.Minute)) || !p.add(at.Add(13*time.Minute)) {
		t.Error("Zeitfenster", p)
	}
	r := newMtpRun("x", "Handy")
	r.mon.loss, r.mon.hold = 75, 15*time.Second
	for range 3 {
		r.slowBack(5 * time.Second) // kam von selbst wieder
	}
	r.slowBack(time.Minute)
	r.slowBack(time.Minute)
	if r.slowOff {
		t.Error("zu früh")
	}
	r.slowBack(time.Minute)
	if !r.slowOff || !strings.Contains(r.slowNote, "umgesteckt") {
		t.Error("nicht abgeschaltet")
	}
	// Erst schnell, dann ewig langsam: kein Neustart. Gar nichts mehr: Neustart.
	for _, off := range []bool{false, true} {
		r := newMtpRun("x", "Handy")
		r.mon.loss, r.mon.hold, r.slowOff = 75, 15*time.Second, off
		r.cur, r.heard, r.steps = "a.mp4", true, 5
		now, live, seen := time.Now(), int64(0), int32(trigNone)
		r.act, r.curAt = now, now
		for i := range 600 {
			now = now.Add(500 * time.Millisecond)
			if live += 200 << 10; i < 200 {
				live += 10 << 20
			}
			if tr := r.tick(now, live, 0); tr != trigNone && seen == trigNone {
				seen = int32(tr)
			}
		}
		if (seen == trigSlow) == off || off && seen != trigNone {
			t.Error("langsam", off, seen)
		}
		for range 1200 {
			now = now.Add(500 * time.Millisecond)
			if tr := r.tick(now, live, 0); off && tr != trigNone {
				seen = int32(tr)
			}
		}
		if off && seen != trigStall {
			t.Error("Stillstand", seen)
		}
	}
}
