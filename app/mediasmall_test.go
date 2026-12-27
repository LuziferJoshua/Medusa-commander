package app

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Mit echten Dateien (von ffmpeg): MEDUSA_KLEIN = Ordner. a20.mp3 = 20 Sekunden,
// v176x144.mp4 und p640x480.png nach Größe.
func TestSmallReal(t *testing.T) {
	dir := os.Getenv("MEDUSA_KLEIN")
	if dir == "" {
		t.Skip("nur von Hand")
	}
	l, _ := os.ReadDir(dir)
	for _, e := range l {
		n, p := e.Name(), filepath.Join(dir, e.Name())
		st, _ := e.Info()
		kind := sortKind(n)
		if !maybeSmall(kind, filepath.Ext(n), st.Size()) {
			t.Error("nicht angesehen:", n, st.Size())
		}
		if g, want := isSmall(kind, p), strings.Contains(n, "20.") && kind == "Audio" || strings.Contains(n, "176x"); g != want {
			t.Errorf("%s: klein %v, %.2f s", n, g, audioSecs(p))
		}
		if kind == "Audio" {
			want := 20.0
			if strings.Contains(n, "75") {
				want = 75
			}
			if s := audioSecs(p); math.Abs(s-want) > 1 {
				t.Errorf("%s: %.2f s", n, s)
			}
		}
	}
	t.Log(len(l), "Dateien")
}

// Beschädigte Dateien dürfen nichts umwerfen.
func TestSmallBroken(t *testing.T) {
	d := t.TempDir()
	for _, h := range []string{"", "ID3\x04\x00\x00\x7f\x7f\x7f\x7f", "RIFF\xff\xff\xff\xffWAVEfmt \xff\xff\xff\xff", "OggS", "fLaC", "\xff\xfb\x90\x00", "\xff\xf1\x50\x80\x00\x1f\xfc", "#!AMR\n", "\x00\x00\x00\x08ftyp\x00\x00\x00\x00moov", "RIFF\x00\x00\x00\x00WAVEdata\x00\x00\x00\x00"} {
		for _, n := range []int{0, 40, 5000} {
			p := filepath.Join(d, "x")
			os.WriteFile(p, append([]byte(h), make([]byte, n)...), 0o644)
			for _, k := range []string{"Bilder", "Videos", "Audio"} {
				isSmall(k, p)
			}
		}
	}
}

func TestSortSmall(t *testing.T) {
	sortHome(t)
	dst := t.TempDir()
	wav := func(secs int) string { // 8 kHz, 8 Bit
		n := secs * 8000
		b := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x40\x1f\x00\x00\x01\x00\x08\x00data")
		return string(append(append(b, byte(n), byte(n>>8), byte(n>>16), 0), make([]byte, n)...))
	}
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	files := map[string]string{"IS/Music/kurz.wav": wav(59), "IS/Music/lang.wav": wav(61)}
	for _, cat := range []bool{false, true} {
		s := newSorter(dst, "A")
		s.cat, s.flat = cat, cat
		no, quiet := func() bool { return false }, func(string) {}
		s.begin(no, quiet)
		for id, body := range files {
			to, there, _ := s.aim(filepath.Join(s.stage, filepath.FromSlash(id)), filepath.Base(id), int64(len(body)), at)
			if cat && !there && !s.has(filepath.Join(s.stage, filepath.FromSlash(id)), int64(len(body))) {
				t.Error("noch einmal kopiert:", id)
			}
			if !there && !cat {
				os.MkdirAll(filepath.Dir(to), 0o755)
				os.WriteFile(to, []byte(body), 0o644)
				os.Chtimes(to, at, at)
				s.done(to, int64(len(body)))
			}
		}
		if err := s.settle(no, quiet); err != nil {
			t.Fatal(err)
		}
		sweepT(s)
		s.close()
	}
	for _, p := range []string{"Audio/Kleine Audios/2023/kurz.wav", "Audio/Musik/2023/lang.wav"} {
		if !exists(filepath.Join(dst, filepath.FromSlash(p))) {
			t.Error(p, dirsUnder(dst, func() bool { return false }))
		}
	}
}
