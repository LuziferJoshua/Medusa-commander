package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sortTree(t *testing.T, root string) (out []string) {
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			r, _ := filepath.Rel(root, p)
			b, _ := os.ReadFile(p)
			out = append(out, filepath.ToSlash(r)+"="+string(b))
		}
		return nil
	})
	return out
}

func sortPut(t *testing.T, p, data string) {
	os.MkdirAll(filepath.Dir(p), 0o777)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	m := time.Date(2019, 5, 3, 10, 0, 0, 0, time.Local)
	os.Chtimes(p, m, m)
}

func TestSortJob(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	fill := func(d string) {
		sortPut(t, d+"/A/IMG_20210704_120000.jpg", "eins")
		sortPut(t, d+"/B/IMG_20210704_120000.jpg", "zwei") // gleicher Name, gleiche Größe, anderer Inhalt
		sortPut(t, d+"/C/IMG_20210704_120000.jpg", "eins") // doppelt
		sortPut(t, d+"/C/tief/film.mp4", "film")
		sortPut(t, d+"/Program Files/x/bild.png", "bleibt")
		sortPut(t, d+"/A/prog.dll", "dll")
		sortPut(t, d+"/A/Thumbs.db", "t")
	}
	job := func(src, dst string) *sortJob {
		return &sortJob{src: []source{{path: src}}, target: dst, levels: kindPresets[1].levels, cat: catNone}
	}
	run := func(j *sortJob) sortFound {
		p, f, err := j.plan(no, quiet)
		if err != nil {
			t.Fatal(err)
		}
		done, left, err := moveSorted(p, j.src, no, quiet)
		if done != len(p.files) || len(left) > 0 || err != nil {
			t.Fatal(done, left, err)
		}
		return f
	}
	want := []string{
		"Bilder/2021/07 Juli/IMG_20210704_120000 (2).jpg=zwei", "Bilder/2021/07 Juli/IMG_20210704_120000.jpg=eins", "Videos/2019/05 Mai/film.mp4=film"}
	rest := []string{"A/Thumbs.db=t", "A/prog.dll=dll", "C/IMG_20210704_120000.jpg=eins", "Program Files/x/bild.png=bleibt"}

	src, dst := t.TempDir(), t.TempDir()
	fill(src)
	f := run(job(src, dst))
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Error(g)
	}
	if g := sortTree(t, src); !slices.Equal(g, rest) {
		t.Error("Rest", g)
	}
	if f.same != 1 || f.numbered != 1 || f.other != 0 || f.system != 2 {
		t.Errorf("%+v", f)
	}
	if exists(src+"/B") || exists(src+"/C/tief") || !exists(src+"/A") {
		t.Error("leere Ordner")
	}

	// Am Ziel liegt schon eine andere Datei gleichen Namens: Sie bleibt, wie sie ist.
	src, dst = t.TempDir(), t.TempDir()
	sortPut(t, src+"/film.mp4", "neu und länger")
	sortPut(t, dst+"/Videos/2019/05 Mai/film.mp4", "alt")
	run(job(src, dst))
	if g := sortTree(t, dst); !slices.Equal(g, []string{"Videos/2019/05 Mai/film (2).mp4=neu und länger", "Videos/2019/05 Mai/film.mp4=alt"}) {
		t.Error(g)
	}

	// An Ort und Stelle, zweimal: Beim zweiten Mal ist nichts mehr zu tun.
	src = t.TempDir()
	fill(src)
	run(job(src, src))
	once := sortTree(t, src)
	p, f, _ := job(src, src).plan(no, quiet)
	if len(p.files) != 0 || f.placed != 3 {
		t.Errorf("%+v %+v", p.files, f)
	}
	if len(once) != len(want)+len(rest) {
		t.Error(once)
	}

	// Ziel innerhalb der Quelle: Was dort liegt, wird nicht noch einmal gelesen.
	src = t.TempDir()
	fill(src)
	run(job(src, src+"/Sortiert"))
	if p, f, _ = job(src, src+"/Sortiert").plan(no, quiet); len(p.files) != 0 || f.same != 1 {
		t.Errorf("%+v %+v", p.files, f)
	}

	// Ohne Datum, mit unbekannten Dateien.
	src, dst = t.TempDir(), t.TempDir()
	sortPut(t, src+"/x.sav", "x")
	old := time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local)
	os.Chtimes(src+"/x.sav", old, old)
	j := job(src, dst)
	j.other = true
	if f = run(j); f.undated != 1 || !exists(dst+"/Sonstiges/Ohne Datum/x.sav") {
		t.Errorf("%+v %v", f, sortTree(t, dst))
	}

	// Einzelne Dateien statt Ordner.
	src, dst = t.TempDir(), t.TempDir()
	fill(src)
	j = job(src+"/C/tief/film.mp4", dst)
	j.src = append(j.src, source{path: src + "/A"}, source{path: src + "/A/IMG_20210704_120000.jpg"})
	run(j)
	if g := sortTree(t, dst); len(g) != 2 {
		t.Error(g)
	}
}

