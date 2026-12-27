package app

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixIt(t *testing.T, path, ref string) (fixDone, error) {
	return fixVideo(path, filepath.Dir(path), ref, func() bool { return false }, func(int64, int64) {})
}

// Zum Nachprüfen mit ffmpeg: MEDUSA_VID = Ordner mit heilen Videos, MEDUSA_VIDOUT = dahin
// kommen beschädigte und reparierte.
func TestVidFixReal(t *testing.T) {
	dir, out := os.Getenv("MEDUSA_VID"), os.Getenv("MEDUSA_VIDOUT")
	if dir == "" {
		t.Skip("nur auf Wunsch")
	}
	l, _ := os.ReadDir(dir)
	for _, e := range l {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		x := filepath.Ext(e.Name())
		n := len(b)
		zero := append([]byte(nil), b...)
		clear(zero[n/2 : n/2+n/20])
		tail0 := append([]byte(nil), b...)
		clear(tail0[n*6/10:])
		noise := append([]byte(nil), b...)
		for i := n / 3; i < n/3+4000; i++ {
			noise[i] ^= byte(i*7 + i>>5 + 1)
		}
		for kind, d := range map[string][]byte{"heil": b, "halb": b[:n*6/10], "loch": zero, "nullende": tail0, "fehlt": append(append([]byte(nil), b[:n/3]...), b[n/3+30001:]...), "rauschen": noise} {
			p := filepath.Join(out, strings.TrimSuffix(e.Name(), x)+"_"+x[1:]+"-"+kind+x)
			os.WriteFile(p, d, 0o644)
			r, err := fixIt(t, p, "")
			if err == errNeedRef {
				r, err = fixIt(t, p, filepath.Join(dir, e.Name()))
			}
			t.Log(filepath.Base(p), "|", err, "|", r.text)
		}
	}
}

// Zufällig zerstörte Dateien dürfen nicht abstürzen, hängen oder riesige Kopien schreiben.
func TestVidFixFuzz(t *testing.T) {
	files := map[string][]byte{}
	for n, s := range vidSamples() {
		files[n] = []byte(s)
	}
	if dir := os.Getenv("MEDUSA_VID"); dir != "" {
		l, _ := os.ReadDir(dir)
		for _, e := range l {
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			files[e.Name()] = b
		}
	}
	dir := t.TempDir()
	r := rand.New(rand.NewSource(5))
	n, ok := 0, 0
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
		for name, orig := range files {
			b := append([]byte(nil), orig...)
			for range 1 + r.Intn(4) {
				i := r.Intn(len(b))
				if r.Intn(2) == 0 { // die Verzeichnisse stehen am Anfang oder am Ende
					i = min(r.Intn(4096), len(b)-1)
					if r.Intn(2) == 0 {
						i = len(b) - 1 - i
					}
				}
				switch r.Intn(4) {
				case 0:
					b[i] = byte(r.Intn(256))
				case 1:
					clear(b[i:min(len(b), i+r.Intn(5000))])
				case 2:
					b = append(b[:i], b[min(len(b), i+r.Intn(3000)):]...)
				case 3:
					for k := i; k < min(len(b), i+4); k++ {
						b[k] = 0xff
					}
				}
				if len(b) == 0 {
					b = []byte{1}
				}
			}
			p := filepath.Join(dir, name)
			os.WriteFile(p, b, 0o644)
			ref := filepath.Join(os.Getenv("MEDUSA_VID"), name)
			t0 := time.Now()
			d, err := fixIt(t, p, ref)
			if e := time.Since(t0); e > 5*time.Second {
				t.Error(name, e)
			}
			if n++; err == nil {
				ok++
				if st, _ := os.Stat(d.out); st == nil || st.Size() > int64(len(b))*3+1<<20 {
					t.Error(name, len(b), st)
				}
				os.Remove(d.out)
			}
		}
	}
	if l, _ := os.ReadDir(dir); len(l) > len(files) {
		t.Error("liegen gebliebene Dateien", l)
	}
	t.Log(n, "Versuche,", ok, "repariert")
}

