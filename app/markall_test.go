package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func marks(p *panel) string {
	var l []string
	for _, e := range p.entries {
		if e.mark {
			l = append(l, e.name)
		}
	}
	return strings.Join(l, " ")
}

func TestMarkAll(t *testing.T) {
	p := &panel{path: t.TempDir(), entries: []entry{{name: "..", up: true, dir: true}, {name: "» Bilder", quick: true, dir: true, path: "x"},
		{name: "ordner", dir: true}, {name: "verweis", dir: true, link: true}, {name: "a.jpg"}, {name: "wolke.txt", link: true}, {name: "versteckt", hidden: true}}}
	if n := p.markAll(true); n != 4 || marks(p) != "ordner a.jpg wolke.txt versteckt" {
		t.Error(n, marks(p))
	}
	if len(p.chosen()) != 4 {
		t.Error(p.chosen())
	}
	if n := p.markAll(false); n != 0 || marks(p) != "" {
		t.Error(n, marks(p))
	}
	(&app{}).group(p, '*')
	if p.cur = 1; strings.Contains(marks(p), "»") {
		t.Error(marks(p))
	}
	if (&app{}).mark(p); p.entries[1].mark {
		t.Error("Einfg auf einer Verknüpfung")
	}
	// Im Baum nur die Nachbarn des Cursors, nie Laufwerke oder Unterordner mit
	r := t.TempDir()
	in := func(s string) string { return filepath.Join(r, s) }
	p = &panel{tree: true, cur: 1, entries: []entry{{name: "platte", dir: true, drive: true, path: r}, {name: "a", dir: true, path: in("a")},
		{name: "innen", dir: true, path: in("a/innen")}, {name: "b", dir: true, path: in("b")}}}
	if p.markAll(true); marks(p) != "a b" {
		t.Error(marks(p))
	}
}

// MEDUSA_BENCHDIR zeigt auf eine kleine, schnelle RAM-Disk.
func TestBenchSmallDisk(t *testing.T) {
	dir := os.Getenv("MEDUSA_BENCHDIR")
	if dir == "" {
		t.Skip("keine RAM-Disk angegeben")
	}
	var stop atomic.Bool
	low, _ := freeSpace(dir)
	start := low
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				if f, _ := freeSpace(dir); f > 0 {
					low = min(low, f)
				}
			}
		}
	}()
	b, err := newBench(dir, &stop, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	pr, err := b.quick(dir)
	b.cleanup()
	close(done)
	t.Logf("frei am Anfang %s, am engsten %s, Ergebnis %+v", human(start), human(low), pr)
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Error("Reste:", left)
	}
}

// Eine sehr kurze Messung wird wiederholt, damit ein Ruckler sie nicht verfälscht.
func TestBenchSteady(t *testing.T) {
	b := &bench{per: 100 * time.Millisecond, ram: true}
	n := 0
	run := func(rate float64) func() (float64, error) {
		n = 0
		return func() (float64, error) {
			n++
			d := 10 * time.Millisecond
			if n == 1 {
				d *= 2 // Ruckler: gleiche Menge in doppelter Zeit
			}
			t := time.Now()
			time.Sleep(d)
			return rate * 0.01 / time.Since(t).Seconds(), nil
		}
	}
	if r, err := b.steady(run(10 << 30)); err != nil || n < 5 || r < 6<<30 || r > 10<<30 {
		t.Error("RAM-Disk", n, r, err)
	}
	b.ram = false
	if b.steady(run(200 << 30)); n != 1 { // 2 GB je Lauf: ein zweiter ginge über die Grenze
		t.Error("SSD", n)
	}
	b.per = time.Millisecond
	if b.steady(run(1)); n != 1 {
		t.Error("lange genug, trotzdem wiederholt", n)
	}
	n = 0
	if _, err := b.steady(func() (float64, error) { n++; return 0, errCancelled }); err != errCancelled || n != 1 {
		t.Error("Abbruch", n, err)
	}
}
