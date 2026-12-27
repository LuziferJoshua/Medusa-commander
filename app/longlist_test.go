package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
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
	if len(j.badNames) != 2 || len(j.errs) != 2 || j.filesOK.Load() != 1 || !strings.Contains(strings.Join(j.errs, ""), "zu lang wegen Ziellaufwerk") {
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
	if n1 == n2 || j.badNames[0].over(n1) > 0 || j.badNames[0].over(n2) > 0 || !strings.HasSuffix(n1, "x.mp4") || !strings.HasSuffix(n2, " (2).mp4") {
		t.Fatal(n1, n2)
	}
	for name, ok := range map[string]bool{"neu.mp4": true, "gut.txt": false, "a:b.mp4": false, "punkt.": false, "neu": false, "neu.MP4": true, n1: false, strings.Repeat("ä", 130) + ".mp4": false} {
		if why := checkName(&j.badNames[1], name, used); (why == "") != ok {
			t.Error(name, why)
		}
	}
	a := &app{longWait: []longItem{{fileItem: j.badNames[0]}, {fileItem: j.badNames[1]}}, jobs: []*task{{}}}
	if a.longReady() != nil {
		t.Error("Liste kommt, obwohl noch ein Auftrag wartet")
	}
	a.jobs = nil
	list := a.longReady()
	if len(list) != 2 || a.longReady() != nil {
		t.Fatal(list)
	}
	if n := columnName(strings.Repeat("a", 90)+"ende.mp4", 40); runewidth.StringWidth(n) != 40 || !strings.HasPrefix(n, "aaa") || !strings.Contains(n, "aende.mp4") {
		t.Error(n)
	}
	rows := []*longRow{{longItem: list[0]}, {longItem: list[1]}}
	if s, b := a.rowText(rows[0], 40); s != list[0].overText(filepath.Base(list[0].dst)) || b {
		t.Error(s, b)
	}
	for i, r := range rows {
		r.t = &task{verb: "Kopieren"}
		r.name = []string{n1, "neu.mp4"}[i]
		if s, b := a.rowText(r, 40); s != "[ Kopieren ]" || !b {
			t.Error(s, b)
		}
	}
	rows[1].out = true
	if s, b := a.rowText(rows[1], 40); s != "ausgelassen" || b || a.rowState(rows[1]) != rowOut || len(usedNames(rows, rows[0])) != 0 {
		t.Error(s, b)
	}
	rows[1].out = false
	if u := usedNames(rows, rows[0]); len(u) != 1 || !u[strings.ToLower(filepath.Join(dst, "neu.mp4"))] {
		t.Error(u)
	}
	// Schnell beide gestartet: Es bleibt bei zwei Aufträgen nacheinander, beide warten.
	keep := []fileItem{j.badNames[0], j.badNames[1]}
	qa := &app{jobWake: make(chan struct{}, 1), p: [2]*panel{{}, {}}}
	qg := &fixGroup{}
	for i, r := range rows {
		c := *r
		c.fileItem = fileItem{src: filepath.Join(src, "fehlt", "x"), dst: filepath.Join(dst, "y"), size: 5}
		rows[i] = &c
		qa.copyRow(&c, qg)
	}
	if len(qa.jobs) != 2 || qg.pending != 2 || qa.rowState(rows[0]) != rowWait || qa.rowState(rows[1]) != rowWait {
		t.Error(len(qa.jobs), qg.pending)
	}
	qa.jobs[0].j = newJob(qa.jobs[0].plan, options{Workers: 1})
	if s, _ := qa.rowText(rows[0], 40); qa.rowState(rows[0]) != rowRun || !strings.Contains(s, "0%") || !strings.Contains(s, "/s") {
		t.Error(s)
	}
	if s, _ := qa.rowText(rows[1], 40); s != "wartet ..." {
		t.Error(s)
	}
	qa.jobs[0].j.run()
	qa.jobs[0].done = true
	if s, b := qa.rowText(rows[0], 60); !b || !strings.Contains(s, "QUELLE NICHT GEFUNDEN") {
		t.Error(s)
	}
	j.badNames = keep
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

// Quelle passt, Ziel liegt tiefer: erst Rückmeldung, dann gekürzt kopieren.
func TestDeepTarget(t *testing.T) {
	defer func(n int) { maxPath = n }(maxPath)
	base := t.TempDir()
	src, dst := filepath.Join(base, "q"), filepath.Join(base, "ein", "viel", "tieferer", "Zielordner", "als", "vorher")
	os.MkdirAll(src, 0o777)
	name := strings.Repeat("Urlaub ", 8) + "x.mp4"
	os.WriteFile(filepath.Join(src, name), []byte("hallo"), 0o644)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("kurz"), 0o644)
	maxPath = nameLen(filepath.Join(src, name)) + 5
	var sc scanner
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	if i := strings.Join(p.volumeInfo(dst), "\n"); !strings.Contains(i, "!1 Dateien: zu lang wegen tieferer Ordnerstruktur") {
		t.Error(i)
	}
	j := newJob(p, options{Workers: 1, AutoMax: 1, BlockMB: 1})
	j.run()
	if len(j.badNames) != 1 || j.filesOK.Load() != 1 || !strings.Contains(j.errs[0], "Zeichen") {
		t.Fatal(j.badNames, j.errs)
	}
	f := j.badNames[0]
	if errState(checkPath(&f)) != stDeep || !strings.Contains(f.overText(name), "zu viel: tieferer Ordner") {
		t.Error(checkPath(&f), f.overText(name))
	}
	short := freeShort(&f, map[string]bool{})
	if short == "" || !strings.HasSuffix(short, ".mp4") || f.over(short) > 0 || checkName(&f, name, nil) == "" {
		t.Fatal(short)
	}
	cut, ok := renameSource(f, short)
	if !ok || nameLen(cut.dst) > maxPath || cut.deep() {
		t.Error(cut.dst, ok)
	}
	k := newJob(&plan{files: []fileItem{cut}, bytes: 5}, options{Workers: 1, AutoMax: 1, BlockMB: 1})
	k.run()
	if b, _ := os.ReadFile(cut.dst); string(b) != "hallo" || len(k.errs) > 0 {
		t.Error(cut.dst, k.errs)
	}
	maxPath = nameLen(filepath.Dir(f.dst)) + 4 // der Ordner allein füllt den Platz
	if n := freeShort(&fileItem{src: "x", dst: f.dst}, nil); n != "" {
		t.Error("Kürzen kann nicht helfen:", n)
	}
}
