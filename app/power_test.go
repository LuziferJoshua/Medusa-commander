package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPowerWatch(t *testing.T) {
	var log []string
	asked := 0
	state, fail := powerActive, error(nil)
	w := &powerWatch{name: "Ziel D:", ask: func() (powerState, error) { asked++; return state, fail },
		log: func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }}
	now := time.Now()
	show := func(w *powerWatch) string { return (&powerSet{list: []*powerWatch{w}}).show() }
	step := func(n int, working bool) {
		for range n {
			now = now.Add(powerEvery)
			w.step(now, working)
		}
	}
	step(100, true)
	if asked != 0 || show(w) != "Ziel D: arbeitet" || w.result(now) != "Ziel D: durchgehend wach" {
		t.Error("beim Schreiben gefragt", asked, show(w))
	}
	step(1, false)
	step(100, true)
	if asked != 1 || show(w) != "Ziel D: arbeitet" {
		t.Error("beim Schreiben gefragt", asked, show(w))
	}
	step(2, false)
	if asked != 3 || show(w) != "Ziel D: wach" || len(log) != 0 || w.result(now) != "Ziel D: durchgehend wach" {
		t.Error(asked, show(w), log, w.result(now))
	}
	state = powerIdleB
	step(30, false)
	fail = errNoPower // zwischendurch beschäftigt
	step(1, false)
	fail = nil
	if step(1, false); show(w) != "Ziel D: Köpfe geparkt" {
		t.Error(show(w))
	}
	state = powerIdleC
	step(10, false)
	step(1, true) // es geht weiter
	step(5, true)
	state = powerIdleB
	step(5, false)
	want := []string{"Köpfe geparkt, weil", "Drehzahl reduziert, weil", "wieder wach nach", "Köpfe geparkt, weil"}
	if len(log) != len(want) {
		t.Fatal(log)
	}
	for i, s := range want {
		if !strings.HasPrefix(log[i], "Ziel D: "+s) {
			t.Error(i, log[i])
		}
	}
	if r := w.result(now); !strings.Contains(r, "2-mal Köpfe geparkt, 1-mal Drehzahl reduziert, zusammen ") {
		t.Error(r)
	}

	log, asked, fail = nil, 0, errNoPower
	w = &powerWatch{name: "Ziel E:", ask: w.ask, log: w.log}
	step(50, false)
	if asked != 1 || len(log) != 1 || show(w)+w.result(now) != "" {
		t.Error("antwortet nicht", asked, log, show(w), w.result(now))
	}
	if s := (*powerSet)(nil); s.show()+s.result() != "" {
		t.Error("ohne")
	}
	// Zwei Platten nebeneinander, gezählt nach ihren Zugriffen
	n, busy, ok := int64(0), false, true
	mk := func(name string, st powerState) *powerWatch {
		return &powerWatch{name: name, ask: func() (powerState, error) { return st, nil }, log: func(string, ...any) {}, ops: func() (int64, bool, bool) { return n, busy, ok }}
	}
	two := &powerSet{list: []*powerWatch{mk("Ziel D:", powerActive), mk("Quelle F:", powerIdleB)}}
	for _, w := range two.list {
		w.tick(now)
	}
	n = 7
	two.list[0].tick(now)
	if s := two.show(); s != "Ziel D: arbeitet · Quelle F: Köpfe geparkt" {
		t.Error(s)
	}
	stuck := mk("Ziel G:", powerActive)
	stuck.ask = func() (powerState, error) { t.Error("gefragt, obwohl ein Zugriff offen ist"); return 0, nil }
	busy = true
	stuck.tick(now)
	busy, ok = false, false
	stuck.tick(now)
	if s := two.result(); !strings.HasPrefix(s, "Festplatten: Ziel D: durchgehend wach\nQuelle F: 1-mal Köpfe geparkt") {
		t.Error(s)
	}
	if powerState(0x55).known() || !powerStandby.known() || powerIdleA.asleep() || !powerStandby.asleep() {
		t.Error("Zustände")
	}
	if _, err := powerAsk(diskInfo{number: 1, bus: "USB", rotating: true}); err == nil || !strings.Contains(err.Error(), "USB") {
		t.Error("USB", err)
	}
}
