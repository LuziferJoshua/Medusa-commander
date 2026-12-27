package app

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStereo16(t *testing.T) {
	at := func(b []byte, i int) int { return int(int16(binary.LittleEndian.Uint16(b[i*2:]))) }
	f32 := make([]byte, 8)
	binary.LittleEndian.PutUint32(f32, math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(f32[4:], math.Float32bits(-2))
	for _, x := range []struct {
		f    pcmFormat
		in   []byte
		l, r int
	}{
		{pcmFormat{1, 8000, 8, false}, []byte{192}, 16383, 16383},
		{pcmFormat{2, 48000, 16, false}, []byte{0, 0x40, 0, 0xc0}, 16383, -16383},
		{pcmFormat{2, 96000, 24, false}, []byte{0, 0, 0x40, 0, 0, 0xc0}, 16383, -16383},
		{pcmFormat{2, 48000, 32, true}, f32, 16383, -32767},
		{pcmFormat{6, 48000, 16, false}, []byte{0, 0x40, 0, 0, 0, 0, 0xff, 0x7f, 0, 0, 0, 0}, 9830, 0},
	} {
		if b := x.f.stereo16(x.in); len(b) != 4 || at(b, 0) != x.l || at(b, 1) != x.r {
			t.Error(x.f, at(b, 0), at(b, 1), "erwartet", x.l, x.r)
		}
	}
}

// Mit MEDUSA_TON=Ordner: spielt die Proben wirklich ab, die Ausgabe wird außen gemessen.
func TestSoundLive(t *testing.T) {
	dir := os.Getenv("MEDUSA_TON")
	if dir == "" {
		t.Skip()
	}
	for _, n := range []string{"lied.mp3", "lied.m4a", "lied.wav", "nachricht.opus"} {
		var pos, dur time.Duration
		t0 := time.Now()
		err := mfSound(filepath.Join(dir, n), nil, make(chan struct{}), func(p, d time.Duration) { pos, dur = p, d })
		took := time.Since(t0)
		t.Log(n, "Dauer", took.Round(10*time.Millisecond), "Stelle", pos, "von", dur, err)
		if err != nil || took < 3500*time.Millisecond || took > 7*time.Second {
			t.Error(n)
		}
	}
	// Film ab Sekunde 2, von 3 bis 5 s stumm, bei 8 s Sprung zurück auf Sekunde 12.
	clk, stop := &videoClock{}, make(chan struct{})
	soundOff.Store(false)
	time.AfterFunc(500*time.Millisecond, func() {
		clk.set(time.Now(), 2*time.Second)
		t.Log("Bild bei 2 s um", time.Now().UnixMilli())
	})
	time.AfterFunc(3500*time.Millisecond, func() { soundOff.Store(true) })
	time.AfterFunc(5500*time.Millisecond, func() { soundOff.Store(false) })
	time.AfterFunc(8500*time.Millisecond, func() {
		clk.stop()
		time.Sleep(200 * time.Millisecond)
		clk.set(time.Now(), 12*time.Second)
		t.Log("Bild bei 12 s um", time.Now().UnixMilli())
	})
	time.AfterFunc(11*time.Second, func() { close(stop) })
	if err := mfSound(filepath.Join(dir, "film.mp4"), clk, stop, nil); err != nil {
		t.Error(err)
	}
	if err := mfSound(filepath.Join(dir, "stumm.mp4"), clk, stop, nil); err == nil {
		t.Error("Film ohne Tonspur")
	}
}
