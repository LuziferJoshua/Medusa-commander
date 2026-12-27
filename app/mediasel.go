package app

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	gopath "path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// „Nur Medien“: Fotos, Videos, Musik, Dokumente, Downloads und alle Messenger.
// Entschieden wird nur nach Namen, ohne eine einzige Größe am Handy abzufragen.
// Jeder Ordner bekommt eine Art:
//
//	a  alles darin (DCIM, Musik ...), auch unbekannte Dateiformate
//	d  Downloads: jede Art in ihren eigenen Ordner am Ziel, nur der Rest bleibt hier
//	m  Messenger: alles darin, auch Chat-Sicherungen und PDFs bleiben an ihrem Platz
//	f  übriger Ordner: nur Dateien mit bekannter Endung
//	s  auslassen
const (
	mediaAll  = 'a'
	mediaDown = 'd'
	mediaChat = 'm'
	mediaPick = 'f'
	mediaSkip = 's'
)

const pdfDir = "PDF-Dokumente"

// mediaHomes: Ordner am Ziel für PDFs und Archive (aus allen Ordnern) und für
// das, was im Download-Ordner liegt. Gehört eine Endung zu zwei Arten, gilt die
// erste gewählte.
var mediaHomes = []struct{ id, dir string }{
	{"pdf", pdfDir}, {"arc", "Archive"}, {"img", "Bilder"}, {"vid", "Videos"}, {"aud", "Audio"}, {"doc", "Dokumente"}, {"code", "Programmieren & KI"},
}

// arcExt: gepackte Archive samt geteilten (.r00, .z01, .001). Apps (.apk) nicht.
var arcExt = func() map[string]bool {
	m := maps.Clone(aggExt["arc"])
	delete(m, ".apk")
	for i := range 100 {
		m[fmt.Sprintf(".r%02d", i)] = true
		m[fmt.Sprintf(".z%02d", i)] = true
		m[fmt.Sprintf(".%03d", i)] = true
	}
	return m
}()

func mediaExt(id string) map[string]bool {
	switch id {
	case "code":
		return codeExt
	case "arc":
		return arcExt
	}
	return aggExt[id]
}

var (
	// Ordner, die ganz mitkommen, je nach gewählten Arten
	mediaFolders = []struct {
		need  []string
		names map[string]bool
	}{
		{[]string{"img", "vid"}, setOf("dcim", "camera", "kamera", "gallery", "galerie")},
		{[]string{"img"}, setOf("pictures", "bilder", "fotos", "photos", "screenshots")},
		{[]string{"vid"}, setOf("movies", "videos", "video", "filme", "screen recordings", "screenrecorder", "screenrecords")},
		{[]string{"aud"}, setOf("music", "musik", "audio", "sounds", "podcasts", "audiobooks", "hörbücher", "ringtones", "klingeltöne", "notifications", "alarms",
			"recordings", "aufnahmen", "voice recorder", "voicerecorder", "sound_recorder", "soundrecorder", "voice", "call_rec", "callrecordings")},
		{[]string{"doc"}, setOf("documents", "dokumente", "document", "books", "ebooks", "scans", "notes")},
		{[]string{"tel"}, setOf("contacts", "kontakte")},
		{[]string{"code"}, setOf("projects", "projekte", "code", "scripts", "skripte", "python", "pydroid3", "qpython", "notebooks", "termux", "acode", "models", "llm")},
	}
	mediaDowns = setOf("download", "downloads", "bluetooth", "quick share", "nearby share", "shareme", "miui share", "midrop")
	mediaChats = setOf("whatsapp", "whatsapp business", "gbwhatsapp", "telegram", "telegram x", "telegram images", "telegram video", "telegram audio", "telegram documents", "signal", "threema", "viber", "viberdownloads", "line", "line_movie",
		"kakaotalk", "kakaotalkdownload", "wechat", "weixin", "tencent", "micromsg", "qqfile_recv", "messenger", "facebook", "facebook messenger", "instagram", "snapchat", "skype", "skype pictures", "discord", "imo", "imoim", "zalo", "bip", "wire", "element", "icq", "hike", "teams", "slack", "ginlo", "sideline", "botim", "tiktok")
	// Teile von App-Kennungen unter Android/media und Android/data
	mediaChatApps = []string{"whatsapp", "telegram", "org.thunderdog", "securesms", "threema", "viber", "jp.naver.line", "kakao", "com.tencent", "com.facebook", "instagram", "snapchat", "skype", "discord", "imoim", "com.zing.zalo", "com.wire", "im.vector", "icq", "microsoft.teams", "com.slack", "ginlo", "im.thebot"}
	mediaNever    = setOf(".thumbnails", ".thumbcache", ".trashed", "lost.dir", "cache", ".cache", "com.android.vending")
)

