package app

import (
	"slices"
	"strings"
	"testing"
)

func TestAgain(t *testing.T) {
	for _, c := range []struct {
		miss, round int
		want        string
	}{{3, 0, "3 Dateien"}, {3, 2, "immer noch nicht"}, {1, 1, "1 Datei wurde immer noch"}, {copyBroke, 0, "nicht bis zum Ende"}} {
		if s := againText(c.miss, c.round, "\n  x.jpg"); !strings.Contains(s, c.want) {
			t.Error(c, s)
		}
	}
	r := &mtpRun{files: 3}
	if s := r.allHere(r.summary(false), nil); !strings.HasPrefix(s, "✔ Fertig. Alle") {
		t.Error(s)
	}
	if s := r.allHere(r.summary(true), errCancelled); strings.Contains(s, "✔") {
		t.Error(s)
	}
	if r.failed = []string{"x"}; strings.Contains(r.allHere(r.summary(false), nil), "✔") {
		t.Error("trotz Fehlern vollständig")
	}
	// Ist alles da, endet die Schleife ohne Rückfrage (sie würde hier hängen).
	n := 0
	(&app{p: [2]*panel{{path: t.TempDir()}, {path: t.TempDir()}}, diskByRoot: map[string]diskInfo{}}).copyLoop("x", nil, func() (int, string) { n++; return 0, "" })
	if n != 1 {
		t.Error("Durchgänge", n)
	}
	if g := oldLists([]string{"a", "b"}, 2); !slices.Equal(g, []string{"a"}) {
		t.Error(g)
	}
	if g := oldLists([]string{"a", "a"}, 2); len(g) != 0 { // dieselbe Datei, neu geschrieben
		t.Error(g)
	}
	if g := oldLists([]string{"a", "b"}, 0); len(g) != 2 {
		t.Error(g)
	}
	s := newSorter(t.TempDir(), "A")
	s.cat, s.deep, s.flat = true, 2, true
	s.moved = 7
	if s.fresh(); !s.cat || s.deep != 2 || s.flat || s.moved != 0 || s.dev != "A" {
		t.Error(s)
	}
	(*sorter)(nil).fresh()
}
