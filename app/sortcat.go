package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// „Nach Medienkategorie ordnen“: Bilder/Kamera-Bilder/2024 statt Bilder/2024.
// Woher eine Datei stammt, zeigen ihr Ordner am Handy und ihr Name. Die Regeln
// gelten auch im MTP-Skript, darum nur einfache Muster, die Go und .NET gleich
// verstehen. Geprüft wird „/ordner/ordner/name“ in Kleinbuchstaben, die erste
// passende Regel gilt.

type catRule struct {
	name  string   // „Kamera“ → Kamera-Bilder
	kinds []string // nil = alle mit Kategorien
	re    *regexp.Regexp
}

// catTail: Arten mit Kategorien und wie ihre Ordner heißen.
var catTail = map[string]string{"Bilder": "Bilder", "Videos": "Videos", "Audio": "Audio", "Dokumente": "Dokumente", pdfDir: "PDFs", "Archive": "Archive"}

const catShots = "Screenshots"

var catRules = []catRule{
	{"Bildschirm", []string{"Bilder", "Videos"}, regexp.MustCompile(`screen_?-? ?shot|scrnshot|bildschirmfoto|screen_?-? ?record|screenrec|bildschirmaufn`)},
	{"KI", nil, regexp.MustCompile(`chatgpt|openai|dall[-_ .·]?e[-_ .0-9]|midjourney|gemini_generated|stable.?diffusion|ideogram|leonardo_ai|/grok|/sora[-_ /]`)},
	{"WhatsApp", nil, regexp.MustCompile(`whatsapp|/(img|vid|aud|ptt|doc)-[0-9]{8}-wa[0-9]+`)},
	{"Telegram", nil, regexp.MustCompile(`telegram`)},
	{"Signal", nil, regexp.MustCompile(`/signal/|/signal-[0-9]{4}`)},
	{"Facebook", nil, regexp.MustCompile(`facebook|/messenger/|/fb_img|/received_[0-9]+`)},
	{"Instagram", nil, regexp.MustCompile(`instagram`)},
	{"TikTok", nil, regexp.MustCompile(`tiktok`)},
	{"Snapchat", nil, regexp.MustCompile(`snapchat`)},
	{"Sprachaufnahmen", []string{"Audio"}, regexp.MustCompile(`/(recordings?|recorder|voice ?recorder|sound_?recorder|call_?rec[a-z]*|(sprach)?aufnahmen?)/`)},
	{"Klingeltöne", []string{"Audio"}, regexp.MustCompile(`/(ringtones?|alarms?|notifications?)/`)},
	{"Download", nil, regexp.MustCompile(`/downloads?/|/bluetooth/`)},
	{"Kamera", []string{"Bilder", "Videos"}, regexp.MustCompile(`/dcim/|/(open)?camera/|/kamera/|/(img|vid|pxl|mvimg)_[0-9]{8}_[0-9]{6}|/[0-9]{8}_[0-9]{6}`)},
	{"Musik", []string{"Audio"}, regexp.MustCompile(`/(music|musik)/`)},
}

func (c catRule) label(kind string) string {
	switch {
	case c.name == "Bildschirm" && kind == "Bilder":
		return catShots
	case len(c.kinds) == 1: // gibt es nur dort, der Name reicht
		return c.name
	}
	return c.name + "-" + catTail[kind]
}

// messengerOf: Kommt die Datei aus einem Messenger oder sozialen Netz? "" = nein.
func messengerOf(rel string) string {
	p := "/" + strings.ToLower(filepath.ToSlash(rel))
	for _, c := range catRules {
		switch c.name {
		case "WhatsApp", "Telegram", "Signal", "Facebook", "Instagram", "TikTok", "Snapchat":
			if c.re.MatchString(p) {
				return c.name
			}
		}
	}
	return ""
}

func catRest(kind string) string { return "Sonstige " + catTail[kind] }

