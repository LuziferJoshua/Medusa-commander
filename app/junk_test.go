package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestJunk(t *testing.T) {
	base := t.TempDir()
	put := func(p string) {
		f := filepath.Join(base, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte("x"), 0o644)
	}
	want := []string{"$ Rechnungen/r.jpg", "Bilder/Windows/ich.jpg", "Programme/meins.jpg", "Urlaub/a.jpg", "Windows.old/Users/b.jpg"}
	for _, p := range want {
		put(p)
	}
	for _, p := range []string{"Urlaub/a.ico", "Urlaub/._a.jpg", "Sicherung/C/Windows/System32/x.png", "Sicherung/C/Windows/Web/y.jpg", "Sicherung/C/Program Files/z.png",
		"Sicherung/C/ProgramData/z.png", "Alt/Programme/Gemeinsame Dateien/q.gif", "$Recycle.Bin/r.jpg", "Alt/$WinREAgent/r.jpg", "Intel/i.png", "NVIDIA/n.png", "Windows/w.jpg", "Nutzer/AppData/Local/c.png"} {
		put(p)
	}
	var got []string
	walkMedia(base, true, nil, func(full string, d fs.DirEntry) {
		if f, ok := idxEntry(base, full, d); ok {
			got = append(got, filepath.ToSlash(f.Rel))
		}
		if idxSkipped(base, filepath.Dir(full)) {
			t.Error("Regeln verschieden:", full)
		}
	})
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Error(got)
	}
	if sysFile("Folder.jpg", false) || !sysFile("AlbumArtSmall.jpg", true) || sysFile("IMG_1.jpg", true) {
		t.Error("sysFile")
	}

	var l []mtpEntry
	for _, p := range []string{"sdcard/DCIM/a.jpg", "sdcard/DCIM/.thumbnails/1.jpg", "sdcard/DCIM/.trashed-17-a.jpg", "sdcard/Android/data/com.spiel/t.png", "sdcard/Android/media/com.whatsapp/WhatsApp/Media/b.jpg",
		"sdcard/WhatsApp/Media/.Statuses/c.jpg", "storage/1234-ABCD/Android/data/x/d.png", "storage/1234-ABCD/Fotos/e.jpg", "sdcard/Apps/f.ico"} {
		l = append(l, mtpEntry{name: filepath.Base(p), path: "adb://SER/" + p})
	}
	var n []string
	for _, e := range adbMedia(l, "img") {
		n = append(n, e.name)
	}
	if fmt.Sprint(n) != "[a.jpg b.jpg c.jpg e.jpg]" {
		t.Error(n)
	}
}