// vidSamples: winzige selbst gebaute Videos. Der Inhalt der Bilder ist egal, der Aufbau zählt.
func vidSamples() map[string]string {
	pic := func(i, n int) string { // ein NAL, fast wie H.264
		return string(u32s(uint32(n))) + "\x41" + strings.Repeat(string(rune('a'+i%26)), n-1)
	}
	const pics = 40
	mdat, sizes, offs := "", []uint32{0, 0, pics}, []uint32{0, pics}
	head := 24 + 8
	for i := range pics {
		p := pic(i, 300+i)
		sizes, offs = append(sizes, uint32(len(p))), append(offs, uint32(head+len(mdat)))
		mdat += p
	}
	entry := make([]byte, 78)
	stsd := string(u32s(0, 1)) + string(mput("avc1", entry, mput("avcC", []byte("\x01\x42\x00\x1e\xff\xe1\x00\x04\x67\x42\x00\x1e\x01\x00\x01\x68"))))
	stbl := mput("stbl", mput("stsd", []byte(stsd)), mput("stts", u32s(0, 1, pics, 40)), mput("stsz", u32s(sizes...)), mput("stco", u32s(offs...)), mput("stsc", u32s(0, 1, 1, 1, 1)), mput("stss", u32s(0, 2, 1, 21)))
	mdia := mput("mdia", mput("mdhd", u32s(0, 0, 0, 1000, pics*40, 0)), mput("hdlr", u32s(0, 0), []byte("vide"), u32s(0, 0, 0, 0)), mput("minf", stbl))
	moov := string(mput("moov", mput("mvhd", make([]byte, 100)), mput("trak", mput("tkhd", make([]byte, 84)), mdia)))
	mp4 := string(mput("ftyp", []byte("isom\x00\x00\x02\x00isommp41"))) + string(mput("mdat", []byte(mdat))) + moov

	l32 := func(v ...uint32) (s string) {
		for _, x := range v {
			s += string(le.AppendUint32(nil, x))
		}
		return s
	}
	chunk := func(id, s string) string { return id + l32(uint32(len(s))) + s + strings.Repeat("\x00", len(s)&1) }
	movi, idx := "movi", ""
	for i := range pics {
		idx += "00dc" + l32(0x10, uint32(len(movi)), uint32(200+i))
		movi += chunk("00dc", strings.Repeat(string(rune('a'+i%26)), 200+i))
	}
	strh := "vidsMJPG" + l32(0, 0, 0, 1, 25, 0, pics, 0, 0, 0, 0, 0)
	hdrl := "hdrl" + chunk("avih", l32(40000, 0, 0, 0x10, pics, 0, 1, 0, 64, 48, 0, 0, 0, 0)) + chunk("LIST", "strl"+chunk("strh", strh)+chunk("strf", l32(40, 64, 48, 0)+"MJPG"+l32(0, 0, 0, 0, 0)))
	avi := chunk("RIFF", "AVI "+chunk("LIST", hdrl)+chunk("LIST", movi)+chunk("idx1", idx))

	seg := string(mkPut(mkInfo, mkPut(0x2AD7B1, []byte{0x0f, 0x42, 0x40}))) + string(mkPut(mkTracks, mkPut(0xAE, mkPut(0xD7, []byte{1}), mkPut(0x83, []byte{1}))))
	for i := range 4 {
		c := mkPut(0xE7, be.AppendUint16(nil, uint16(i*400)))
		for k := range 10 {
			c = append(c, mkPut(0xA3, []byte{0x81, 0, byte(k * 40), map[bool]byte{true: 0x80}[k == 0]}, []byte(strings.Repeat("v", 200+k)))...)
		}
		seg += string(mkPut(mkCluster, c))
	}
	mkv := string(mkPut(0x1A45DFA3, mkPut(0x4282, []byte("matroska")))) + string(mkPut(mkSegment, []byte(seg)))
	ts := strings.Repeat("\x47\x01\x00\x10"+strings.Repeat("p", 184), 200)
	return map[string]string{"a.mp4": mp4, "a.avi": avi, "a.mkv": mkv, "a.ts": ts}
}

