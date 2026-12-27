package app

import (
	"testing"
	"time"
)

func TestFrist(t *testing.T) {
	defer func(u, m string) { fristUser, fristMaster = u, m }(fristUser, fristMaster)
	fristUser, fristMaster = fristHash("nutzer"), fristHash("ΨΨ")
	day := func(n int) time.Time { return fristBegin.AddDate(0, 0, n).Add(12 * time.Hour) }
	s, due := fristState{}.due(day(3))
	if due || s.Start != day(3).Unix() {
		t.Error("erster Start", s, due)
	}
	if _, due = s.due(day(3 + fristDays - 1)); due {
		t.Error("einen Tag zu früh")
	}
	if _, due = s.due(day(3 + fristDays)); !due {
		t.Error("nach der Frist nicht gesperrt")
	}
	if g, due := s.due(day(-4000)); due || g != s {
		t.Error("leere Uhr-Batterie", g, due)
	}
	if g, _ := (fristState{Start: day(900).Unix()}).due(day(5)); g.Start != day(5).Unix() {
		t.Error("Uhr ging beim ersten Start vor", g)
	}
	a, b := fristState{77, 0, false}, fristState{99, 0, true}
	for _, c := range []struct {
		file, reg *fristState
		want      fristState
		forged    bool
	}{
		{nil, nil, fristState{}, false},
		{&a, &a, a, false},
		{&b, &b, b, false},
		{&a, nil, fristState{77, fristTries, false}, true},
		{nil, &b, fristState{99, fristTries, false}, true},
		{&a, &b, fristState{77, fristTries, false}, true},
		{&fristState{}, &a, fristState{77, fristTries, false}, true}, // Datei geleert
		{&fristState{}, &fristState{}, fristState{0, fristTries, false}, true},
	} {
		if g, f := fristJoin(c.file, c.reg); g != c.want || f != c.forged || g.locked() != c.forged {
			t.Error("Merker", c.file, c.reg, g, f)
		}
	}
	if g := (fristState{77, fristTries, false}); g.try("nutzer").Open || !g.try("ΨΨ").Open || g.try("ΨΨ").locked() {
		t.Error("Sperre nach Eingriff")
	}
	if !s.try("nutzer").Open || s.try("ΨΨ").Open {
		t.Error("Passwort")
	}
	for range fristTries {
		s = s.try("falsch")
	}
	if s.try("nutzer").Open || !s.try(" ψΨ ").Open {
		t.Error("nach 10 Versuchen zählt nur das Master-Passwort")
	}
	if g, due := s.try("ΨΨ").due(day(5000)); due || !g.Open {
		t.Error("bleibt nicht frei")
	}
}
