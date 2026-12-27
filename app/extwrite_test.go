package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// extKinds: so formatiert mkfs die Test-Images.
var extKinds = []struct {
	name string
	mb   int
	args string
}{
	{"ext4", 200, "-t ext4"},
	{"ext4-1k", 60, "-t ext4 -b 1024"},
	{"ext4-2k", 100, "-t ext4 -b 2048 -G 4"},
	{"ext4-crc16", 200, "-t ext4 -O ^metadata_csum,uninit_bg"},
	{"ext4-alt", 200, "-t ext4 -O ^metadata_csum,^64bit,^flex_bg -I 128"},
	{"ext4-ohne-journal", 200, "-t ext4 -O ^has_journal"},
	{"ext3", 200, "-t ext3"},
	{"ext3-1k", 60, "-t ext3 -b 1024"},
	{"ext2", 200, "-t ext2"},
	{"ext2-1k", 40, "-t ext2 -b 1024"},
}

func extImage(t *testing.T, mb int, args string) string {
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		t.Skip("mkfs.ext4 fehlt")
	}
	img := filepath.Join(t.TempDir(), "img")
	if out, err := exec.Command("mkfs.ext4", append(strings.Fields(args), "-q", "-F", "-L", "Test", img, fmt.Sprint(mb, "M"))...).CombinedOutput(); err != nil {
		t.Fatalf("mkfs: %v %s", err, out)
	}
	return img
}

func fsck(img string) error {
	out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()
	if err != nil {
		return fmt.Errorf("e2fsck: %v\n%s", err, out[:min(len(out), 3000)])
	}
	return nil
}

func extRW(t *testing.T, img string) *extFS {
	t.Helper()
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	e, err := extOpen(f)
	if err != nil {
		t.Fatal(err)
	}
	e.rw = func() (extDev, error) { return os.OpenFile(img, os.O_RDWR, 0) }
	return e
}

// mounted hängt das Image vom Kernel ein (nur als root), führt f aus und hängt es aus.
func mounted(t *testing.T, img string, f func(dir string)) bool {
	t.Helper()
	dir := t.TempDir()
	if os.Getuid() != 0 || exec.Command("mount", "-o", "loop", img, dir).Run() != nil {
		return false
	}
	defer func() {
		if out, err := exec.Command("umount", dir).CombinedOutput(); err != nil {
			t.Errorf("umount: %s", out)
		}
	}()
	f(dir)
	return true
}

// extModel tut dasselbe wie der Schreiber, nur im Speicher.
type extModel struct {
	t     *testing.T
	e     *extFS
	r     *rand.Rand
	files map[string][]byte
	dirs  map[string]bool
	times map[string]time.Time
}

func newModel(t *testing.T, e *extFS, seed uint64) *extModel {
	return &extModel{t, e, rand.New(rand.NewPCG(seed, 1)), map[string][]byte{}, map[string]bool{"": true}, map[string]time.Time{}}
}

func (m *extModel) ino(p string) uint32 {
	in, err := m.e.find(strings.Split(p, "/"), false)
	if err != nil {
		m.t.Helper()
		m.t.Fatalf("%q: %v", p, err)
	}
	return in.no
}

func splitPath(p string) (dir, name string) {
	i := strings.LastIndexByte(p, '/')
	return p[:max(i, 0)], p[i+1:]
}

func (m *extModel) ent(p string) (uint32, extEnt) {
	dir, name := splitPath(p)
	d := m.ino(dir)
	in, _ := m.e.inode(d)
	x, ok, err := m.e.dirFind(in, name, false)
	if !ok {
		m.t.Helper()
		m.t.Fatalf("%q fehlt: %v", p, err)
	}
	return d, x
}

func (m *extModel) write(p string, b []byte) error {
	dir, name := splitPath(p)
	f, err := m.e.create(m.ino(dir), name, int64(len(b)))
	if err != nil {
		return err
	}
	defer f.close()
	for at := 0; at < len(b); {
		k := min((1+m.r.IntN(8))*4096, len(b)-at)
		if err := f.write(b[at : at+k]); err != nil {
			return err
		}
		at += k
	}
	when := time.Unix(1e9+int64(m.r.IntN(3e9)), int64(m.r.IntN(1e9)))
	if err := f.finish(int64(len(b)), when, time.Time{}); err != nil {
		return err
	}
	m.files[p], m.times[p] = b, when
	return nil
}

func (m *extModel) mkdir(p string) {
	dir, name := splitPath(p)
	if _, err := m.e.mkdir(m.ino(dir), name, time.Now()); err != nil {
		m.t.Fatal(p, err)
	}
	m.dirs[p] = true
}

