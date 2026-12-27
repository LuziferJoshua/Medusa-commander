package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// vmTree vergleicht einen Ordner im Image mit einem echten. Verknüpfungen zählen nur
// beim Namen. slack: so ungenau speichert das Dateisystem die Zeit.
func vmTree(t *testing.T, d *discImg, dir discRec, ref string, slack time.Duration) (files int) {
	t.Helper()
	l, err := d.readDir(dir)
	if err != nil {
		t.Fatal(ref, err)
	}
	want, err := os.ReadDir(ref)
	if err != nil {
		t.Fatal(err)
	}
	var a, b []string
	for _, r := range l {
		a = append(a, r.name)
	}
	for _, e := range want {
		b = append(b, e.Name())
	}
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) {
		t.Fatalf("%s: %d Einträge statt %d\n%.300q\n%.300q", ref, len(a), len(b), a, b)
	}
	for _, r := range l {
		p := filepath.Join(ref, r.name)
		if r.link {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || r.lost != nil {
			t.Fatal(err, r.lost)
		}
		if r.dir != st.IsDir() {
			t.Fatal(p, "Ordner?")
		}
		if r.dir {
			files += vmTree(t, d, r, p, slack)
			continue
		}
		if dt := r.mtime.Sub(st.ModTime()).Abs(); dt > slack {
			t.Fatalf("%s: Zeit %v statt %v", p, r.mtime, st.ModTime())
		}
		h := sha256.New()
		n, err := io.CopyBuffer(struct{ io.Writer }{h}, struct{ io.Reader }{io.NewSectionReader(d.open(r), 0, r.size)}, make([]byte, 300_001))
		f, _ := os.ReadFile(p)
		if s := sha256.Sum256(f); err != nil || n != st.Size() || !bytes.Equal(h.Sum(nil), s[:]) {
			t.Fatalf("%s: %d von %d Byte, falscher Inhalt: %v", p, n, st.Size(), err)
		}
		files++
	}
	return files
}

// TestVMReal: MEDUSA_VM = Ordner mit Platten, die qemu-img und die Werkzeuge von Linux
// angelegt haben.
func TestVMReal(t *testing.T) {
	base := os.Getenv("MEDUSA_VM")
	if base == "" {
		t.Skip("keine Platten")
	}
	b, err := os.ReadFile(filepath.Join(base, "img", "roh.img")) // Anfang der Platte und der Windows-Partitionen gelöscht
	if err != nil {
		t.Fatal(err)
	}
	clear(b[:34*512])
	for _, at := range []int{2048, 83968, 165888} {
		clear(b[at*512 : at*512+1536])
	}
	os.WriteFile(filepath.Join(base, "img", "gerettet.img"), b, 0o644)
	b = nil
	l, _ := os.ReadDir(filepath.Join(base, "img"))
	for _, e := range l {
		if strings.HasPrefix(e.Name(), "schnapp-basis") { // steht für sich voller Unsinn
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			t.Parallel()
			d, err := discOpen(filepath.Join(base, "img", e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			defer d.close()
			if x := filepath.Ext(e.Name()); x == ".ima" || e.Name() == "alt16.img" {
				if d.root.vol == nil {
					t.Fatal("kein FAT")
				}
				if x == ".img" {
					vmTree(t, d, d.root, filepath.Join(base, "ref"), 2*time.Second)
				} else if l, err := d.readDir(d.root); err != nil || len(l) != 2 {
					t.Fatal(l, err)
				}
				return
			}
			l, err := d.readDir(d.root)
			if err != nil || len(l) != 4 {
				t.Fatal(err, l)
			}
			for i, w := range []struct {
				name, ref string
				slack     time.Duration
			}{{"Teil 1 · Windows · NTFS", "ref.ntfs", time.Microsecond}, {"Teil 2 · EFI · FAT32", "ref", 2 * time.Second},
				{"Teil 3 · Austausch · exFAT", "ref", 2 * time.Second}, {"Teil 4 · Linux · ext4", "ref.ext", time.Second}} {
				if e.Name() == "gerettet.img" {
					w.name += vmSaved
				}
				if l[i].name != w.name || l[i].lost != nil {
					t.Fatal(l[i].name, l[i].lost)
				}
				if n := vmTree(t, d, l[i], filepath.Join(base, w.ref), w.slack); n < 900 {
					t.Error(w.name, n)
				}
			}
			r, err := d.lookup(filepath.Join(l[3].name, "kurz", "tief"))
			if err != nil || !r.dir {
				t.Error("Verknüpfung:", err)
			}
		})
	}
}

func vmSample(t testing.TB, dir, name string) string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "vm", name+".gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func vmPull(t testing.TB, img, dst string) *discCopy {
	t.Helper()
	d, err := discOpen(img)
	if err != nil {
		t.Fatal(img, err)
	}
	defer d.close()
	c := &discCopy{stop: func() bool { return false }, show: func(string) {}, taken: map[string]bool{}, buf: make([]byte, 1<<20)}
	if err := c.copy(d, d.root, dst, 0); err != nil {
		t.Fatal(img, err)
	}
	return c
}