func TestSortSame(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	old := "/Videos/2019/05 Mai/film.mp4"
	for _, c := range []struct {
		rule  int
		newer bool
		want  []string
		left  int
	}{
		{sameNumber, true, []string{"Videos/2019/05 Mai/film (2).mp4=neu1", "Videos/2019/05 Mai/film (3).mp4=neu2", "Videos/2019/05 Mai/film.mp4=alt"}, 0},
		{sameKeep, true, []string{"Videos/2019/05 Mai/film.mp4=alt"}, 2},
		{sameNewer, false, []string{"Videos/2019/05 Mai/film.mp4=alt"}, 2},
		{sameNewer, true, []string{"Videos/2019/05 Mai/film (2).mp4=neu2", "Videos/2019/05 Mai/film.mp4=neu1"}, 0},
		{sameOver, false, []string{"Videos/2019/05 Mai/film (2).mp4=neu2", "Videos/2019/05 Mai/film.mp4=neu1"}, 0}, // zwei neue: keine geht verloren
	} {
		src, dst := t.TempDir(), t.TempDir()
		sortPut(t, src+"/1/film.mp4", "neu1")
		sortPut(t, src+"/2/film.mp4", "neu2")
		sortPut(t, dst+old, "alt")
		if m := time.Date(2019, 5, 1, 0, 0, 0, 0, time.Local); c.newer {
			os.Chtimes(dst+old, m, m)
		} else {
			os.Chtimes(dst+old, m.AddDate(1, 0, 0), m.AddDate(1, 0, 0))
		}
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: kindPresets[1].levels, cat: catNone, same: c.rule}
		p, _, err := j.plan(no, quiet)
		if err != nil {
			t.Fatal(err)
		}
		if _, left, err := moveSorted(p, j.src, no, quiet); err != nil || len(left) > 0 {
			t.Error(left, err)
		}
		if g := sortTree(t, dst); !slices.Equal(g, c.want) || len(sortTree(t, src)) != c.left {
			t.Error(sameText[c.rule], c.newer, g, sortTree(t, src))
		}
	}
	// An Ort und Stelle: Die Datei am Zielplatz ist selbst eine Quelle, sie bleibt immer.
	src := t.TempDir()
	sortPut(t, src+"/a/film.mp4", "eins")
	sortPut(t, src+old, "zwei")
	j := &sortJob{src: []source{{path: src}}, target: src, levels: kindPresets[1].levels, cat: catNone, same: sameOver}
	p, _, _ := j.plan(no, quiet)
	moveSorted(p, j.src, no, quiet)
	if g := sortTree(t, src); len(g) != 2 {
		t.Error(g)
	}
}

// Dasselbe beim Einsortieren vom Handy.
func TestSorterSame(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := "/Videos/2019/05 Mai/film.mp4"
	for _, c := range []struct {
		rule int
		want []string
	}{
		{sameNumber, []string{"Videos/2019/05 Mai/film (2).mp4=neu1", "Videos/2019/05 Mai/film (3).mp4=neu2", "Videos/2019/05 Mai/film.mp4=alt"}},
		{sameKeep, []string{"Videos/2019/05 Mai/film.mp4=alt"}},
		{sameNewer, []string{"Videos/2019/05 Mai/film.mp4=alt"}}, // gleich alt
		{sameOver, []string{"Videos/2019/05 Mai/film (2).mp4=neu2", "Videos/2019/05 Mai/film.mp4=neu1"}},
	} {
		dst := t.TempDir()
		sortPut(t, dst+old, "alt")
		round := func() *sorter {
			s := monthSorter(dst, "Testhandy")
			s.list = filepath.Join(t.TempDir(), "liste.txt")
			defer s.close()
			s.rule = c.rule
			s.load()
			sortPut(t, s.stage+"/1/film.mp4", "neu1")
			sortPut(t, s.stage+"/2/film.mp4", "neu2")
			if err := s.run(nil, nil, true, func() bool { return false }, func(string) {}); err != nil || len(s.left) > 0 {
				t.Error(err, s.left)
			}
			if exists(s.stage) {
				t.Error("Sammelordner blieb")
			}
			return s
		}
		s := round()
		if g := sortTree(t, dst); !slices.Equal(g, c.want) {
			t.Error(sameText[c.rule], g)
		}
		// Die Liste: Was behalten wurde, wird mit derselben Regel nicht noch einmal geholt.
		again := monthSorter(dst, "Testhandy")
		again.list, again.rule = s.list, c.rule
		again.load()
		again.close()
		if len(again.old) != 2 {
			t.Error(sameText[c.rule], again.old)
		}
		if c.rule == sameKeep {
			again = monthSorter(dst, "Testhandy")
			again.list, again.rule = s.list, sameOver
			again.load()
			again.close()
			if len(again.old) != 0 {
				t.Error("andere Regel", again.old)
			}
		}
	}
}

