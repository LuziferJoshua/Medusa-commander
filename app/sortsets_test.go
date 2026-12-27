package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fillImages(t *testing.T, d string) {
	raw := string(rawDisc(sampleISO(t, "jol")[:400<<10], 2352, 1))
	for n, s := range map[string]string{
		// CloneCD, das CUE-Blatt nennt die .img
		"Filme/Matrix.img": raw, "Filme/Matrix.ccd": "[CloneCD]", "Filme/Matrix.sub": "sub", "Filme/Matrix.cue": "FILE \"Matrix.img\" BINARY",
		// gleicher Name, anderer Inhalt
		"alt/Matrix.img": raw + "x", "alt/Matrix.ccd": "[CloneCD]", "alt/Matrix.sub": "sub2",
		"Filme/Tron.bin": raw, "Filme/Tron.cue": "FILE \"Tron.bin\" BINARY",
		"Filme/dvd.MDF": "mdf", "Filme/dvd.mds": "mds", "Filme/allein.iso": "iso", "Filme/roh.bin": raw + "roh",
		// Spiel mit Tonspuren, die anders heißen
		"Spiel/Quake.cue": "FILE \"Spur 1.bin\" BINARY\nFILE \"Spur 2.wav\" WAVE\n", "Spiel/Spur 1.bin": raw + "q", "Spiel/Spur 2.wav": strings.Repeat("ton", 9000),
		// kein Image
		"Musik/Album.cue": "FILE \"Album.flac\" WAVE", "Musik/Album.flac": "flac", "Firmware/bios.bin": strings.Repeat("b", 400<<10), "Filme/film.sub": "untertitel",
		// virtuelle Rechner
		"VMs/Win98/Win98.vbox": "v", "VMs/Win98/Win98.vdi": "platte", "VMs/Win98/Logs/VBox.log": "log",
		"VMs/lose.vhdx": "vhdx", "Export/Linux.ovf": "ovf", "Export/Linux-disk1.vmdk": "d1", "Export/Linux-disk2.vmdk": "d2",
	} {
		sortPut(t, d+"/"+n, s)
	}
}

func TestSortSets(t *testing.T) {
	no, quiet := func() bool { return false }, func(string) {}
	job := func(src, dst string) *sortJob {
		return &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art", "jahr"}, small: true}
	}
	run := func(j *sortJob) sortFound {
		p, f, err := j.plan(no, quiet)
		if err != nil {
			t.Fatal(err)
		}
		n := int64(0)
		for _, x := range p.files {
			n += x.size
		}
		if n != p.bytes {
			t.Error("Summe", n, p.bytes)
		}
		if _, left, err := moveSorted(p, j.src, no, quiet); err != nil || len(left) > 0 {
			t.Error(left, err)
		}
		return f
	}
	want := []string{
		"Audio/Musik/2019/Album.flac", "BIOS & Firmware/2019/bios.bin",
		"Disk-Images/2019/Matrix (2)/Matrix.ccd", "Disk-Images/2019/Matrix (2)/Matrix.img", "Disk-Images/2019/Matrix (2)/Matrix.sub",
		"Disk-Images/2019/Matrix/Matrix.ccd", "Disk-Images/2019/Matrix/Matrix.cue", "Disk-Images/2019/Matrix/Matrix.img", "Disk-Images/2019/Matrix/Matrix.sub",
		"Disk-Images/2019/Quake/Quake.cue", "Disk-Images/2019/Quake/Spur 1.bin", "Disk-Images/2019/Quake/Spur 2.wav",
		"Disk-Images/2019/Tron/Tron.bin", "Disk-Images/2019/Tron/Tron.cue",
		"Disk-Images/2019/allein.iso", "Disk-Images/2019/dvd/dvd.MDF", "Disk-Images/2019/dvd/dvd.mds", "Disk-Images/2019/roh.bin",
		"Virtuelle Rechner/2019/Linux/Linux-disk1.vmdk", "Virtuelle Rechner/2019/Linux/Linux-disk2.vmdk", "Virtuelle Rechner/2019/Linux/Linux.ovf",
		"Virtuelle Rechner/2019/Win98/Logs/VBox.log", "Virtuelle Rechner/2019/Win98/Win98.vbox", "Virtuelle Rechner/2019/Win98/Win98.vdi",
		"Virtuelle Rechner/2019/lose.vhdx",
	}
	slices.Sort(want)
	fix := func(l []string) []string { // welcher der beiden Filme die Nummer bekommt, ist egal
		slices.Sort(l)
		return l
	}
	check := func(what, dir string, want []string) {
		if g := fix(treeNames(t, dir)); !slices.Equal(g, want) {
			t.Error(what + "\n" + strings.Join(g, "\n"))
		}
	}
	src, dst := t.TempDir(), t.TempDir()
	fillImages(t, src)
	f := run(job(src, dst))
	if f.sets != 7 || f.numbered != 1 || f.other != 2 {
		t.Errorf("%+v", f)
	}
	g := fix(treeNames(t, dst))
	if slices.Contains(g, "Disk-Images/2019/Matrix (2)/Matrix.cue") { // dann bekam „alt“ den Namen zuerst
		for i := range want {
			if want[i] == "Disk-Images/2019/Matrix/Matrix.cue" {
				want[i] = "Disk-Images/2019/Matrix (2)/Matrix.cue"
			}
		}
		slices.Sort(want)
	}
	check("sortiert", dst, want)
	for _, x := range []string{"Musik/Album.cue", "Filme/film.sub"} {
		if !exists(filepath.Join(src, x)) {
			t.Error("weg:", x)
		}
	}

	// Noch einmal dasselbe: alles schon da. Und an Ort und Stelle bleibt alles liegen.
	src = t.TempDir()
	fillImages(t, src)
	if p, f, _ := job(src, dst).plan(no, quiet); len(p.files) != 0 || f.same != len(want) {
		t.Errorf("zweites Mal: %d %+v", len(p.files), f)
	}
	if p, f, _ := job(dst, dst).plan(no, quiet); len(p.files) != 0 || f.placed != len(want) {
		t.Errorf("an Ort und Stelle: %v %+v", p.files, f)
	}

	// Früher kam nur die .img mit, ohne Ordner: Der Rest kommt daneben.
	dst = t.TempDir()
	src = t.TempDir()
	sortPut(t, src+"/F.img", "bild")
	sortPut(t, src+"/F.ccd", "ccd")
	sortPut(t, dst+"/Disk-Images/2019/F.img", "bild")
	run(job(src, dst))
	check("ergänzt", dst, []string{"Disk-Images/2019/F.ccd", "Disk-Images/2019/F.img"})

	// Nur Images, nur virtuelle Rechner, nur Bilder
	for _, c := range []struct {
		kind string
		n    int
	}{{kindDisc, 16}, {kindVM, 7}, {"Bilder", 0}} {
		src, dst := t.TempDir(), t.TempDir()
		fillImages(t, src)
		j := job(src, dst)
		j.other = true
		j.exts = map[string]bool{}
		for _, k := range mediaKinds {
			if k.name == c.kind {
				for _, e := range k.ext {
					j.exts[e] = true
				}
			}
		}
		if len(j.exts) == 0 {
			t.Fatal("keine Art", c.kind)
		}
		run(j)
		if g := treeNames(t, dst); len(g) != c.n {
			t.Error(c.kind, strings.Join(g, "\n"))
		}
	}

	// Einzelne Dateien markiert
	src, dst = t.TempDir(), t.TempDir()
	fillImages(t, src)
	j := job(src, dst)
	j.src = []source{{path: src + "/Filme/Matrix.img"}, {path: src + "/Filme/Matrix.ccd"}, {path: src + "/Filme/Matrix.img"}}
	run(j)
	check("markiert", dst, []string{"Disk-Images/2019/Matrix/Matrix.ccd", "Disk-Images/2019/Matrix/Matrix.img"})
	os.RemoveAll(dst)
}

