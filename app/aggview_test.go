package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBands(t *testing.T) {
	for n, want := range map[int64]int{0: 0, 500 << 10: 0, 500<<10 + 1: 1, 3 << 20: 1, 3<<20 + 1: 2, 80 << 20: 2, 80<<20 + 1: 3, 1 << 30: 3, 1<<30 + 1: 4, 9 << 40: 4} {
		if got := inBand(sizeBands, n); got != want {
			t.Errorf("%d: %s", n, sizeBands[got].name)
		}
	}
	for wh, want := range map[[2]int64]int{{640, 480}: 0, {1280, 720}: 1, {1920, 1080}: 1, {3840, 2160}: 2, {4000, 3000}: 3, {5760, 4312}: 3, {8000, 6000}: 4} {
		if got := inBand(pixBands, wh[0]*wh[1]); got != want {
			t.Errorf("%v: %s", wh, pixBands[got].name)
		}
	}
	p := &panel{path: filepath.Join(t.TempDir(), "★ Videos")}
	var list []entry
	for i, n := range []int64{100, 1 << 20, 50 << 20, 60 << 20, 200 << 20, 5 << 30} {
		list = append(list, entry{name: string(rune('a' + i)), size: n})
	}
	head, out := p.banded("vid", list)
	if len(out) != 6 || !strings.Contains(head.name, "alle Dateien (6)") || !head.quick || p.bandAll != nil {
		t.Fatal(head.name, len(out))
	}
	p.band = 3
	if head, out = p.banded("vid", list); len(out) != 2 || !strings.Contains(head.name, "mittel, 3 bis 80 MB (2 von 6)") || len(p.bandAll) != 6 {
		t.Fatal(head.name, len(out))
	}
	if l, pix := bandsFor("mtp:x", "img"); pix && isPhonePath("mtp:x") || len(l) == 0 {
		t.Fatal("Handy")
	}
}

func TestPicDim(t *testing.T) {
	dir := t.TempDir()
	save := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	var j bytes.Buffer
	jpeg.Encode(&j, image.NewGray(image.Rect(0, 0, 1234, 567)), nil)
	ifd := func(o binary.ByteOrder, w, h uint16) []byte {
		b := make([]byte, 200)
		copy(b, map[bool]string{true: "II*\x00", false: "MM\x00*"}[o == binary.LittleEndian])
		o.PutUint32(b[4:], 8)
		o.PutUint16(b[8:], 3)
		for i, v := range [][2]uint32{{256, 160}, {257, 120}, {330, 60}} {
			o.PutUint16(b[10+12*i:], uint16(v[0]))
			o.PutUint16(b[12+12*i:], 4)
			o.PutUint32(b[14+12*i:], 1)
			o.PutUint32(b[18+12*i:], v[1])
		}
		o.PutUint16(b[60:], 2)
		for i, v := range []uint16{w, h} {
			o.PutUint16(b[62+12*i:], uint16(256+i))
			o.PutUint16(b[64+12*i:], 3)
			o.PutUint32(b[66+12*i:], 1)
			o.PutUint16(b[70+12*i:], v)
		}
		return b
	}
	heic := append([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), []byte("\x00\x00\x00\x14ispe\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00\x02\x00\x00\x00\x00\x14ispe\x00\x00\x00\x00\x00\x00\x0f\xc0\x00\x00\x0b\xd0")...)
	psd := append([]byte("8BPS\x00\x01\x00\x00\x00\x00\x00\x00\x00\x03"), 0, 0, 3, 0, 0, 0, 4, 0, 0, 8, 0, 3)
	for name, c := range map[string]struct {
		b    []byte
		w, h uint32
	}{"a.jpg": {j.Bytes(), 1234, 567}, "a.nef": {ifd(binary.BigEndian, 6000, 4000), 6000, 4000}, "a.cr2": {ifd(binary.LittleEndian, 5184, 3456), 5184, 3456},
		"a.heic": {heic, 4032, 3024}, "a.psd": {psd, 1024, 768}, "a.svg": {[]byte("<svg xmlns='http://www.w3.org/2000/svg' width='5'/>"), 0, 0}, "leer.jpg": {nil, 0, 0}, "kaputt.jpg": {j.Bytes()[:30], 0, 0}} {
		if d := picDim(save(name, c.b)); d.W != c.w || d.H != c.h {
			t.Errorf("%s: %v", name, d)
		}
	}
	for i := range 400 { // kaputte Dateien dürfen nichts anrichten
		b := append(ifd(binary.LittleEndian, 9, 9), heic...)
		b[4+i%190] ^= byte(i*37 + 1)
		picDim(save("x.tif", b))
	}
}

func TestEmptyStars(t *testing.T) {
	root := string(filepath.Separator)
	key := idxKey(root)
	idxMu.Lock()
	old := idxDrives[key]
	idxDrives[key] = &driveIdx{Root: root, When: time.Now(), Kinds: idxRules, Files: []idxFile{{Rel: "bilder/a.jpg", Kind: kImg}, {Rel: "home/anna/x.mp3", Kind: kAud}}}
	idxMu.Unlock()
	defer func() {
		idxMu.Lock()
		if delete(idxDrives, key); old != nil {
			idxDrives[key] = old
		}
		idxMu.Unlock()
	}()
	var l []entry
	for _, d := range driveAggDefs {
		l = append(l, entry{name: d.label, quick: true, path: filepath.Join(root, d.label)})
	}
	home := filepath.Join(root, "home", "anna")
	for _, d := range localAggDefs {
		l = append(l, entry{name: d.label, quick: true, path: filepath.Join(home, d.label)})
	}
	l = append(l, entry{name: "» Downloads", quick: true, path: filepath.Join(home, "Downloads")})
	p := &panel{path: root, entries: l}
	if !starsStale(p) {
		t.Error("leere ★ stehen da und keiner merkt es")
	}
	var got []string
	p.entries = hideEmpty(root, append([]entry(nil), l...))
	for _, e := range p.entries {
		got = append(got, e.name)
	}
	if s := strings.Join(got, ","); s != "★ Bilder,★ Audios,★ Eigene Musik,» Downloads" {
		t.Error(s)
	}
	if starsStale(p) {
		t.Error("würde immer wieder neu laden")
	}
	idxMu.Lock()
	idxDrives[key].Files = append(idxDrives[key].Files, idxFile{Rel: "film.mp4", Kind: kVid})
	idxMu.Unlock()
	if !starsStale(p) {
		t.Error("neues Video nicht bemerkt")
	}
	idxMu.Lock()
	delete(idxDrives, key)
	idxMu.Unlock()
	if len(hideEmpty(root, append([]entry(nil), l...))) != len(l) || starsStale(p) {
		t.Error("noch nicht durchsucht: alles zeigen")
	}
}
