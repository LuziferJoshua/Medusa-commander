package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func putPNG(t *testing.T, p string, w, h int) {
	os.MkdirAll(filepath.Dir(p), 0o777)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, image.NewGray(image.Rect(0, 0, w, h)))
	f.Close()
	m := time.Date(2019, 5, 3, 10, 0, 0, 0, time.Local)
	os.Chtimes(p, m, m)
}

func treeNames(t *testing.T, root string) (l []string) {
	for _, s := range sortTree(t, root) {
		n, _, _ := strings.Cut(s, "=")
		l = append(l, n)
	}
	return l
}

func fillMess(t *testing.T, d string) {
	sortPut(t, d+"/Spiel/spiel.exe", "x")
	sortPut(t, d+"/Spiel/engine.dll", "x")
	sortPut(t, d+"/Spiel/bilder/textur.jpg", "x")
	sortPut(t, d+"/Projekt/go.mod", "x")
	sortPut(t, d+"/Projekt/logo.jpg", "x")
	sortPut(t, d+"/Film/VIDEO_TS/VTS_01_1.VOB", "x")
	sortPut(t, d+"/AVCHD/BDMV/STREAM/00001.MTS", "kamera")
	sortPut(t, d+"/Downloads/a.exe", "x")
	sortPut(t, d+"/Downloads/a.dll", "x")
	sortPut(t, d+"/Downloads/foto.jpg", "foto")
	sortPut(t, d+"/Downloads/Setup-Drucker.exe", "setup")
	sortPut(t, d+"/WhatsApp Images/IMG-20210704-WA0001.jpg", "wa")
	sortPut(t, d+"/x/ubuntu.iso", "iso")
	sortPut(t, d+"/x/halter.stl", "stl")
	sortPut(t, d+"/x/Verknüpfung.lnk", "l")
	putPNG(t, d+"/x/knopf.png", 16, 16)
	putPNG(t, d+"/x/wand.png", 800, 600)
}

