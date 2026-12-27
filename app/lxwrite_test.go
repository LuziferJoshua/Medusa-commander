package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
)

// lxTestDisk macht ein Image zur Platte und gibt den Pfad der Partition zurück.
func lxTestDisk(t *testing.T, img string) string {
	t.Helper()
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	d := lxDisk{number: 77, sig: img, size: st.Size(), sector: 512, dev: lxAligned{f, 512},
		rw: func() (extDev, error) { return os.OpenFile(img, os.O_RDWR, 0) }}
	set := func(f func() []lxDisk) (old func() []lxDisk) {
		lx.busy.Lock()
		defer lx.busy.Unlock()
		old, lxDisks = lxDisks, f
		return old
	}
	old := set(func() []lxDisk { return []lxDisk{d} })
	t.Cleanup(func() {
		set(func() []lxDisk { return nil })
		lxPlug()
		set(old)
		f.Close()
	})
	lxPlug()
	return lxHead + "Test"
}

func lxCopy(t *testing.T, src []source, dst string, po policy, o options) *job {
	t.Helper()
	var sc scanner
	p, err := sc.run(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	p.apply(po)
	j := newJob(p, o)
	go j.run()
	select {
	case <-j.finished:
	case <-time.After(60 * time.Second):
		t.Fatal("Kopie hängt")
	}
	return j
}

func sameTree(t *testing.T, a, b string) (n int) {
	t.Helper()
	read := func(p string) []byte {
		f, err := openAny(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	rdWalk(a, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		r, _ := filepath.Rel(a, p)
		q := filepath.Join(b, r)
		x, e1 := rdLstat(p)
		y, e2 := rdLstat(q)
		if e1 != nil || e2 != nil || x.IsDir() != y.IsDir() {
			t.Fatalf("%s: %v %v", r, e1, e2)
		}
		if n++; !d.IsDir() && (!bytes.Equal(read(p), read(q)) || !x.ModTime().Equal(y.ModTime())) {
			t.Fatalf("%s: anders", r)
		}
		return nil
	})
	return n
}

func TestLinuxWrite(t *testing.T) {
	for _, kind := range []string{"-t ext4", "-t ext3"} {
		t.Run(kind, func(t *testing.T) {
			img := extImage(t, 300, kind)
			root := lxTestDisk(t, img)
			src := t.TempDir()
			for i := range 300 {
				d := filepath.Join(src, "Fotos", fmt.Sprintf("Jahr %d", i%7), strings.Repeat("ü", i%5+1))
				os.MkdirAll(d, 0o755)
				b := bytes.Repeat([]byte{byte(i)}, i*i*7)
				p := filepath.Join(d, fmt.Sprintf("Bild %d.jpg", i))
				os.WriteFile(p, b, 0o644)
				os.Chtimes(p, time.Time{}, time.Unix(1e9+int64(i), 123456700))
			}
			os.WriteFile(filepath.Join(src, "Fotos", "film.mp4"), bytes.Repeat([]byte("film"), 10<<20), 0o644)
			from := []source{{path: filepath.Join(src, "Fotos")}}
			dst := filepath.Join(root, "Sicherung", "heute")

			// Ohne Freigabe geht nichts.
			before, _ := os.ReadFile(img)
			if j := lxCopy(t, from, dst, policySkip, options{Workers: 4}); len(j.errs) == 0 || j.filesOK.Load() > 0 {
				t.Fatal("ohne Freigabe geschrieben")
			}
			for _, err := range []error{fsMkdirAll(dst), fsRemoveAll(filepath.Join(root, "lost+found")), fsRename(filepath.Join(root, "lost+found"), filepath.Join(root, "x"))} {
				if err == nil {
					t.Fatal("ohne Freigabe geändert")
				}
			}
			if after, _ := os.ReadFile(img); !bytes.Equal(before, after) {
				t.Fatal("Image verändert")
			}
			p := lxOf(root)
			if err := p.fs.canWrite(); err != nil {
				t.Fatal(err)
			}
			p.allow(true)
			defer p.allow(false)
			free, _ := freeSpace(root)

			j := lxCopy(t, from, dst, policySkip, options{Workers: 12, BlockMB: 1, Verify: true, DirsFirst: true})
			if len(j.errs) > 0 || j.filesOK.Load() != 301 {
				t.Fatalf("%d kopiert, %q", j.filesOK.Load(), j.errs)
			}
			if err := fsck(img); err != nil { // muss ohne weiteres Zutun fertig sein
				t.Fatal(err)
			}
			n := sameTree(t, from[0].path, filepath.Join(dst, "Fotos"))
			if now, _ := freeSpace(root); free-now < 40<<20 {
				t.Errorf("frei: vorher %d, nachher %d", free, now)
			}
			var sc scanner // zweiter Lauf: alles gleich
			if pl, err := sc.run(from, dst); err != nil || len(pl.files) != 0 || pl.identical != 301 {
				t.Fatalf("zweiter Lauf: %d neu, %v", len(pl.files), err)
			}
			// geänderte Datei ersetzen, Schreibweise egal
			f := filepath.Join(src, "Fotos", "Jahr 1", "üü", "Bild 1.jpg")
			os.WriteFile(f, []byte("neu und anders"), 0o644)
			if j = lxCopy(t, from, dst, policyOverwrite, options{Workers: 2}); len(j.errs) > 0 || j.filesOK.Load() != 1 {
				t.Fatalf("ersetzen: %d %q", j.filesOK.Load(), j.errs)
			}
			sameTree(t, from[0].path, filepath.Join(dst, "Fotos"))
			// auf derselben Partition kopieren, umbenennen, verschieben
			if j = lxCopy(t, []source{{path: filepath.Join(dst, "Fotos")}}, filepath.Join(root, "zweite"), policySkip, options{Workers: 3}); len(j.errs) > 0 {
				t.Fatal(j.errs)
			}
			if err := fsRename(filepath.Join(root, "zweite", "Fotos"), filepath.Join(root, "Bilder")); err != nil {
				t.Fatal(err)
			}
			if k := sameTree(t, filepath.Join(root, "Bilder"), from[0].path); k != n {
				t.Errorf("%d statt %d", k, n)
			}
			if err := fsRename(filepath.Join(root, "Bilder"), filepath.Join(root, "BILDER")); err != nil {
				t.Fatal(err)
			}
			// löschen wie mit F8
			if gone, err := deleteChecked([]string{dst, filepath.Join(root, "zweite")}, wipeAll); err != nil || len(gone) != 2 {
				t.Fatal(gone, err)
			}
			if noBin([]string{dst}, 0) == "" {
				t.Error("Papierkorb auf Linux")
			}
			// zurück auf den PC verschieben
			back := t.TempDir()
			if j = lxCopy(t, []source{{path: filepath.Join(root, "BILDER")}}, back, policySkip, options{Workers: 4, Move: true}); len(j.errs) > 0 {
				t.Fatal(j.errs)
			}
			sameTree(t, from[0].path, filepath.Join(back, "BILDER"))
			if exists(filepath.Join(root, "BILDER")) {
				t.Error("Quelle noch da")
			}
			if err := fsck(img); err != nil {
				t.Fatal(err)
			}
			long := filepath.Join(root, strings.Repeat("ü", 128))
			if nameFits(long) || !nameFits(long[:len(long)-2]) {
				t.Error("Länge falsch geprüft")
			}

			// Die Platte verschwindet mitten in der Arbeit: Das muss gemeldet werden.
			if err := fsMkdirAll(filepath.Join(root, "verloren")); err != nil {
				t.Fatal(err)
			}
			q := lxOf(root)
			q.fs.w.mu.Lock()
			q.fs.w.dev.Close()
			q.fs.w.mu.Unlock()
			if err := lxSync(); err == nil {
				t.Error("verlorene Änderung nicht gemeldet")
			} else if n := strings.Count(err.Error(), "„"); n != 1 {
				t.Errorf("%d-mal gemeldet: %v", n, err)
			}
			if err := lxSync(); err != nil {
				t.Error("noch einmal gemeldet:", err)
			}
			if err := fsck(img); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestLinuxSort: Medien von einer Linux-Platte in eine Ablage einsortieren, die vom
// Handy stammt, und umgekehrt. Es muss dasselbe herauskommen wie vom Laufwerk des PCs.
func TestLinuxSort(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	never, quiet := func() bool { return false }, func(string) {}
	at := time.Date(2023, 9, 1, 8, 0, 0, 0, time.Local)
	files := map[string][]byte{
		"DCIM/Camera/IMG_20210704_120000.jpg":                    bytes.Repeat([]byte("foto"), 50_000),
		"DCIM/Camera/ohne-namen.jpg":                             append(exifJpg("2019:12:24 18:00:00"), make([]byte, 400_000)...),
		"DCIM/Camera/film.mp4":                                   mp4At(time.Date(2020, 5, 15, 12, 0, 0, 0, time.UTC)),
		"WhatsApp/Media/WhatsApp Images/IMG-20220115-WA0007.jpg": bytes.Repeat([]byte("wa"), 200_000),
		"Music/lied.mp3":                                         bytes.Repeat([]byte("la"), 3<<20),
		"Download/Rechnung 2018-11-02.pdf":                       []byte("pdf"),
	}
	put := func(dir string) {
		for n, b := range files {
			p := filepath.Join(dir, filepath.FromSlash(n))
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, b, 0o644)
			os.Chtimes(p, at, at)
		}
	}
	home := t.TempDir()
	put(filepath.Join(home, "Speicher"))
	img := extImage(t, 300, "-t ext4")
	root := lxTestDisk(t, img)
	lxOf(root).allow(true)
	defer lxOf(root).allow(false)
	if j := lxCopy(t, []source{{path: filepath.Join(home, "Speicher")}}, root, policySkip, options{Workers: 2}); len(j.errs) > 0 {
		t.Fatal(j.errs)
	}
	lxSrc := filepath.Join(root, "Speicher")
	job := func(src, dst string) *sortJob { // so steht es ab Werk im Fenster
		return &sortJob{src: []source{{path: src}}, target: dst, levels: kindPresets[0].levels, cat: catIn, small: true}
	}
	look := func(j *sortJob) (*plan, sortFound) {
		t.Helper()
		p, f, err := j.plan(never, quiet)
		if err != nil || len(f.problems) > 0 {
			t.Fatal(err, f.problems)
		}
		return p, f
	}
	run := func(p *plan, move bool) {
		t.Helper()
		j := newJob(p, options{Workers: 3, Move: move, Verify: true})
		go j.run()
		<-j.finished
		if len(j.errs) > 0 || int(j.filesOK.Load()) != len(p.files) {
			t.Fatal(j.filesOK.Load(), len(p.files), j.errs)
		}
	}

	// Alles kam schon vom Handy: Von der Linux-Platte kommt nichts doppelt dazu.
	phone := t.TempDir()
	s := newSorter(phone, "A")
	defer s.close()
	s.cat = true
	s.load()
	put(filepath.Join(s.stage, "IS"))
	want := map[string]int64{}
	for n, b := range files {
		want[filepath.Join(s.stage, "IS", filepath.FromSlash(n))] = int64(len(b))
	}
	if err := s.run(want, nil, true, never, quiet); err != nil {
		t.Fatal(err)
	}
	before := len(sortTree(t, phone))
	if p, f := look(job(lxSrc, phone)); len(p.files) != 0 || f.same != len(files) {
		for _, x := range p.files {
			t.Error("käme noch einmal:", x.dst)
		}
		t.Fatalf("%+v\n%.300q", f, sortTree(t, phone))
	}
	// Neues kommt in dieselben Ordner, gleicher Name mit anderem Inhalt wird nummeriert.
	if err := fsMkdirAll(filepath.Join(root, "Neu")); err != nil {
		t.Fatal(err)
	}
	more := t.TempDir()
	sortPut(t, more+"/Neu/DCIM/Camera/IMG_20210704_120000.jpg", strings.Repeat("ganz anderes Bild", 30_000))
	sortPut(t, more+"/Neu/DCIM/Camera/IMG_20240101_120000.jpg", strings.Repeat("neues Bild", 50_000))
	if j := lxCopy(t, []source{{path: more + "/Neu"}}, root, policySkip, options{Workers: 1}); len(j.errs) > 0 {
		t.Fatal(j.errs)
	}
	p, _ := look(job(filepath.Join(root, "Neu"), phone))
	if run(p, false); len(sortTree(t, phone)) != before+2 || !exists(filepath.Join(phone, "Bilder", "Kamera-Bilder", "2024", "IMG_20240101_120000.jpg")) ||
		!exists(filepath.Join(phone, "Bilder", "Kamera-Bilder", "2021", "IMG_20210704_120000 (2).jpg")) {
		t.Fatalf("%.200q", sortTree(t, phone))
	}

	// Vom PC und von Linux aus entsteht dasselbe, auch mit Linux als Ziel.
	pc := t.TempDir()
	p, _ = look(job(filepath.Join(home, "Speicher"), pc))
	run(p, false)
	p, _ = look(job(filepath.Join(home, "Speicher"), filepath.Join(root, "Vom PC")))
	run(p, false)
	sameTree(t, pc, filepath.Join(root, "Vom PC"))

	// Auf der Linux-Partition umräumen, danach ist nichts mehr zu tun.
	j := job(lxSrc, filepath.Join(root, "Sortiert"))
	if p, _ = look(j); !sameVolume(p, j.target) {
		t.Fatal("nicht dieselbe Partition")
	}
	if done, left, err := moveSorted(p, j.src, never, quiet); done != len(files) || len(left) > 0 || err != nil {
		t.Fatal(done, left, err)
	}
	sameTree(t, pc, filepath.Join(root, "Sortiert"))
	if l, err := rdDir(lxSrc); err != nil || len(l) > 0 {
		t.Error("leere Ordner bleiben", l, err)
	}
	if p, f := look(job(j.target, j.target)); len(p.files) != 0 || f.placed != len(files) {
		t.Errorf("%+v", f)
	}
	// Auf den PC verschieben
	out := t.TempDir()
	p, _ = look(job(j.target, out))
	run(p, true)
	sameTree(t, pc, out)
	if err := fsck(img); err != nil {
		t.Error(err)
	}
}

// TestLinuxPeek: Der kleine Puffer liefert an jeder Stelle dasselbe wie eine normale Datei.
func TestLinuxPeek(t *testing.T) {
	img := extImage(t, 60, "-t ext4")
	root := lxTestDisk(t, img)
	lxOf(root).allow(true)
	defer lxOf(root).allow(false)
	r := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{0, 1, lxPeekStep - 1, lxPeekStep, 3*lxPeekStep + 77} {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(r.Uint32())
		}
		f, err := lxCreate(filepath.Join(root, "x"), int64(n))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.write(b), f.finish(int64(n), time.Now(), time.Time{})); err != nil {
			t.Fatal(err)
		}
		f.close()
		g, err := rdOpen(filepath.Join(root, "x"))
		if err != nil {
			t.Fatal(err)
		}
		if err := iotest.TestReader(g, b); err != nil {
			t.Fatal(n, err)
		}
		for range 500 {
			off, k := r.IntN(n+10), r.IntN(2*lxPeekStep)
			x, y := make([]byte, k), make([]byte, k)
			i, e1 := g.ReadAt(x, int64(off))
			j, e2 := bytes.NewReader(b).ReadAt(y, int64(off))
			if i != j || !bytes.Equal(x[:i], y[:j]) || k > 0 && (e1 == nil) != (e2 == nil) {
				t.Fatal(n, off, k, i, j, e1, e2)
			}
		}
		if st, _ := g.Stat(); st.Size() != int64(n) {
			t.Error(st.Size())
		}
	}
}

// shakyDisk scheitert an einer Stelle left-mal und verträgt höchstens most Byte auf einmal.
type shakyDisk struct {
	b          []byte
	left, most int
	err        error
	n          int
}

func (d *shakyDisk) ReadAt(p []byte, off int64) (int, error) {
	d.n++
	if len(p) > d.most {
		return 0, errors.New("zu viel auf einmal")
	}
	if at := int64(200_000); off <= at && off+int64(len(p)) > at && d.left > 0 {
		d.left--
		return 0, d.err
	}
	return bytes.NewReader(d.b).ReadAt(p, off)
}

func TestLinuxRetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := lxWait
	lxWait = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { lxWait = old }()
	b := make([]byte, 1<<20)
	for i := range b {
		b[i] = byte(i * i >> 7)
	}
	usb := errors.New("Aussetzer")
	for _, c := range []struct {
		what string
		d    shakyDisk
		good int
	}{
		{"alles gut", shakyDisk{most: 1 << 20}, 1 << 20},
		{"ein Aussetzer", shakyDisk{left: 1, most: 1 << 20, err: usb}, 1 << 20},
		{"drei Aussetzer", shakyDisk{left: 3, most: 1 << 20, err: usb}, 1 << 20},
		{"Gehäuse verträgt nur kleine Stücke", shakyDisk{left: 2, most: 64 << 10, err: usb}, 1 << 20},
		{"bleibt unlesbar", shakyDisk{left: 1 << 30, most: 1 << 20, err: usb}, 3 * lxSmall},
		{"kaputte Stelle", shakyDisk{left: 1 << 30, most: 1 << 20, err: syscall.EIO}, 3 * lxSmall},
	} {
		c.d.b = b
		p := make([]byte, len(b))
		n, err := lxRetry{&c.d, 1}.ReadAt(p, 0)
		if n != c.good || (err == nil) != (n == len(b)) || !bytes.Equal(p[:n], b[:n]) || c.d.n > 25 {
			t.Errorf("%s: %d Byte, %v, %d Versuche", c.what, n, err, c.d.n)
		}
	}
}

// Alles auf der Linux-Partition markiert: Die Ordner des Systems bleiben außen vor, einzeln
// markiert kommen sie mit.
func TestLinuxSortSystem(t *testing.T) {
	src := t.TempDir()
	for _, n := range []string{"etc/logo.png", "usr/share/icons/symbol.png", "bin/x.png", "home/anna/Bilder/foto.jpg", "media/film.mp4", "bild.jpg",
		"home/anna/sicherung/usr/share/s.png", "home/anna/sicherung/etc/e.png", "home/anna/sicherung/var/v.png", "home/anna/sicherung/home/alt.jpg", "timeshift/t.png"} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, bytes.Repeat([]byte(n), 9000), 0o644)
	}
	root := lxTestDisk(t, extImage(t, 64, "-t ext4"))
	lxOf(root).allow(true)
	defer lxOf(root).allow(false)
	var up []source
	l, _ := os.ReadDir(src)
	for _, d := range l {
		up = append(up, source{path: filepath.Join(src, d.Name())})
	}
	if j := lxCopy(t, up, root, policySkip, options{Workers: 1}); len(j.errs) > 0 {
		t.Fatal(j.errs)
	}
	plan := func(names ...string) (got string, f sortFound) {
		t.Helper()
		j := &sortJob{target: t.TempDir(), levels: kindPresets[0].levels, cat: catIn}
		for _, n := range names {
			j.src = append(j.src, source{path: filepath.Join(root, n)})
		}
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range p.files {
			got += filepath.Base(x.src) + " "
		}
		return got, f
	}
	all, f := plan("bild.jpg", "bin", "etc", "home", "lost+found", "media", "timeshift", "usr")
	if all != "bild.jpg foto.jpg alt.jpg film.mp4 " || f.sysDirs != 5 || !strings.Contains(f.text(), "bin, etc, lost+found, timeshift") {
		t.Error(all, f.sysDirs, f.text())
	}
	if one, _ := plan("usr"); one != "symbol.png " {
		t.Error("einzeln markiert", one)
	}
}

