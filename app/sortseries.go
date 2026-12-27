package app

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Serien: Videos, die gleich heißen und sich nur in der Nummer unterscheiden, kommen beim
// Sortieren in einen Ordner mit dem Namen der Serie.

const seriesDir = "Serien"

// seriesRoot: der Ordner, in dem die Serien liegen. Ist das Ziel schon einer, geht es dort
// weiter, sonst entstünde Serien in Serien.
func (j *sortJob) seriesRoot() string { return j.videoRoot(seriesDir) }

func (j *sortJob) videoRoot(sub string) string {
	if j.only != "" {
		switch b := filepath.Base(j.target); {
		case strings.EqualFold(b, sub):
			return j.target
		case strings.EqualFold(b, "Videos"):
			return filepath.Join(j.target, sub)
		}
	}
	return filepath.Join(j.target, "Videos", sub)
}

var (
	// Eindeutig eine Folge, auch wenn nur eine da ist.
	reEpisode = regexp.MustCompile(`(?i)(?:^|[^\pL\d])(?:s\d{1,2} ?[/-]? ?e\d{1,3}|\d{1,2}x\d{2,3}(?:$|[^\pL\d])|(?:staffel|season|folge|episode|ep) ?\.? ?\d{1,4}(?:$|[^\pL\d])|\d{1,4}\. ?(?:folge|staffel|episode))`)
	reNumber  = regexp.MustCompile(`\d+`)
	reQuality = regexp.MustCompile(`(?i)(?:^|[ (\[-])(?:2160p|1080[pi]|720p|576p|480p|4k|uhd|hdr|x ?26[45]|h ?26[45]|hevc|xvid|divx|bluray|blu-ray|bdrip|brrip|web-?dl|web-?rip|hdtv(?:rip)?|dvd-?rip|german dl|ac3)(?:$|[ )\]-])`)
	reTag     = regexp.MustCompile(`\[[^\]]*\]|\{[^}]*\}`)
	reCopy    = regexp.MustCompile(`(?i)(?: ?\(\d{1,2}\)| - kopie| - copy)+$`)
	reSeason  = regexp.MustCompile(`(?i)^(?:staffel|season|s) ?\d{1,2}$|^\d{1,2}\. staffel$`)
	reSpaces  = regexp.MustCompile(` {2,}`)
)

// seriesDull: So nennen Kameras, Handys und Programme ihre Videos. Das ist kein Titel.
var seriesDull = setOf("vid", "video", "videos", "img", "image", "mov", "mvi", "dsc", "dscn", "dscf", "pxl", "clip", "film", "filme", "movie", "gopr", "dji",
	"capture", "captures", "aufnahme", "bildschirmaufnahme", "bildschirmvideo", "screen", "screenrecorder", "recorder", "recording", "whatsapp", "signal", "telegram", "snapchat", "tiktok",
	"facebook", "instagram", "youtube", "messenger", "received", "inshot", "track", "titel", "title", "vts", "record", "rec", "cam", "camera", "kamera", "stream", "untitled",
	"unbenannt", "sequence", "sequenz", "trim", "sam", "sany", "pict", "datei", "file", "download", "downloads", "videoplayback", "test", "intro", "neu", "neues", "neuer", "ordner", "the", "der", "die", "das", "und",
	"teil", "part", "folge", "episode", "staffel", "season", "slomo", "zeitraffer", "timelapse", "copy", "kopie", "export", "ohne", "mah", "lrv", "gif", "ezgif", "animation")

// seriesTitle macht aus dem Anfang eines Namens einen Ordnernamen, "" = kein Titel.
func seriesTitle(s string) string {
	s = strings.TrimRight(reSpaces.ReplaceAllString(reTag.ReplaceAllString(s, " "), " "), " -–,;:(+#&/")
	s = strings.TrimLeft(s, " -–,;:)+#&/")
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(w)) >= 3 && !seriesDull[w] {
			return sanitizeName(s)
		}
	}
	return ""
}

func seriesYear(s string) bool { return len(s) == 4 && (s[:2] == "19" || s[:2] == "20") }

type seriesName struct {
	sure       string // Titel, eindeutig eine Folge
	same, rest string // sonst: gleich bis auf die letzte Nummer → Titel in rest
	sameNo     string
	front      string // Titel vor der ersten Nummer, danach steht noch etwas
	frontNo    string
}

