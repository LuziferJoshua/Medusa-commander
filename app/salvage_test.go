package app

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// badDisk kann bestimmte Bereiche nicht lesen. exact: liefert, was davor steht.
type badDisk struct {
	b     []byte
	bad   []salvSpan
	exact bool
	reads int
}

func (d *badDisk) ReadAt(p []byte, off int64) (int, error) {
	d.reads++
	n := min(int64(len(p)), int64(len(d.b))-off)
	for _, s := range d.bad {
		if off < s.off+s.n && off+n > s.off {
			k := max(s.off-off, 0)
			if !d.exact {
				k = 0
			}
			copy(p[:k], d.b[off:])
			return int(k), fmt.Errorf("Data error: %w", syscall.EIO)
		}
	}
	copy(p[:n], d.b[off:])
	if n < int64(len(p)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

type memFile []byte

func (m memFile) WriteAt(p []byte, off int64) (int, error) { return copy(m[off:], p), nil }

func TestSalvage(t *testing.T) {
	rnd := rand.New(rand.NewSource(5))
	for round := range 60 {
		size := int64(1 + rnd.Intn(9<<20))
		if round == 0 {
			size = 30 << 20
		}
		d := &badDisk{b: make([]byte, size), exact: round%2 == 0}
		rnd.Read(d.b)
		for range rnd.Intn(5) {
			d.bad = append(d.bad, salvSpan{int64(rnd.Intn(int(size))) &^ 4095, int64(1+rnd.Intn(20)) * 4096})
		}
		slices.SortFunc(d.bad, func(a, b salvSpan) int { return int(a.off - b.off) })
		out := make(memFile, size)
		s := &salvage{r: d, w: out, size: size, exact: d.exact, stop: func() bool { return false }, quick: func() bool { return false }, show: func(string, int64, int64) {}}
		if err := s.run(); err != nil {
			t.Fatal(err)
		}
		isBad := make([]bool, size)
		for _, x := range d.bad {
			for i := x.off; i < min(x.off+x.n, size); i++ {
				isBad[i] = true
			}
		}
		lost := make([]bool, size)
		for _, x := range s.dead {
			for i := x.off; i < x.off+x.n; i++ {
				if lost[i] {
					t.Fatal("doppelt gezählt")
				}
				lost[i] = true
			}
		}
		extra := 0
		for i := range d.b {
			switch {
			case lost[i] && out[i] != 0 && out[i] != d.b[i], !lost[i] && out[i] != d.b[i]:
				t.Fatalf("Runde %d: Byte %d falsch, als verloren gemeldet: %v", round, i, lost[i])
			case isBad[i] && !lost[i]:
				t.Fatalf("Runde %d: kaputte Stelle %d nicht gemeldet", round, i)
			case lost[i] && !isBad[i]:
				extra++
			}
		}
		// Nur zwischen zwei kaputten Stellen in denselben 64 KB darf Gesundes verloren gehen.
		if extra > 64<<10*len(d.bad) || len(d.bad) == 1 && extra > 4096 {
			t.Errorf("Runde %d: %d gesunde Bytes verloren bei %v", round, extra, d.bad)
		}
		if d.reads > 40+int(size>>20)*20+len(d.bad)*80 {
			t.Errorf("Runde %d: %d Lesezugriffe bei %d kaputten Stellen", round, d.reads, len(d.bad))
		}
	}
	// „Genug versucht“ und Abbruch
	d := &badDisk{b: bytes.Repeat([]byte{7}, 5<<20), bad: []salvSpan{{1 << 20, 1 << 20}}}
	out := make(memFile, 5<<20)
	s := &salvage{r: d, w: out, size: 5 << 20, stop: func() bool { return false }, quick: func() bool { return true }, show: func(string, int64, int64) {}}
	if err := s.run(); err != nil || spanSum(s.dead) < 1<<20 || spanSum(s.dead) > 3<<20 {
		t.Fatal(err, spanSum(s.dead))
	}
	s = &salvage{r: d, w: out, size: 5 << 20, stop: func() bool { return true }, quick: s.quick, show: s.show}
	if err := s.run(); !errors.Is(err, errCancelled) {
		t.Fatal(err)
	}
}

// Von der Linux-Partition: Eine kaputte Stelle mitten in einem großen Film.
func TestSalvageLinux(t *testing.T) {
	img := extImage(t, 64, "")
	root := lxTestDisk(t, img)
	data := make([]byte, 9<<20+777)
	rand.New(rand.NewSource(1)).Read(data)
	src := filepath.Join(t.TempDir(), "q.bin")
	os.WriteFile(src, data, 0o644)
	run(t, "debugfs", "-w", "-R", "write "+src+" film.bin", img)
	raw, _ := os.ReadFile(img)
	at := int64(bytes.Index(raw, data[5<<20:5<<20+64]))
	if at < 0 {
		t.Fatal("Datei liegt nicht im Image")
	}
	d := &badDisk{b: raw, bad: []salvSpan{{at, 8192}}, exact: true}
	lx.busy.Lock()
	lxDisks = func() []lxDisk {
		return []lxDisk{{number: 78, sig: "kaputt", size: int64(len(raw)), sector: 512, dev: lxAligned{d, 512}}}
	}
	lx.busy.Unlock()
	lxPlug()
	dir := t.TempDir()
	no := func() bool { return false }
	r, err := salvageFile(root+string(filepath.Separator)+"film.bin", filepath.Join(dir, "film.bin"), no, no, func(string, int64, int64, int64) {})
	if err != nil {
		t.Fatal(err)
	}
	if r.lost != 8192 || !strings.HasSuffix(r.out, "film (gerettet).bin") {
		t.Fatal(r)
	}
	want := bytes.Clone(data)
	clear(want[5<<20 : 5<<20+8192])
	got, _ := os.ReadFile(r.out)
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatal("Inhalt falsch")
	}
	if l, _ := os.ReadDir(dir); len(l) != 1 {
		t.Fatal("Reste im Ordner", l)
	}
}

func TestUnreadableTwins(t *testing.T) {
	p := &plan{files: []fileItem{{id: 0, src: "/a/Film.mp4", dst: "/z/Film.mp4", size: 5}, {id: 1, src: "/b/film.mp4", dst: "/z/Film (2).mp4", size: 5}, {id: 2, src: "/a/x.mp3", dst: "/z/x.mp3", size: 9}, {id: 3, src: "/c/y.mp3", dst: "/z/y.mp3", size: 9}},
		res: []uint8{stBad, stNew, stBad, stRead}}
	p.skips = []skipItem{{name: "/q/Y.mp3", size: 9, dir: -1, state: stTwin}}
	l, n := (&task{plan: p, dst: "/z"}).unreadable()
	if n != 2 || len(l) != 1 || l[0].src != "/a/x.mp3" {
		t.Fatal(l, n)
	}
	if l, n := (*task)(nil).unreadable(); l != nil || n != 0 {
		t.Fatal(l, n)
	}
}

func run(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v %s", name, args, err, out)
	}
}