// codeExt: Programmier- und KI-Dateien. „.ts“ steht schon bei den Videos.
var codeExt = setOf(".py", ".pyw", ".pyi", ".pyx", ".ipynb", ".json", ".jsonl", ".ndjson", ".json5", ".geojson", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".env", ".xml", ".xsd", ".xsl",
	".js", ".mjs", ".cjs", ".jsx", ".tsx", ".css", ".scss", ".html", ".htm", ".php", ".vue", ".svelte", ".wasm",
	".go", ".rs", ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".cs", ".java", ".kt", ".kts", ".gradle", ".swift", ".dart", ".rb", ".pl", ".lua", ".r", ".jl", ".scala", ".hs", ".pas", ".bas", ".asm", ".ino", ".m", ".mm",
	".sh", ".bash", ".zsh", ".bat", ".cmd", ".ps1", ".psm1", ".vbs", ".ahk", ".reg", ".sql", ".sqlite", ".sqlite3", ".db3", ".parquet", ".tsv", ".md", ".rst", ".log", ".diff", ".patch", ".proto", ".graphql", ".tf", ".dockerfile", ".tex", ".bib",
	".gguf", ".ggml", ".safetensors", ".onnx", ".tflite", ".pt", ".pth", ".ckpt", ".h5", ".keras", ".pb", ".mlmodel", ".npy", ".npz", ".pkl", ".joblib", ".lora", ".prompt", ".apkg")

// mediaSorts: was sich unter „Nur Medien“ einzeln an- und abschalten lässt.
var mediaSorts = []struct{ id, label, help string }{
	{"img", "Bilder", "Fotos und Bilder, auch seltene Handyformate wie HEIC, AVIF oder RAW. DCIM und Bilder-Ordner kommen ganz mit."},
	{"vid", "Videos", "Videos, auch seltene Handyformate wie 3GPP, HEVC oder K3G."},
	{"aud", "Audio", "Musik, Hörbücher, Klingeltöne, Sprachaufnahmen."},
	{"doc", "Dokumente", "Word, Excel, Text, E-Books und Ähnliches. PDFs haben einen eigenen Schalter."},
	{"pdf", "PDF", "PDFs aus allen Ordnern kommen in den Ordner „" + pdfDir + "“."},
	{"arc", "Archive", "ZIP, RAR, 7z, CAB, TAR und andere gepackte Dateien, auch geteilte. Sie kommen aus allen Ordnern in den Ordner „Archive“."},
	{"code", "Programmieren & KI", "Python, Notebooks, JSON, Skripte, Quelltexte, Web- und Datenbankdateien sowie KI-Modelle (GGUF, Safetensors, ONNX, TFLite ...)."},
	{"chat", "Messenger", "Die Ordner von WhatsApp, Telegram, Signal, Threema, Viber und anderen komplett, samt Chat-Sicherungen. AUS = diese Ordner bleiben ganz weg."},
	{"down", "Downloads", "Was im Download-Ordner übrig bleibt, etwa Apps und unbekannte Dateien. Bilder, Videos, PDFs, Archive usw. daraus kommen in eigene Ordner am Ziel. Oben abgewählte Arten bleiben weg."},
	{"tel", "Telefonnummern", "Eine Excel-Tabelle im Ordner „" + phoneDir + "“. Klappt nur mit USB-Debugging oder mit einer am Handy exportierten Kontaktdatei (.vcf)."},
	{"sms", "SMS und MMS", "Alle Nachrichten als Excel-Tabelle im Ordner „" + msgDir + "“, MMS-Bilder und andere Anhänge daneben. Klappt nur mit USB-Debugging, und manche Handys geben die Nachrichten nicht heraus. Anfangs ausgeschaltet."},
}

// mediaIsOff: Nachrichten sind privat und kommen nur auf Wunsch mit.
func mediaIsOff(off map[string]bool, id string) bool {
	v, known := off[id]
	return v || !known && id == "sms"
}

// mediaPlan sind die Regeln für die gewählten Arten.
type mediaPlan struct {
	on        map[string]bool
	full, ext map[string]bool
	// Endung → Ordner am Ziel, "" = abgewählt
	every map[string]string // PDFs und Archive: überall außer in Messenger-Ordnern
	down  map[string]string // im Download-Ordner
}

