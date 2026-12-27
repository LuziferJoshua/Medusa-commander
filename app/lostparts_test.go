package app

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lostTry: Platten ohne Verzeichnis absuchen und wieder anstecken.
func lostTry(t *testing.T, disks ...[]byte) []*lxPart {
	t.Helper()
	lostMem.mu.Lock()
	lostMem.loaded, lostMem.m = true, map[string][]lostSlice{}
	lostMem.mu.Unlock()
	t.Cleanup(func() { os.Remove(lostFile()) })
	in := map[int]io.ReaderAt{}
	var all []*lostScan
	for i, d := range disks {
		r := bytes.NewReader(d)
		in[20-i] = r
		all = append(all, &lostScan{d: lxDisk{number: 20 - i, sig: fmt.Sprintf("%p", r), size: int64(len(d)), sector: 512, dev: lxAligned{r, 512}}})
	}
	if l := raidPlug(t, in, int64(len(disks[0]))); len(l) != 0 {
		t.Fatal("war gar nicht verloren", l[0].name, l[0].kind)
	}
	lostSearch(all, func() bool { return false }, func(string) {})
	for s, l := range lostSort(all) {
		lostKeep(s.d.sig, l)
	}
	lx.busy.Lock()
	clear(lx.sigs) // wie lostShow
	lx.busy.Unlock()
	return raidPlug(t, in, int64(len(disks[0])))
}

// lay legt Bereiche auf eine leere Platte, wie ein NAS.
func lay(parts ...[]byte) []byte {
	d := make([]byte, 40*512)
	for _, p := range parts {
		d = append(d, p...)
		d = append(d, make([]byte, 1<<20-len(d)%(1<<20)+40*512)...)
	}
	rand.New(rand.NewSource(1)).Read(d[:34*512]) // Windows hat hier etwas Eigenes hingeschrieben
	d[510], d[511] = 0, 0
	return append(d, make([]byte, 3<<20)...)
}

func TestLostExt(t *testing.T) {
	for _, bs := range []string{"1024", "4096"} {
		img := extImage(t, 300, "-b "+bs)
		data := make([]byte, 3<<20+5)
		rand.New(rand.NewSource(3)).Read(data)
		src := filepath.Join(t.TempDir(), "q.bin")
		os.WriteFile(src, data, 0o644)
		run(t, "debugfs", "-w", "-R", "write "+src+" film.dat", img)
		raw, _ := os.ReadFile(img)
		// Eine Image-Datei auf der Platte darf nicht als eigene Partition erscheinen.
		small, _ := os.ReadFile(extImage(t, 20, ""))
		copy(raw[200<<20:], small)
		for _, how := range []string{"Verzeichnis weg", "Anfang überschrieben"} {
			b := bytes.Clone(raw)
			if how != "Verzeichnis weg" { // so viel überschreibt das schnelle Formatieren vorn
				copy(b, "\xeb\x52\x90NTFS    ")
				rand.New(rand.NewSource(2)).Read(b[512:8192])
			}
			l := lostTry(t, lay(b))
			if how != "Verzeichnis weg" { // dann ist nicht zu unterscheiden, was zu was gehört
				l = slices.DeleteFunc(l, func(p *lxPart) bool { return p.size < 100<<20 })
			}
			if len(l) != 1 || l[0].fs == nil {
				t.Errorf("%s %s: %d %v", bs, how, len(l), l)
				continue
			}
			if l[0].fs.rw != nil {
				t.Error("darauf darf Medusa nicht schreiben")
			}
			if got, err := rdFileAll(l[0].root() + "film.dat"); err != nil || !bytes.Equal(got, data) {
				t.Error(bs, how, "Inhalt falsch", err)
			}
		}
	}
	// Gespiegelt im alten Format, eine Hälfte fehlt, vorn überschrieben.
	raw, _ := os.ReadFile(extImage(t, 300, "-b 4096"))
	b := append(raw, make([]byte, 128<<10)...)
	copy(b, "\xeb\x52\x90NTFS    ")
	rand.New(rand.NewSource(2)).Read(b[512:8192])
	superOld(b, 1, 2, 0, 0)
	if l := lostTry(t, lay(b)); len(l) != 1 || l[0].fs == nil || l[0].fs.rw != nil {
		t.Error("Spiegel", len(l), l)
	}
	junk := make([]byte, 30<<20)
	rand.New(rand.NewSource(8)).Read(junk)
	if l := lostTry(t, junk); len(l) != 0 {
		t.Error("in Zufallsdaten etwas gefunden", l)
	}
}

