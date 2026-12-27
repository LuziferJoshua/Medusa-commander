package app

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func sampleISO(t testing.TB, name string) []byte {
	f, err := os.Open(filepath.Join("testdata", name+".iso.gz"))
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
	return b
}

// rawDisc macht aus einem ISO ein rohes Image wie CloneCD und CDRWIN.
func rawDisc(iso []byte, ss, mode int) []byte {
	var out []byte
	for i := 0; i+2048 <= len(iso); i += 2048 {
		s := make([]byte, 2352, 2448)
		copy(s, cdSync)
		s[15] = byte(mode)
		copy(s[map[int]int{1: 16, 2: 24}[mode]:], iso[i:i+2048])
		if ss == 2336 {
			s = s[16:]
		}
		out = append(out, s[:ss]...)
	}
	return out
}

// discTree: alle Dateien eines Images mit Inhalt.
func discTree(t *testing.T, path string) map[string]string {
	d, err := discOpen(path)
	if err != nil {
		t.Errorf("%s: %v", filepath.Base(path), err)
		return nil
	}
	defer d.f.Close()
	out := map[string]string{}
	var walk func(r discRec, at string)
	walk = func(r discRec, at string) {
		l, err := d.readDir(r)
		if err != nil {
			t.Error(at, err)
		}
		for _, x := range l {
			if x.dir {
				walk(x, at+x.name+"/")
				continue
			}
			b, err := io.ReadAll(d.open(x))
			if err != nil || int64(len(b)) != x.size {
				t.Error(at+x.name, len(b), x.size, err)
			}
			if x.size > 5000 { // auch mitten hinein
				p := make([]byte, 3000)
				if n, err := d.open(x).ReadAt(p, 4001); n != 3000 || err != nil || !bytes.Equal(p, b[4001:7001]) {
					t.Error("mitten in", x.name, n, err)
				}
			}
			out[at+x.name] = string(b)
		}
	}
	walk(d.root, "")
	return out
}

func wantTree(t *testing.T, what string, got map[string]string) {
	big := ""
	for i := range 150 {
		big += strings.Repeat(fmt.Sprintf("%07d\n", i), 256)
	}
	want := map[string]string{"lies mich.txt": "hallo\n", "MPEGAV/AVSEQ01.DAT": big[:300001], "Schöner Ordner/tief/leer.bin": "",
		"Schöner Ordner/Ein ziemlich langer Name für eine Datei auf der Scheibe 2005.txt": "lang"}
	for i := range 120 {
		want[fmt.Sprintf("Schöner Ordner/tief/nr%03d.txt", i)] = fmt.Sprint(i)
	}
	if len(got) != len(want) {
		t.Error(what, len(got), "statt", len(want))
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("%s: %s %v, %d statt %d Byte", what, k, ok, len(g), len(v))
			return
		}
	}
}

func TestDiscOpen(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	junk := bytes.Repeat([]byte{0x55, 0xAA, 1}, 700_001)
	for _, n := range []string{"jol", "udf"} {
		iso := sampleISO(t, n)
		wantTree(t, n+" iso", discTree(t, put(n+".iso", iso)))
		for _, ss := range []int{2352, 2448} {
			for mode := 1; mode <= 2; mode++ {
				b := rawDisc(iso, ss, mode)
				wantTree(t, fmt.Sprint(n, ss, mode), discTree(t, put("film.img", b)))
				if n == "jol" {
					wantTree(t, fmt.Sprint(n, ss, mode, " verschoben"), discTree(t, put("film.cdi", append(junk[:len(junk):len(junk)], b...))))
				}
			}
		}
		wantTree(t, n+" 2336", discTree(t, put("film.bin", rawDisc(iso, 2336, 2))))
	}
	wantTree(t, "Vorspann 2048", discTree(t, put("film.nrg", append(junk[:len(junk):len(junk)], sampleISO(t, "jol")...))))

	// Steuerdateien
	raw := rawDisc(sampleISO(t, "jol"), 2352, 1)
	put("film.img", raw)
	put("Spur 1.bin", raw)
	put("schön.bin", raw)
	put("dvd.mdf", sampleISO(t, "udf"))
	for n, s := range map[string]string{"film.ccd": "[CloneCD]", "a.cue": "\ufeffFILE \"C:\\alt\\Spur 1.bin\" BINARY\r\n TRACK 01 MODE1/2352\r\n",
		"b.cue": "REM x\nfile sch\xf6n.bin BINARY\n", "film.cue": "FILE \"weg.bin\" BINARY\n", "dvd.mds": "MEDIA DESCRIPTOR"} {
		os.Remove(filepath.Join(dir, "film.bin"))
		wantTree(t, n, discTree(t, put(n, []byte(s))))
	}

	// Im alten Teil steht nur ein Hinweis, das meiste nur in UDF
	got := discTree(t, put("win.iso", sampleISO(t, "win")))
	if len(got) != 2 || got["README.TXT"] != "nur udf" || len(got["sources/install größer.wim"]) != 120*2048 || !strings.HasPrefix(got["sources/install größer.wim"][119*2048:], "0000119") {
		t.Error("win:", len(got))
	}
	for _, b := range [][]byte{nil, junk, make([]byte, 3<<20), []byte("CD001")} {
		if _, err := discOpen(put("kein.bin", b)); err == nil {
			t.Error("als Image erkannt", len(b))
		}
	}
	// Beschädigt: Fehler ja, Absturz oder Endlosschleife nein
	for _, n := range []string{"udf", "win", "jol"} {
		iso := sampleISO(t, n)
		for k := range 300 {
			b := bytes.Clone(iso)
			for i := range 40 {
				at := (k*7919 + i*104729) % min(len(b), 700*2048)
				b[at] ^= byte(1 + k + i)
			}
			if d, err := discOpen(put("kaputt.iso", b[:len(b)-k*2048])); err == nil {
				if l, err := d.readDir(d.root); err == nil {
					for _, x := range l {
						if x.dir {
							d.readDir(x)
						} else {
							d.open(x).ReadAt(make([]byte, 5000), 0)
						}
					}
				}
				d.f.Close()
			}
		}
	}
}

