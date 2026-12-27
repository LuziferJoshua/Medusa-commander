package app

import (
	"bytes"
	"encoding/binary"
	"io"
	"path/filepath"
	"strings"
)

// videoWhy sieht in ein Video ohne Bild hinein und sagt, was ihm fehlt. "" = nichts Auffälliges.
func videoWhy(path string) string {
	f, err := openAny(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	switch f.(type) {
	case *lxFile, io.Seeker:
	default: // aus einem Image: nicht erst alles auspacken
		return ""
	}
	s, err := craftOpen(f, "", 0)
	if err != nil {
		return ""
	}
	if s.size == 0 {
		return "Die Datei ist leer (0 Byte)"
	}
	head := s.part(0, 64<<10)
	if len(head) == 0 {
		return ""
	}
	if len(bytes.TrimLeft(head, "\x00")) == 0 {
		return "Beschädigt: Am Anfang stehen nur Nullen (Download oder Kopie nie fertig geworden?)"
	}
	if t := strings.ToLower(string(bytes.TrimLeft(head[:min(len(head), 512)], "\xef\xbb\xbf \t\r\n"))); strings.HasPrefix(t, "<!doctype") || strings.HasPrefix(t, "<html") {
		return "Das ist eine Webseite, kein Video (Download fehlgeschlagen)"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".3gp", ".3g2", ".f4v":
	default:
		return ""
	}
	// MP4 besteht aus Teilen: Länge, Name, Inhalt. Ohne „moov“ weiß niemand, wo die Bilder liegen.
	moov, known := false, false
	for at, n := int64(0), 0; at < s.size && n < 5000; n++ {
		h := s.part(at, 16)
		if len(h) < 8 {
			break
		}
		size, name := int64(binary.BigEndian.Uint32(h)), string(h[4:8])
		if size == 1 && len(h) == 16 {
			size = int64(binary.BigEndian.Uint64(h[8:]))
		}
		switch name {
		case "ftyp", "moov", "mdat", "free", "skip", "wide", "uuid", "moof", "sidx", "styp", "mfra", "udta", "meta", "pnot", "emsg", "pdin":
			known = true
		default:
			if !known {
				return "" // vielleicht nur eine falsche Endung
			}
			if !moov {
				return "Beschädigt: Mitten im Video fehlen Daten"
			}
			return ""
		}
		moov = moov || name == "moov"
		if size == 0 { // bis zum Ende
			break
		}
		if size < 8 {
			break
		}
		if at+size > s.size {
			return "Unvollständig: Es fehlen " + human(at+size-s.size) + " am Ende (Download abgebrochen?)"
		}
		at += size
	}
	if known && !moov {
		return "Unvollständig: Das Inhaltsverzeichnis des Videos fehlt (Download oder Aufnahme abgebrochen?)"
	}
	return ""
}
