package app

import (
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func exifJpg(date string) []byte {
	t := []byte("MM\x00\x2a\x00\x00\x00\x08")
	t = append(t, 0, 1, 0x87, 0x69, 0, 4, 0, 0, 0, 1, 0, 0, 0, 26, 0, 0, 0, 0)
	t = append(t, 0, 1, 0x90, 0x03, 0, 2, 0, 0, 0, 20, 0, 0, 0, 44, 0, 0, 0, 0)
	t = append(t, date+"\x00"...)
	b := append([]byte("\xff\xd8\xff\xe0\x00\x04ab\xff\xe1\x00\x00Exif\x00\x00"), t...)
	binary.BigEndian.PutUint16(b[10:], uint16(len(t)+8))
	return append(b, 0xff, 0xda, 0, 0)
}

func mp4At(t time.Time) []byte {
	box := func(n string, b []byte) []byte {
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(b)+8)), n...), b...)
	}
	sec := uint32(t.Sub(time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)) / time.Second)
	h := append(binary.BigEndian.AppendUint32(make([]byte, 4), sec), make([]byte, 30)...)
	return slices.Concat(box("ftyp", []byte("isom1234")), box("mdat", make([]byte, 99)), box("moov", box("mvhd", h)))
}

func TestSortDate(t *testing.T) {
	d, now := t.TempDir(), time.Now()
	old := time.Date(2015, 3, 9, 9, 0, 0, 0, time.Local)
	for _, c := range []struct {
		name string
		data []byte
		m    time.Time
		want string
	}{
		{"IMG_20210704_120000.jpg", exifJpg("2019:12:24 18:00:00"), old, "2021-07"},
		{"IMG-20220115-WA0007.jpg", nil, old, "2022-01"},
		{"Rechnung 2018-11-02.pdf", nil, old, "2018-11"},
		{"FB_IMG_1609502400000.jpg", nil, old, "2021-01"},
		{"foto.jpg", exifJpg("2019:12:24 18:00:00"), old, "2019-12"},
		{"kaputt.jpg", exifJpg("0000:00:00 00:00:00"), old, "2015-03"},
		{"film.mp4", mp4At(time.Date(2020, 5, 15, 12, 0, 0, 0, time.UTC)), old, "2020-05"},
		{"IMG_20219904_120000.jpg", []byte("\xff\xd8\xff"), old, "2015-03"},
		{"received_202107041234567.jpeg", nil, old, "2015-03"},
		{"neu.mp3", nil, now.Add(time.Minute), "0001-01"}, // Uhrzeit des Kopierens
		{"alt.mp3", nil, time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local), "0001-01"},
	} {
		p := filepath.Join(d, c.name)
		os.WriteFile(p, c.data, 0o644)
		if g := sortDate(p, c.m, now).Format("2006-01"); g != c.want {
			t.Errorf("%s: %s statt %s", c.name, g, c.want)
		}
	}
	for n := range len(exifJpg("2019:12:24 18:00:00")) { // abgeschnitten: kein Absturz
		p := filepath.Join(d, "x.jpg")
		os.WriteFile(p, exifJpg("2019:12:24 18:00:00")[:n], 0o644)
		exifDate(p)
		os.WriteFile(p, mp4At(now)[:min(n, 60)], 0o644)
		mp4Date(p)
	}
}