func TestVidFix(t *testing.T) {
	for _, c := range []struct {
		name, from string
		do         func(string) string
		want       string // Teil der Meldung, "" = kein Fehler gefunden
		secs       string
	}{
		{"heil.mp4", "a.mp4", nil, "", ""},
		{"heil.avi", "a.avi", nil, "", ""},
		{"heil.ts", "a.ts", nil, "", ""},
		{"ohne Index.mkv", "a.mkv", nil, "Verzeichnis zum Spulen", "0:01"},
		{"loch.mp4", "a.mp4", func(s string) string { return s[:4000] + strings.Repeat("\x00", 700) + s[4700:] }, "beschädigte Bilder", "0:02"},
		{"stück fehlt.mp4", "a.mp4", func(s string) string { return s[:4000] + s[4700:] }, "der Rest passt jetzt wieder", "0:02"},
		{"halb.avi", "a.avi", func(s string) string { return s[:len(s)/2] }, "Verzeichnis zum Spulen", "0:01"},
		{"loch.avi", "a.avi", func(s string) string { return s[:4000] + strings.Repeat("\x00", 700) + s[4700:] }, "beschädigte Stelle", "0:01"},
		{"halb.mkv", "a.mkv", func(s string) string { return s[:len(s)/2] }, "Es fehlen", "0:01"},
		{"loch.ts", "a.ts", func(s string) string { return s[:4000] + "Müll" + s[4700:] }, "fielen weg", ""},
		{"falsch.mp4", "a.mkv", nil, "in Wirklichkeit MKV", "0:01"},
		{"moov fehlt.mp4", "a.mp4", func(s string) string { return s[:9000] }, "FEHLER Inhaltsverzeichnis fehlt", ""},
		{"leer.mp4", "a.mp4", func(string) string { return "" }, "FEHLER 0 Byte", ""},
		{"seite.mp4", "a.mp4", func(string) string { return "<html>" + strings.Repeat("x", 600) }, "FEHLER Webseite", ""},
		{"text.mp4", "a.mp4", func(string) string { return strings.Repeat("Hallo ", 600) }, "FEHLER fehlt", ""},
	} {
		dir := t.TempDir()
		s := vidSamples()[c.from]
		if c.do != nil {
			s = c.do(s)
		}
		p := filepath.Join(dir, c.name)
		os.WriteFile(p, []byte(s), 0o644)
		d, err := fixIt(t, p, "")
		if b, _ := os.ReadFile(p); string(b) != s {
			t.Error(c.name, "Original verändert")
		}
		l, _ := os.ReadDir(dir)
		if want, bad := strings.CutPrefix(c.want, "FEHLER "); bad || want == "" {
			if err == nil || bad && !strings.Contains(err.Error(), want) || !bad && err != errNoFault || len(l) != 1 {
				t.Error(c.name, err, d.text, len(l))
			}
			continue
		}
		if err != nil || !strings.Contains(d.text, c.want) || !strings.Contains(d.text, c.secs) || !strings.Contains(d.out, " (repariert).") || len(l) != 2 {
			t.Errorf("%s: %v %q %d", c.name, err, d.text, len(l))
			continue
		}
		// Das Ergebnis muss selbst heil sein.
		if x, err := fixIt(t, d.out, ""); err != errNoFault {
			t.Error(c.name, "Ergebnis nicht heil", err, x.text)
		}
	}
}

func TestRefInfo(t *testing.T) { // Ohne lesbare Bildgröße taugt es nicht als Vorbild
	p := filepath.Join(t.TempDir(), "a.mp4")
	for _, s := range []string{vidSamples()["a.mp4"], "", "x"} {
		os.WriteFile(p, []byte(s), 0o644)
		if g := refInfo(p); g != "" {
			t.Error(g)
		}
	}
}