func (m *extModel) data(most int) []byte {
	b := make([]byte, m.r.IntN(most+1))
	for i := 0; i < len(b); i += 512 { // erkennbar, aber schnell erzeugt
		copy(b[i:], fmt.Sprint(m.r.Uint64(), i))
	}
	return b
}

func pickKey[V any](r *rand.Rand, m map[string]V) string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l[r.IntN(len(l))]
}

func (m *extModel) name(dir string) string {
	n := fmt.Sprintf("%x %s", m.r.Uint32(), strings.Repeat("ä", m.r.IntN(90)))
	return strings.TrimPrefix(dir+"/"+n+"x", "/")
}

func (m *extModel) step(most int) {
	t := m.t
	t.Helper()
	switch k := m.r.IntN(20); {
	case k < 10 || len(m.files) < 3:
		p := m.name(pickKey(m.r, m.dirs))
		if err := m.write(p, m.data(most)); err != nil {
			t.Fatal(p, err)
		}
	case k < 12:
		m.mkdir(m.name(pickKey(m.r, m.dirs)))
	case k < 14: // ersetzen
		p := pickKey(m.r, m.files)
		if err := m.write(p, m.data(most)); err != nil {
			t.Fatal(p, err)
		}
	case k < 17:
		p := pickKey(m.r, m.files)
		if err := m.e.remove(m.ent(p)); err != nil {
			t.Fatal(p, err)
		}
		delete(m.files, p)
	case k < 19: // umbenennen, auch in einen anderen Ordner oder über eine andere Datei
		p, to := pickKey(m.r, m.files), m.name(pickKey(m.r, m.dirs))
		if k == 18 {
			to = pickKey(m.r, m.files)
		}
		if p == to {
			return
		}
		dir, name := splitPath(to)
		d, x := m.ent(p)
		if err := m.e.rename(d, x, m.ino(dir), name); err != nil {
			t.Fatal(p, to, err)
		}
		m.files[to], m.times[to] = m.files[p], m.times[p]
		delete(m.files, p)
	default: // Ordner verschieben
		p, up := pickKey(m.r, m.dirs), pickKey(m.r, m.dirs)
		to := m.name(up)
		if p == "" {
			return
		}
		dir, name := splitPath(to)
		d, x := m.ent(p)
		err := m.e.rename(d, x, m.ino(dir), name)
		if inside := up == p || strings.HasPrefix(up, p+"/"); inside != (err != nil) {
			t.Fatal("Ordner verschieben", p, to, err)
		}
		if err != nil {
			return
		}
		for _, f := range slices.Collect(keysOf(m.files)) {
			if strings.HasPrefix(f, p+"/") {
				m.files[to+f[len(p):]], m.times[to+f[len(p):]] = m.files[f], m.times[f]
				delete(m.files, f)
			}
		}
		for _, f := range slices.Collect(keysOf(m.dirs)) {
			if f == p || strings.HasPrefix(f, p+"/") {
				m.dirs[to+f[len(p):]] = true
				delete(m.dirs, f)
			}
		}
	}
}

func keysOf[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		l := make([]string, 0, len(m))
		for k := range m {
			l = append(l, k)
		}
		for _, k := range l {
			if !yield(k) {
				return
			}
		}
	}
}

// check vergleicht mit dem, was e zeigt.
func (m *extModel) check(e *extFS) {
	m.t.Helper()
	n := 0
	var walk func(no uint32, dir string)
	walk = func(no uint32, dir string) {
		in, err := e.inode(no)
		if err != nil {
			m.t.Fatal(err)
		}
		l, err := e.readDir(in)
		if err != nil {
			m.t.Fatal(dir, err)
		}
		for _, x := range l {
			p := strings.TrimPrefix(dir+"/"+x.raw, "/")
			if strings.HasPrefix(p, "alt") || p == "lost+found" {
				continue
			}
			n++
			if m.dirs[p] {
				walk(x.ino, p)
				continue
			}
			want, ok := m.files[p]
			in, err := e.inode(x.ino)
			if err != nil || !ok {
				m.t.Fatalf("%q gehört nicht hierher %v", p, err)
			}
			got := make([]byte, in.size)
			if k, err := e.readAt(in, got, 0); k < len(got) || err != nil && err != io.EOF || !bytes.Equal(got, want) {
				m.t.Fatalf("%q: anderer Inhalt (%d statt %d Byte, %v)", p, len(got), len(want), err)
			}
			if at := m.times[p]; in.mtime.Unix() != at.Unix() && (e.inoSize > 128 || at.Unix() < 1<<31) {
				m.t.Fatalf("%q: %v statt %v", p, in.mtime, at)
			}
		}
	}
	walk(extRoot, "")
	if n != len(m.files)+len(m.dirs)-1 {
		m.t.Fatalf("%d Einträge statt %d", n, len(m.files)+len(m.dirs)-1)
	}
}

