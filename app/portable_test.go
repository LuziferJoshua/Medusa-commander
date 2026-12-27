package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPortable(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"Rufus/rufus.exe", "Rufus/rufus.ini", "Rufus/doc/hilfe.pdf", "Rufus/bild.jpg", "GimpPortable/Gimp.exe", "GimpPortable/App/x.dll", "GimpPortable/Data/a.cfg",
		"Installiert/spiel.exe", "Installiert/a.dll", "Installiert/unins000.exe", "Downloads/tool.exe", "Downloads/a.ini", "Downloads/setup-x.exe", "Urlaub/foto.jpg", "Urlaub/desktop.ini"} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(n), 0o644)
	}
	run := func(on bool, src, dst string) string {
		off := (&config{}).sortOffNow()
		if !off["Portable Programme"] {
			t.Error("anfangs aus")
		}
		off["Portable Programme"] = !on
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art"}, cat: catNone, off: sortOffKinds(off)}
		p, _, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			l = append(l, filepath.ToSlash(r))
		}
		slices.Sort(l)
		return strings.Join(l, "\n")
	}
	p := "Portable Programme/"
	want := strings.Join([]string{"Bilder/foto.jpg", p + "GimpPortable/App/x.dll", p + "GimpPortable/Data/a.cfg", p + "GimpPortable/Gimp.exe",
		p + "Rufus/bild.jpg", p + "Rufus/doc/hilfe.pdf", p + "Rufus/rufus.exe", p + "Rufus/rufus.ini"}, "\n")
	if g := run(true, src, dst); g != want {
		t.Error(g)
	}
	if g := run(false, src, dst); strings.Contains(g, "Portable") || strings.Contains(g, ".exe") {
		t.Error("aus", g)
	}
	if g := run(true, filepath.Join(src, "Rufus"), dst); strings.Count(g, p+"Rufus/") != 4 { // direkt ausgewählt
		t.Error(g)
	}
}