func TestSorter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	dst := t.TempDir()
	never, quiet := func() bool { return false }, func(string) {}
	tree := func() (l []string) {
		filepath.Walk(dst, func(p string, i os.FileInfo, _ error) error {
			if !i.IsDir() {
				r, _ := filepath.Rel(dst, p)
				l = append(l, filepath.ToSlash(r))
			}
			return nil
		})
		return l
	}
	fill := func(s *sorter, m map[string]string) map[string]int64 {
		w := map[string]int64{}
		for n, x := range m {
			p := filepath.Join(s.stage, filepath.FromSlash(n))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(x), 0o644)
			at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
			os.Chtimes(p, at, at)
			w[p] = int64(len(x))
		}
		return w
	}
	files := map[string]string{
		"IS/DCIM/a/foto.jpg": "eins", "IS/DCIM/b/foto.jpg": "eins", "IS/DCIM/c/foto.jpg": "zwei", "IS/DCIM/d/foto.jpg": "dreizehn",
		"IS/DCIM/e/foto.jpg": "zwei", "IS/DCIM/.nomedia": "", "IS/WhatsApp/Databases/msgstore.db.crypt14": "chat1", "IS/WhatsApp/x/Stickers/s.webp": "s",
		"Bilder/Download/IMG-20220115-WA0007.jpg": "wa", "IS/Musik/lied.mp3": "la", "IS/App/rest.xyz": "r", "Archive/x.r00": "r"}
	s := monthSorter(dst, "A")
	t.Cleanup(s.close)
	s.load()
	if e := s.run(fill(s, files), nil, true, never, quiet); e != nil {
		t.Fatal(e)
	}
	want := []string{"Archive/2023/09 September/x.r00", "Audio/2023/09 September/lied.mp3", "Bilder/2022/01 Januar/IMG-20220115-WA0007.jpg",
		"Bilder/2023/09 September/foto (2).jpg", "Bilder/2023/09 September/foto (3).jpg", "Bilder/2023/09 September/foto.jpg",
		"Chat-Sicherungen/2023/09 September/msgstore.db.crypt14", "Sonstiges/2023/09 September/rest.xyz", "Sticker/2023/09 September/s.webp"}
	if g := tree(); !slices.Equal(g, want) {
		t.Errorf("%s", strings.Join(g, "\n"))
	}
	if s.same != 2 || s.again != 2 || s.dropped != 1 || len(s.left) != 0 || exists(s.stage) {
		t.Errorf("%+v", s)
	}

	// Zweiter Durchgang: Medien sind bekannt, was sich ändern kann nicht.
	s = monthSorter(dst, "A")
	t.Cleanup(s.close)
	s.load()
	r := newMtpRun("", "A")
	s.tell(r)
	aimed := func(p string) bool { _, ok := s.aims[s.rel(p)]; return ok }
	for n, x := range files {
		p := filepath.Join(s.stage, filepath.FromSlash(n))
		k := aimed(p)
		if !s.has(p, int64(len(x))) || s.has(p, 99) || k != !(strings.HasSuffix(n, "14") || strings.HasSuffix(n, "xyz")) {
			t.Error(n, k)
		}
	}
	// Anderes Handy, dieselben Dateien, und eine geänderte Sicherung
	s = monthSorter(dst, "B")
	t.Cleanup(s.close)
	s.load()
	w := fill(s, map[string]string{"IS/x/foto.jpg": "zwei", "IS/WhatsApp/Databases/msgstore.db.crypt14": "chat2"})
	halb := filepath.Join(s.stage, "IS", "halb.jpg") // Sammelordner enthält Unvollständiges
	os.WriteFile(halb, []byte("h"), 0o644)
	if e := s.run(w, nil, false, never, quiet); e != nil || !exists(halb) || s.same != 1 {
		t.Errorf("%v %+v", e, s)
	}
	want = append(want, "Chat-Sicherungen/2023/09 September/msgstore.db (2).crypt14")
	slices.Sort(want)
	got := slices.DeleteFunc(tree(), func(p string) bool { return strings.HasPrefix(p, "~") })
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("%s", strings.Join(got, "\n"))
	}
	// Abgebrochen: bleibt liegen und kommt beim nächsten Mal dran
	s = monthSorter(dst, "B")
	t.Cleanup(s.close)
	s.load()
	if e := s.run(maps.Clone(w), nil, true, func() bool { return true }, quiet); e != errCancelled {
		t.Error(e)
	}
	if e := s.run(nil, []string{halb}, true, never, quiet); e != nil || !exists(halb) { // fehlgeschlagen: nicht einsortieren
		t.Error(e)
	}
	// Vom Benutzer gelöscht: wird wieder geholt
	os.Remove(filepath.Join(dst, "Audio", "2023", "09 September", "lied.mp3"))
	s = monthSorter(dst, "A")
	t.Cleanup(s.close)
	s.load()
	if s.has(filepath.Join(s.stage, "IS", "Musik", "lied.mp3"), 2) {
		t.Error("gelöschte Datei gilt noch als vorhanden")
	}
}
