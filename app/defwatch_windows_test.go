package app

import (
	"testing"
	"time"
)

func TestCPUTimesWindows(t *testing.T) {
	a, ok := cpuTimes()
	for t0, x := time.Now(), 0; time.Since(t0) < time.Second; x++ { // selbst rechnen
	}
	b, ok2 := cpuTimes()
	u, ok3 := b.since(a)
	t.Logf("%+v", u)
	if !ok || !ok2 || !ok3 || b.own-a.own < 300*time.Millisecond || u.own <= 0 || u.all <= 0 || u.all > 100 {
		t.Error(a, b, u)
	}
}