// catOf: Ordner der Kategorie für die Datei rel (Pfad am Handy), "" = diese Art hat
// keine.
func catOf(rel, kind string) string {
	if catTail[kind] == "" {
		return ""
	}
	p := "/" + strings.ToLower(strings.ReplaceAll(filepath.ToSlash(rel), `\`, "/"))
	for _, c := range catRules {
		if (c.kinds == nil || slices.Contains(c.kinds, kind)) && c.re.MatchString(p) {
			return c.label(kind)
		}
	}
	return catRest(kind)
}

// catKnown: Ist name ein Kategorie-Ordner dieser Art?
func catKnown(kind, name string) bool {
	if catTail[kind] == "" {
		return false
	}
	for _, c := range catRules {
		if (c.kinds == nil || slices.Contains(c.kinds, kind)) && c.label(kind) == name {
			return true
		}
	}
	return name == catRest(kind) || name == smallDir[kind]
}

// catVars: dieselben Regeln für das MTP-Skript.
func (s *sorter) catVars() string {
	b := "$scat=@{}\n"
	if s.cat {
		for _, k := range []string{"Bilder", "Videos", "Audio", "Dokumente", pdfDir, "Archive"} {
			var l []string
			for _, c := range catRules {
				if c.kinds == nil || slices.Contains(c.kinds, k) {
					l = append(l, "@([regex]"+psQuote(c.re.String())+","+psQuote(c.label(k))+")")
				}
			}
			b += "$scat[" + psQuote(k) + "]=@(" + strings.Join(append(l, "@([regex]'',"+psQuote(catRest(k))+")"), ",") + ")\n"
		}
	}
	return b + `function Cat([string]$pl,[string]$k){
 $c=$scat[$k]; if(-not $c){ return '' }
 $q='/'+$pl.Substring($sroot.Length).Replace('\','/').TrimStart('/').ToLowerInvariant()
 foreach($e in $c){ if($e[0].IsMatch($q)){ return $e[1] } }
}
`
}

// screenShort: übliche kurze Seiten von Handy-Bildschirmen.
var screenShort = []int{540, 720, 750, 828, 1080, 1125, 1170, 1179, 1206, 1242, 1284, 1290, 1440}

// isShot: Hochformat in Bildschirmgröße und keine Angabe zur Kamera.
func isShot(path string) bool {
	f, err := os.Open(lp(path))
	if err != nil {
		return false
	}
	c, kind, err := image.DecodeConfig(f)
	f.Close()
	if err != nil || !slices.Contains(screenShort, c.Width) {
		return false
	}
	r := float64(c.Height) / float64(c.Width)
	if r < 1.75 || r > 2.4 || kind != "png" && r < 1.95 { // 16:9 machen auch Kameras
		return false
	}
	return kind == "png" || !hasCamera(path)
}

// hasCamera: Das Foto nennt den Hersteller der Kamera.
func hasCamera(path string) bool {
	b := exifPart(path)
	if len(b) < 14 {
		return false
	}
	var o binary.ByteOrder = binary.LittleEndian
	if bytes.HasPrefix(b, []byte("MM")) {
		o = binary.BigEndian
	}
	at := int64(o.Uint32(b[4:]))
	if at+2 > int64(len(b)) {
		return false
	}
	for i := range int64(o.Uint16(b[at:])) {
		e := at + 2 + 12*i
		if e+12 > int64(len(b)) {
			return false
		}
		if o.Uint16(b[e:]) == 0x010F {
			return true
		}
	}
	return false
}

// moveTo: Der Platz to (ab dst) passt nicht zu dem, wie jetzt geordnet wird. dir:
// der Ordner, in den die Datei id gehört. Ein genaueres Datum als im bisherigen
// Pfad erfindet das nicht.
func (s *sorter) moveTo(id, to string) (dir string, ok bool) {
	p := strings.Split(filepath.ToSlash(to), "/")
	kind := sortKind(id)
	if len(p) < 2 || p[0] != kind && (kind != sortApps || p[0] != sortOther) { // Programme lagen früher unter Sonstiges
		return "", false
	}
	date, had := p[1:len(p)-1], ""
	if len(date) > 0 && catKnown(kind, date[0]) {
		had, date = date[0], date[1:]
	}
	switch {
	case len(date) == 0 || len(date) == 1 && date[0] == sortNoDate:
	default:
		if _, err := time.Parse("2006", date[0]); err != nil || len(date) > 3 || len(date) > 1 && !slices.Contains(monthDE[1:], date[1]) {
			return "", false // nicht von Medusa
		}
		if len(date) == 3 {
			if _, err := time.Parse("2006-01-02", date[2]); err != nil {
				return "", false
			}
		}
	}
	date = date[:min(len(date), s.deep+1)]
	dir = kind
	if s.cat {
		c := catOf(id, kind)
		if had != "" && (had == smallDir[kind] || had == catShots && c == catRest(kind)) { // an der Datei selbst erkannt
			c = had
		}
		dir = filepath.Join(dir, c)
	}
	dir = filepath.Join(append([]string{dir}, date...)...)
	return dir, dir != filepath.Dir(filepath.FromSlash(to))
}

// layout: Kennung der jetzigen Ordnung in der Liste.
func (s *sorter) layout() string {
	if s.cat {
		return "k" + string(rune('1'+s.deep))
	}
	return "o" + string(rune('1'+s.deep))
}
