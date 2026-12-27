package app

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Der Knopf „+ 1 Minute“ gilt genau für den Countdown, der gerade läuft.
func TestLonger(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	r := newMtpRun("t", "d")
	r.mon.loss, r.mon.floor, r.mon.hold, r.mon.hard = 75, 1<<20, 15*time.Second, true
	r.resp = 20 * time.Second
	button := func(now time.Time) string {
		_, l := r.view(now)
		if s := l[len(l)-1]; strings.HasPrefix(s, liveButton) {
			return s
		}
		return ""
	}
	t0 := time.Now()
	r.line("O "+b64("Messenger"), 0)
	r.act = t0
	if button(t0.Add(time.Second)) != "" {
		t.Error("Knopf ohne Countdown")
	}
	stall := func() int {
		for i := 1; i < 2000; i++ {
			if r.tick(t0.Add(time.Duration(i)*time.Second), -1, 0) != trigNone {
				return i
			}
		}
		return -1
	}
	if button(t0.Add(5*time.Second)) == "" {
		t.Error("kein Knopf beim Einlesen")
	}
	r.longer(t0.Add(5 * time.Second))
	r.longer(t0.Add(6 * time.Second))
	if s := r.countLine(t0.Add(7 * time.Second)); !strings.Contains(s, "Frist 7 Min.") {
		t.Error(s)
	}
	if !strings.Contains(button(t0.Add(7*time.Second)), "bisher +2") {
		t.Error(button(t0.Add(7 * time.Second)))
	}
	if n := stall(); n != 421 {
		t.Error("Einlesen verlängert:", n)
	}
	t0 = t0.Add(time.Hour) // das Handy meldet sich: wieder die normale Frist
	r.act = t0
	if n := stall(); n != 301 {
		t.Error("nächstes Einlesen:", n)
	}
	// Mitten in einer Datei.
	r.line("F "+b64("/x/a"), 0)
	t0 = t0.Add(time.Hour)
	r.act, r.curAt = t0, t0
	r.longer(t0.Add(15 * time.Second))
	if n := stall(); n != 81 {
		t.Error("keine Antwort verlängert:", n)
	}
	// Zu langsam: verlängern, dann schnell, dann wieder langsam.
	for _, more := range []int{0, 1, 2} {
		m := speedMon{floor: 1 << 20, hold: 15 * time.Second, hard: true}
		now, sum, at := time.Now(), int64(0), 0
		for i := 1; i < 400 && at == 0; i++ {
			sum += 100 << 10
			if i == 10 {
				m.more = time.Duration(more) * time.Minute
			}
			if m.updateHard(now.Add(time.Duration(i)*time.Second), sum, true) {
				at = i
			}
		}
		if want := 16 + 60*more; at < want-1 || at > want+1 {
			t.Error(fmt.Sprintf("Tempo, +%d: %d s", more, at))
		}
		sum += 1 << 30
		m.updateHard(now.Add(time.Duration(at+1)*time.Second), sum, true)
		if m.lowFor != 0 || m.more != 0 {
			t.Error("Verlängerung bleibt hängen:", m.lowFor, m.more)
		}
	}
	r.stage = "warte"
	if button(t0.Add(30*time.Second)) != "" {
		t.Error("Knopf während des Neustarts")
	}
	r.backing = true
	if button(t0.Add(30*time.Second)) == "" {
		t.Error("kein Knopf beim Warten auf das Handy")
	}
	r.backing, r.stage, r.mon.loss = false, "", -1
	if button(t0.Add(30*time.Second)) != "" {
		t.Error("Knopf, obwohl der Neustart aus ist")
	}
}

func TestProgressBox(t *testing.T) {
	for _, c := range []struct {
		class, title string
		button, bar  bool
		want         bool
	}{
		{"#32770", "Kopieren...", true, true, true},
		{"#32770", "", true, true, true},
		{"OperationStatusWindow", "25% abgeschlossen", false, false, true},
		{"OperationStatusWindow", "1 unterbrochene Aktion", false, false, false},
		{"OperationStatusWindow", "Dateien ersetzen oder überspringen", false, false, false},
		{"#32770", "Fehler beim Kopieren der Datei", true, false, false},
		{"#32770", "Frage", true, false, false},
		{"ConsoleWindowClass", "Kopieren", false, false, false},
	} {
		if isProgressBox(c.class, c.title, c.button, c.bar) != c.want {
			t.Errorf("%+v", c)
		}
	}
}
