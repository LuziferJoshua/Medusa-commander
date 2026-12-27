package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSortHosted(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for i, n := range []string{"Lade/Film.part1.rar", "Lade/Film.part2.rar", "Lade/alt.rar", "Lade/alt.r00", "Lade/alt.r01", "Lade/daten.7z.001", "Lade/daten.7z.002", "Lade/solo.part1.rar",
		"Lade/allein.zip", "Lade/Medusa-main.zip", "Lade/liste.dlc", "Lade/x.torrent", "Lade/halb.crdownload",
		"Code/klon/.git/config", "Code/klon/main.py", "Code/klon/bild.jpg", "Code/Marlin-2.1-main/README.md", "Code/Marlin-2.1-main/src/a.h", "Code/eigen/go.mod", "Code/eigen/x.go", "Reise-main/foto.jpg"} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(n), 0o644)
		at := time.Date(2010+i%3, 5, 5, 5, 5, 5, 0, time.Local) // Teile aus verschiedenen Jahren
		os.Chtimes(p, at, at)
	}
	run := func(on bool) []string {
		off := (&config{}).sortOffNow()
		if !off["GitHub & Projekte"] || !off["Download-Listen"] {
			t.Error("anfangs aus")
		}
		off["GitHub & Projekte"], off["Download-Listen"] = !on, !on
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art", "jahr"}, cat: catNone, off: sortOffKinds(off)}
		p, _, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			d := strings.Split(filepath.ToSlash(r), "/")
			if len(d[1]) == 4 && d[1][:2] == "20" {
				d[1] = "J"
			}
			l = append(l, strings.Join(d, "/"))
		}
		slices.Sort(l)
		return l
	}
	arc := []string{"Archive/J/Film/Film.part1.rar", "Archive/J/Film/Film.part2.rar", "Archive/J/alt/alt.rar", "Archive/J/alt/alt.r00", "Archive/J/alt/alt.r01",
		"Archive/J/daten/daten.7z.001", "Archive/J/daten/daten.7z.002", "Archive/J/solo.part1.rar", "Archive/J/allein.zip", "Bilder/J/foto.jpg"}
	g := "GitHub & Projekte/"
	on := append(slices.Clone(arc), g+"Medusa-main.zip", g+"klon/.git/config", g+"klon/main.py", g+"klon/bild.jpg", g+"Marlin-2.1-main/README.md", g+"Marlin-2.1-main/src/a.h",
		g+"eigen/go.mod", g+"eigen/x.go", "Download-Listen/J/liste.dlc", "Download-Listen/J/x.torrent")
	off := append(slices.Clone(arc), "Archive/J/Medusa-main.zip") // wie bisher bei den Archiven
	slices.Sort(on)
	slices.Sort(off)
	if l := run(true); !slices.Equal(l, on) {
		t.Error("an\n" + strings.Join(l, "\n"))
	}
	if l := run(false); !slices.Equal(l, off) {
		t.Error("aus\n" + strings.Join(l, "\n"))
	}
	for s, want := range map[string]bool{"[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://codeload.github.com/a/b\r\n": true, "ReferrerUrl=https://github.com/x": true,
		"HostUrl=https://mega.nz/": false, "HostUrl=https://notgithub.com/x": false} {
		if gitFrom.MatchString(s) != want {
			t.Error(s)
		}
	}
}
