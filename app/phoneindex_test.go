package app

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func jl(end, dir string, names ...string) []string {
	f := []string{"J", end, b64(dir)}
	if len(names) > 0 {
		f = append(f, b64(strings.Join(names, "\n")))
	}
	return f
}

// Der längste Aufruf muss unter die Windows-Grenze von 32.767 Zeichen passen.
func TestScriptLength(t *testing.T) {
	long := `C:\Users\` + strings.Repeat("Ordner mit Namen\\", 11)
	j := mtpItemJob(long, `mtp:\Samsung A17 5G\Interner Speicher`, long+`Samsung\Interner Speicher`,
		newMediaPlan(nil).vars(func(k string) string { return long + k }), " 'f' ''")
	n := len(utf16.Encode([]rune(j.script))) + strings.Count(j.script, `"`) + strings.Count(j.script, `\`)
	t.Logf("Nur Medien: %d Zeichen", n)
	args, tidy := psShort(append(psArgs(), "$klist='x'\n"+j.script))
	total := 0
	for _, a := range args {
		total += len(utf16.Encode([]rune(a))) + strings.Count(a, `"`) + 3
	}
	if total > 32000 {
		t.Fatalf("Aufruf zu lang: %d", total)
	}
	tidy()
	args, tidy = psShort(append(psArgs(), strings.Repeat("ä", 40000)))
	name := strings.Split(args[len(args)-1], "'")[1]
	if b, err := os.ReadFile(name); err != nil || len(b) != 80000 {
		t.Fatal("Skriptdatei fehlt", err)
	}
	if tidy(); len(args[len(args)-1]) > 500 {
		t.Fatal("nicht gekürzt")
	}
	if _, err := os.Stat(name); err == nil {
		t.Fatal("Skriptdatei liegt noch da")
	}
}

func TestPhoneIndex(t *testing.T) {
	idxOff.Store(false)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	const dev = "Testhandy 1"
	root := mtpPrefix + dev + `\Interner Speicher`
	key := phoneKey(dev)
	defer func() { phoneMu.Lock(); delete(phoneMem, key); phoneMu.Unlock() }()
	var r phoneRec
	for _, f := range [][]string{
		jl("1", "Interner Speicher", "DDCIM", "DWhatsApp", "DLeer", "Fbrief.pdf"),
		jl("0", "Interner Speicher/DCIM", "FIMG_20240103_120000.jpg", "D.thumbnails"),
		jl("1", "Interner Speicher/DCIM", "Ffilm.mp4"),
		jl("1", "Interner Speicher/DCIM/.thumbnails", "Fklein.jpg"),
		jl("1", "Interner Speicher/WhatsApp", "Fbild.jpg"),
		jl("1", "Interner Speicher/Leer"),
	} {
		r.add(f)
	}
	r.last = "Interner Speicher/DCIM"
	r.size(`C:\Ziel\DCIM\film.mp4`, 77)
	if len(r.dirs) != 3 || len(r.pend) != 2 {
		t.Fatalf("bestätigt %d, offen %d", len(r.dirs), len(r.pend))
	}
	if _, _, ok := phoneAge(root); ok {
		t.Fatal("noch nichts eingelesen")
	}
	phoneCommit(dev, &r, true, "Interner Speicher")
	check := func() {
		t.Helper()
		if _, part, ok := phoneAge(root); !ok || part {
			t.Fatal("Stand fehlt")
		}
		l := phoneFiles(root, "img")
		if len(l) != 2 {
			t.Fatalf("Bilder: %v", l)
		}
		for _, e := range l {
			if e.name == "IMG_20240103_120000.jpg" && (e.size != -1 || e.mtime.Format("2006-01-02 15:04") != "2024-01-03 12:00" || e.path != root+`\DCIM\IMG_20240103_120000.jpg`) {
				t.Fatalf("%+v", e)
			}
		}
		if l = phoneFiles(root, "vid"); len(l) != 1 || l[0].size != 77 {
			t.Fatalf("Videos: %v", l)
		}
	}
	check()
	phoneMu.Lock()
	phoneWrite(key)
	delete(phoneMem, key) // Neustart
	phoneMu.Unlock()
	check()

	// Fahrplan fürs Kopieren: Messenger nie, Frisches ja, Altes nein.
	read := func() string {
		f := phoneLists(dev, &phoneRec{})
		if f == "" {
			return ""
		}
		defer os.Remove(f)
		b, _ := os.ReadFile(f)
		return string(b)
	}
	s := read()
	if !strings.Contains(s, "PInterner Speicher/DCIM\r\n") || !strings.Contains(s, "F77\tfilm.mp4") || strings.Contains(s, "PInterner Speicher/WhatsApp") {
		t.Fatal(s)
	}
	phoneMu.Lock()
	phoneGet(key).At["Interner Speicher/DCIM"] = time.Now().Add(-2 * time.Hour).Unix()
	phoneMu.Unlock()
	if s = read(); strings.Contains(s, "PInterner Speicher/DCIM\r\n") {
		t.Fatal("alter Stand darf beim Kopieren nicht gelten")
	}

	// Abbruch: das zuletzt Gelesene (leer, weil das Handy weg ist) zählt nicht.
	var b phoneRec
	b.add(jl("1", "Interner Speicher/DCIM"))
	phoneCommit(dev, &b, false)
	check()
	if l, ok := phoneList(root + `\DCIM`); !ok || len(l) != 3 {
		t.Fatal(l)
	}
	phoneDirty(root + `\DCIM`)
	if _, ok := phoneList(root + `\DCIM`); ok {
		t.Fatal("nach Strg+R muss frisch gelesen werden")
	}
	if m, _ := filepath.Glob(filepath.Join(idxDir(), "handy", "*.gob")); len(m) != 1 {
		t.Fatal(m)
	}
}

func TestDateOfName(t *testing.T) {
	for n, w := range map[string]string{
		"IMG_20240103_120509.jpg": "2024-01-03 12:05:09", "VID-20231231-WA0007.mp4": "2023-12-31 00:00:00",
		"Screenshot_2024-02-05-10-11-12.png": "2024-02-05 10:11:12", "20240607_080910.jpg": "2024-06-07 08:09:10",
		"IMG_20249903_1.jpg": "", "DSC_1234.jpg": "", "2024.jpg": "", "PXL_20240103_120509123.jpg": "2024-01-03 12:05:09",
	} {
		got := ""
		if d := dateOfName(n); !d.IsZero() {
			got = d.Format("2006-01-02 15:04:05")
		}
		if got != w {
			t.Errorf("%s: %q statt %q", n, got, w)
		}
	}
}

// Dateien aus einem Ordner sind ein Auftrag, gleiche Namen überschreiben sich nicht.
func TestPullJobs(t *testing.T) {
	r := `mtp:\H\Interner Speicher\`
	j := mtpPullJobs("H", []source{{path: r + `DCIM\a.jpg`}, {path: r + `Bilder\a.jpg`}, {path: r + `DCIM\b.jpg`}}, "Z")
	if len(j) != 2 || !strings.Contains(j[1].script, "'a (DCIM).jpg'") || !strings.Contains(j[1].script, "'b.jpg'") || strings.Contains(j[0].script, "(Bilder)") {
		t.Fatal(len(j), j)
	}
	if j = mtpPullJobs("H", []source{{path: `mtp:\H\Interner Speicher`}}, "Z"); len(j) != 1 || j[0].full != "Interner Speicher" {
		t.Fatal(j)
	}
}
