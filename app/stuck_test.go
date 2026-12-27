package app

import (
	"strings"
	"testing"
	"time"
)

func TestWhy(t *testing.T) {
	j := newJob(&plan{}, options{Workers: 1})
	now := time.Now()
	see := func(want string, at time.Time) {
		t.Helper()
		if g := j.why(at); want == "" && g != "" || !strings.Contains(g, want) {
			t.Errorf("%q statt %q", g, want)
		}
	}
	s := &slot{name: "/a/film.mkv"}
	s.phase.Store("")
	j.slots[0] = s
	j.moveTick(now)
	see("", now.Add(5*time.Second))
	j.rd.begin()
	j.moveTick(now.Add(40 * time.Second))
	see("auf die Quelle", now.Add(40*time.Second))
	see("film.mkv", now.Add(40*time.Second))
	for i := range 5 {
		j.moveTick(now.Add(time.Duration(61+i) * time.Second))
	}
	if len(j.events) != 1 || !strings.Contains(j.events[0], "auf die Quelle") {
		t.Error(j.events)
	}
	j.rd.end(100) // es geht weiter
	j.moveTick(now.Add(70 * time.Second))
	see("", now.Add(75*time.Second))
	j.wr.begin()
	see("auf das Ziel", now.Add(100*time.Second))
	j.wr.end(0)
	s.phase.Store("prüfe")
	see("prüft film.mkv", now.Add(100*time.Second))
	j.dirStep.Store(2)
	see("gleich fertig", now)
	j.dirStep.Store(0)
	j.resting, j.restEnd = true, now.Add(30*time.Second)
	see("weiter in 31 s", now)
	j.resting, j.paused = false, true
	see("angehalten", now)
}
