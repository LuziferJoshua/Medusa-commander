package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// raidPlug: Diese Platten sind angesteckt, Nummer → Inhalt.
func raidPlug(t *testing.T, disks map[int]io.ReaderAt, size int64) []*lxPart {
	t.Helper()
	lx.busy.Lock()
	old := lxDisks
	lxDisks = func() (l []lxDisk) {
		for n, r := range disks {
			l = append(l, lxDisk{number: n, sig: fmt.Sprintf("%p", r), size: size, sector: 512, dev: lxAligned{r, 512},
				rw: func() (extDev, error) { return nil, io.ErrClosedPipe }})
		}
		return l
	}
	lx.busy.Unlock()
	lxPlug()
	t.Cleanup(func() {
		lx.busy.Lock()
		lxDisks = func() []lxDisk { return nil }
		lx.busy.Unlock()
		lxPlug()
		lx.busy.Lock()
		lxDisks = old
		lx.busy.Unlock()
	})
	return lxParts()
}

// Echte Platten, angelegt mit mdadm und lvm unter Linux (MEDUSA_RAID nennt den Ordner,
// Prüfsummen in q.log).
func TestRaidReal(t *testing.T) {
	dir := os.Getenv("MEDUSA_RAID")
	if dir == "" {
		t.Skip("keine Images")
	}
	log, _ := os.ReadFile(filepath.Join(dir, "q.log"))
	sums := map[string]map[string]string{}
	for _, l := range strings.Split(string(log), "\n") {
		if f := strings.Fields(l); len(f) == 4 && strings.HasSuffix(f[0], "SUM") {
			if sums[f[1]] == nil {
				sums[f[1]] = map[string]string{}
			}
			sums[f[1]][strings.TrimPrefix(f[3], "/m/")] = f[2]
		}
	}
	open := func(l string) map[int]io.ReaderAt {
		out := map[int]io.ReaderAt{}
		for i, c := range l {
			f, err := os.Open(filepath.Join(dir, "img", string(c)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			out[90-7*i] = f // die zweite Platte hat die kleinere Nummer
		}
		return out
	}
	for _, c := range []struct{ disks, names string }{{"cd", "null10"}, {"ef", "null12"}, {"gh", "ungleich"}, {"ij", "spiegel10"}, {"kl", "spiegel09"},
		{"mn", "lvmraid"}, {"op", "lvlin lvstreif"}, {"cdefghijklmnop", "null10 null12 ungleich spiegel10 spiegel09 lvmraid lvlin lvstreif"}} {
		list := raidPlug(t, open(c.disks), 128<<20)
		if strings.Contains(c.disks, "h") {
			lx.busy.Lock()
			f := lxDisks
			lxDisks = func() []lxDisk {
				l := f()
				for i := range l {
					st, _ := l[i].dev.(lxAligned).r.(*os.File).Stat()
					l[i].size = st.Size()
					l[i].sig += "x"
				}
				return l
			}
			lx.busy.Unlock()
			lxPlug()
			list = lxParts()
		}
		want := strings.Fields(c.names)
		seen := map[string]bool{}
		for _, p := range list {
			seen[p.name] = true
			if (p.err != nil || p.fs == nil) && p.name != "fuell" { // „fuell“ ist leer
				t.Errorf("%s: %s %s: %v", c.disks, p.name, p.kind, p.err)
			}
		}
		if len(list) != len(want) && !strings.Contains(c.names, "lvmraid") || len(list) > len(want)+1 { // in „nas“ liegt noch ein leerer Bereich
			t.Errorf("%s: %d Einträge statt %d", c.disks, len(list), len(want))
		}
		for _, n := range want {
			if !seen[n] || len(sums[n]) != 7 {
				t.Errorf("%s: %s fehlt, da sind %v", c.disks, n, seen)
				continue
			}
			for f, sum := range sums[n] {
				b, err := rdFileAll(lxHead + n + string(filepath.Separator) + filepath.FromSlash(f))
				if got := fmt.Sprintf("%x", sha256.Sum256(b)); err != nil || got != sum {
					t.Errorf("%s/%s falsch: %v", n, f, err)
				}
			}
		}
	}
	// Nur eine Platte: gespiegelt geht, sonst ein klarer Hinweis
	for _, c := range []struct {
		disks string
		ok    bool
	}{{"c", false}, {"f", false}, {"m", false}, {"i", true}, {"l", true}, {"o", false}} {
		l := raidPlug(t, open(c.disks), 128<<20)
		if len(l) == 0 || (l[0].err == nil) != c.ok {
			t.Errorf("allein %s: %d %v", c.disks, len(l), l)
			continue
		}
		if !c.ok && !strings.Contains(l[0].err.Error(), "alle Platten") {
			t.Error(c.disks, l[0].err)
		}
		if c.ok && l[0].fs.rw != nil {
			t.Error("auf einen Spiegel darf Medusa nicht schreiben")
		}
	}
}

func rdFileAll(path string) ([]byte, error) {
	f, err := rdOpen(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// superOld schreibt die Angaben im alten Format 0.90, wie auf NAS-Geräten vor etwa 2010.
func superOld(d []byte, level, disks, role int, chunk uint32) {
	at := (len(d)/512&^127 - 128) * 512
	w := func(i int, v uint32) { binary.LittleEndian.PutUint32(d[at+4*i:], v) }
	for i, v := range map[int]uint32{0: mdMagic, 1: 0, 2: 90, 5: 1, 7: uint32(level), 8: uint32(at >> 10), 9: uint32(disks), 10: uint32(disks), 13: 2, 14: 3, 15: 4, 39: 7, 65: chunk, 995: uint32(role)} {
		w(i, v)
	}
}

// Ein altes NAS: zwei Platten zu einer großen, abwechselnd oder aneinandergehängt.
func TestRaidOld(t *testing.T) {
	img := extImage(t, 40, "-b 4096")
	data := make([]byte, 7<<20+5)
	rand.New(rand.NewSource(3)).Read(data)
	src := filepath.Join(t.TempDir(), "q.bin")
	os.WriteFile(src, data, 0o644)
	run(t, "debugfs", "-w", "-R", "write "+src+" film.dat", img)
	raw, _ := os.ReadFile(img)
	const half, chunk = 20 << 20, 64 << 10
	size := half + 128<<10
	for _, level := range []int{0, -1} {
		d := [2][]byte{make([]byte, size), make([]byte, size)}
		n := 0
		for i := 0; i < len(raw); i += chunk {
			k := i / chunk
			if level == 0 {
				copy(d[k%2][k/2*chunk:], raw[i:i+chunk])
			} else if cap := (size/512&^127 - 128) * 512; i < cap {
				copy(d[0][i:], raw[i:min(i+chunk, cap)])
				n = cap
			} else {
				copy(d[1][i-n:], raw[i:i+chunk])
			}
		}
		superOld(d[0], level, 2, 0, chunk)
		superOld(d[1], level, 2, 1, chunk)
		l := raidPlug(t, map[int]io.ReaderAt{4: bytes.NewReader(d[1]), 9: bytes.NewReader(d[0])}, int64(size))
		if len(l) != 1 || l[0].err != nil || l[0].name != "Test" {
			t.Fatalf("Art %d: %d %+v", level, len(l), l)
		}
		if b, err := rdFileAll(l[0].root() + "film.dat"); err != nil || !bytes.Equal(b, data) {
			t.Error("Inhalt falsch", level, err)
		}
		// Eine abgezogen: Das Laufwerk ist weg, der Hinweis bleibt. Wieder dran: wieder da.
		one := bytes.NewReader(d[0])
		if l := raidPlug(t, map[int]io.ReaderAt{9: one}, int64(size)); len(l) != 1 || l[0].fs != nil || l[0].err == nil {
			t.Error("eine Platte allein", l)
		}
		if l := raidPlug(t, map[int]io.ReaderAt{9: one, 12: bytes.NewReader(d[1])}, int64(size)); len(l) != 1 || l[0].fs == nil {
			t.Error("wieder angesteckt", l)
		}
	}
	// Alte Angaben hinter einem gewöhnlichen Dateisystem stören nicht.
	plain := append(bytes.Clone(raw), make([]byte, 128<<10)...)
	superOld(plain, 0, 2, 0, chunk)
	if l := raidPlug(t, map[int]io.ReaderAt{3: bytes.NewReader(plain)}, int64(len(plain))); len(l) != 1 || l[0].fs == nil {
		t.Error("Reste eines alten Verbunds", l)
	}
}

func TestLvmParseBroken(t *testing.T) {
	text := `nas { id = "x" seqno = 3 extent_size = 8192 physical_volumes { pv0 { id = "a-b" pe_start = 2048 } } logical_volumes { l { status = ["READ", "VISIBLE"] segment1 { start_extent = 0 extent_count = 2 type = "striped" stripe_count = 1 stripes = ["pv0", 0] } } } }`
	if g, l := lvmJoin(text, map[string]io.ReaderAt{"ab": strings.NewReader("")}); g != "nas" || len(l) != 1 || l[0].err != nil || l[0].dev.size != 2*8192*512 {
		t.Fatal(g, l)
	}
	rnd := rand.New(rand.NewSource(9))
	for range 20000 {
		b := []byte(text)
		for range 1 + rnd.Intn(6) {
			b[rnd.Intn(len(b))] = "{}[]=\"# 0,x"[rnd.Intn(11)]
		}
		lvmJoin(string(b[:rnd.Intn(len(b)+1)]), nil)
	}
	junk := make([]byte, 256<<10)
	for i := range 3000 {
		rnd.Read(junk[:6000])
		binary.LittleEndian.PutUint32(junk[4096:], mdMagic)
		binary.LittleEndian.PutUint32(junk[4100:], 1)
		binary.LittleEndian.PutUint64(junk[4096+144:], 8)
		if i%2 == 0 {
			copy(junk[512:], "LABELONE")
			copy(junk[536:], "LVM2 001")
			binary.LittleEndian.PutUint32(junk[532:], 32)
		}
		mdLook(bytes.NewReader(junk), int64(len(junk)))
		lvmLook(bytes.NewReader(junk))
	}
}