func (m *extModel) checkDir(dir string) {
	m.t.Helper()
	n := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		r, _ := filepath.Rel(dir, p)
		if r == "lost+found" || strings.HasPrefix(r, "alt") {
			return filepath.SkipDir
		}
		if err != nil {
			m.t.Fatal(err)
		}
		if n++; !d.IsDir() {
			if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, m.files[r]) {
				m.t.Fatalf("Linux sieht %q anders: %d statt %d Byte %v", r, len(b), len(m.files[r]), err)
			}
		} else if r != "." && !m.dirs[r] {
			m.t.Fatalf("Linux sieht %q", r)
		}
		return nil
	})
	if n != len(m.files)+len(m.dirs) {
		m.t.Fatalf("Linux sieht %d Einträge statt %d", n, len(m.files)+len(m.dirs))
	}
}

func TestExtWrite(t *testing.T) {
	for i, k := range extKinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			img := extImage(t, k.mb, k.args)
			// Vorarbeit von Linux: großer Ordner mit Suchbaum, Verknüpfungen, zerstückelter Platz
			linux := mounted(t, img, func(dir string) {
				os.Mkdir(filepath.Join(dir, "alt"), 0o755)
				for i := range 3000 {
					os.WriteFile(filepath.Join(dir, "alt", fmt.Sprintf("Datei mit einem längeren Namen %d", i)), make([]byte, i%5000), 0o644)
				}
				for i := range 1500 {
					os.Remove(filepath.Join(dir, "alt", fmt.Sprintf("Datei mit einem längeren Namen %d", 2*i)))
				}
				os.Symlink("alt", filepath.Join(dir, "alt-kurz"))
				os.Symlink(strings.Repeat("lang/", 30), filepath.Join(dir, "alt-lang"))
				os.Link(filepath.Join(dir, "alt", "Datei mit einem längeren Namen 1"), filepath.Join(dir, "alt-hart"))
				exec.Command("setfattr", "-n", "user.x", "-v", strings.Repeat("y", 300), filepath.Join(dir, "alt-hart")).Run()
			})
			e := extRW(t, img)
			m := newModel(t, e, uint64(i))
			for i := range 400 {
				if m.step(300_000); i%97 == 0 {
					if err := e.Sync(); err != nil {
						t.Fatal(err)
					}
					if err := fsck(img); err != nil {
						t.Fatal(i, err)
					}
				}
			}
			if linux { // in den Ordner mit Suchbaum schreiben und Altes löschen
				alt := m.ino("alt")
				for i := range 300 {
					f, err := e.create(alt, fmt.Sprintf("neu %d", i), 5)
					if err == nil {
						f.write([]byte("hallo"))
						err = f.finish(5, time.Now(), time.Time{})
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				for _, p := range []string{"alt-kurz", "alt-lang", "alt-hart", "alt/Datei mit einem längeren Namen 1", "alt/Datei mit einem längeren Namen 4001"}[:4] {
					if err := e.remove(m.ent(p)); err != nil {
						t.Fatal(p, err)
					}
				}
			}
			big := m.data(20 << 20)
			if err := m.write("groß", big); err != nil {
				t.Fatal(err)
			}
			m.check(e)
			if err := e.Sync(); err != nil {
				t.Fatal(err)
			}
			if e.w.dev != nil || len(e.over) > 0 {
				t.Error("nach Sync ist noch etwas offen")
			}
			if err := fsck(img); err != nil {
				t.Fatal(err)
			}
			m.check(extRW(t, img))
			if !linux {
				t.Log("ohne Gegenprobe durch Linux (nicht root)")
				return
			}
			mounted(t, img, func(dir string) {
				m.checkDir(dir)
				l, _ := os.ReadDir(filepath.Join(dir, "alt"))
				if len(l) != 1500-1+300 {
					t.Errorf("%d Einträge in alt", len(l))
				}
				for d := range m.dirs { // jetzt schreibt wieder Linux
					if err := os.WriteFile(filepath.Join(dir, d, "von Linux"), []byte("x"), 0o644); err != nil {
						t.Error(err)
					}
				}
				os.RemoveAll(filepath.Join(dir, "alt"))
			})
			if err := fsck(img); err != nil {
				t.Fatal("danach Linux:", err)
			}
			if err := e.do(func() error { return nil }); !errors.Is(err, errExtChange) {
				t.Errorf("Linux war dazwischen, Medusa merkt es nicht: %v", err)
			}
		})
	}
}

