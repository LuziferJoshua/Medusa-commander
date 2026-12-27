package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// lxTestDisks: zwei Platten-Images (MEDUSA_LXTEST nennt den Ordner, gebaut von lximg.sh).
func lxTestDisks(t *testing.T) string {
	dir := os.Getenv("MEDUSA_LXTEST")
	if dir == "" {
		t.Skip("keine Images")
	}
	old := lxDisks
	var l []lxDisk
	for i, n := range []string{"gpt.img", "mbr.img", "p2"} {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		st, _ := f.Stat()
		l = append(l, lxDisk{number: i + 1, sig: n, size: st.Size(), sector: 512, dev: lxAligned{f, 512}})
		t.Cleanup(func() { f.Close() })
	}
	set := func(f func() []lxDisk) {
		lx.busy.Lock()
		lxDisks = f
		lx.busy.Unlock()
	}
	set(func() []lxDisk { return l })
	t.Cleanup(func() {
		set(func() []lxDisk { return nil })
		lxPlug()
		set(old)
	})
	lxPlug()
	return dir
}

func TestLinuxDisks(t *testing.T) {
	dir := lxTestDisks(t)
	var got []string
	for _, p := range lxParts() {
		got = append(got, fmt.Sprintf("%s %s %v", p.name, p.kind, p.err == nil))
	}
	want := []string{"Daten ext4 true", "Platte1-Teil3 LUKS false", "Platte1-Teil4 btrfs false", "Platte1-Teil5 ext3 true",
		"Daten-2 ext4 true", "Platte2-Teil5 ext3 true", "Platte2-Teil6 LUKS false", "Platte3-Teil0 ext3 true"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q\nstatt %q", got, want)
	}
	root := lxHead + "Daten" + string(filepath.Separator)
	home := filepath.Join(root, "home", "anna")
	for _, c := range []struct {
		p    string
		root bool
	}{{root, true}, {strings.TrimSuffix(root, string(filepath.Separator)), true}, {home, false}} {
		if !lxIs(c.p) || lxIsRoot(c.p) != c.root || lxRoot(c.p) != root || volumeRoot(c.p) != root {
			t.Errorf("%s: %v %v %s", c.p, lxIs(c.p), lxIsRoot(c.p), lxRoot(c.p))
		}
	}
	if lxIs(lxHead[:len(lxHead)-2]) || lxIs(`C:\`) || lxIs("/home") {
		t.Error("lxIs zu großzügig")
	}
	if _, err := rdDir(lxHead + "Platte1-Teil3"); err == nil || !strings.Contains(err.Error(), "LUKS") {
		t.Error(err)
	}
	if _, err := rdDir(lxHead + "gibtsnicht"); err == nil {
		t.Error("unbekannte Partition")
	}

	// Übersicht
	q := map[string]string{}
	for _, e := range quickEntries(root) {
		q[e.name] = strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(e.path, root)), "/")
	}
	for name, path := range map[string]string{"» Persönlicher Ordner anna": "home/anna", "» Persönlicher Ordner ben": "home/ben",
		"» Desktop anna": "home/anna/Schreibtisch", "» Desktop ben": "home/ben/Desktop", "» Downloads anna": "home/anna/Netz",
		"» Bilder anna": "home/anna/Bilder", "» Eigene Dateien anna": "home/anna/Dokumente", "★ Bilder": "★ Bilder", "★ Eigene Videos anna": "home/anna/★ Eigene Videos"} {
		if q[name] != path {
			t.Errorf("Übersicht %s: %q statt %q", name, q[name], path)
		}
	}

	// ★ Bilder: nur eigene, nicht die Symbole des Systems
	idxOff.Store(true)
	defer idxOff.Store(false)
	p := &panel{sort: "name"}
	names := func(path string) (out []string) {
		if err := p.load(path, ""); err != nil {
			t.Fatal(path, err)
		}
		for _, e := range p.entries {
			if !e.up && !e.quick {
				out = append(out, e.name)
			}
		}
		slices.Sort(out)
		return out
	}
	if l := names(filepath.Join(root, "★ Bilder")); !slices.Equal(l, []string{"Bild.png", "bild (2).png", "meer.jpg"}) {
		t.Errorf("★ Bilder: %q", l)
	}
	if l := names(filepath.Join(home, "★ Eigene Videos")); !slices.Equal(l, []string{"film.mp4"}) {
		t.Errorf("★ Videos: %q", l)
	}
	if l := names(filepath.Join(home, "Ferien")); !slices.Equal(l, []string{"meer.jpg"}) { // Verknüpfung auf einen Ordner
		t.Errorf("Ferien: %q", l)
	}
	if l := names(filepath.Join(root, "dok")); !slices.Equal(l, []string{"brief.pdf"}) {
		t.Errorf("dok: %q", l)
	}
	if names(root); !p.entries[0].up || !p.entries[1].quick {
		t.Errorf("Wurzel: %+v", p.entries[:2])
	}

	// Kopieren wie mit F5, dann alles vergleichen
	dst := t.TempDir()
	var sc scanner
	pl, err := sc.run([]source{{path: filepath.Join(root, "home")}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	j := newJob(pl, options{Verify: true})
	go j.run()
	select {
	case <-j.finished:
	case <-time.After(20 * time.Second):
		t.Fatal("Kopie hängt")
	}
	sums, _ := os.ReadFile(filepath.Join(dir, "summen"))
	n := 0
	for _, l := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
		sum, name, _ := strings.Cut(l, "  ./")
		if !strings.HasPrefix(name, "home/") {
			continue
		}
		name = strings.NewReplacer("Notiz: wichtig?", "Notiz_ wichtig_", "/bild.png", "/bild (2).png").Replace(name)
		f, err := os.Open(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil {
			t.Error(err)
			continue
		}
		h := sha256.New()
		io.Copy(h, f)
		f.Close()
		if fmt.Sprintf("%x", h.Sum(nil)) != sum {
			t.Errorf("%s: anderer Inhalt", name)
		}
		n++
	}
	if st, err := os.Stat(filepath.Join(dst, "home", "anna", "Bilder", "Urlaub", "meer.jpg")); err != nil || st.ModTime().Unix() != 1551675967 {
		t.Errorf("Datum: %v %v", st, err)
	}
	if n != 8 {
		t.Errorf("%d Dateien verglichen", n)
	}
	// zweiter Lauf: alles gleich
	sc = scanner{}
	if pl, err = sc.run([]source{{path: filepath.Join(root, "home")}}, dst); err != nil || len(pl.files) != 0 || pl.identical != n {
		t.Errorf("zweiter Lauf: %d neu, %d gleich, %v", len(pl.files), pl.identical, err)
	}
	dirs := 0
	rdWalk(home, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			dirs++
			if d.Name() == ".cache" {
				return fs.SkipDir
			}
		}
		return err
	})
	if dirs != 8 {
		t.Errorf("%d Ordner", dirs)
	}
	for _, f := range []func(string) bool{discView, inDisc} {
		if !f(home) {
			t.Error("gilt nicht als nur lesbar")
		}
	}
	if o, err := discTemp(filepath.Join(home, "Netz", "film.mp4"), 1<<20); err != nil {
		t.Error(err)
	} else {
		os.Remove(o)
	}
}
