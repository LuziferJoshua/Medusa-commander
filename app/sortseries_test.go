package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFindSeries(t *testing.T) {
	want := map[string]string{
		"a/Polizeiruf 110 folge 337.mp4": "Polizeiruf 110", "a/Polizeiruf 110 Folge 338 - Titel.mp4": "Polizeiruf 110",
		"a/Die.Simpsons.S01E02.German.1080p.mkv": "Die Simpsons", "b/die simpsons s01e03.avi": "Die Simpsons", "b/Die Simpsons 1x04 Los.avi": "Die Simpsons",
		"Breaking Bad/Staffel 1/S01E01.mkv": "Breaking Bad", "Breaking Bad/Staffel 1/S01E02 - Los.mkv": "Breaking Bad",
		"a/Löwenzahn 12.mp4": "Löwenzahn", "a/Löwenzahn 013.mp4": "Löwenzahn",
		"a/Tatort 01 - Taxi.mp4": "Tatort", "a/Tatort 02 - Kressin.mp4": "Tatort", "a/Tatort 03 - Saar.mp4": "Tatort",
		"a/Rocky 1 [HD 1976].mp4": "Rocky", "a/Rocky 2 [HD 1979].mp4": "Rocky", "a/Der Pate Teil 1.mp4": "Der Pate", "a/Der Pate Teil 2.mp4": "Der Pate",
		"a/01 Die Sendung.mp4": "Die Sendung", "a/02 Die Sendung.mp4": "Die Sendung",
		"a/Alf 7.mp4": "ALF", // den Ordner gibt es schon
		// keine Serien
		"a/Die ewige Welle Tatort.mp4": "", "a/Die ewige Welle Tatort(2).mp4": "", "a/Der letzte Angestellte [HD Thriller 2011].mp4": "",
		"a/VID_20190203_123456.mp4": "", "a/VID_20190203_123457.mp4": "", "a/MVI_0001.mov": "", "a/MVI_0002.mov": "", "a/video (1).mp4": "", "a/video 2.mp4": "", "a/video 3.mp4": "",
		"a/Dune 1984.mp4": "", "a/Dune 2021.mp4": "", "a/Urlaub (1).mp4": "", "a/Urlaub (2).mp4": "", "a/12 Monkeys.mp4": "", "a/Film 1920x1080.mp4": "", "a/S01E01.mp4": "",
		"a/GX010012.MP4": "", "a/GX010013.MP4": "", "a/Ocean 11 Teil.mp4": "",
	}
	var l []string
	for p := range want {
		l = append(l, p)
	}
	slices.Sort(l)
	got := findSeries(l, []string{"ALF"})
	for _, p := range l {
		if !strings.EqualFold(got[p], want[p]) {
			t.Errorf("%s: %q statt %q", p, got[p], want[p])
		}
	}
}

func TestSortSeries(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"x/Löwenzahn 12.mp4", "y/Löwenzahn 13.mp4", "Einzelfilm.mp4", "Löwenzahn 14.jpg", "WhatsApp Video/VID-20190203-WA0001.mp4"} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(n), 0o644)
	}
	run := func(on bool) (string, sortFound) {
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art", "jahr"}, cat: catNone, off: map[string]bool{"Bilder": true}, series: on}
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			if l = append(l, filepath.ToSlash(r)); on { // für den zweiten Lauf
				os.MkdirAll(filepath.Dir(f.dst), 0o755)
				b, _ := os.ReadFile(f.src)
				os.WriteFile(f.dst, b, 0o644)
			}
		}
		slices.Sort(l)
		return strings.Join(l, "\n"), f
	}
	if g, _ := run(false); strings.Contains(g, "Serien") {
		t.Error(g)
	}
	g, f := run(true)
	if l := strings.Split(g, "\n"); len(l) != 4 || l[2] != "Videos/Serien/Löwenzahn/Löwenzahn 12.mp4" || l[3] != "Videos/Serien/Löwenzahn/Löwenzahn 13.mp4" || f.series != 2 || !strings.Contains(f.text(), "1 Serie") {
		t.Error(g, f.text())
	}
	if g, f := run(true); g != "" || f.same != 4 {
		t.Error("zweiter Lauf", g, f.text())
	}
}
