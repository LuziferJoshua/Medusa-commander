package app

import (
	"strings"
	"testing"
	"time"
)

func TestCPUBrake(t *testing.T) {
	run := func(limit int, u cpuUse, n int, b *cpuBrake) time.Duration {
		m := &cpuMeter{n: b.seen}
		b.limit = limit
		var d time.Duration
		for range n {
			m.add(u)
			d = b.pause(m, time.Second)
			if x := b.pause(m, time.Second); x != d {
				t.Error("eine Messung zählt doppelt", d, x)
			}
		}
		return d
	}
	full, calm := cpuUse{def: 55, adb: 4, all: 97}, cpuUse{def: 20, adb: 10, all: 60}
	b := &cpuBrake{}
	if d := run(85, full, 1, b); d != 150*time.Millisecond || !strings.Contains(b.text(), "85 %") {
		t.Error(d, b.text())
	}
	if d := run(85, full, 30, b); d != time.Second { // nie langsamer als halbes Tempo
		t.Error(d)
	}
	if d := run(85, cpuUse{def: 40, all: 80}, 5, b); d != time.Second { // knapp darunter: halten
		t.Error(d)
	}
	if d := run(85, calm, 20, b); d != 0 || b.text() != "" {
		t.Error(d, b.text())
	}
	if d := run(85, cpuUse{def: 3, own: 35, adb: 3, all: 100}, 9, &cpuBrake{}); d != 0 { // andere Programme schuld
		t.Error(d)
	}
	if d := run(0, full, 9, &cpuBrake{}); d != 0 {
		t.Error(d)
	}
	if (&cpuBrake{limit: 85}).pause(nil, time.Second) != 0 {
		t.Error("ohne Messung")
	}
	for v, want := range map[int]string{0: "AUS", 85: "AN – unter 85 %", 70: "AN – unter 70 %", 33: "AUS"} {
		if c := (config{CPUMax: v}); !strings.HasPrefix(c.cpuMaxText(), want) {
			t.Error(v, c.cpuMaxText())
		}
	}
}