// extCuts: Mit MEDUSA_CUTS läuft der Test gründlicher.
var extCuts = func() int {
	n, _ := strconv.Atoi(os.Getenv("MEDUSA_CUTS"))
	return max(n, 30)
}()

// extTape zeichnet auf, was in welcher Reihenfolge auf die Platte geht.
type extTape struct {
	*os.File
	mu  sync.Mutex
	log []tapeRec
}

type tapeRec struct {
	off  int64
	b    []byte // nil = Sync
	step int
}

func (d *extTape) WriteAt(p []byte, off int64) (int, error) {
	d.mu.Lock()
	d.log = append(d.log, tapeRec{off: off, b: slices.Clone(p)})
	d.mu.Unlock()
	return d.File.WriteAt(p, off)
}
func (d *extTape) Sync() error {
	d.mu.Lock()
	d.log = append(d.log, tapeRec{})
	d.mu.Unlock()
	return nil
}
func (d *extTape) Close() error { return nil }

// TestExtCrash zieht an vielen Stellen „das Kabel“: Alles vor dem letzten Sync ist auf der
// Platte, von allem danach nur eine zufällige Auswahl.
func TestExtCrash(t *testing.T) {
	for i, k := range extKinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			img := extImage(t, 24, k.args)
			linux := mounted(t, img, func(dir string) { // danach hat das Journal Prüfsummen
				os.WriteFile(filepath.Join(dir, "alt"), []byte("x"), 0o644)
			})
			before, err := os.ReadFile(img)
			if err != nil {
				t.Fatal(err)
			}
			e := extRW(t, img)
			f, _ := os.OpenFile(img, os.O_RDWR, 0)
			defer f.Close()
			tape := &extTape{File: f}
			e.rw = func() (extDev, error) { return tape, nil }
			m := newModel(t, e, uint64(i)+100)
			type state struct { // so sah es nach jedem Sync aus
				at    int
				files map[string][]byte
			}
			if linux {
				m.files["alt"] = []byte("x")
			}
			snap := func() state {
				s := state{len(tape.log), map[string][]byte{}}
				for k, v := range m.files {
					s.files[k] = v
				}
				return s
			}
			states := []state{snap()}
			for range 12 {
				for range 25 {
					m.step(40_000)
				}
				if err := e.Sync(); err != nil {
					t.Fatal(err)
				}
				states = append(states, snap())
			}
			r := rand.New(rand.NewPCG(uint64(i), 7))
			journal := e.compat&4 != 0
			dirty, recovered := 0, 0
			for no := range extCuts {
				cut := r.IntN(len(tape.log) + 1)
				last := 0
				for j := range cut {
					if tape.log[j].b == nil {
						last = j
					}
				}
				disk := slices.Clone(before)
				for j, x := range tape.log[:cut] {
					for at := 0; at < len(x.b); at += 512 { // auch mitten in einem Block
						n := 512
						if x.off+int64(at) == 1024 { // den Superblock schreibt auch Linux nur als Ganzes
							n = 1024
						}
						if j < last || r.IntN(2) == 0 {
							copy(disk[x.off+int64(at):], x.b[at:min(at+n, len(x.b))])
						}
						if n > 512 {
							at += 512
						}
					}
				}
				p := filepath.Join(t.TempDir(), "cut")
				if err := os.WriteFile(p, disk, 0o600); err != nil {
					t.Fatal(err)
				}
				var s0, s1 state
				for j, s := range states {
					if s.at <= cut {
						s0, s1 = s, states[min(j+1, len(states)-1)]
					}
				}
				same := func(e *extFS, who string) {
					t.Helper()
					got := map[string][]byte{}
					var walk func(no uint32, dir string)
					walk = func(no uint32, dir string) {
						in, err := e.inode(no)
						if err != nil {
							t.Fatal(who, err)
						}
						l, err := e.readDir(in)
						if err != nil {
							t.Fatal(who, dir, err)
						}
						for _, x := range l {
							q := strings.TrimPrefix(dir+"/"+x.raw, "/")
							in, err := e.inode(x.ino)
							if err != nil {
								t.Fatal(who, err)
							}
							if in.dir() {
								walk(x.ino, q)
								continue
							}
							b := make([]byte, in.size)
							e.readAt(in, b, 0)
							got[q] = b
						}
					}
					walk(extRoot, "")
					eq := func(want map[string][]byte) bool {
						if len(got) != len(want) {
							return false
						}
						for k, v := range want {
							if b, ok := got[k]; !ok || !bytes.Equal(b, v) {
								return false
							}
						}
						return true
					}
					if !eq(s0.files) && !eq(s1.files) {
						t.Fatalf("%s: Schnitt bei %d: weder alter (%d) noch neuer Stand (%d), sondern %d Dateien", who, cut, len(s0.files), len(s1.files), len(got))
					}
				}
				if !journal {
					// Ohne Journal muss die Partition als „nicht sauber“ gelten, wenn etwas fehlt.
					if err := fsck(p); err != nil {
						if dirty++; disk[1024+58]&1 != 0 {
							t.Fatalf("Schnitt bei %d: beschädigt, aber als sauber gekennzeichnet\n%v", cut, err)
						}
						if e, err := extOpen(bytes.NewReader(disk)); err == nil {
							e.rw = func() (extDev, error) { return nil, nil }
							if e.canWrite() == nil {
								t.Fatal("Medusa würde darauf weiterschreiben")
							}
						}
					}
					continue
				}
				if disk[1024+96]&extInJrnl != 0 {
					recovered++
				}
				same(extRW(t, p), "Medusa liest")
				// Medusa räumt selbst auf und schreibt weiter
				q := p + "2"
				os.WriteFile(q, disk, 0o600)
				m2 := newModel(t, extRW(t, q), 5)
				if err := m2.write("weiter", []byte("geht")); err != nil {
					t.Fatal("weiterschreiben:", err)
				}
				if err := errors.Join(m2.e.Sync(), fsck(q)); err != nil {
					t.Fatal("nach dem Weiterschreiben:", err)
				}
				// Linux räumt auf: beim Einhängen oder mit e2fsck
				if linux && no%3 == 0 {
					if !mounted(t, p, func(string) {}) {
						t.Fatalf("Schnitt bei %d: Linux hängt es nicht ein", cut)
					}
				} else if out, err := exec.Command("e2fsck", "-y", "-E", "journal_only", p).CombinedOutput(); err != nil && !strings.Contains(string(out), "recovering journal") {
					t.Fatalf("%v %s", err, out)
				}
				if err := fsck(p); err != nil {
					t.Fatalf("Schnitt bei %d: %v", cut, err)
				}
				same(extRW(t, p), "nachdem Linux aufgeräumt hat")
				os.Remove(p)
				os.Remove(q)
			}
			t.Logf("%d Schritte aufgezeichnet, %d Schnitte: %d mit Journal gerettet, %d ohne Journal als unsauber erkannt", len(tape.log), extCuts, recovered, dirty)
		})
	}
}

