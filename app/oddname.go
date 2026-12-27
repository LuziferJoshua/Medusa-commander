package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// WhatsApp legt manche Dateien ohne Endung ab, etwa „AUD-20240101-WA0236.“. Mit dem
// Punkt am Ende kann der Explorer sie nicht löschen, und ohne Endung landen sie
// unter Sonstiges. Medusa hängt deshalb „.dat“ an und sieht beim Einsortieren
// hinein: Erkennt sie, was es ist, bekommt die Datei die richtige Endung.

var waName = regexp.MustCompile(`^(?i:AUD|PTT|IMG|VID|DOC|STK)-\d{8}-WA\d+`)

// oddName: Diesem Namen fehlt die Endung, oder Windows kommt mit ihm nicht zurecht.
func oddName(name string) bool {
	if safeFile(name) != name {
		return true
	}
	e := filepath.Ext(name)
	return waName.MatchString(name) && (e == "" || e == ".dat")
}

// goodName: der bessere Name für die Datei path, die jetzt name heißen soll.
func goodName(path, name string) string {
	if !oddName(name) {
		return name
	}
	bare := strings.TrimRight(name, ". ")
	if waName.MatchString(bare) {
		bare = strings.TrimSuffix(bare, ".dat")
	}
	if e := strings.ToLower(filepath.Ext(bare)); e != "" && (kindOf(bare) != 0 || appExt[e]) {
		return safeName(bare) // „bild.jpg.“
	}
	if e := sniffExt(path, name); e != "" && bare != "" {
		return safeName(bare + e)
	}
	return safeFile(name)
}

// sniffExt erkennt am Anfang der Datei, was sie ist, "" = unbekannt.
func sniffExt(path, name string) string {
	f, err := os.Open(lp(path))
	if err != nil {
		return ""
	}
	defer f.Close()
	h := make([]byte, 512)
	n, _ := io.ReadFull(f, h)
	h = h[:n]
	at := func(i int, s string) bool { return len(h) >= i+len(s) && string(h[i:i+len(s)]) == s }
	sound := strings.HasPrefix(strings.ToUpper(name), "AUD") || strings.HasPrefix(strings.ToUpper(name), "PTT")
	switch {
	case at(0, "OggS"):
		if bytes.Contains(h, []byte("OpusHead")) {
			return ".opus"
		}
		return ".ogg"
	case at(0, "ID3"):
		return ".mp3"
	case at(0, "#!AMR"):
		return ".amr"
	case at(0, "fLaC"):
		return ".flac"
	case at(0, "RIFF") && at(8, "WAVE"):
		return ".wav"
	case at(0, "RIFF") && at(8, "WEBP"):
		return ".webp"
	case at(4, "ftypM4A"), at(4, "ftypM4B"), at(4, "ftyp") && sound:
		return ".m4a"
	case at(4, "ftyp3g"):
		return ".3gp"
	case at(4, "ftypheic"), at(4, "ftypmif1"):
		return ".heic"
	case at(4, "ftyp"):
		return ".mp4"
	case at(0, "\xff\xd8\xff"):
		return ".jpg"
	case at(0, "\x89PNG"):
		return ".png"
	case at(0, "GIF8"):
		return ".gif"
	case at(0, "%PDF"):
		return ".pdf"
	case len(h) > 3 && h[0] == 0xff && h[1]&0xf6 == 0xf0: // ADTS
		return ".aac"
	case len(h) > 3 && h[0] == 0xff && h[1]&0xe0 == 0xe0 && h[1]&6 != 0 && h[2]>>4 != 15:
		return ".mp3"
	}
	return ""
}

// safeRel macht jeden Teil eines Dateipfades für Windows brauchbar.
func safeRel(rel string) string {
	p := strings.Split(rel, string(filepath.Separator))
	for i, s := range p {
		if s != "" {
			if p[i] = safeName(s); i == len(p)-1 {
				p[i] = safeFile(s)
			}
		}
	}
	return strings.Join(p, string(filepath.Separator))
}