func TestSortMess(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	want := []string{
		"3D-Druck & CAD/2019/halter.stl",
		"Bilder/Download-Bilder/2019/foto.jpg",
		"Bilder/Kleine Bilder/2019/knopf.png",
		"Bilder/Sonstige Bilder/2019/wand.png",
		"Bilder/WhatsApp-Bilder/2021/IMG-20210704-WA0001.jpg",
		"Disk-Images/2019/ubuntu.iso",
		"Installationsdateien/2019/Setup-Drucker.exe",
		"Videos/Sonstige Videos/2019/00001.MTS",
	}
	job := func(src, dst string) *sortJob {
		return &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art", "jahr"}, small: true}
	}
	src, dst := t.TempDir(), t.TempDir()
	fillMess(t, src)
	j := job(src, dst)
	p, f, err := j.plan(no, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if f.kept != 3 || f.small != 1 || f.other != 1 || f.system != 2 {
		t.Errorf("%+v", f)
	}
	moveSorted(p, j.src, no, quiet)
	if g := treeNames(t, dst); !slices.Equal(g, want) {
		t.Error(strings.Join(g, "\n"))
	}
	for _, x := range []string{"/Spiel/bilder/textur.jpg", "/Projekt/logo.jpg", "/Film/VIDEO_TS/VTS_01_1.VOB", "/Downloads/a.exe", "/x/Verknüpfung.lnk"} {
		if !exists(src + x) {
			t.Error("fehlt:", x)
		}
	}

	// An Ort und Stelle: Beim zweiten Mal bleibt alles, wo es ist.
	src = t.TempDir()
	fillMess(t, src)
	j = job(src, src)
	p, _, _ = j.plan(no, quiet)
	moveSorted(p, j.src, no, quiet)
	if p, f, _ = job(src, src).plan(no, quiet); len(p.files) != 0 || f.placed != len(want) {
		t.Errorf("%+v %+v", p.files, f)
	}

	// Früher ohne Kategorien einsortiert: Was schon da ist, kommt nicht doppelt.
	src, dst = t.TempDir(), t.TempDir()
	fillMess(t, src)
	j = job(src, dst)
	j.cat, j.small = catNone, false
	p, _, _ = j.plan(no, quiet)
	for _, x := range p.files {
		b, _ := os.ReadFile(x.src)
		sortPut(t, x.dst, string(b))
	}
	if p, f, _ = job(src, dst).plan(no, quiet); len(p.files) != 0 || f.same != len(want) {
		t.Errorf("%+v %+v", p.files, f)
	}

	// WhatsApp & Co. ganz extra, auch beim zweiten Mal an Ort und Stelle.
	src = t.TempDir()
	fillMess(t, src)
	sortPut(t, src+"/WhatsApp/Media/WhatsApp Voice Notes/PTT-20210705-WA0002.opus", "v")
	sortPut(t, src+"/WhatsApp/Databases/msgstore.db.crypt14", "c")
	sortPut(t, src+"/Telegram/Telegram Video/film.mp4", "tg")
	j = job(src, src)
	j.cat = catOwn
	p, _, _ = j.plan(no, quiet)
	moveSorted(p, j.src, no, quiet)
	for _, x := range []string{"/WhatsApp/Bilder/2021/IMG-20210704-WA0001.jpg", "/WhatsApp/Audio/Sprachnachrichten/2021/PTT-20210705-WA0002.opus",
		"/WhatsApp/Chat-Sicherungen/2019/msgstore.db.crypt14", "/Telegram/Videos/2019/film.mp4", "/Bilder/Download-Bilder/2019/foto.jpg"} {
		if !exists(src + x) {
			t.Error("fehlt:", x, treeNames(t, src))
		}
	}
	j = job(src, src)
	j.cat = catOwn
	if p, f, _ = j.plan(no, quiet); len(p.files) != 0 {
		t.Errorf("%+v %+v", p.files, f)
	}

	// Muster ohne {art}: Kleines trotzdem extra.
	j = job(src, t.TempDir())
	j.levels, j.whole = []string{"jahr"}, true
	p, f, _ = j.plan(no, quiet)
	if f.kept != 0 || !slices.ContainsFunc(p.files, func(x fileItem) bool { return x.dst == filepath.Join(j.target, "2019", "Kleine Bilder", "knopf.png") }) {
		t.Errorf("%+v", f)
	}
}

func TestFindDupes(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	d := t.TempDir()
	big := strings.Repeat("0123456789abcdef", 1<<16) + "ende" // 1 MB
	late := big[:900000] + "X" + big[900001:]                 // gleich lang, der Unterschied liegt zwischen den Stücken
	for n, s := range map[string]string{"a/1.jpg": "eins", "b/2.jpg": "eins", "c/3.jpg": "zwei", "a/g1.bin": big, "b/g2.bin": big, "c/g3.bin": late, "a/leer": "", "b/leer": "",
		"Program Files/x/p.jpg": "eins", "Spiel/a.exe": "eins", "Spiel/a.dll": "eins", "x/desktop.ini": "eins", ".git2/k.jpg": "eins"} {
		sortPut(t, d+"/"+n, s)
	}
	os.Link(d+"/a/1.jpg", d+"/a/1b.jpg")
	get := func(o dupeOpt, roots ...string) (l []string, n dupeNote) {
		sets, n, err := findDupes(roots, o, no, quiet)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range sets {
			s := ""
			for _, f := range g {
				r, _ := filepath.Rel(d, f.path)
				s += filepath.ToSlash(r) + " "
			}
			l = append(l, s)
		}
		return l, n
	}
	g, n := get(dupeOpt{}, d)
	if !slices.Equal(g, []string{"a/g1.bin b/g2.bin ", "a/1.jpg b/2.jpg "}) || n.kept != 1 || n.links != 1 || n.bad != 0 {
		t.Errorf("%q %+v", g, n)
	}
	if g, _ = get(dupeOpt{all: true, exts: map[string]bool{"exe": true, "jpg": true}}, d); !slices.Equal(g, []string{"Spiel/a.exe a/1.jpg b/2.jpg "}) {
		t.Errorf("%q", g)
	}
	// Eine Spalte liegt in der anderen: keine Datei mit sich selbst vergleichen.
	if g, _ = get(dupeOpt{}, d, d+"/b"); !slices.Equal(g, []string{"a/g1.bin b/g2.bin ", "a/1.jpg b/2.jpg "}) {
		t.Errorf("%q", g)
	}

	// Stichproben: große Videos ja, andere Dateien werden trotzdem ganz verglichen.
	e := t.TempDir()
	huge := strings.Repeat("0123456789abcdef", dupeQuick/16) + "ende"
	at := dupePart + 1000 // zwischen den ersten beiden Stellen
	diff := huge[:at] + "X" + huge[at+1:]
	for n, s := range map[string]string{"a.mp4": huge, "b.mp4": huge, "c.vhd": huge, "d.vhd": diff} {
		sortPut(t, e+"/"+n, s)
	}
	if sets, _, _ := findDupes([]string{e}, dupeOpt{quick: true}, no, quiet); len(sets) != 1 || slices.ContainsFunc(sets[0], func(f dupFile) bool { return strings.HasSuffix(f.path, "d.vhd") }) {
		t.Errorf("%+v", sets)
	}
	if !strings.Contains((dupeGroups{{{path: "x", size: 5}, {path: "y", size: 5}}}).report(), "2-mal") {
		t.Error("Bericht")
	}

	// Abbrechen geht jederzeit.
	if _, _, err := findDupes([]string{d}, dupeOpt{}, func() bool { return true }, quiet); err != errCancelled {
		t.Error(err)
	}
}

func TestRecycleDupes(t *testing.T) {
	deleteWait = 0
	defer func() { deleteWait = 3 * time.Second }()
	no, quiet := func() bool { return false }, func(string) {}
	d := t.TempDir()
	mk := func(n, s string) dupFile {
		sortPut(t, d+"/"+n, s)
		st, _ := os.Stat(d + "/" + n)
		return dupFile{path: d + "/" + n, size: st.Size(), mtime: st.ModTime()}
	}
	keep := mk("bleibt", "x")
	var del []dupeDel
	for i := range 250 {
		del = append(del, dupeDel{mk("k"+string(rune('a'+i/26))+string(rune('a'+i%26)), "x"), keep})
	}
	gone := mk("ohne-original", "x")
	del = append(del, dupeDel{gone, dupFile{path: d + "/fehlt", size: 1}}) // die Kopie, die bleiben sollte, ist weg
	os.WriteFile(del[3].f.path, []byte("geändert"), 0o644)
	calls := 0
	bin := func(l []string) error { // ein Pfad hält immer die ganze Portion auf
		calls++
		if len(l) > 100 {
			t.Error("Portion zu groß")
		}
		if slices.Contains(l, del[7].f.path) {
			return os.ErrPermission
		}
		for _, p := range l {
			os.Remove(p)
		}
		return nil
	}
	g, changed, err := recycleDupes(del, bin, no, quiet)
	if len(g) != 248 || changed != 2 || err == nil {
		t.Error(len(g), changed, err)
	}
	for _, p := range []string{keep.path, gone.path, del[3].f.path, del[7].f.path} {
		if !exists(p) {
			t.Error("weg:", p)
		}
	}
}

// Linux: Bibliotheken und Module bleiben liegen, Pakete zum Installieren kommen mit.
func TestLinuxFiles(t *testing.T) {
	for n, junk := range map[string]bool{"libc.so.6": true, "libfoo.so": true, "libz.so.1.2.11": true, "nvidia.ko": true, "x.pyc": true,
		"brief.so.pdf": false, "foto.jpg": false, "so.txt": false, "discord.deb": false} {
		if sysJunk(n) != junk {
			t.Error(n, !junk)
		}
	}
	for _, n := range []string{"discord.deb", "a.rpm", "Krita.AppImage", "spiel.flatpak", "treiber.run", "app.apk"} {
		if k := sortKindPC(n); !strings.HasPrefix(k, "Installation") && k != sortApps {
			t.Error(n, k)
		}
	}
	if !mediaSkipDir("/x", "/x/src", "linux-headers-4.15.0-54", false) {
		t.Error("Kernel-Quelltexte")
	}
}

// Die Auswahlliste vor dem Sortieren kennt jede Art, und was abgewählt ist, bleibt liegen.
func TestSortPick(t *testing.T) {
	src := t.TempDir()
	for _, n := range []string{"a.jpg", "wuerfel.stl", "druck.gcode", "kopf.h", "arial.ttf", "brief.pdf", "text.docx", "setup.deb", "raetsel.xyz"} {
		os.WriteFile(filepath.Join(src, n), []byte(n), 0o644)
	}
	run := func(off map[string]bool, way int, other bool) (string, sortFound) {
		j := &sortJob{src: []source{{path: src}}, target: t.TempDir(), way: way, levels: sortWays[way].presets[0].levels, cat: catNone, other: other, off: sortOffKinds(off)}
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, x := range p.files {
			l = append(l, filepath.Base(x.src))
		}
		slices.Sort(l)
		return strings.Join(l, " "), f
	}
	for way := range 2 {
		if g, f := run((&config{}).sortOffNow(), way, false); g != "a.jpg brief.pdf druck.gcode text.docx wuerfel.stl" || f.off != 3 || f.other != 1 || !strings.Contains(f.text(), "\n3 Dateien bleiben liegen, weil ihre Art in der Auswahl aus ist: 1× Installationspakete, 1× Programmieren, 1× Schriften") {
			t.Error(way, g, f.off, f.other)
		}
	}
	_, f := run((&config{}).sortOffNow(), byKind, false)
	for _, r := range f.rows() { // hinter jeder Zeile stehen ihre Dateien
		if who := f.who[r.key]; len(who) != r.n {
			t.Error(r.key, r.n, who)
		} else if r.key == "off" && !strings.Contains(strings.Join(who, "|"), "Schriften: "+filepath.Join(src, "arial.ttf")) {
			t.Error(who)
		}
	}
	none := map[string]bool{}
	for _, k := range sortPicks {
		none[k.label] = true
	}
	delete(none, "Dokumente")
	if g, _ := run(none, byKind, false); g != "text.docx" { // PDFs sind eine eigene Art
		t.Error(g)
	}
	if g, _ := run(map[string]bool{}, byKind, true); !strings.Contains(g, "kopf.h") || !strings.Contains(g, "raetsel.xyz") {
		t.Error("alles", g)
	}
	seen := map[string]bool{}
	for _, k := range sortPicks {
		for _, n := range k.kinds {
			seen[n] = true
		}
	}
	for _, k := range mediaKinds[1:] {
		if !seen[k.name] {
			t.Error("fehlt in der Liste:", k.name)
		}
	}
}

// Jede Endung aus dem 3D-Druck landet auch dort und nicht bei einer anderen Art.
func TestCadKinds(t *testing.T) {
	for want, m := range map[string]map[string]bool{kindLoad: loadExt, "3D-Druck & CAD": cadExt, kindDesign: designExt, kindCraft: craftExt, "Schriften": fontExt, kindAI: aiExt, kindMail: mailExt} {
		for x := range m {
			if k := sortKindPC("teil" + x); k != want {
				t.Error(x, k, want)
			}
			if sysJunk("teil" + x) {
				t.Error("Systemdatei?", x)
			}
		}
	}
	// Eine gespeicherte Auswahl von früher kennt neue Arten nicht: Dann gilt, was anfangs gilt.
	c := &config{SortOff: map[string]bool{"Bilder": true, "Schriften": false}}
	if off := c.sortOffNow(); !off["Bilder"] || off["Schriften"] || !off["Treiber"] || off["Videos"] {
		t.Error(off)
	}
}
