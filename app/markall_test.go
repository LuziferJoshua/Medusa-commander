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
