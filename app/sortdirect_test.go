package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sortHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
}

type fromPhone struct {
	path, data string
	at         time.Time
}

// pullDirect spielt eine Kopie über USB-Debugging nach.
func pullDirect(t *testing.T, s *sorter, files []fromPhone) (pulled int) {
	t.Helper()
	never, quiet := func() bool { return false }, func(string) {}
	if err := s.begin(never, quiet); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		local := filepath.Join(s.stage, filepath.FromSlash(f.path))
		if s.has(local, int64(len(f.data))) {
			continue
		}
		p, there, ok := s.aim(local, filepath.Base(local), int64(len(f.data)), f.at)
		if !ok || there {
			continue
		}
		if exists(p) {
			t.Fatalf("%s würde überschrieben", p)
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(f.data), 0o644)
		os.Chtimes(p, f.at, f.at)
		s.done(p, int64(len(f.data)))
		pulled++
	}
	if exists(s.stage) {
		t.Error("es gibt einen Sammelordner")
	}
	if err := s.settle(never, quiet); err != nil || len(s.left)+len(s.loose) > 0 {
		t.Error(err, s.left, s.loose)
	}
	sweepT(s)
	s.close()
	return pulled
}

func TestSortDirect(t *testing.T) {
	sortHome(t)
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	exif := string(exifJpg("2019:12:24 18:00:00"))
	files := []fromPhone{
		{"IS/DCIM/a/foto.jpg", "eins", at}, {"IS/DCIM/b/foto.jpg", "eins", at}, {"IS/DCIM/c/foto.jpg", "zwei", at},
		{"IS/DCIM/d/IMG_20240503_120000.jpg", "x", at}, {"IS/DCIM/alt.jpg", exif, at}, {"IS/DCIM/.nomedia", "", at},
		{"IS/Musik/lied.mp3", "la", at}, {"IS/WhatsApp/Databases/msgstore.db.crypt14", "chat1", at}, {"IS/x/kaputt.mp3", "?", time.Time{}},
	}
	want := []string{"Audio/2023/09 September/lied.mp3=la", "Audio/Ohne Datum/kaputt.mp3=?", "Bilder/2019/12 Dezember/alt.jpg=" + exif,
		"Bilder/2023/09 September/foto (2).jpg=zwei", "Bilder/2023/09 September/foto.jpg=eins", "Bilder/2024/05 Mai/IMG_20240503_120000.jpg=x",
		"Chat-Sicherungen/2023/09 September/msgstore.db.crypt14=chat1"}
	dst := t.TempDir()
	s := monthSorter(dst, "A")
	if n := pullDirect(t, s, files); n != 8 || s.moved != 7 || s.same != 1 || s.again != 1 || s.dropped != 1 || s.undated != 1 {
		t.Errorf("%d %+v", n, s)
	}
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Errorf("%q", g)
	}
	// Noch einmal: nichts wird ein zweites Mal geholt. Nur die geänderte Sicherung kommt.
	files[7].data = "chat22"
	if n := pullDirect(t, monthSorter(dst, "A"), files); n != 1 {
		t.Error(n)
	}
	want = append(want, "Chat-Sicherungen/2023/09 September/msgstore.db (2).crypt14=chat22")
	slices.Sort(want)
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Errorf("%q", g)
	}
	// Anderes Handy mit denselben Bildern: Es sortiert weiter hinein, nichts doppelt.
	s = monthSorter(dst, "B")
	if pullDirect(t, s, files[:5]); s.moved != 0 || s.same != 3 {
		t.Errorf("%+v", s)
	}
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Errorf("%q", g)
	}
}

func TestSortDirectSame(t *testing.T) {
	at := time.Date(2019, 5, 2, 8, 0, 0, 0, time.Local)
	const d = "Videos/2019/05 Mai/"
	for rule, want := range map[int][]string{
		sameNumber: {d + "film (2).mp4=neu1", d + "film (3).mp4=neu2", d + "film.mp4=alt"},
		sameKeep:   {d + "film.mp4=alt"},
		sameNewer:  {d + "film (2).mp4=neu2", d + "film.mp4=neu1"},
		sameOver:   {d + "film (2).mp4=neu2", d + "film.mp4=neu1"},
	} {
		sortHome(t)
		dst := t.TempDir()
		p := filepath.Join(dst, filepath.FromSlash(d), "film.mp4")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("alt"), 0o644)
		os.Chtimes(p, at.Add(-time.Hour), at.Add(-time.Hour))
		s := monthSorter(dst, "A")
		s.rule = rule
		pullDirect(t, s, []fromPhone{{"1/film.mp4", "neu1", at}, {"2/film.mp4", "neu2", at}})
		if g := sortTree(t, dst); !slices.Equal(g, want) {
			t.Error(sameText[rule], g)
		}
	}
}

