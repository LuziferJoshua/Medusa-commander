package app

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

// Jeder Menüpunkt hat eine Erklärung, und jede Erklärung gehört zu einem Punkt.
func TestMenuHelpAll(t *testing.T) {
	a := &app{p: [2]*panel{{path: t.TempDir()}, {path: t.TempDir()}}}
	used := map[string]bool{}
	see := func(s string) {
		h := menuHelp(s)
		if h == "" {
			t.Errorf("ohne Erklärung: %q", s)
		}
		if strings.Contains(h, "  ") || !strings.HasSuffix(h, ".") {
			t.Errorf("Text zu %q: %q", s, h)
		}
		for k, v := range menuHelps {
			if v == h && strings.HasPrefix(strings.TrimSpace(s), k) {
				used[k] = true
			}
		}
	}
	for _, on := range []bool{false, true} {
		a.cfg.AutoCopy, a.cfg.NoDoneSound, a.cfg.NoIndex, a.cfg.NoAudioPrev, a.cfg.NoVideoSound = on, on, on, on, on
		names, menus := a.menus()
		for i, n := range names {
			see(n)
			for _, it := range menus[i] {
				if it.run != nil {
					see(it.text)
					see(" " + it.text + " ") // so stehen sie unter F2
				}
			}
		}
	}
	for _, s := range []string{"Neuer Ordner ...", "Aktualisieren", "Öffnen", `Kopieren  → F:\Bilder`, `Verschieben → F:\Bilder`,
		"Umbenennen", "E-Mail-Anhang (Standardprogramm)", "Alles wieder normal", "✓ Typ", "  Datum"} {
		see(s)
	}
	see(salvMenu)
	see(onlyMenu)
	see("  Alle Dateien (12)")
	for i, b := range pixBands {
		see(bandText(b))
		if i < len(sizeBands) {
			see("● " + bandText(sizeBands[i]))
		}
	}
	for k := range menuHelps {
		if !used[k] && !(slowEdition && strings.HasPrefix(k, "Windows-Defender")) {
			t.Errorf("Erklärung ohne Menüpunkt: %q", k)
		}
	}
	if menuHelp(" C:  System  SSD  20 GB frei von 200 GB") != "" || menuHelp(`Bilder\Kopierliste.txt`) != "" {
		t.Error("Erklärung für etwas, das kein Menüpunkt ist")
	}
}

// Die Erklärung verdeckt nie die Zeile unter der Maus und bleibt im Bild. Ist
// neben dem Menü Platz, verdeckt sie auch vom Menü nichts.
func TestBubbleBeside(t *testing.T) {
	long := strings.Repeat("Ein langer Satz zum Erklären. ", 14)
	for _, scr := range [][2]int{{80, 25}, {100, 37}, {160, 50}, {240, 67}} {
		w, h := scr[0], scr[1]
		for _, keep := range []rect{{3, 0, 40, 19}, {w - 45, 0, 42, 19}, {w/2 - 38, 2, 76, h - 6}, {w/2 - 38, h/2 - 6, 76, 12}, {w/2 - 20, 0, 40, 14}} {
			for my := keep.y + 1; my < keep.y+keep.h-1; my++ {
				for _, text := range []string{"Kurz.", menuHelps["Kopieren:"], long} {
					l, b := bubbleBeside(w, h, keep, my, text)
					if b.x < 0 || b.y < 0 || b.x+b.w > w || b.y+b.h > h {
						t.Fatal("außerhalb", scr, keep, my, b)
					}
					if my >= b.y && my < b.y+b.h && b.hits(keep) {
						t.Fatal("verdeckt die Zeile", scr, keep, my, b)
					}
					if (w-keep.x-keep.w-1 >= 52 || keep.x-1 >= 52) && b.h < h-2 && b.hits(keep) {
						t.Fatal("verdeckt das Menü trotz Platz", scr, keep, my, b)
					}
					for _, s := range l {
						if runewidth.StringWidth(s) > b.w-4 {
							t.Fatal("zu breit", s)
						}
					}
				}
			}
		}
	}
}
