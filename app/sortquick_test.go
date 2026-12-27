package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSortOnly(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"a/Inuyasha032.mp4", "a/tief/Inuyasha080.mp4", "Dark S01E02.mkv", "Urlaub.mp4", "foto.jpg", "lied.mp3", "doc.pdf", "DCIM/Camera/VID_20240503_120000.mp4"} {
		sortPut(t, filepath.Join(src, n), "x"+n)
	}
	id3 := func(genre string) string { // ID3v2.3 mit einem Genre
		f := "TCON\x00\x00\x00" + string(rune(len(genre)+1)) + "\x00\x00\x00" + genre + "TPE1\x00\x00\x00\x05\x00\x00\x00Anna"
		return "ID3\x03\x00\x00\x00\x00\x00" + string(rune(len(f))) + f + strings.Repeat("\x00", 200)
	}
	sortPut(t, src+"/m/rock.mp3", id3("Rock"))
	sortPut(t, src+"/m/zahl.mp3", id3("(17)")+"y")
	sortPut(t, src+"/m/ohne.mp3", id3("")+"zz")
	plan := func(j *sortJob) (got []string) {
		j.src = []source{{path: src}}
		p, found, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if j.only == onlySeries && len(found.shows) != 2 {
			t.Error(found.shows)
		}
		for _, f := range p.files {
			r, _ := filepath.Rel(j.target, f.dst)
			got = append(got, filepath.ToSlash(r))
		}
		slices.Sort(got)
		return got
	}
	for target, pre := range map[string]string{dst: "Videos/Serien/", filepath.Join(dst, "Videos"): "Serien/", filepath.Join(dst, "Serien"): ""} {
		got := plan(&sortJob{target: target, way: byKind, levels: kindPresets[0].levels, cat: catNone, series: true, only: onlySeries, log: true})
		if want := []string{pre + "Dark/Dark S01E02.mkv", pre + "Inuyasha/Inuyasha032.mp4", pre + "Inuyasha/Inuyasha080.mp4"}; !slices.Equal(got, want) {
			t.Error(got)
		}
	}
	os.Truncate(filepath.Join(src, "Urlaub.mp4"), filmMin)
	os.Truncate(filepath.Join(src, "DCIM/Camera/VID_20240503_120000.mp4"), filmMin)
	os.Truncate(filepath.Join(src, "a/Inuyasha032.mp4"), filmMin)
	if got := plan(&sortJob{target: dst, way: byKind, levels: kindPresets[0].levels, cat: catNone, series: true, only: onlyFilms}); !slices.Equal(got, []string{"Videos/Filme/Urlaub.mp4"}) {
		t.Error(got)
	}
	if got := plan(&sortJob{target: dst, way: byKind, levels: kindPresets[0].levels, cat: catNone, series: true, only: onlyVideos}); len(got) != 5 {
		t.Error(got)
	}
	for only, want := range map[string]string{onlyPics: "foto.jpg", onlyDocs: "doc.pdf"} {
		if got := plan(&sortJob{target: dst, way: byKind, levels: kindPresets[0].levels, cat: catNone, series: true, only: only}); len(got) != 1 || !strings.HasSuffix(got[0], want) {
			t.Error(only, got)
		}
	}
	got := plan(&sortJob{target: dst, way: byTags, levels: musicPresets[1].levels})
	want := []string{"Rock/Anna/Unbekanntes Album/rock.mp3", "Rock/Anna/Unbekanntes Album/zahl.mp3", "Sonstiges/Anna/Unbekanntes Album/ohne.mp3", "Sonstiges/Unbekannter Künstler/Unbekanntes Album/lied.mp3"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
}

// Schon Kopiertes: große Dateien mit gleichem Datum nur in Stichproben, sonst ganz.
func TestSortAgain(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	big := make([]byte, stampBig+99)
	at := time.Date(2020, 5, 5, 5, 5, 5, 0, time.Local)
	put := func(dir string, b []byte) {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(dir+"/film.mp4", b, 0o644)
		os.Chtimes(dir+"/film.mp4", at, at)
	}
	put(src, big)
	put(filepath.Join(dst, "Videos", "2020"), big)
	j := &sortJob{src: []source{{path: src}}, target: dst, way: byKind, levels: kindPresets[0].levels, cat: catNone}
	run := func() (int, int) {
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return len(p.files), f.same
	}
	if n, same := run(); n != 0 || same != 1 {
		t.Error("gleich:", n, same)
	}
	big[0] = 1
	put(src, big)
	if n, same := run(); n != 1 || same != 0 {
		t.Error("anders:", n, same)
	}
}