func newMediaPlan(off map[string]bool) mediaPlan {
	m := mediaPlan{map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]string{}, map[string]string{}}
	for _, k := range mediaSorts {
		m.on[k.id] = !mediaIsOff(off, k.id)
	}
	for _, f := range mediaFolders {
		all := true
		for _, id := range f.need {
			all = all && m.on[id]
		}
		if all {
			maps.Copy(m.full, f.names)
		}
	}
	for _, h := range mediaHomes {
		for e := range mediaExt(h.id) {
			if m.on[h.id] && m.down[e] == "" && (e != ".pdf" || h.id == "pdf") {
				m.down[e] = h.dir
			} else if m.down[e] == "" {
				m.down[e] = ""
			}
			if m.on[h.id] {
				m.ext[e] = true
			}
			if h.id == "pdf" || h.id == "arc" {
				m.every[e] = m.down[e]
			}
		}
	}
	if m.on["tel"] || m.on["doc"] {
		maps.Copy(m.ext, setOf(".vcf", ".vcard", ".ics"))
	}
	return m
}

// sub: Art des Unterordners rel (Pfad ab dem Speicher, mit „/“) in einem
// Ordner der Art mode. Dasselbe steht als PowerShell in vars.
func (m mediaPlan) sub(mode rune, rel string) rune {
	rel = strings.ToLower(rel)
	name := gopath.Base(rel)
	chat := func() bool {
		for _, a := range mediaChatApps {
			if strings.Contains(name, a) {
				return true
			}
		}
		return false
	}
	chats := mediaChat
	if !m.on["chat"] {
		chats = mediaSkip
	}
	switch {
	case mediaNever[name]:
		return mediaSkip
	case mode == mediaChat:
		return mediaChat
	case mediaChats[name]:
		return rune(chats)
	case rel == "android/obb":
		return mediaSkip
	case gopath.Dir(rel) == "android/data":
		if chat() {
			return rune(chats)
		}
		return mediaSkip // Zwischenspeicher der Apps, meist gesperrt
	case gopath.Dir(rel) == "android/media" && chat():
		return rune(chats)
	case mode == mediaAll:
		return mediaAll
	case mode == mediaDown || mediaDowns[name]:
		return mediaDown
	case m.full[name]:
		return mediaAll
	}
	return mediaPick
}

// take: Gehört die Datei name in einem Ordner der Art mode dazu, und in welchen
// Ordner am Ziel kommt sie ("" = bleibt an ihrem Platz)?
func (m mediaPlan) take(mode rune, name string) (take bool, dir string) {
	ext := strings.ToLower(gopath.Ext(name))
	if mode == mediaChat {
		return true, ""
	}
	if d, ok := m.every[ext]; ok {
		return d != "", d
	}
	switch mode {
	case mediaDown:
		if d, ok := m.down[ext]; ok {
			return d != "", d
		}
		return m.on["down"] || m.ext[ext], ""
	case mediaPick:
		return m.ext[ext], ""
	}
	return true, ""
}

func psSet(m map[string]bool) string {
	var l []string
	for k := range m {
		l = append(l, psQuote(k)+"=1")
	}
	sort.Strings(l)
	return "@{" + strings.Join(l, ";") + "}"
}

// partExt: Teile eines Archivs (.r00, .z01, .001). Das Skript behandelt sie wie
// .rar, statt 300 Endungen aufzuzählen.
var partExt = regexp.MustCompile(`^\.([rz][0-9][0-9]|[0-9][0-9][0-9])$`)

// psExts: Tabelle $name mit denselben Werten je Gruppe von Endungen. Kurz, denn
// Windows erlaubt für einen Aufruf nur 32.767 Zeichen.
func psExts(name string, m map[string]string) string {
	by := map[string][]string{}
	for e, v := range m {
		if !partExt.MatchString(e) {
			by[v] = append(by[v], e)
		}
	}
	s := "$" + name + "=@{}\n"
	for _, v := range slices.Sorted(maps.Keys(by)) {
		slices.Sort(by[v])
		s += "foreach($e in '" + strings.Join(by[v], " ") + "'.Split(' ')){ $" + name + "[$e]=" + v + " }\n"
	}
	return s
}

func psHomes(name string, m map[string]string, home func(string) string) string {
	q := map[string]string{}
	for e, d := range m {
		if q[e] = "''"; d != "" {
			q[e] = psQuote(home(d))
		}
	}
	return psExts(name, q)
}

// vars: Regeln für CopyTree. home: Zielordner einer Art für diesen Speicher.
func (m mediaPlan) vars(home func(string) string) string {
	rest := "$false"
	if m.on["down"] {
		rest = "$true"
	}
	ext := map[string]string{}
	for e := range m.ext {
		ext[e] = "1"
	}
	return psExts("mx", ext) + psHomes("mevery", m.every, home) + psHomes("mdown", m.down, home) + "$mrest=" + rest + "\n" + m.rules()
}

