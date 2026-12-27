package app

import (
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCatOf(t *testing.T) {
	for rel, want := range map[string]string{
		"IS/DCIM/Camera/IMG_20240503_120000.jpg":                                       "Kamera-Bilder",
		"IS/DCIM/Screenshots/Screenshot_2024-05-03.png":                                "Screenshots",
		"IS/Pictures/Screenshots/x.jpg":                                                "Screenshots",
		"IS/DCIM/ScreenRecorder/rec.mp4":                                               "Bildschirm-Videos",
		"IS/Download/ChatGPT Image 3. Mai 2025.png":                                    "KI-Bilder",
		"IS/Download/DALL·E 2024-01-01.png":                                            "KI-Bilder",
		"IS/Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Video/VID-1.mp4":        "WhatsApp-Videos",
		"IS/Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Voice Notes/1/PTT.opus": "WhatsApp-Audio",
		"IS/Bilder/IMG-20220115-WA0007.jpg":                                            "WhatsApp-Bilder",
		"IS/Download/film.mp4":                                                         "Download-Videos",
		"IS/Download/20240503_120000.mp4":                                              "Download-Videos",
		"IS/Movies/20240503_120000.mp4":                                                "Kamera-Videos",
		"IS/Movies/film.mp4":                                                           "Sonstige Videos",
		"IS/Music/lied.mp3":                                                            "Musik",
		"IS/MIUI/sound_recorder/a.mp3":                                                 "Sprachaufnahmen",
		"IS/Notifications/a.ogg":                                                       "Klingeltöne",
		"IS/x/a.mp3":                                                                   "Sonstige Audio",
		"IS/Documents/a.docx":                                                          "Sonstige Dokumente",
		"IS/Download/a.pdf":                                                            "Download-PDFs",
		"IS/DCIM/a.zip":                                                                "Sonstige Archive",
		"IS/DCIM/Facebook/FB_IMG_1.jpg":                                                "Facebook-Bilder",
		"IS/Sorau/a.jpg":                                                               "Sonstige Bilder",
		"IS/x/kontakt.vcf":                                                             "",
		"IS/x/a.apk":                                                                   "",
		"IS/x/a.py":                                                                    "",
	} {
		k := sortKind(rel)
		if g := catOf(rel, k); g != want || want != "" && !catKnown(k, g) {
			t.Errorf("%s: %q statt %q", rel, g, want)
		}
	}
	for _, y := range []string{"2024", sortNoDate, "Kamera-Videos", "Interner Speicher"} {
		if catKnown("Bilder", y) {
			t.Error(y)
		}
	}
}

func TestSortCat(t *testing.T) {
	sortHome(t)
	dst := t.TempDir()
	never, quiet := func() bool { return false }, func(string) {}
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	pic := func(w, h int, isPng bool) string {
		p := filepath.Join(t.TempDir(), "x")
		f, _ := os.Create(p)
		if isPng {
			png.Encode(f, image.NewGray(image.Rect(0, 0, w, h)))
		} else {
			jpeg.Encode(f, image.NewGray(image.Rect(0, 0, w, h)), nil)
		}
		f.Close()
		b, _ := os.ReadFile(p)
		return string(b)
	}
	files := map[string]string{
		"IS/DCIM/Camera/a.jpg": "a", "IS/Pictures/alt/shot.png": pic(720, 1600, true), "IS/Pictures/alt/hd.jpg": pic(720, 1280, false),
		"IS/Pictures/alt/lang.jpg": pic(720, 1600, false), "IS/Pictures/alt/quer.png": pic(1600, 720, true), "IS/Download/dl.png": pic(720, 1600, true),
		"IS/Download/b.mp4": "b", "IS/Music/c.mp3": "c", "IS/x/d.vcf": "d",
	}
	run := func(cat bool, deep int, flat bool) (s *sorter, had int) {
		s = newSorter(dst, "A")
		t.Cleanup(s.close)
		s.cat, s.deep, s.flat = cat, deep, flat
		if e := s.begin(never, quiet); e != nil {
			t.Fatal(e)
		}
		for id, body := range files {
			p := filepath.Join(s.stage, filepath.FromSlash(id))
			if s.has(p, int64(len(body))) {
				had++
				continue
			}
			to, there, _ := s.aim(p, filepath.Base(id), int64(len(body)), at)
			if there {
				had++
				continue
			}
			os.MkdirAll(filepath.Dir(to), 0o755)
			os.WriteFile(to, []byte(body), 0o644)
			os.Chtimes(to, at, at)
			s.done(to, int64(len(body)))
		}
		if e := s.settle(never, quiet); e != nil {
			t.Fatal(e)
		}
		sweepT(s)
		s.close()
		return s, had
	}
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
	want := []string{"Audio/Musik/2023/c.mp3", "Bilder/Download-Bilder/2023/dl.png", "Bilder/Kamera-Bilder/2023/a.jpg", "Bilder/Screenshots/2023/lang.jpg",
		"Bilder/Screenshots/2023/shot.png", "Bilder/Sonstige Bilder/2023/hd.jpg", "Bilder/Sonstige Bilder/2023/quer.png", "Kontakte/2023/d.vcf", "Videos/Download-Videos/2023/b.mp4"}
	if run(true, 0, false); !slices.Equal(tree(), want) {
		t.Fatal(tree())
	}
	if s, had := run(true, 0, false); had != len(files) || s.elsewhere() != 0 || !slices.Equal(tree(), want) {
		t.Fatal(had, s.elsewhere(), tree())
	}
	// Von früher ohne Kategorie, dann umziehen, und zurück.
	dst = t.TempDir()
	run(false, 1, false)
	if g := tree(); g[1] != "Bilder/2023/09 September/a.jpg" {
		t.Fatal(g)
	}
	s := newSorter(dst, "A")
	if s.cat = true; s.elsewhere() != len(files) {
		t.Error(s.elsewhere())
	}
	if _, had := run(true, 0, true); had != len(files) || len(tree()) != len(files) || !slices.Contains(tree(), "Bilder/Kamera-Bilder/2023/a.jpg") || !slices.Contains(tree(), "Bilder/Screenshots/2023/shot.png") {
		t.Error(had, tree())
	}
	if _, had := run(false, 0, true); had != len(files) || !slices.Contains(tree(), "Bilder/2023/shot.png") || exists(filepath.Join(dst, "Bilder", "Kamera-Bilder")) {
		t.Error(had, tree())
	}
	if hasCamera(filepath.Join(dst, "Bilder/2023/lang.jpg")) {
		t.Error("Kamera")
	}
}
