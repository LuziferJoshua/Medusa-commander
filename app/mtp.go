package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Umschaltbar: MEDUSA_MTPSIM=1 liefert ein simuliertes Handy (zum Testen der
// Oberfläche ohne echtes Gerät). Sonst der echte Zugriff über die Windows-Shell.
func mtpSimOn() bool { return os.Getenv("MEDUSA_MTPSIM") != "" }

func mtpDevices() []driveInfo {
	if mtpSimOn() {
		return simDevices()
	}
	return mtpDevicesReal()
}

func mtpList(path string) ([]mtpEntry, error) {
	if mtpSimOn() {
		return simList(path), nil
	}
	return mtpListReal(path)
}

// mtpSpace liefert Belegung und Kapazität eines MTP-Speichers aus der
// Laufwerksinfo, nicht durch Aufsummieren der Dateien.
func mtpSpace(path string) (used, capB int64, ok bool) {
	if mtpSimOn() {
		return 265 << 20, 1 << 30, true // Sim: fester Wert für den Fortschrittstest
	}
	return mtpSpaceReal(path)
}

func mtpUsedBytes(path string) (int64, bool) {
	u, _, ok := mtpSpace(path)
	return u, ok
}

// ---- Simulierter MTP-Gerätebaum (nur für Tests der Oberfläche) ----

func simDevices() []driveInfo {
	dev := "Pixel 7 (Sim)"
	var out []driveInfo
	for _, m := range simList(mtpPrefix + dev) { // je Speicher ein eigener Eintrag
		if m.dir {
			out = append(out, driveInfo{root: mtpPrefix + dev + `\` + m.name, label: dev + " · " + m.name, kind: "MTP"})
		}
	}
	if len(out) == 0 {
		out = []driveInfo{{root: mtpPrefix + dev, label: dev, kind: "MTP"}}
	}
	return out
}

func simDir(n string) mtpEntry { return mtpEntry{name: n, dir: true} }
func simFile(n string, mb float64) mtpEntry {
	return mtpEntry{name: n, size: int64(mb * 1024 * 1024), mtime: time.Now().Add(-48 * time.Hour)}
}

var simTree = map[string][]mtpEntry{
	"": {simDir("Interner Speicher"), simDir("SD-Karte")},
	"Interner Speicher": {
		simDir("DCIM"), simDir("Download"), simDir("Documents"), simDir("Music"),
		simDir("Pictures"), simDir("WhatsApp"), simDir("Android"),
		simFile("selfie.jpg", 2.4), simFile("notiz.txt", 0.001),
	},
	"Interner Speicher/DCIM":             {simDir("Camera"), simDir("Screenshots")},
	"Interner Speicher/DCIM/Camera":      {simFile("IMG_20240101_101500.jpg", 3.1), simFile("IMG_20240102_140200.jpg", 2.8), simFile("VID_20240103_0001.mp4", 48.0)},
	"Interner Speicher/DCIM/Screenshots": {simFile("Screenshot_2024-01-05.png", 1.2)},
	"Interner Speicher/Download":         {simFile("rechnung.pdf", 0.3), simFile("lied.mp3", 5.4), simFile("app.apk", 22.0)},
	"Interner Speicher/Documents":        {simFile("brief.docx", 0.08), simFile("tabelle.xlsx", 0.2)},
	"Interner Speicher/Music":            {simFile("track01.mp3", 7.1), simFile("track02.mp3", 6.3)},
	"Interner Speicher/Pictures":         {simFile("bild1.jpg", 1.9), simFile("bild2.jpg", 2.2)},
	"Interner Speicher/WhatsApp":         {simDir("Media")},
	"Interner Speicher/WhatsApp/Media":   {simDir("WhatsApp Images"), simDir("WhatsApp Video"), simDir("WhatsApp Audio")},
	"SD-Karte":                           {simDir("Backup"), simFile("archiv.zip", 512.0)},
	"SD-Karte/Backup":                    {simFile("kontakte.vcf", 0.05)},
}

func simList(path string) []mtpEntry {
	key := strings.Join(mtpSegments(path), "/")
	return simTree[key]
}

// Virtuelle MTP-Pfade: "mtp:\<Gerätename>\<Ordner>\<Unterordner>".
// Handys/Tablets erscheinen so neben den Laufwerksbuchstaben, obwohl sie unter
// Windows keinen Buchstaben bekommen (Zugriff über die Windows-Shell/MTP).
const mtpPrefix = `mtp:\`

func mtpIsPath(p string) bool { return strings.HasPrefix(p, mtpPrefix) }

// psQuote: PowerShell-Einzelquote.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func mtpDeviceName(p string) string {
	r := strings.TrimPrefix(p, mtpPrefix)
	if i := strings.IndexByte(r, '\\'); i >= 0 {
		return r[:i]
	}
	return r
}

// mtpSegments: die Ordnerkette unter dem Gerät (ohne Gerätename).
func mtpSegments(p string) []string {
	r := strings.Trim(strings.TrimPrefix(p, mtpPrefix), `\`)
	parts := strings.Split(r, `\`)
	if len(parts) <= 1 {
		return nil
	}
	out := parts[1:]
	// leere Teile entfernen
	res := out[:0]
	for _, s := range out {
		if s != "" {
			res = append(res, s)
		}
	}
	return res
}

func mtpJoin(p, name string) string { return strings.TrimRight(p, `\`) + `\` + name }

func mtpParent(p string) (string, bool) {
	r := strings.TrimRight(strings.TrimPrefix(p, mtpPrefix), `\`)
	if i := strings.LastIndexByte(r, '\\'); i >= 0 {
		return mtpPrefix + r[:i], true
	}
	return computerPath, true // Gerätewurzel -> Computer-Ansicht
}

// mtpEntry ist ein Eintrag (Datei/Ordner) auf einem MTP-Gerät.
type mtpEntry struct {
	name  string
	dir   bool
	size  int64
	mtime time.Time
	path  string // nur bei Sammelansichten: der echte, tiefe Gerätepfad
}

// Sammelordner (virtuell): alle Dateien eines Typs über den ganzen Speicher.
var aggDefs = []struct{ label, id string }{
	{"★ Alle Bilder", "img"},
	{"★ Alle Videos", "vid"},
	{"★ Alle Audios", "aud"},
	{"★ Alle Dokumente", "doc"},
	{"★ Alle PDFs", "pdf"},
	{"★ Alle Archive", "arc"},
}

var aggExt = map[string]map[string]bool{
	"img": setOf(".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".heic", ".heif", ".dng", ".tif", ".tiff",
		".jpe", ".jfif", ".jps", ".mpo", ".pns", ".avif", ".jxl", ".hif", ".heics", ".heifs", ".avci", ".wbmp", ".svg", ".psd", ".insp",
		".raw", ".arw", ".cr2", ".cr3", ".nef", ".orf", ".rw2", ".raf", ".srw", ".pef", ".gpr"),
	"vid": setOf(".mp4", ".mkv", ".mov", ".avi", ".3gp", ".webm", ".m4v", ".wmv", ".flv", ".mts",
		".m2ts", ".ts", ".mpg", ".mpeg", ".vob", ".m2v", ".mod", ".tod", ".vro", ".divx", ".ogv", ".rm", ".rmvb", ".dv", ".f4v", ".3g2", ".asf",
		".3gpp", ".3gpp2", ".3gp2", ".mp4v", ".mpg4", ".mpe", ".m2t", ".qt", ".mp", ".h263", ".h264", ".h265", ".hevc", ".264", ".265", ".insv", ".lrv", ".mxf", ".k3g", ".skm", ".amv", ".mjpg", ".mjpeg", ".ogm"),
	"aud": setOf(".mp3", ".m4a", ".aac", ".wav", ".ogg", ".opus", ".flac", ".amr", ".wma", ".mid",
		".aiff", ".aif", ".ape", ".mka", ".m4b", ".ac3", ".wv", ".mpc", ".ra", ".au", ".dsf", ".alac",
		".3ga", ".awb", ".qcp", ".caf", ".oga", ".spx", ".m4r", ".m4p", ".mp2", ".midi", ".imy", ".xmf", ".mxmf", ".mmf", ".rtttl", ".rtx", ".ota", ".aa", ".aax", ".dff", ".tta", ".weba", ".m3u", ".m3u8", ".pls"),
	"doc": setOf(".pdf", ".txt", ".rtf", ".doc", ".docx", ".odt", ".md", ".xls", ".xlsx", ".ods", ".ppt", ".pptx", ".csv", ".epub",
		".docm", ".dot", ".dotx", ".xlsm", ".pps", ".ppsx", ".odp", ".pages", ".numbers", ".key", ".html", ".htm", ".mht", ".eml", ".msg", ".mobi", ".azw", ".azw3", ".fb2", ".djvu", ".xps", ".hwp", ".wps"),
	"pdf": setOf(".pdf"),
	"arc": setOf(".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zipx", ".cab", ".apk",
		".zst", ".lz", ".lz4", ".lzma", ".z", ".tbz", ".tbz2", ".txz", ".tzst", ".arj", ".lzh", ".lha", ".ace", ".sit", ".sitx", ".alz", ".egg"),
}

func setOf(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func aggIDof(label string) string {
	for _, a := range aggDefs {
		if a.label == label {
			return a.id
		}
	}
	return ""
}

// aggType erkennt, ob ein Pfad eine Sammelansicht ist (letztes Segment).
func aggType(path string) (scanRoot, id string) {
	segs := mtpSegments(path)
	if len(segs) == 0 {
		return "", ""
	}
	if id = aggIDof(segs[len(segs)-1]); id == "" {
		return "", ""
	}
	root, _ := mtpParent(path)
	return root, id
}

// loadMtp füllt das Panel mit dem Inhalt eines MTP-Ordners (über die Shell).
func (p *panel) loadMtp(path, focus string) error {
	if root, id := aggType(path); id != "" { // Sammelansicht (Alle Bilder/Videos/Audios)
		return p.loadMtpAgg(path, root, id, focus)
	}
	if list, ok := phoneList(path); ok && phoneHere(mtpDeviceName(path)) { // schon einmal gelesen: sofort zeigen
		p.fillMtp(path, list, focus)
		return nil
	}
	list, err := mtpList(path)
	if err != nil {
		return err
	}
	p.fillMtp(path, list, focus)
	return nil
}

func (p *panel) fillMtp(path string, list []mtpEntry, focus string) {
	p.path = path
	p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
	for _, m := range list {
		e := entry{name: m.name, dir: m.dir, mtime: m.mtime}
		if m.dir {
			e.size = -1
		} else {
			e.size = m.size
		}
		p.entries = append(p.entries, e)
	}
	p.order()
	// Sonderansicht an der Speicher-Wurzel: Schnellzugriffe auf Medien-/
	// Messenger-Ordner (wie beim Windows-Laufwerk), oben angepinnt.
	if len(mtpSegments(path)) <= 1 {
		q := append([]entry{copyAllEntry()}, mtpQuickEntries(path, list)...)
		ins := 1 // nach ".."
		p.entries = append(p.entries[:ins:ins], append(q, p.entries[ins:]...)...)
	}
	p.cur, p.top = min(p.cur, max(len(p.entries)-1, 0)), 0
	p.focus(focus)
}

// loadMtpAgg sammelt rekursiv alle Dateien eines Typs über den Speicher und
// zeigt sie als flache Liste – standardmäßig nach Zeit sortiert.
func (p *panel) loadMtpAgg(path, scanRoot, id, focus string) error {
	var files []mtpEntry
	if mtpSimOn() {
		files = simAggregate(scanRoot, id)
	} else if _, _, ok := phoneAge(scanRoot); ok {
		files = phoneFiles(scanRoot, id)
	} else {
		return errors.New("Das Handy ist noch nicht eingelesen.")
	}
	p.path = path
	p.setSort("time") // zeitliche Abfolge, neueste zuerst (mit Klick auf die Spaltenköpfe umstellbar)
	p.entries = []entry{{name: "..", dir: true, up: true, size: -1}}
	for _, m := range files {
		p.entries = append(p.entries, entry{name: m.name, size: m.size, mtime: m.mtime, path: m.path})
	}
	head, list := p.banded(id, p.entries[1:])
	p.entries = append(p.entries[:1:1], list...)
	p.order()
	p.entries = slices.Insert(p.entries, 1, head)
	p.cur, p.top = 0, 0
	p.focus(focus)
	return nil
}

func simAggregate(scanRoot, id string) []mtpEntry {
	exts := aggExt[id]
	dev := mtpDeviceName(scanRoot)
	start := strings.Join(mtpSegments(scanRoot), "/")
	var out []mtpEntry
	var walk func(key string)
	walk = func(key string) {
		for _, m := range simTree[key] {
			child := m.name
			if key != "" {
				child = key + "/" + m.name
			}
			if m.dir {
				walk(child)
			} else if exts[strings.ToLower(filepath.Ext(m.name))] {
				full := mtpPrefix + dev + `\` + strings.ReplaceAll(child, "/", `\`)
				out = append(out, mtpEntry{name: m.name, size: m.size, mtime: m.mtime, path: full})
			}
		}
	}
	walk(start)
	return out
}

// mtpCategories: Medien-/Messenger-Kategorien mit möglichen Ordnernamen
// (Android-Geräte benennen das unterschiedlich).
var mtpCategories = []struct {
	label string
	names []string
}{
	{"Kamera (DCIM)", []string{"DCIM"}},
	{"Bilder", []string{"Pictures", "Bilder", "Gallery", "Galerie", "Images"}},
	{"Downloads", []string{"Download", "Downloads"}},
	{"Musik", []string{"Music", "Musik", "Audio"}},
	{"Videos/Filme", []string{"Movies", "Videos", "Video", "Filme"}},
	{"Dokumente", []string{"Documents", "Dokumente", "Dokument"}},
	{"WhatsApp", []string{"WhatsApp", "WhatsApp Media"}},
	{"Telegram", []string{"Telegram"}},
	{"Signal", []string{"Signal"}},
}

// mtpQuickEntries baut die Schnellzugriffe aus den bereits geladenen Einträgen
// des aktuellen Ordners (Speicher-Wurzel) – mehrere mögliche Ordnernamen je
// Kategorie, nur vorhandene werden verlinkt. Kein zusätzlicher Gerätezugriff.
func mtpQuickEntries(curPath string, list []mtpEntry) []entry {
	return buildQuick(curPath, list, mtpJoin)
}

// buildQuick baut die Schnellzugriffe (Medien-/Messenger-Ordner, WhatsApp-Medien,
// virtuelle Sammelordner) – gemeinsam für MTP und ADB, nur die Pfad-Verknüpfung
// (join) unterscheidet sich.
func buildQuick(curPath string, list []mtpEntry, join func(a, b string) string) []entry {
	have := map[string]string{} // Kleinschreibung -> echter Name
	for _, m := range list {
		if m.dir {
			have[strings.ToLower(m.name)] = m.name
		}
	}
	var out []entry
	for _, c := range mtpCategories {
		for _, nm := range c.names {
			if actual, ok := have[strings.ToLower(nm)]; ok {
				out = append(out, entry{name: "» " + c.label, dir: true, quick: true,
					path: join(curPath, actual), size: -1})
				break
			}
		}
	}
	if wa, ok := have["whatsapp"]; ok {
		media := join(join(curPath, wa), "Media")
		out = append(out,
			entry{name: "» WhatsApp-Bilder", dir: true, quick: true, path: join(media, "WhatsApp Images"), size: -1},
			entry{name: "» WhatsApp-Videos", dir: true, quick: true, path: join(media, "WhatsApp Video"), size: -1},
			entry{name: "» WhatsApp-Audio", dir: true, quick: true, path: join(media, "WhatsApp Audio"), size: -1},
			entry{name: "» WhatsApp-Sprachnachrichten", dir: true, quick: true, path: join(media, "WhatsApp Voice Notes"), size: -1},
		)
	}
	for _, a := range aggDefs {
		out = append(out, entry{name: a.label, dir: true, quick: true, path: join(curPath, a.label), size: -1})
	}
	return out
}