// Altes Format: Dort steht nirgends, wo der Bereich anfängt.
func TestLostOld(t *testing.T) {
	raw, _ := os.ReadFile(extImage(t, 40, "-b 4096"))
	const half, chunk = 20 << 20, 64 << 10
	d := [2][]byte{make([]byte, half+128<<10), make([]byte, half+128<<10)}
	for i := 0; i < len(raw); i += chunk {
		k := i / chunk
		copy(d[k%2][k/2*chunk:], raw[i:i+chunk])
	}
	for _, size := range []bool{true, false} {
		for i := range d {
			superOld(d[i], 0, 2, i, chunk)
			if !size {
				at := (len(d[i])/512&^127 - 128) * 512
				clear(d[i][at+32 : at+36])
			}
		}
		if l := lostTry(t, lay(d[0]), lay(d[1])); len(l) != 1 || l[0].fs == nil || l[0].name != "Test" {
			t.Error("Größe bekannt:", size, len(l), l)
		}
	}
}

// Echte Verbünde (MEDUSA_RAID), die Platten danach „initialisiert“ oder kurz formatiert.
func TestLostReal(t *testing.T) {
	dir := os.Getenv("MEDUSA_RAID")
	if dir == "" {
		t.Skip("keine Images")
	}
	log, _ := os.ReadFile(filepath.Join(dir, "q.log"))
	img := func(c string) []byte { b, _ := os.ReadFile(filepath.Join(dir, "img", c)); return b }
	// Die Zweitschrift im Streifen täuscht einen Anfang weiter vorn vor.
	far := func(c string) []byte { return append(make([]byte, 64<<20), append(img(c), make([]byte, 90<<20)...)...) }
	if l := lostTry(t, far("c"), far("d")); len(l) != 1 || l[0].fs == nil || l[0].name != "null10" {
		t.Error("nur ein Verbund erwartet:", len(l), l)
	}
	for _, c := range []struct{ a, b, names string }{{"ic", "jd", "spiegel10 null10"}, {"e", "f", "null12"}, {"k", "l", "spiegel09"}, {"m", "n", "lvmraid"}, {"o", "p", "lvlin lvstreif"}} {
		for _, format := range []bool{false, true} {
			if format && (c.a == "e" || c.a == "o") {
				continue // hier stehen die Kennungen selbst am Anfang und wären überschrieben
			}
			var d [2][]byte
			for i, s := range []string{c.a, c.b} {
				var p [][]byte
				for _, x := range strings.Split(s, "") {
					b := img(x)
					if format && x != "m" { // nur der Anfang des Bereichs, dort liegt das Dateisystem
						copy(b, "\xeb\x52\x90NTFS    ")
						rand.New(rand.NewSource(2)).Read(b[512:8192])
					}
					p = append(p, b)
				}
				d[i] = lay(p...)
			}
			if format && c.a == "m" {
				continue
			}
			seen := map[string]*lxPart{}
			for _, p := range lostTry(t, d[0], d[1]) {
				seen[p.name] = p
			}
			for _, n := range strings.Fields(c.names) {
				if format && strings.HasPrefix(n, "spiegel") {
					continue // unter 128 MB hat ext4 keine Zweitschrift
				}
				if seen[n] == nil || seen[n].fs == nil {
					t.Errorf("%s (formatiert %v): fehlt, da sind %v", n, format, seen)
					continue
				}
				good := 0
				for _, l := range strings.Split(string(log), "\n") {
					f := strings.Fields(l)
					if len(f) != 4 || !strings.HasSuffix(f[0], "SUM") || f[1] != n {
						continue
					}
					b, err := rdFileAll(lxHead + n + string(filepath.Separator) + filepath.FromSlash(strings.TrimPrefix(f[3], "/m/")))
					if err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == f[2] {
						good++
					}
				}
				if good != 7 {
					t.Errorf("%s (formatiert %v): nur %d von 7 Dateien richtig", n, format, good)
				}
			}
		}
	}
}
