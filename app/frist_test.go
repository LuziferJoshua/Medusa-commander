package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"medusa2/frei"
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
	s, _ = s.due(day(200))
	if g, due := s.due(day(199)); due || g != s || g.back(day(199)) {
		t.Error("kleine Korrektur der Uhr", g, due)
	}
	for _, n := range []int{190, 3, -4000} {
		if g, due := s.due(day(n)); due || g != s || !g.back(day(n)) {
			t.Error("Uhr zurückgestellt", n, g, due)
		}
	}
	if s.back(day(201)) || !(fristState{}).back(day(-30)) || (fristState{Open: true, Last: s.Last}).back(day(3)) {
		t.Error("back")
	}
	one, two := s, s
	two.Last += 99
	if g, forged := fristJoin(&one, &two); forged || g != two {
		t.Error("nur der letzte Start weicht ab", g, forged)
	}
	a, b := fristState{Start: 77, Fails: 0, Open: false}, fristState{Start: 99, Fails: 0, Open: true}
	for _, c := range []struct {
		file, reg *fristState
		want      fristState
		forged    bool
	}{
		{nil, nil, fristState{}, false},
		{&a, &a, a, false},
		{&b, &b, b, false},
		{&a, nil, fristState{Start: 77, Fails: fristTries, Open: false}, true},
		{nil, &b, fristState{Start: 99, Fails: fristTries, Open: false}, true},
		{&a, &b, fristState{Start: 77, Fails: fristTries, Open: false}, true},
		{&fristState{}, &a, fristState{Start: 77, Fails: fristTries, Open: false}, true}, // Datei geleert
		{&fristState{}, &fristState{}, fristState{Start: 0, Fails: fristTries, Open: false}, true},
	} {
		if g, f := fristJoin(c.file, c.reg); g != c.want || f != c.forged || g.locked() != c.forged {
			t.Error("Merker", c.file, c.reg, g, f)
		}
	}
	if g := (fristState{Start: 77, Fails: fristTries, Open: false}); g.try("nutzer").Open || !g.try("ΨΨ").Open || g.try("ΨΨ").locked() {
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

// Ein Setup mit eigenem Passwort: Das allgemeine gilt dort nicht mehr.
func TestFristOwn(t *testing.T) {
	defer func(u string) { fristUser = u }(fristUser)
	fristUser = fristHash("allgemein")
	d := t.TempDir()
	fristOwn(d)
	os.WriteFile(filepath.Join(d, frei.File), []byte("Unsinn"), 0o644)
	if fristOwn(d); !(fristState{}).try("allgemein").Open {
		t.Error("ohne eigenes Passwort")
	}
	os.WriteFile(filepath.Join(d, frei.File), frei.Stamp(nil, frei.Hash("Anna-Tiger-4827")), 0o644)
	if fristOwn(d); (fristState{}).try("allgemein").Open || !(fristState{}).try("Anna-Tiger-4827").Open {
		t.Error("eigenes Passwort")
	}
}
