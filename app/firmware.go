package app

import (
	"path/filepath"
	"regexp"
	"strings"
)

const kindFirm = "BIOS & Firmware"

// firmExt: Endungen, die es fast nur bei BIOS-Dateien und Gerätesoftware gibt.
var firmExt = setOf(".cap", ".rom", ".bio", ".fd", ".fw", ".uf2", ".hex", ".ihex", ".eep", ".srec", ".s19", ".mcs", ".dfu", ".trx", ".chk", ".upd", ".frm", ".swu",
	".wph", ".ami", ".ffs", ".efi", ".ubi", ".squashfs", ".sysupgrade", ".pup", ".kdz", ".pac", ".ozip")

// firmWords: So heißt die Datei oder ihr Ordner, wenn die Endung allein nichts sagt.
var firmWords = regexp.MustCompile(`bios|uefi|firmware|marlin|klipper|tasmota|esphome|openwrt|dd-wrt|bootloader|(^|[^a-z])(fw|esp32|esp8266|stm32|bootrom)([^a-z]|$)`)

// Gigabyte zählt in der Endung (B550.F13), MSI hängt die Version an (E7C91AMS.1A0), ASRock
// nimmt Ziffern (B45MP4.50).
var (
	firmGiga = regexp.MustCompile(`\.f\d{1,2}[a-z]?$`)
	firmMSI  = regexp.MustCompile(`^e7[0-9a-f]{3}[a-z0-9]*\.[0-9a-z]{3}$`)
	firmNum  = regexp.MustCompile(`\.\d{2}[a-z]?$`)
	firmBin  = setOf(".bin", ".dat", "", ".elf", ".update")
)

// isFirmware: rel mit Ordner, sonst nichts anderes erkannt.
func isFirmware(rel string) bool {
	l := strings.ToLower(filepath.ToSlash(rel))
	name := l[strings.LastIndexByte(l, '/')+1:]
	x := filepath.Ext(name)
	if firmExt[x] || firmMSI.MatchString(name) {
		return true
	}
	dir := strings.TrimSuffix(l[:len(l)-len(name)], "/")
	if hint := firmWords.MatchString(name) || firmWords.MatchString(dir[strings.LastIndexByte(dir, '/')+1:]); !hint {
		return false
	}
	return firmBin[x] || firmGiga.MatchString(name) || firmNum.MatchString(name)
}

// biosImage: Ist diese .bin von innen der Inhalt eines BIOS-Chips?
func biosImage(path string, size int64) bool {
	if size < 64<<10 || size > 64<<20 || size&(size-1) != 0 || !strings.EqualFold(filepath.Ext(path), ".bin") {
		return false
	}
	f, err := rdOpen(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 48)
	if n, _ := f.ReadAt(b, 0); n == 48 && (string(b[16:20]) == "\x5A\xA5\xF0\x0F" || string(b[40:44]) == "_FVH") { // Intel, UEFI
		return true
	}
	n, _ := f.ReadAt(b[:1], size-16) // hier fängt der Prozessor an: ein Sprung
	return n == 1 && (b[0] == 0xEA || b[0] == 0xE9)
}