// Ein beschädigtes Dateisystem: Ein Ordner enthält sich selbst.
func TestLinuxLoop(t *testing.T) {
	if _, err := exec.LookPath("debugfs"); err != nil {
		t.Skip("debugfs fehlt")
	}
	img := extImage(t, 16, "-t ext4")
	foto := filepath.Join(t.TempDir(), "foto.jpg")
	os.WriteFile(foto, bytes.Repeat([]byte("x"), 90_000), 0o644)
	for _, c := range []string{"mkdir /a", "mkdir /a/b", "write " + foto + " /a/b/foto.jpg", "ln /a /a/b/kreis", "ln / /a/wurzel", "symlink /a/X11 ."} {
		if out, err := exec.Command("debugfs", "-w", "-R", c, img).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	root := lxTestDisk(t, img)
	if l, _ := rdDir(filepath.Join(root, "a", "b")); len(l) != 2 {
		t.Fatal("Kreis fehlt", l)
	}
	dirs, files := 0, 0
	rdWalk(root, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			dirs++
		} else if d.Type().IsRegular() { // X11 → „.“ ist ein Verweis und kein Ordner
			files++
		}
		if dirs > 50 {
			t.Fatal("läuft im Kreis", p)
		}
		return nil
	})
	if dirs != 4 || files != 1 { // Wurzel, lost+found, a, b
		t.Error(dirs, files)
	}
	r := newIdxRun(driveInfo{root: root}, true)
	r.work(func() bool { return r.dirs > 50 }, nil)
	if len(r.files) != 1 || r.dirs > 4 {
		t.Error("Verzeichnis", r.dirs, len(r.files))
	}
}