// Absturz: Ein halbes Bild unter dem endgültigen Namen wird ersetzt, eine Kopie
// ohne letzte Prüfung beim nächsten Mal zu Ende gebracht.
func TestSortDirectCrash(t *testing.T) {
	sortHome(t)
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	dst := t.TempDir()
	half := filepath.Join(dst, "Bilder", "2023", "09 September", "IMG_20230901_1.jpg")
	os.MkdirAll(filepath.Dir(half), 0o755)
	os.WriteFile(half, []byte("gan\x00\x00\x00\x00\x00\x00\x00"), 0o644)
	exif := string(exifJpg("2019:12:24 18:00:00"))
	files := []fromPhone{{"IS/IMG_20230901_1.jpg", "ganzes hie", at}, {"IS/alt.jpg", exif, at}}
	s := monthSorter(dst, "A")
	s.begin(func() bool { return false }, func(string) {})
	p, _, _ := s.aim(filepath.Join(s.stage, "IS", "alt.jpg"), "alt.jpg", int64(len(exif)), at)
	os.WriteFile(p, []byte(exif), 0o644)
	os.Chtimes(p, at, at)
	s.done(p, int64(len(exif)))
	s.close() // hier endet es
	if n := pullDirect(t, monthSorter(dst, "A"), files); n != 1 {
		t.Error(n)
	}
	if g := sortTree(t, dst); !slices.Equal(g, []string{"Bilder/2019/12 Dezember/alt.jpg=" + exif, "Bilder/2023/09 September/IMG_20230901_1.jpg=ganzes hie"}) {
		t.Errorf("%q", g)
	}
}

func TestTorn(t *testing.T) {
	d := t.TempDir()
	for _, c := range []struct {
		old, from string
		want      bool
	}{{"", "abc", true}, {"ab", "abc", true}, {"ab\x00", "abc", true}, {"\x00\x00", "abc", true}, {"abd", "abc", false}, {"abcd", "abc", false}, {"a\x00c", "abc", false}} {
		os.WriteFile(d+"/a", []byte(c.old), 0o644)
		os.WriteFile(d+"/b", []byte(c.from), 0o644)
		if torn(d+"/a", d+"/b") != c.want {
			t.Errorf("%q %q", c.old, c.from)
		}
	}
}