// rules: nur die Regeln für Ordner (MediaSub).
func (m mediaPlan) rules() string {
	chats := string(rune(mediaChat))
	if !m.on["chat"] {
		chats = string(rune(mediaSkip))
	}
	var apps []string
	for _, a := range mediaChatApps {
		apps = append(apps, psQuote(a))
	}
	return "$mfull=" + psSet(m.full) + "\n$mchat=" + psSet(mediaChats) + "\n$mnever=" + psSet(mediaNever) +
		"\n$mapps=@(" + strings.Join(apps, ",") + ")\n$mdowns=" + psSet(mediaDowns) + "\n$mc='" + chats + "'" + `
function ChatApp($n){ foreach($a in $mapps){ if($n.Contains($a)){ return $true } }; return $false }
function MediaSub($mode,$rel){
 $r=$rel.ToLowerInvariant(); $i=$r.LastIndexOf('/'); $n=$r.Substring($i+1); $up=''; if($i -gt 0){ $up=$r.Substring(0,$i) }
 if($mnever.ContainsKey($n)){ return 's' }
 if($mode -eq 'm'){ return 'm' }
 if($mchat.ContainsKey($n)){ return $mc }
 if($r -eq 'android/obb'){ return 's' }
 if($up -eq 'android/data'){ if(ChatApp $n){ return $mc }; return 's' }
 if($up -eq 'android/media' -and (ChatApp $n)){ return $mc }
 if($mode -eq 'a'){ return 'a' }
 if($mode -eq 'd' -or $mdowns.ContainsKey($n)){ return 'd' }
 if($mfull.ContainsKey($n)){ return 'a' }
 return 'f'
}
`
}

// filter wendet dieselbe Auswahl auf eine fertige Dateiliste an (ADB).
func (p mediaPlan) filter(files []adbFile, remote, local string, home func(string) string) (out []adbFile) {
	root := strings.TrimRight(remote, "/") + "/"
	modes := map[string]rune{".": mediaPick}
	var mode func(dir string) rune
	mode = func(dir string) rune {
		if m, ok := modes[dir]; ok {
			return m
		}
		m := mode(gopath.Dir(dir))
		if m != mediaSkip {
			m = p.sub(m, dir)
		}
		modes[dir] = m
		return m
	}
	for _, f := range files {
		rel := strings.TrimPrefix(f.remote, root)
		m := mode(gopath.Dir(rel))
		if m == mediaSkip {
			continue
		}
		take, dir := p.take(m, rel)
		if !take {
			continue
		}
		if dir != "" {
			if r, err := filepath.Rel(local, f.local); err == nil {
				f.local = filepath.Join(home(dir), r)
			}
		}
		out = append(out, f)
	}
	return out
}

// chatName: Name des Messengers, in dessen Ordner rel liegt.
func chatName(rel string) string {
	l := strings.Split(filepath.ToSlash(rel), "/")
	for i := len(l) - 2; i >= 0; i-- { // der ganze Ordnername, z. B. „WhatsApp Business“
		if mediaChats[strings.ToLower(l[i])] {
			return l[i]
		}
	}
	if len(l) > 3 && strings.EqualFold(l[0], "Android") {
		return l[2]
	}
	return ""
}

// pdfCollect legt PDFs aus den Messenger-Ordnern zusätzlich in den PDF-Ordner,
// je Messenger ein Unterordner (als zweiter Eintrag derselben Datei, ohne Platz
// zu kosten, sonst als Kopie).
func pdfCollect(dir, pdf string, stop func() bool) (n int) {
	filepath.WalkDir(lp(dir), func(p string, d fs.DirEntry, err error) error {
		if stop() {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".pdf") {
			return nil
		}
		rel, e := filepath.Rel(lp(dir), p)
		st, e1 := os.Stat(p)
		chat := chatName(rel)
		if e != nil || e1 != nil || chat == "" {
			return nil
		}
		to := filepath.Join(pdf, chat, d.Name())
		if old, e := os.Stat(lp(to)); e == nil {
			if old.Size() == st.Size() {
				return nil
			}
			x := filepath.Ext(to) // gleicher Name, anderer Inhalt
			to = strings.TrimSuffix(to, x) + fmt.Sprintf("~%d", st.Size()) + x
			if _, e := os.Stat(lp(to)); e == nil {
				return nil
			}
		}
		if os.MkdirAll(lp(filepath.Dir(to)), 0o777) == nil && (os.Link(p, lp(to)) == nil || copyPlain(p, lp(to), st) == nil) {
			n++
		}
		return nil
	})
	return n
}

func copyPlain(from, to string, st fs.FileInfo) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(to)
		return err
	}
	return os.Chtimes(to, st.ModTime(), st.ModTime())
}
