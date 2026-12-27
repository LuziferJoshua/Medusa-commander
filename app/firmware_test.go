package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFirmware(t *testing.T) {
	for n, want := range map[string]string{
		"D/ROG-STRIX-B550-F.CAP": kindFirm, "D/BIOS/B550AORUS.F13": kindFirm, "D/E7C91AMS.1A0": kindFirm, "D/bios b450/B45MP4.50": kindFirm,
		"D/pico.uf2": kindFirm, "D/marlin-ender3.bin": kindFirm, "D/firmware/skr.bin": kindFirm, "D/fw_1.2.bin": kindFirm, "D/esp32-cam.bin": kindFirm,
		"D/spiel.bin": sortOther, "D/daten.dat": sortOther, "D/notiz.50": sortOther, "D/firmware/anleitung.pdf": pdfDir, "D/BIOS/foto.jpg": "Bilder",
	} {
		if g := sortKindPC(n); g != want {
			t.Error(n, g, want)
		}
	}
	for x := range firmExt {
		if k := sortKindPC("D/x" + x); k != kindFirm {
			t.Error(x, k)
		}
	}
	src := t.TempDir()
	chip, junk := make([]byte, 1<<20), make([]byte, 1<<20)
	copy(chip[16:], "\x5A\xA5\xF0\x0F")
	os.WriteFile(filepath.Join(src, "dump.bin"), chip, 0o644)
	os.WriteFile(filepath.Join(src, "daten.bin"), junk, 0o644)
	j := &sortJob{src: []source{{path: src}}, target: t.TempDir(), levels: []string{"art"}, cat: catNone, off: map[string]bool{}}
	p, f, err := j.plan(func() bool { return false }, func(string) {})
	if err != nil || len(p.files) != 1 || filepath.Base(filepath.Dir(p.files[0].dst)) != kindFirm || f.other != 1 {
		t.Error(err, p.files, f)
	}
}
