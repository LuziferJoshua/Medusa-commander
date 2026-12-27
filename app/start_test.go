package app

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"medusa2/tcl"
)

// Ein Laufwerk, das nicht antwortet, hält nichts auf und erscheint später von selbst.
func TestSlowDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var news atomic.Int64
		m := driveMemo{late: func() { news.Add(1) }}
		var asked atomic.Int64
		ask := func() (driveInfo, bool) {
			n := asked.Add(1)
			time.Sleep(12 * time.Second)
			return driveInfo{root: `D:\`, kind: "Fest", label: "Daten", total: 5, free: n}, true
		}
		get := func(quiet bool, most time.Duration) driveInfo {
			t.Helper()
			t0 := time.Now()
			d, ok := m.get(`D:\`, "a", quiet, ask)
			if w := time.Since(t0); !ok || w > most {
				t.Error("gewartet", w, ok)
			}
			return d
		}
		if d := get(false, driveWait); d.label != driveSlow || d.root != `D:\` {
			t.Error(d)
		}
		if d := get(true, 0); d.label != driveSlow || asked.Load() != 1 { // gefragt ist schon
			t.Error(d, asked.Load())
		}
		time.Sleep(10 * time.Second)
		if d := get(true, 0); d.label != "Daten" || news.Load() != 1 || asked.Load() != 1 {
			t.Error(d, news.Load(), asked.Load())
		}
		if d := get(false, driveWait); d.label != "Daten" || asked.Load() != 2 { // wieder langsam: der letzte Stand
			t.Error(d, asked.Load())
		}
		time.Sleep(20 * time.Second)
		if news.Load() != 1 { // nichts Neues, sonst fragte Medusa ewig weiter
			t.Error(news.Load())
		}
	})
}

func TestStartDirs(t *testing.T) {
	good, wd := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(good, "da.txt"), nil, 0o644)
	t.Setenv("HOME", wd)
	a := &app{s: tcl.New(100, 30), w: 100, h: 30}
	for i := range a.p {
		a.p[i] = &panel{sort: "name", path: wd}
	}
	a.startDirs([2]string{good, filepath.Join(good, "gibt es nicht")}, wd)
	if a.p[0].path != good || len(a.p[0].entries) != 2 || a.p[1].path != wd {
		t.Error(a.p[0].path, a.p[1].path)
	}
	// Der Ordner einer Platte, die erst noch anläuft
	q := &panel{sort: "name", path: good}
	q.load(good, "")
	for _, moved := range []bool{true, false} {
		a.p[1].path = map[bool]string{true: "/woanders", false: wd}[moved]
		a.lateWait[1] = lateDir{want: good, instead: wd}
		if a.lastDir(1) != map[bool]string{true: "/woanders", false: good}[moved] {
			t.Error(a.lastDir(1))
		}
		a.lateDirs <- lateDir{i: 1, p: q, instead: wd}
		if !a.popLateDir() || (a.p[1].path == good) == moved || a.waiting(1) {
			t.Error(moved, a.p[1].path)
		}
	}
	if a.popLateDir() {
		t.Error("nichts da")
	}
	stop := a.startNote("Test …")
	time.Sleep(400 * time.Millisecond)
	stop()
	cells := make([]tcl.Cell, 3000)
	a.s.(*tcl.Grid).Snapshot(cells)
	seen := ""
	for _, c := range cells[2800:2900] {
		seen += string(c.Ru)
	}
	if !strings.Contains(seen, "Test …") {
		t.Error("kein Hinweis")
	}
}

func thumbTest(t *testing.T) (*thumbStore, string) {
	dir := t.TempDir()
	s := &thumbStore{dir: filepath.Join(dir, "v"), limF: 1 << 20, limW: 100 << 10, free: func(string) (int64, int64) { return 1 << 40, 1 << 41 },
		volOf: func(r string) (string, bool, bool) { return r, false, true }}
	return s, filepath.Join(dir, "quelle")
}

func thumbPic(n int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 100, 80))
	for i := range img.Pix {
		img.Pix[i] = byte(i * n * 7 >> 3)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	return img
}

func TestThumbStore(t *testing.T) {
	s, dir := thumbTest(t)
	mod := time.Unix(1e9, 5)
	p := func(n string) string { return filepath.Join(dir, n) }
	if s.put(p("klein.jpg"), 160, mod, 1000, thumbPic(1), thumbInfo{}) != 0 {
		t.Error("kleine Quellen lohnen nicht")
	}
	if s.put(p("A.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{pages: 3}) == 0 {
		t.Fatal("nicht abgelegt")
	}
	if img, in, ok := s.get(p("a.JPG"), 160, mod, 1e6); !ok || img.Rect.Dx() != 100 || in.pages != 3 {
		t.Error(in, ok)
	}
	if _, _, ok := s.get(p("a.jpg"), 480, mod, 1e6); ok {
		t.Error("andere Größe")
	}
	s.save()
	again := &thumbStore{dir: s.dir, limF: s.limF, limW: s.limW, volOf: s.volOf, free: s.free} // neu gestartet
	if _, _, ok := again.get(p("a.jpg"), 160, mod, 1e6); !ok {
		t.Error("nach dem Neustart weg")
	}
	s = again
	// Überschrieben: das alte Bild verschwindet, das neue nimmt seinen Platz ein
	if _, _, ok := s.get(p("a.jpg"), 160, mod.Add(1), 1e6); ok {
		t.Error("veraltet")
	}
	if n, f, _ := s.stat(); n != 0 || f != 0 {
		t.Error(n, f)
	}
	s.put(p("a.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s.put(p("a.jpg"), 160, mod, 2e6, thumbPic(2), thumbInfo{})
	if n, f, _ := s.stat(); n != 1 || f != diskSum(s.dir) {
		t.Error(n, f, diskSum(s.dir))
	}
	// Gelöscht, auch über den Ordner darüber, aber nichts mit ähnlichem Namen
	s.put(p("a.jpg2.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s.forget([]string{p("A.jpg")})
	if n, _, _ := s.stat(); n != 1 {
		t.Error(n)
	}
	s.prune(dir, map[string]bool{"b.jpg": true})
	if n, _, _ := s.stat(); n != 0 {
		t.Error("anderswo gelöscht", n)
	}
	s.put(p("x.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s.prune(filepath.Dir(dir), map[string]bool{})
	if n, _, _ := s.stat(); n != 1 {
		t.Error("anderer Ordner", n)
	}
	s.forget([]string{dir})
	if n, f, _ := s.stat(); n != 0 || f != 0 || diskSum(s.dir) != 0 {
		t.Error(n, f)
	}
	// Abgestürzt vor dem Speichern der Liste
	s.put(p("a.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s.save()
	s.put(p("b.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s = &thumbStore{dir: s.dir, limF: s.limF, limW: s.limW, volOf: s.volOf, free: s.free}
	if n, f, _ := s.stat(); n != 1 || f != diskSum(s.dir) {
		t.Error("nach dem Absturz", n, f, diskSum(s.dir))
	}
	s.recs["x"], s.recs["f-1/kurz"] = nil, nil
}

func diskSum(dir string) (n int64) {
	filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(p, ".mv") {
			n += i.Size()
		}
		return nil
	})
	return n
}

func TestThumbLimit(t *testing.T) {
	s, dir := thumbTest(t)
	usb, card := true, "K1"
	s.volOf = func(string) (string, bool, bool) { return card, usb, true }
	mod := time.Now()
	one := s.put(filepath.Join(dir, "oft", "0.jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	s.limW = one * 12
	for _, r := range s.recs {
		r.Uses, r.Last = 20, r.Last-86400
	}
	name := func(i int) string { return filepath.Join(dir, "jetzt", string(rune('a'+i))+".jpg") }
	for i := range 25 {
		s.put(filepath.Join(dir, "alt", string(rune('a'+i))+".jpg"), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	}
	for i := range 8 {
		s.put(name(i), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	}
	if _, _, w := s.stat(); w > s.limW || w != diskSum(s.dir) {
		t.Error(w, s.limW, diskSum(s.dir))
	}
	if _, _, ok := s.get(filepath.Join(dir, "oft", "0.jpg"), 160, mod, 1e6); !ok {
		t.Error("oft Gebrauchtes verdrängt")
	}
	for i := range 8 {
		if _, _, ok := s.get(name(i), 160, mod, 1e6); !ok {
			t.Error("aktueller Ordner verdrängt", i)
		}
	}
	// Abgezogen: erst nach ein paar Sekunden, ein kurzer Aussetzer zählt nicht
	root := strings.ToUpper(volumeRoot(dir))
	now := time.Now()
	s.present(map[string]bool{}, now)
	s.present(map[string]bool{root: true}, now.Add(time.Second))
	s.present(map[string]bool{}, now.Add(6*time.Second))
	if n, _, _ := s.stat(); n == 0 {
		t.Error("zu früh gelöscht")
	}
	s.present(map[string]bool{}, now.Add(12*time.Second))
	if n, _, w := s.stat(); n != 0 || w != 0 || diskSum(s.dir) != 0 {
		t.Error("nicht gelöscht", n, w)
	}
	// Abgezogen, während Medusa nicht lief
	s.put(name(1), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	card = "K2"
	s.vols = nil
	if s.sweep([]string{root}); diskSum(s.dir) != 0 {
		t.Error("beim Start nicht aufgeräumt")
	}
	usb = false
	s.vols = nil
	s.put(name(1), 160, mod, 1e6, thumbPic(1), thumbInfo{})
	if s.sweep(nil); diskSum(s.dir) == 0 {
		t.Error("feste Platte aufgeräumt")
	}
	s.free = func(string) (int64, int64) { return 1 << 30, 1 << 40 }
	if s.freeAt = (time.Time{}); s.put(name(2), 160, mod, 1e6, thumbPic(1), thumbInfo{}) != 0 {
		t.Error("Platte fast voll")
	}
}

// Vom Bild bis zur Kachel: zweites Mal aus dem Speicher, nach dem Überschreiben neu.
func TestThumbTile(t *testing.T) {
	s, dir := thumbTest(t)
	old := thumbs
	thumbs = s
	defer func() { thumbs = old }()
	os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "foto.jpg")
	write := func(c color.Color, at time.Time) {
		img := image.NewRGBA(image.Rect(0, 0, 3000, 2000))
		for i := range img.Pix {
			img.Pix[i] = 255
		}
		for y := range 2000 {
			for x := range 3000 {
				img.Set(x, y, c)
			}
		}
		f, _ := os.Create(p)
		jpeg.Encode(f, img, &jpeg.Options{Quality: 95})
		f.Close()
		os.Chtimes(p, at, at)
	}
	red := func(i *image.RGBA) bool { c := i.RGBAAt(20, 20); return c.R > 200 && c.B < 60 }
	at := time.Unix(1.7e9, 0)
	write(color.RGBA{255, 0, 0, 255}, at)
	img, kept, _ := tileMake(p, 480, false)
	if kept == 0 || !red(img) || img.Rect.Dx() != 480 {
		t.Fatal(kept, img.Rect)
	}
	if img, kept, _ = tileMake(p, 160, false); kept != 0 || !red(img) || img.Rect.Dx() != 160 { // aus dem größeren
		t.Error(kept, img.Rect)
	}
	write(color.RGBA{0, 0, 255, 255}, at.Add(time.Hour))
	if img, _, _ = tileMake(p, 160, false); red(img) {
		t.Error("altes Bild nach dem Überschreiben")
	}
}