// bluray baut ein UDF 2.50 mit Metadaten-Partition, zerstückelter Datei und
// fortgesetzter Liste, wie auf einer Blu-ray.
func bluray(film []byte) []byte {
	le := binary.LittleEndian
	img := make([]byte, 700*2048)
	sec := func(i int) []byte { return img[i*2048 : (i+1)*2048] }
	tag := func(b []byte, id uint16) []byte { le.PutUint16(b, id); return b }
	copy(sec(16)[1:], "BEA01")
	copy(sec(17)[1:], "NSR03")
	a := tag(sec(256), 2)
	le.PutUint32(a[16:], 16*2048)
	le.PutUint32(a[20:], 32)
	const start, meta = 300, 20 // Partition ab 300, die Metadaten ab Block 20
	p := tag(sec(32), 5)
	le.PutUint32(p[188:], start)
	l := tag(sec(33), 6)
	copy(l[84:], "\x08FILM")
	l[84+127] = 5
	le.PutUint32(l[212:], 2048)
	le.PutUint32(l[252:], 0)
	le.PutUint16(l[256:], 1) // liegt in den Metadaten
	le.PutUint32(l[264:], 70)
	copy(l[440:], []byte{1, 6, 1, 0, 0, 0})
	m := l[446:]
	m[0], m[1] = 2, 64
	copy(m[5:], "*UDF Metadata Partition")
	le.PutUint32(m[40:], 1)
	tag(sec(34), 8)
	file := func(b []byte, dir bool, size, kind int, ads []byte) {
		tag(b, 266)
		if b[27] = 5; dir {
			b[27] = 4
		}
		b[34] = byte(kind)
		le.PutUint64(b[56:], uint64(size))
		copy(b[92:], []byte{0, 0x10, 0xD7, 7, 5, 6, 7, 8, 9})
		le.PutUint32(b[212:], uint32(len(ads)))
		copy(b[216:], ads)
	}
	short := func(v ...uint32) (out []byte) {
		for _, x := range v {
			out = le.AppendUint32(out, x)
		}
		return out
	}
	// Die Metadaten liegen in zwei getrennten Stücken: Block 0–3 und 4–9
	file(sec(start+1), false, 10*2048, 0, short(4*2048, meta, 6*2048, meta+50))
	mb := func(i int) []byte {
		if i < 4 {
			return sec(start + meta + i)
		}
		return sec(start + meta + 50 + i - 4)
	}
	le.PutUint32(tag(mb(0), 256)[404:], 1)
	le.PutUint16(mb(0)[408:], 1)
	fid := func(name string, flags byte, icb uint32) []byte {
		n := []byte{16}
		for _, u := range utf16.Encode([]rune(name)) {
			n = append(n, byte(u>>8), byte(u))
		}
		b := make([]byte, (38+len(n)+3)&^3)
		tag(b, 257)
		b[18], b[19] = flags, byte(len(n))
		le.PutUint32(b[24:], icb)
		le.PutUint16(b[28:], 1)
		copy(b[38:], n)
		return b
	}
	root := append(fid("", 10, 1), fid("BDMV", 2, 5)...)
	root = append(root, fid("weg.txt", 4, 6)...)
	file(mb(1), true, len(root), 3, root)
	sub := append(fid("00000.m2ts", 0, 6), fid("Notiz ß 日本.txt", 1, 8)...)
	file(mb(5), true, len(sub), 0, short(uint32(len(sub)), 3)) // Ordnerinhalt in den Metadaten
	copy(mb(3), sub)
	// Film: 10 Blöcke, Lücke von 2 Blöcken, der Rest steht in einer Fortsetzung
	long := func(n, pos uint32, part uint16) []byte {
		b := short(n, pos, 0, 0)
		le.PutUint16(b[8:], part)
		return b
	}
	file(mb(6), false, len(film), 1, append(append(long(10*2048, 100, 0), long(2*2048|2<<30, 0, 0)...), long(2048|3<<30, 7, 1)...))
	rest := append(long(5*2048, 200, 0), long(uint32(len(film)-17*2048), 150, 0)...)
	le.PutUint32(tag(mb(7), 258)[20:], uint32(len(rest)))
	copy(mb(7)[24:], rest)
	copy(img[(start+100)*2048:], film[:10*2048])
	copy(img[(start+200)*2048:], film[12*2048:17*2048])
	copy(img[(start+150)*2048:], film[17*2048:])
	file(mb(8), false, 4, 3, []byte("klar"))
	return img
}

func TestDiscBluray(t *testing.T) {
	film := make([]byte, 20*2048+777)
	for i := range film {
		film[i] = byte(i*i>>9 + i)
	}
	clear(film[10*2048 : 12*2048])
	p := filepath.Join(t.TempDir(), "bd.iso")
	os.WriteFile(p, bluray(film), 0o644)
	got := discTree(t, p)
	if len(got) != 2 || got["BDMV/00000.m2ts"] != string(film) || got["BDMV/Notiz ß 日本.txt"] != "klar" {
		t.Error(len(got), len(got["BDMV/00000.m2ts"]))
	}
	d, err := discOpen(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.f.Close()
	if r, err := d.lookup("bdmv/00000.M2TS"); d.label != "FILM" || err != nil || r.mtime.Year() != 2007 {
		t.Error(d.label, r.mtime, err)
	}
}