// vmCheck: In jeder Datei der Testplatten steht ihr eigener Name, immer wieder.
func vmCheck(t testing.TB, dir string) (files int) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			t.Error(err)
		} else if !e.IsDir() {
			b, _ := os.ReadFile(p)
			if line := e.Name() + "\n"; string(b) != strings.Repeat(line, len(b)/len(line)+1)[:len(b)] {
				t.Error("falscher Inhalt:", p)
			}
			files++
		}
		return nil
	})
	return files
}

var vmSamples = []string{"roh.img", "box.vdi", "ware.vmdk", "paket.vmdk", "pc.vhd", "hyper.vhdx", "qemu.qcow2"}

func TestVMFormats(t *testing.T) {
	for _, n := range vmSamples {
		t.Run(n, func(t *testing.T) {
			dir := t.TempDir()
			img, dst := vmSample(t, dir, n), filepath.Join(dir, "raus")
			if c := vmPull(t, img, dst); c.files != 4*64+1 || c.notes() != "" {
				t.Error(c.files, c.notes())
			}
			if n := vmCheck(t, dst); n != 4*64+1 {
				t.Error(n)
			}
			for _, want := range []string{"Teil 1 · Windows · NTFS/gepackt/gepackt.log", "Teil 2 · EFI · FAT12/Schöner Ordner/Übung €.txt",
				"Teil 5 · Austausch · exFAT/klein.txt", "Teil 6 · Linux · ext4/Schöner Ordner/tief/tiefer/ein langer Dateiname mit Wörtern.dat"} {
				st, err := os.Stat(filepath.Join(dst, filepath.FromSlash(want)))
				if err != nil {
					t.Error(err)
				} else if filepath.Ext(want) != ".log" && st.ModTime().Unix() != 1.6e9 {
					t.Error(want, st.ModTime())
				}
			}
			// noch einmal: alles schon da
			if c := vmPull(t, img, dst); c.files != 0 || c.skipped != 4*64+1 {
				t.Error(c.files, c.skipped)
			}
			// so wie die Spalte es sieht
			in := filepath.Join(img, "Teil 1 · Windows · NTFS", "Schöner Ordner")
			p := &panel{path: dir}
			if err := p.load(in, ""); err != nil || len(p.entries) != 3 {
				t.Error(err, len(p.entries))
			}
			if !isDisc(img) || inImage(img) || !inImage(in) {
				t.Error("Pfade")
			}
			f, err := discTemp(filepath.Join(in, "Übung €.txt"), 1<<20)
			if b, _ := os.ReadFile(f); err != nil || len(b) != 5000 {
				t.Error(err, len(b))
			}
			discMu.Lock()
			for k, d := range discCache {
				d.close()
				delete(discCache, k)
			}
			discMu.Unlock()
		})
	}
}

// Ein Paket mit zwei Platten.
func TestVMOva(t *testing.T) {
	dir := t.TempDir()
	f, _ := os.Create(filepath.Join(dir, "a.ova"))
	w := tar.NewWriter(f)
	w.WriteHeader(&tar.Header{Name: "a.ovf", Size: 4, Mode: 0o644})
	w.Write([]byte("<x/>"))
	for _, n := range []string{"paket.vmdk", "ware.vmdk"} {
		b, _ := os.ReadFile(vmSample(t, dir, n))
		w.WriteHeader(&tar.Header{Name: n, Size: int64(len(b)), Mode: 0o644})
		w.Write(b)
	}
	w.Close()
	f.Close()
	dst := filepath.Join(dir, "raus")
	if c := vmPull(t, f.Name(), dst); c.files != 2*257 || c.notes() != "" || vmCheck(t, dst) != 2*257 {
		t.Error(c.files, c.notes())
	}
}