// Images auf einer Linux-Partition: öffnen, darin lesen und einsortieren.
func TestLinuxDisc(t *testing.T) {
	img := extImage(t, 300, "-t ext4")
	root := lxTestDisk(t, img)
	lxOf(root).allow(true)
	defer lxOf(root).allow(false)
	home := t.TempDir()
	fillImages(t, filepath.Join(home, "x"))
	raw := rawDisc(sampleISO(t, "udf"), 2352, 1)
	os.WriteFile(filepath.Join(home, "x", "Filme", "Matrix.img"), raw, 0o644)
	if j := lxCopy(t, []source{{path: filepath.Join(home, "x")}}, root, policySkip, options{Workers: 2}); len(j.errs) > 0 {
		t.Fatal(j.errs)
	}
	for _, n := range []string{"Matrix.img", "Matrix.ccd", "Matrix.cue"} {
		wantTree(t, n, discTree(t, filepath.Join(root, "x", "Filme", n)))
	}
	disc := filepath.Join(root, "x", "Filme", "Matrix.ccd")
	in := filepath.Join(disc, "Schöner Ordner")
	if inImage(disc) || !isDisc(disc) || !inImage(in) || isDisc(filepath.Join(root, "x")) || !inDisc(root) {
		t.Error("Pfade")
	}
	p := &panel{path: root}
	if err := p.load(in, ""); err != nil || len(p.entries) != 3 {
		t.Fatal(err, len(p.entries))
	}
	f, err := discTemp(filepath.Join(disc, "lies mich.txt"), 1<<20)
	if b, _ := os.ReadFile(f); err != nil || string(b) != "hallo\n" {
		t.Error(err, string(b))
	}
	if b, err := openAny(disc); err != nil { // die Datei selbst bleibt eine Datei
		t.Error(err)
	} else {
		b.Close()
	}

	dst := t.TempDir()
	j := &sortJob{src: []source{{path: filepath.Join(root, "x")}}, target: dst, levels: []string{"art", "jahr"}, small: true}
	pl, found, err := j.plan(func() bool { return false }, func(string) {})
	if err != nil || len(found.problems) > 0 {
		t.Fatal(err, found.problems)
	}
	to := map[string]bool{}
	for _, f := range pl.files {
		if k := strings.ToLower(f.dst); to[k] {
			t.Error("doppeltes Ziel", f.dst)
		} else {
			to[k] = true
		}
	}
	job := newJob(pl, options{Workers: 2, Verify: true})
	go job.run()
	<-job.finished
	if len(job.errs) > 0 || len(pl.files) < 24 {
		t.Error(len(pl.files), job.errs)
	}
	n := 0
	filepath.WalkDir(dst, func(q string, d os.DirEntry, err error) error {
		if filepath.Ext(q) == ".cue" || filepath.Ext(q) == ".ccd" {
			if _, err := os.Stat(discResolve(q)); err != nil {
				t.Error("getrennt:", q)
			}
			n++
		}
		return nil
	})
	if n != 5 {
		t.Error(n, "Steuerdateien")
	}
}