func seriesRead(path string) (n seriesName) {
	base := filepath.Base(path)
	s := strings.TrimSuffix(base, filepath.Ext(base))
	s = strings.Map(func(r rune) rune {
		if r == '_' || r == '.' && !strings.Contains(s, " ") {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(reCopy.ReplaceAllString(reSpaces.ReplaceAllString(s, " "), ""))
	if at := reEpisode.FindStringIndex(s); at != nil {
		if n.sure = seriesTitle(s[:at[0]]); n.sure == "" && at[0] < 3 { // „S01E02.mkv“: Der Ordner sagt, welche Serie
			dir := filepath.Dir(path)
			if reSeason.MatchString(filepath.Base(dir)) {
				dir = filepath.Dir(dir)
			}
			n.sure = seriesTitle(filepath.Base(dir))
		}
		return n
	}
	s = strings.TrimSpace(reTag.ReplaceAllString(s, " "))
	if at := reQuality.FindStringIndex(s); at != nil && at[0] > 0 {
		s = strings.TrimSpace(s[:at[0]])
	}
	var nums [][]int
	for _, at := range reNumber.FindAllStringIndex(s, -1) {
		switch x := s[at[0]:at[1]]; {
		case len(x) > 4: // Datum, Uhrzeit oder Kennung: aus einer Kamera oder App
			return n
		case !seriesYear(x):
			nums = append(nums, at)
		}
	}
	if len(nums) == 0 {
		return n
	}
	at := nums[len(nums)-1]
	n.sameNo = strings.TrimLeft(s[at[0]:at[1]], "0")
	n.same = strings.ToLower(s[:at[0]] + "#" + s[at[1]:])
	if n.rest = seriesTitle(cutPart(s[:at[0]])); n.rest == "" {
		n.rest = seriesTitle(s[at[1]:])
	}
	at = nums[0]
	if n.front = seriesTitle(cutPart(s[:at[0]])); strings.TrimSpace(s[at[1]:]) == "" {
		n.front = ""
	}
	n.frontNo = strings.TrimLeft(s[at[0]:at[1]], "0")
	return n
}

// cutPart nimmt „Teil“ und Ähnliches vor der Nummer weg.
func cutPart(s string) string {
	t := strings.TrimRight(s, " .-(#")
	for _, w := range []string{"teil", "part", "kapitel", "nr", "vol", "pt"} {
		if k := len(t) - len(w); k > 0 && strings.EqualFold(t[k:], w) && t[k-1] == ' ' {
			return t[:k]
		}
	}
	return s
}

// seriesKey: „Die.Simpsons“ und „die simpsons“ sind dieselbe Serie.
func seriesKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// findSeries ordnet Videos ihrer Serie zu. have: Ordner, die es im Ziel schon gibt.
func findSeries(paths, have []string) map[string]string {
	names := map[string]string{} // Schlüssel → Ordnername
	for _, h := range have {
		names[seriesKey(h)] = h
	}
	folder := func(title string) string {
		k := seriesKey(title)
		if names[k] == "" {
			names[k] = title
		}
		return names[k]
	}
	out := map[string]string{}
	type group struct {
		title string
		nos   map[string]bool
		paths []string
	}
	same, front := map[string]*group{}, map[string]*group{}
	add := func(m map[string]*group, key, title, no, path string) {
		g := m[key]
		if g == nil {
			g = &group{title: title, nos: map[string]bool{}}
			m[key] = g
		}
		g.nos[no] = true
		g.paths = append(g.paths, path)
	}
	for _, p := range paths {
		n := seriesRead(p)
		if n.sure != "" {
			out[p] = folder(n.sure)
			continue
		}
		if n.rest != "" {
			add(same, n.same, n.rest, n.sameNo, p)
		}
		if n.front != "" {
			add(front, seriesKey(n.front), n.front, n.frontNo, p)
		}
	}
	take := func(m map[string]*group, least int) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys) // sonst hinge der Name vom Zufall ab
		for _, k := range keys {
			g := m[k]
			if len(g.nos) < least && names[seriesKey(g.title)] == "" {
				continue
			}
			for _, p := range g.paths {
				if out[p] == "" {
					out[p] = folder(g.title)
				}
			}
		}
	}
	take(same, 2)
	take(front, 3)
	return out
}