// VirtualBox legt Schnappschüsse in einen Unterordner und nennt die Platte davor nur
// mit ihrer Kennung.
func TestVMSnapshot(t *testing.T) {
	dir := t.TempDir()
	base := vmSample(t, dir, "box.vdi")
	b, _ := os.ReadFile(base)
	le := binary.LittleEndian
	table, data, n := le.Uint32(b[0x154:]), int(le.Uint32(b[0x158:])), int(le.Uint32(b[0x180:]))
	const block = 1 << 20
	snap := slices.Clone(b[:data])
	le.PutUint32(snap[0x4C:], 4)
	copy(snap[0x1A8:], b[0x188:0x198])
	copy(snap[0x188:], "eine neue Nummer")
	old, k := slices.Clone(b), uint32(0)
	for i := range n {
		e := snap[int(table)+4*i:]
		at := le.Uint32(e)
		if le.PutUint32(e, 0xFFFFFFFF); at < 0xFFFFFFFE && i%2 == 1 { // jeder zweite Block ist neu
			from := data + int(at)*block
			snap = append(snap, b[from:from+block]...)
			le.PutUint32(snap[int(table)+4*i:], k)
			clear(old[from : from+block])
			k++
		}
	}
	os.WriteFile(base, old, 0o644)
	os.Mkdir(filepath.Join(dir, "Snapshots"), 0o755)
	img := filepath.Join(dir, "Snapshots", "{1}.vdi")
	os.WriteFile(img, snap, 0o644)
	dst := filepath.Join(dir, "raus")
	if c := vmPull(t, img, dst); c.files != 257 || c.notes() != "" || vmCheck(t, dst) != 257 || k < 2 {
		t.Error(c.files, k, c.notes())
	}
	os.Remove(base)
	if _, err := discOpen(img); err == nil || !strings.Contains(err.Error(), "Schnappschuss") {
		t.Error(err)
	}
}

// Was nicht geht, muss es sagen. Beschreibungen dürfen nichts anderswo öffnen.
func TestVMRefuse(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"leer.vdi":  {nil, "abgeschnitten"},
		"null.vhd":  {make([]byte, 5<<20), "noch leer"},
		"netz.vmdk": {[]byte("# Disk DescriptorFile\nRW 100 FLAT \"\\\\\\\\boese\\\\c$\\\\x-flat.vmdk\" 0\n" + strings.Repeat("#", 600)), "x-flat.vmdk"},
		"weg.vmdk":  {[]byte("# Disk DescriptorFile\nRW 100 FLAT \"../../../etc/passwd\" 0\n" + strings.Repeat("#", 600)), "passwd"},
		"selbst.vmdk": {[]byte("# Disk DescriptorFile\nparentCID=1234abcd\nparentFileNameHint=\"selbst.vmdk\"\nRW 100 ZERO\n" + strings.Repeat("#", 600)),
			"selbst.vmdk"},
	} {
		if d, err := discOpen(put(name, c.b)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Error(name, d, err)
		}
	}
	// zwei, die aufeinander aufbauen
	for _, n := range []string{"a", "b"} {
		put(n+".vmdk", []byte("# Disk DescriptorFile\nparentCID=1234abcd\nparentFileNameHint=\""+map[string]string{"a": "b", "b": "a"}[n]+".vmdk\"\nRW 100 ZERO\n"+strings.Repeat("#", 600)))
	}
	if _, err := discOpen(filepath.Join(dir, "a.vmdk")); err == nil {
		t.Error("Kreis")
	}
	p := vmSample(t, dir, "roh.img")
	b, _ := os.ReadFile(p)
	luks := slices.Clone(b)
	copy(luks[18432*512:], "LUKS\xba\xbe")
	copy(luks[2048*512+3:], "-FVE-FS-")
	d, err := discOpen(put("dicht.img", luks))
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	l, _ := d.readDir(d.root)
	if len(l) != 4 || l[0].lost == nil || l[1].lost != nil || l[3].lost == nil || !strings.Contains(l[3].lost.Error(), "verschlüsselt") {
		t.Error(l)
	}
	if _, err := d.readDir(l[0]); err == nil {
		t.Error("BitLocker")
	}
}

