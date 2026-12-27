package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLive(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("alt"), 0o644)
	os.WriteFile(filepath.Join(dir, "m.txt"), nil, 0o644)
	a := &app{p: [2]*panel{{path: computerPath}, {}}}
	p := a.p[1]
	if err := p.load(dir, "m.txt"); err != nil {
		t.Fatal(err)
	}
	p.entries[p.cur].mark = true
	defer live.watch([2]string{})
	now := time.Now()
	a.applyLive(now)
	names := func() string {
		var l []string
		for _, e := range p.entries {
			l = append(l, e.name)
		}
		return strings.Join(l, " ")
	}
	old := p.current()
	live.add(filepath.Join(dir, "Bilder", "2019", "x.jpg"), 5, now)
	live.add(filepath.Join(dir, "Bilder", "2018", "y.jpg"), 5, now)
	live.add(filepath.Join(dir, "a.txt"), 7, now)
	live.add(filepath.Join(dir, "b.txt"), 9, now)
	live.add(dir+"2/fremd.txt", 9, now)
	if a.applyLive(now.Add(time.Second)) {
		t.Error("zu früh")
	}
	if !a.applyLive(now.Add(3*time.Second)) || names() != ".. Bilder a.txt b.txt m.txt" {
		t.Error(names())
	}
	if e := p.current(); e.name != "m.txt" || !e.mark || old.name != "m.txt" || p.entries[3].size != 9 || !p.entries[1].dir {
		t.Error("Auswahl", e, old, p.entries)
	}
	live.add(filepath.Join(dir, "Bilder", "2020", "z.jpg"), 5, now)
	if a.applyLive(now.Add(9 * time.Second)) {
		t.Error("nichts Neues zu sehen")
	}

	// Vom Handy: neu lesen, alle 5 Sekunden, nur wenn das Ziel zu sehen ist
	os.Mkdir(filepath.Join(dir, "WhatsApp"), 0o755)
	a.readLive(now)
	if strings.Contains(names(), "WhatsApp") {
		t.Error("ohne Kopie")
	}
	a.liveDirs = []string{filepath.Join(dir, "WhatsApp")}
	a.readLive(now)
	if names() != ".. WhatsApp b.txt m.txt" || p.current().name != "m.txt" || !p.current().mark {
		t.Error(names())
	}

	// Ein ganzer Auftrag meldet seine Dateien selbst.
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "q.txt"), []byte("hallo"), 0o644)
	dst := filepath.Join(dir, "Neu", "q.txt")
	os.Mkdir(filepath.Dir(dst), 0o755)
	in, _ := os.Stat(filepath.Join(src, "q.txt"))
	pl := &plan{files: []fileItem{{src: filepath.Join(src, "q.txt"), dst: dst, size: 5, mtime: in.ModTime()}}, bytes: 5}
	newJob(pl, options{Workers: 1, BlockMB: 1}).run()
	if !a.applyLive(now.Add(20*time.Second)) || !strings.Contains(names(), "Neu") {
		t.Error("Auftrag", names())
	}
}

func TestStripClick(t *testing.T) {
	a := &app{w: 100, h: 30, queueRow: -1}
	stripX.Store(50)
	stripY.Store(27)
	defer stripY.Store(0)
	if _, ok := a.stripAt(60, 27); ok {
		t.Error("ohne Auftrag")
	}
	a.jobs = []*task{{plan: &plan{}}}
	for _, c := range []struct {
		x, y, row int
		ok        bool
	}{{60, 27, 0, true}, {60, 28, 1, true}, {60, 29, 0, false}, {40, 27, 0, false}, {60, 26, 0, false}} {
		if row, ok := a.stripAt(c.x, c.y); row != c.row || ok != c.ok {
			t.Error(c, row, ok)
		}
	}
}
