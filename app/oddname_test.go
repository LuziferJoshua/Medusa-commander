package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGoodName(t *testing.T) {
	d := t.TempDir()
	for _, c := range [][3]string{
		{"AUD-20240101-WA0236.", "OggS\x00\x02..OpusHead", "AUD-20240101-WA0236.opus"},
		{"AUD-20240101-WA0236.dat", "ID3\x03", "AUD-20240101-WA0236.mp3"},
		{"AUD-20240101-WA0237", "\x00\x00\x00\x18ftypmp42", "AUD-20240101-WA0237.m4a"},
		{"VID-20240101-WA0001", "\x00\x00\x00\x18ftypmp42", "VID-20240101-WA0001.mp4"},
		{"AUD-20240101-WA0238.", "\xff\xfb\x90\x00abc", "AUD-20240101-WA0238.mp3"},
		{"AUD-20240101-WA0239.", "\xff\xf1\x50\x80abc", "AUD-20240101-WA0239.aac"},
		{"AUD-20240101-WA0240.", "irgendwas", "AUD-20240101-WA0240.dat"},
		{"IMG-20240101-WA0001.", "\xff\xd8\xff\xe0", "IMG-20240101-WA0001.jpg"},
		{"README", "\xff\xd8\xff\xe0", "README"}, {"Lied.mp3", "OggS", "Lied.mp3"}, {"Brief.", "?", "Brief.dat"}, {"echt.dat", "OggS", "echt.dat"}, {"bild.jpg.", "\xff\xd8\xff", "bild.jpg"},
	} {
		p := filepath.Join(d, "x")
		os.WriteFile(p, []byte(c[1]), 0o666)
		if g := goodName(p, c[0]); g != c[2] || safeFile(g) != g {
			t.Errorf("%q: %q, soll %q", c[0], g, c[2])
		}
	}
}

// Erst liegt die Datei wie früher mit Punkt unter Sonstiges, dann wird sie beim
// nächsten Mal berichtigt und danach nicht noch einmal geholt.
func TestSortOddOld(t *testing.T) {
	dst := t.TempDir()
	stop, show := func() bool { return false }, func(string) {}
	body := "OggS\x00\x02..OpusHead"
	name := "AUD-20240101-WA0236."
	old := filepath.Join("Sonstiges", "2024", name)
	os.MkdirAll(filepath.Join(dst, "Sonstiges", "2024"), 0o777)
	os.WriteFile(lp(filepath.Join(dst, old)), []byte(body), 0o666)
	s := newSorter(dst, "A")
	id := filepath.Join("WhatsApp", name)
	s.note(id + "\t" + "16" + "\t" + old)
	s.close()

	for run := range 2 {
		s = newSorter(dst, "A")
		if err := s.begin(stop, show); err != nil {
			t.Fatal(err)
		}
		if !s.has(filepath.Join(s.stage, "WhatsApp", safeFile(name)), int64(len(body))) {
			t.Error(run, "würde noch einmal kopiert")
		}
		if err := s.settle(stop, show); err != nil {
			t.Fatal(err)
		}
		s.close()
		if b, err := os.ReadFile(filepath.Join(dst, "Audio", "2024", "AUD-20240101-WA0236.opus")); err != nil || string(b) != body {
			t.Error(run, err)
		}
		if _, err := os.Lstat(lp(filepath.Join(dst, old))); err == nil {
			t.Error(run, "alte Datei noch da")
		}
	}

	// neu vom Handy
	s = newSorter(dst, "A")
	s.begin(stop, show)
	p, there, ok := s.aim(filepath.Join(s.stage, "WhatsApp", "AUD-20240102-WA0001.dat"), "AUD-20240102-WA0001.dat", 4, time.Date(2024, 1, 2, 3, 4, 5, 0, time.Local))
	if there || !ok {
		t.Fatal(p, there, ok)
	}
	os.MkdirAll(filepath.Dir(p), 0o777)
	os.WriteFile(p, []byte("ID3\x03"), 0o666)
	s.done(p, 4)
	if err := s.settle(stop, show); err != nil {
		t.Fatal(err)
	}
	s.close()
	if _, err := os.Stat(filepath.Join(dst, "Audio", "2024", "AUD-20240102-WA0001.mp3")); err != nil || s.by["Audio"] != 1 {
		t.Error(err, s.by)
	}
}