// Das Skript (MTP) muss dieselben Plätze aussuchen wie aim. Braucht PowerShell.
func TestSortScript(t *testing.T) {
	ps := os.Getenv("MEDUSA_PWSH")
	if ps == "" {
		t.Skip("MEDUSA_PWSH fehlt")
	}
	sortHome(t)
	dst := t.TempDir()
	os.MkdirAll(filepath.Join(dst, "Bilder", "2024", "05 Mai"), 0o755)
	os.WriteFile(filepath.Join(dst, "Bilder", "2024", "05 Mai", "IMG_20240503_120000.jpg"), nil, 0o644)
	names := []string{"IS/a/IMG_20240503_120000.jpg", "IS/b/IMG_20240503_120000.jpg", "IS/b/VID-20231301-WA0001.mp4", "IS/b/VID-20231231-WA0001.mp4", "IS/FB_IMG_1609459200000.jpg",
		"IS/Screenshot_2022-02-30-1609459200000.png", "IS/Screenshot_2022.02.28.png", "IS/2022-02_28.png", "IS/20990101.jpg", "IS/lied.mp3", "IS/.nomedia", "IS/bild.ICO", "IS/thumbs.db", "IS/a.r07", "IS/a.z12", "IS/a.003",
		"IS/Stickers/s.webp", "IS/bild.webp", "IS/k.vcf", "IS/msg.db.crypt15", "IS/notiz", "IS/buch.pdf", "IS/x.py", "IS/größe ä.docx", "IS/x.unbekannt", "IS/Ordner/x.unbekannt", "IS/a.b.TAR", "IS/IMG_20240503120000.HEIC", "IS/x/IMG_20240503_120000123.jpg",
		"IS/DCIM/Camera/a.jpg", "IS/DCIM/Screenshots/b.png", "IS/Download/ChatGPT Image 3.png", "IS/Download/c.mp4", "IS/Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Video/d.mp4", "IS/Music/e.mp3", "IS/MIUI/sound_recorder/f.mp3", "IS/Ringtones/g.ogg", "IS/Bluetooth/h.pdf", "IS/Pictures/Telegram/i.jpg", "IS/20240503_120000.mp4", "IS/ÄRGER/Bildschirmfoto.png", "IS/k.zip"}
	os.WriteFile(filepath.Join(dst, "Bilder", "2024", "IMG_20240503_120000.jpg"), nil, 0o644)
	for i := range 16 {
		s := newSorter(dst, "A")
		s.rule, s.deep, s.cat = []int{sameNumber, sameKeep}[i%2], i/2%4-1, i > 7
		in, _ := json.Marshal(names)
		script := mtpCopyTreeFunc() + s.vars() + "$names=ConvertFrom-Json ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString(in) + "')))\n" +
			"foreach($n in $names){ $q=Spot ($sroot+'/'+$n) ([IO.Path]::GetFileName($n)) }\nforeach($x in $su.ToArray()){ Write-Output $x }\n"
		f := filepath.Join(t.TempDir(), "x.ps1")
		os.WriteFile(f, append([]byte("\xef\xbb\xbf"), script...), 0o644)
		c := exec.Command(ps, "-NoProfile", "-NonInteractive", "-File", f)
		c.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
		out, err := c.CombinedOutput()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || len(lines) != len(names) {
			t.Fatalf("%v %s", err, out)
		}
		told := monthSorter(dst, "A")
		for i, n := range names {
			told.told(strings.Fields(lines[i]))
			want, _, ok := s.aim(filepath.Join(s.stage, filepath.FromSlash(n)), filepath.Base(n), 7, time.Time{})
			id := filepath.FromSlash(n)
			got := told.aims[id]
			if fmt.Sprint(ok) != fmt.Sprint(got != "") || ok && filepath.Join(dst, got) != want || told.first[id] != s.first[id] && s.first[id] != "" {
				t.Errorf("%s: Skript %q (%q), Medusa %q (%q)", n, got, told.first[id], want, s.first[id])
			}
		}
	}
}

// Zweites Handy ins selbe Ziel, abgebrochen, von vorn begonnen: Nichts wird ein
// zweites Mal geholt, nichts liegt doppelt da, auch nicht bei gleichen Namen.
func TestSortDirectAgain(t *testing.T) {
	sortHome(t)
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	dst := t.TempDir()
	pullDirect(t, monthSorter(dst, "A"), []fromPhone{{"IS/foto.jpg", "vom ersten", at}, {"IS/gleich.jpg", "gleich", at}})
	files := []fromPhone{{"IS/foto.jpg", "vom zweiten", at}, {"IS/gleich.jpg", "gleich", at}, {"IS/x/foto.jpg", "VOM ZWEITEN", at}, {"IS/neu.jpg", "neu", at}}
	s := monthSorter(dst, "B")
	s.begin(func() bool { return false }, func(string) {})
	for _, f := range files[:3] {
		size := int64(len(f.data))
		p, there, ok := s.aim(filepath.Join(s.stage, filepath.FromSlash(f.path)), filepath.Base(f.path), size, at)
		if ok && !there {
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(f.data), 0o644)
			os.Chtimes(p, at, at)
			s.done(p, size)
		}
	}
	s.close() // hier abgebrochen
	d := "Bilder/2023/09 September/"
	want := []string{d + "foto (2).jpg=vom zweiten", d + "foto (3).jpg=VOM ZWEITEN", d + "foto.jpg=vom ersten", d + "gleich.jpg=gleich", d + "neu.jpg=neu"}
	for i, n := range []int{1, 0} {
		if g := pullDirect(t, monthSorter(dst, "B"), files); g != n {
			t.Error(i, "geholt:", g)
		}
		if g := sortTree(t, dst); !slices.Equal(g, want) {
			t.Errorf("%d %q", i, g)
		}
	}
	// Dasselbe Handy auf dem anderen Weg (MTP statt USB-Debugging) hat eine eigene Liste.
	pullDirect(t, monthSorter(dst, "B über MTP"), files)
	if g := sortTree(t, dst); !slices.Equal(g, want) {
		t.Errorf("%q", g)
	}
}
