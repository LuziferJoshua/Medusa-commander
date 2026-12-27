package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlayTwice(t *testing.T) {
	bad := errors.New("belegt")
	n := 0
	stop := make(chan struct{})
	never := func() bool { return false }
	err := playTwice(stop, func() error {
		if n++; n == 1 {
			return bad
		}
		return nil
	}, never)
	if err != nil || n != 2 {
		t.Error("zweiter Versuch", err, n)
	}
	n = 0
	if err := playTwice(stop, func() error { n++; return bad }, func() bool { return true }); err != bad || n != 1 {
		t.Error("lief schon", err, n)
	}
	n = 0
	go func() { time.Sleep(50 * time.Millisecond); close(stop) }()
	if err := playTwice(stop, func() error { n++; return bad }, never); err != nil || n != 1 {
		t.Error("Maus ist weg", err, n)
	}
}

// Wer über ein Video hinwegfährt, während das vorige noch schließt, startet nichts.
func TestPlaySlot(t *testing.T) {
	playSlot <- struct{}{}
	p := &player{path: "x.mp4", stop: make(chan struct{})}
	done := make(chan struct{})
	go func() { p.run(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	p.mu.Lock()
	if p.err != nil || p.seq != 0 {
		t.Error("nicht gewartet", p.err)
	}
	p.mu.Unlock()
	close(p.stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("wartet weiter")
	}
	<-playSlot
}

func TestVideoBad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kaputt.mp4")
	os.WriteFile(path, []byte("nichts"), 0o644)
	if videoKnownBad(path) != nil {
		t.Error("noch nicht versucht")
	}
	videoRemember(path, errNoPicture)
	if videoKnownBad(path) != errNoPicture {
		t.Error("vergessen")
	}
	p := videoPlay(path)
	if _, _, _, ready, err := p.info(); ready || err == nil {
		t.Error("Meldung kommt nicht sofort", err)
	}
	videoStop()
	os.WriteFile(path, []byte("jetzt ganz"), 0o644)
	if videoKnownBad(path) != nil {
		t.Error("die Datei ist neu")
	}
	videoRemember(path, errNoPicture)
	if videoForget(); videoKnownBad(path) != nil {
		t.Error("Strg+R")
	}
	os.WriteFile(path, nil, 0o644)
	if videoKnownBad(path) != errVideoEmpty {
		t.Error("leer")
	}
}

func TestVideoWhy(t *testing.T) {
	dir := t.TempDir()
	atom := func(name string, n, stored int) string {
		return string([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}) + name + strings.Repeat("x", stored-8)
	}
	ftyp, moov := atom("ftyp", 24, 24), atom("moov", 300, 300)
	for name, c := range map[string]struct{ data, want string }{
		"gut.mp4":     {ftyp + moov + atom("mdat", 5000, 5000), ""},
		"gut2.mp4":    {ftyp + atom("mdat", 5000, 5000) + moov, ""},
		"halb.mp4":    {ftyp + atom("mdat", 9000, 5000), "Es fehlen 3,9 KB"},
		"ohne.mp4":    {ftyp + atom("mdat", 5000, 5000), "Inhaltsverzeichnis"},
		"loch.mp4":    {ftyp + atom("mdat", 5000, 5000) + strings.Repeat("\x00", 900), "Mitten im Video"},
		"null.mkv":    {strings.Repeat("\x00", 90000), "nur Nullen"},
		"leer.avi":    {"", "leer"},
		"seite.mp4":   {"\n<!DOCTYPE html><html>", "Webseite"},
		"anderes.mp4": {"RIFFxxxxAVI LIST", ""},
	} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(c.data), 0o644)
		if g := videoWhy(p); (g == "") != (c.want == "") || !strings.Contains(g, c.want) {
			t.Errorf("%s: %q", name, g)
		}
	}
}
