package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Name am Ziel zu lang → steht in der Liste → neuer Name → Quelle umbenannt und kopiert.
func TestBadNames(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	p := &plan{}
	add := func(have, want string) {
		f := fileItem{src: filepath.Join(src, have), dst: filepath.Join(dst, want), size: 5}
		os.WriteFile(f.src, []byte("hallo"), 0o644)
		p.files = append(p.files, f)
		p.bytes += 5
	}
	add("gut.txt", "gut.txt")
	add("a.mp4", strings.Repeat("x", 259)+".mp4") // 8 zu viel
	add("b.mp4", strings.Repeat("x", 260)+".mp4")
	run := func(p *plan) *job {
		j := newJob(p, options{Workers: 2, AutoMax: 2, BlockMB: 1})
		j.run()
		return j
	}
	j := run(p)
	if len(j.badNames) != 2 || len(j.errs) != 2 || j.filesOK.Load() != 1 || !strings.Contains(strings.Join(j.errs, ""), "(8 Zeichen zu viel)") {
		t.Fatal(j.badNames, j.errs)
	}
	if l, _ := os.ReadDir(dst); len(l) != 1 {
		t.Error("Reste am Ziel:", len(l))
	}
	r := buildReport(j, 0, "x")
	if len(r.badNames) != 2 || !strings.Contains(r.text, "Zu lange Namen: 2") || strings.Contains(r.text, "nochmal starten") {
		t.Error(r.text)
	}
	used := map[string]bool{}
	n1 := freeShort(&j.badNames[0], used)
	used[strings.ToLower(filepath.Join(dst, n1))] = true
	n2 := freeShort(&j.badNames[1], used)
	if n1 == n2 || tooMuch(n1) > 0 || tooMuch(n2) > 0 || !strings.HasSuffix(n1, "x.mp4") || !strings.HasSuffix(n2, " (2).mp4") {
		t.Fatal(n1, n2)
	}
	for name, ok := range map[string]bool{"neu.mp4": true, "gut.txt": false, "a:b.mp4": false, "punkt.": false, n1: false, strings.Repeat("ä", 130): false} {
		if why := checkName(&j.badNames[1], name, used); (why == "") != ok {
			t.Error(name, why)
		}
	}
	for _, l := range longLines(j.badNames, 80) {
		if !strings.Contains(l, "Zeichen zu viel)") || !strings.Contains(l, ".mp4") {
			t.Error(l)
		}
	}
	// Beide nacheinander wie aus der Liste, die erst danach zugeht: nur eine Meldung.
	g := &fixGroup{pending: 2}
	for i, name := range []string{n1, "neu.mp4"} {
		f, ok := renameSource(j.badNames[i], name)
		if !ok || filepath.Base(f.src) != name {
			t.Fatal(f, ok)
		}
		q := run(&plan{files: []fileItem{f}, bytes: 5})
		if len(q.errs) > 0 {
			t.Fatal(q.errs)
		}
		g.pending--
		g.files++
		g.bytes += 5
		if _, ok := g.report(); ok {
			t.Error("Meldung zu früh")
		}
		for _, dir := range []string{src, dst} {
			if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != "hallo" {
				t.Error(dir, err)
			}
		}
	}
	g.closed = true
	if r, ok := g.report(); !ok || !strings.Contains(r.text, "2 umbenannte Dateien") {
		t.Error(r)
	}
	if !errors.Is(badName(&j.badNames[0]), errBadName) {
		t.Error("Fehlerart")
	}
}