// Beschädigte Images dürfen weder abstürzen noch hängen.
func TestVMDamage(t *testing.T) {
	for _, n := range vmSamples {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			good, _ := os.ReadFile(vmSample(t, dir, n))
			r := rand.New(rand.NewPCG(1, 2))
			var spots []int // nur dort, wo etwas steht
			for i := 0; i < len(good); i += 512 {
				if !bytes.Equal(good[i:i+512], make([]byte, 512)) {
					spots = append(spots, i)
				}
			}
			for i := range 60 {
				b := slices.Clone(good)
				for range 1 + r.IntN(40) {
					at := spots[r.IntN(len(spots))]
					if r.IntN(3) == 0 {
						at = spots[r.IntN(min(len(spots), 40))]
					}
					b[at+r.IntN(512)] = byte(r.Uint32())
				}
				if i%10 == 9 {
					b = b[:r.IntN(len(b))]
				}
				p := filepath.Join(dir, "kaputt"+filepath.Ext(n))
				os.WriteFile(p, b, 0o644)
				d, err := discOpen(p)
				if err != nil {
					continue
				}
				left := 3000
				var walk func(x discRec, deep int)
				walk = func(x discRec, deep int) {
					if left--; left < 0 || deep > 20 {
						return
					}
					if !x.dir {
						buf := make([]byte, 100_000)
						d.open(x).ReadAt(buf, 0)
						d.open(x).ReadAt(buf, max(x.size-50_000, 0))
						return
					}
					l, _ := d.readDir(x)
					for _, y := range l {
						walk(y, deep+1)
					}
				}
				walk(d.root, 0)
				d.close()
			}
		})
	}
}

// Das Original einer wichtigen Stelle ist hin, die Kopie muss es richten.
func TestVMRescue(t *testing.T) {
	dir := t.TempDir()
	raw, _ := os.ReadFile(vmSample(t, dir, "roh.img"))
	ware, _ := os.ReadFile(vmSample(t, dir, "ware.vmdk"))
	const ntfs, fat = 2048 * 512, 10240 * 512
	le := binary.LittleEndian
	mft := ntfs + int(le.Uint64(raw[ntfs+48:]))*4096
	junk := func(b []byte) {
		for i := range b {
			b[i] = 0xD7
		}
	}
	for _, c := range []struct {
		name  string
		img   []byte
		hurt  func(b []byte)
		saved bool
	}{
		{"aufteilung.img", raw, func(b []byte) { clear(b[:512]) }, true},
		{"ntfs-start.img", raw, func(b []byte) { junk(b[ntfs : ntfs+4096]) }, true},
		{"ntfs-liste.img", raw, func(b []byte) { junk(b[mft : mft+1024]) }, false},
		{"fat-tabelle.img", raw, func(b []byte) { junk(b[fat+512 : fat+1024]) }, false},
		{"tabelle.vmdk", ware, func(b []byte) { junk(b[int(le.Uint64(b[56:]))*512:][:16]) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := slices.Clone(c.img)
			c.hurt(b)
			img, dst := filepath.Join(dir, c.name), filepath.Join(dir, c.name+" raus")
			os.WriteFile(img, b, 0o644)
			if k := vmPull(t, img, dst); k.files != 257 || k.notes() != "" || vmCheck(t, dst) != 257 {
				t.Error(k.files, k.notes())
			}
			l, _ := os.ReadDir(dst)
			if saved := slices.ContainsFunc(l, func(e os.DirEntry) bool { return strings.HasSuffix(e.Name(), vmSaved) }); saved != c.saved || len(l) != 4 {
				t.Error(l)
			}
			if now, _ := os.ReadFile(img); !bytes.Equal(now, b) {
				t.Error("Image verändert")
			}
		})
	}
	t.Run("ext", func(t *testing.T) {
		p := extImage(t, 300, "-t ext4")
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteAt(make([]byte, 8192), 0) // Kopf und der Anfang der Gruppenliste
		f.Close()
		img := filepath.Join(dir, "ext.img")
		os.Rename(p, img)
		d, err := discOpen(img)
		if err != nil {
			t.Fatal(err)
		}
		defer d.close()
		l, _ := d.readDir(d.root)
		if len(l) != 1 || !strings.HasSuffix(l[0].name, vmSaved) {
			t.Fatal(l)
		}
		if l, err := d.readDir(l[0]); err != nil || len(l) == 0 {
			t.Error(l, err)
		}
	})
}