// Mehrere Quellen nacheinander in denselben Ordner: Alles addiert sich, auch wenn
// der erste Auftrag noch wartet.
func TestSortAdd(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	id3 := func(genre, artist string) string {
		tag := func(id, v string) string { return id + "\x00\x00\x00" + string(rune(len(v)+1)) + "\x00\x00\x00" + v }
		b := tag("TCON", genre) + tag("TPE1", artist)
		return "ID3\x03\x00\x00\x00\x00\x00" + string(rune(len(b))) + b + "ton"
	}
	dst := t.TempDir()
	a := &app{}
	var plans []*plan
	var srcs [][]source
	for _, x := range []string{"eins", "zwei", "eins"} {
		src := t.TempDir()
		sortPut(t, src+"/film.mp4", x)
		sortPut(t, src+"/lied.mp3", id3("Rock", x))
		sortPut(t, src+"/ohne.mp3", x)
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: kindPresets[1].levels, cat: catNone, music: []string{"genre", "kuenstler"}, same: sameOver, taken: a.sortPending()}
		p, _, err := j.plan(no, quiet)
		if err != nil {
			t.Fatal(err)
		}
		a.jobs = append(a.jobs, &task{plan: p, sorted: j.taken})
		plans, srcs = append(plans, p), append(srcs, j.src)
	}
	for i, p := range plans {
		if _, left, err := moveSorted(p, srcs[i], no, quiet); err != nil || len(left) > 0 {
			t.Error(left, err)
		}
	}
	var got []string
	for _, f := range sortTree(t, dst) {
		n, _, _ := strings.Cut(f, "=")
		got = append(got, n)
	}
	want := []string{"Audio/2019/05 Mai/ohne (2).mp3", "Audio/2019/05 Mai/ohne.mp3", "Audio/Rock/eins/lied.mp3", "Audio/Rock/zwei/lied.mp3",
		"Videos/2019/05 Mai/film (2).mp4", "Videos/2019/05 Mai/film.mp4"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
}

// Zweite Quelle in dieselben Jahresordner, kopiert über die Warteschlange: Die
// Ordner bleiben, die Dateien kommen dazu.
func TestSortTwiceCopy(t *testing.T) {
	dst := t.TempDir()
	for _, x := range []string{"eins", "zwei"} {
		src := t.TempDir()
		sortPut(t, src+"/film.mp4", x)
		sortPut(t, src+"/"+x+".mp4", x+x)
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: kindPresets[1].levels, cat: catNone}
		p, _, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		c := newJob(p, options{Workers: 1, AutoMax: 1, BlockMB: 1})
		go c.run()
		<-c.finished
		if n := c.filesOK.Load(); n != 2 {
			t.Error(x, n)
		}
	}
	want := []string{"Videos/2019/05 Mai/eins.mp4=einseins", "Videos/2019/05 Mai/film (2).mp4=zwei", "Videos/2019/05 Mai/film.mp4=eins", "Videos/2019/05 Mai/zwei.mp4=zweizwei"}
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Error(g)
	}
}

func TestSortProgress(t *testing.T) {
	s := sortProgress{all: 98_000, dir: "D:\\Bilder"}
	if g := s.text(); g != "Ordner werden gelesen, 98.000 Dateien gefunden\nD:\\Bilder" {
		t.Error(g)
	}
	s.n, s.start, s.cmp = 24_500, time.Now().Add(-10*time.Minute), "film.mp4"
	if g := s.text(); g != "24.500 von 98.000 Dateien (25 %), noch etwa 30 Minuten\nD:\\Bilder\nGibt es schon, vergleiche den Inhalt: film.mp4" {
		t.Error(g)
	}
}