func TestExtFull(t *testing.T) {
	for _, k := range []string{"-t ext4", "-t ext2 -b 1024"} {
		img := extImage(t, 16, k)
		e := extRW(t, img)
		m := newModel(t, e, 3)
		var err error
		n := 0
		for ; err == nil; n++ {
			err = m.write(fmt.Sprintf("d%d", n), m.data(900_000))
		}
		if !isDiskFull(err) || n < 5 {
			t.Fatalf("%d Dateien, dann %v", n, err)
		}
		m.check(e)
		for i := range n - 2 { // Platz schaffen und sofort wieder füllen
			p := fmt.Sprintf("d%d", i)
			if err := e.remove(m.ent(p)); err != nil {
				t.Fatal(err)
			}
			delete(m.files, p)
		}
		if err := m.write("neu", make([]byte, 5<<20)); err != nil {
			t.Fatal(err)
		}
		m.check(e)
		if err := errors.Join(e.Sync(), fsck(img)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestExtRefuse: Womit Medusa sich nicht auskennt oder was unsauber ist, bleibt unberührt.
func TestExtRefuse(t *testing.T) {
	for _, k := range []string{"-O bigalloc", "-O quota", "-O inline_data,meta_bg,^resize_inode", "-O mmp", "-O sparse_super2"} {
		img := extImage(t, 64, "-t ext4 "+k)
		a, _ := os.ReadFile(img)
		if err := extRW(t, img).do(func() error { return nil }); err == nil {
			t.Errorf("%s: nicht abgelehnt", k)
		}
		if b, _ := os.ReadFile(img); !bytes.Equal(a, b) {
			t.Errorf("%s: verändert", k)
		}
	}
	img := extImage(t, 64, "-t ext4")
	e := extRW(t, img)
	other := extImage(t, 64, "-t ext4") // inzwischen steckt eine andere Platte
	e.rw = func() (extDev, error) { return os.OpenFile(other, os.O_RDWR, 0) }
	if err := e.do(func() error { return nil }); !errors.Is(err, errExtChange) {
		t.Error(err)
	}
}
