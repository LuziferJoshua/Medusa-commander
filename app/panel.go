package app

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

type entry struct {
	name  string
	size  int64 // -1: Ordner, Größe unbekannt
	mtime time.Time
	dir   bool
	up    bool
	link  bool
	mark  bool
	quick bool // Sonderauswahl-Shortcut (Desktop/Dokumente/...); nur Navigation
	// nur im Verzeichnisbaum:
	path                     string
	depth                    int
	open, drive              bool
	hidden, system, readonly bool
	created                  time.Time
}

type panel struct {
	path     string
	entries  []entry
	cur, top int
	brief    bool
	sort     string       // name ext time size clock none
	desc     bool         // absteigend (Z→A, größte, neueste bzw. späteste zuerst)
	heads    []headRegion // wo die Spaltenköpfe stehen (für Klick = sortieren)
	info     bool
	tree     bool
	roots    []entry
	thumbs   bool
	head     string // Spaltenköpfe der Laufwerksübersicht
	gcols    int
	grows    int
	diskVol  string
	disk     diskInfo
	extW     int    // Breite für die Endungen in diesem Ordner, siehe extWidth
	extOf    *entry // dafür berechnet
	extN     int
	extHand  string // in diesem Ordner von Hand eingestellt
	facts    func(driveInfo) driveFacts
	band     int                   // ★-Ansicht: nur diese Größe, 0 = alle, siehe aggview.go
	bandPath string                // für diese Ansicht eingestellt
	bandAll  []entry               // dann die ganze Liste
	disks    func(string) diskInfo // Laufwerksdaten für die Listen, siehe driveTag
}

func parentDir(p string) (string, bool) {
	if mtpIsPath(p) {
		return mtpParent(p)
	}
	if adbIsPath(p) {
		return adbParent(p)
	}
	if idevIsPath(p) {
		return idevParent(p)
	}
	if lxIsRoot(p) {
		return p, false
	}
	up := filepath.Dir(p)
	return up, up != p
}

// bodyY: erste Zeile der Dateiliste (Rahmen, Laufwerksleiste, Spaltenköpfe darüber).
const bodyY = 3

const computerPath = "::Computer::"

// driveCols: Spalten der Laufwerksübersicht hinter Buchstabe und Name.
var driveCols = []string{"Bauart", "Anschluss", "Lesen", "Schreiben", "frei", "gesamt"}

// driveTable: die Laufwerksübersicht als Spalten. Lesen und Schreiben sind bei
// Laufwerken die höchsten Raten aus dem Laufwerkstest, bei Handys der 75-%-Wert der
// Kopien.
func driveTable(drives []driveInfo, facts func(driveInfo) driveFacts) (head string, rows []string) {
	cells, names := make([][]string, len(drives)), make([]string, len(drives))
	wide, wn := make([]int, len(driveCols)), runewidth.StringWidth("Laufwerk")
	for k, c := range driveCols {
		wide[k] = runewidth.StringWidth(c)
	}
	rate := func(v float64) string {
		if v > 0 {
			return mbs(v)
		}
		return "–"
	}
	for i, d := range drives {
		f := driveFacts{tag: driveTag(d, nil)}
		if facts != nil {
			f = facts(d)
		}
		c := []string{f.tag, f.conn, rate(f.read), rate(f.write), "", ""}
		if d.total > 0 {
			c[4], c[5] = human(d.free), human(d.total)
		}
		if d.kind == "Netz" || d.kind == "CD/DVD" { // dafür gibt es keinen Test
			c[2], c[3] = "", ""
		}
		for k := range c {
			wide[k] = max(wide[k], runewidth.StringWidth(c[k]))
		}
		names[i] = runewidth.FillRight(d.root, 5) + runewidth.Truncate(d.label, 20, "~")
		if isDevicePath(d.root) || lxIs(d.root) {
			names[i] = "» " + runewidth.Truncate(strings.TrimSuffix(strings.TrimSuffix(d.label, " (ADB)"), " (Apple)"), 20, "~")
		}
		wn = max(wn, runewidth.StringWidth(names[i]))
		cells[i] = c
	}
	line := func(name string, c []string) string {
		s := name + "  " + runewidth.FillRight(c[0], wide[0])
		s += "  " + runewidth.FillRight(c[1], wide[1])
		for k := 2; k < len(c); k++ {
			s += "  " + runewidth.FillLeft(c[k], wide[k])
		}
		return s
	}
	for i := range drives {
		if names[i] = line(fit(names[i], wn), cells[i]); strings.Contains(drives[i].label, "zulassen") {
			names[i] = "» " + drives[i].label // Handy wartet auf die Freigabe: ganzen Hinweis zeigen
		}
	}
	return line(fit("Laufwerk", wn), driveCols), names
}

// driveFacts: was die Übersicht über ein Laufwerk oder Handy weiß.
type driveFacts struct {
	tag, conn   string
	read, write float64
}

func (a *app) driveFacts(d driveInfo) (f driveFacts) {
	switch d.kind {
	case "MTP":
		dev := mtpDeviceName(d.root)
		return driveFacts{tag: "MTP", conn: usbConnOf(mtpUsbID(dev)).short(), read: phoneSpeed(a.cfg.Runs[phoneKey(dev)])}
	case "ADB":
		s := adbSerial(d.root)
		f = driveFacts{tag: "Debug", conn: adbConn(s), read: phoneSpeed(a.cfg.Runs[adbKey(s, adbUnixPath(d.root))])}
		if u := adbUnixPath(d.root); u == "" || u == "/" { // Stammverzeichnis: kein eigener Speicher
			f.read = 0
		}
		return f
	case "APPLE":
		return driveFacts{tag: "Apple"}
	case "Netz", "CD/DVD":
		return driveFacts{tag: driveTag(d, nil)}
	}
	in := a.driveDiskSoon(d.root)
	m := measOf(in.key)
	return driveFacts{driveTag(d, a.driveDiskSoon), in.connText(), m.topR, m.topW}
}

// adbConn: Anschluss eines Handys mit USB-Debugging.
func adbConn(serial string) string {
	if strings.Contains(serial, ":") {
		return "WLAN"
	}
	for _, n := range usbNodes() {
		if i := strings.LastIndex(n.id, `\`); i >= 0 && strings.EqualFold(n.id[i+1:], serial) {
			return usbConnOf(n.id).short()
		}
	}
	return ""
}

func (p *panel) loadComputer(drives []driveInfo, focus string) {
	head, rows := driveTable(drives, p.facts)
	p.path, p.head = computerPath, head
	p.tree, p.info = false, false
	p.entries = nil
	for i, d := range drives {
		name := rows[i]
		p.entries = append(p.entries, entry{name: name, path: d.root, dir: true, drive: true, size: -1})
	}
	p.cur, p.top = 0, 0
	for i, e := range p.entries {
		if samePath(e.path, focus) {
			p.cur = i
		}
	}
}

// toComputer öffnet die Laufwerksübersicht in Fenster i (Knopf „Laufwerke").
func (a *app) toComputer(i int) {
	p := a.p[i]
	if a.act = i; p.path == computerPath {
		return
	}
	a.plain(p)
	a.drives = listDrives()
	at := p.path
	for _, d := range a.drives {
		if samePath(at, d.root) || isInside(at, d.root) {
			at = d.root
		}
	}
	p.loadComputer(a.drives, at)
}

func (p *panel) load(path, focus string) error {
	if path != p.bandPath {
		p.band, p.bandPath, p.bandAll = 0, "", nil
	}
	if path == computerPath {
		p.loadComputer(listDrives(), focus)
		return nil
	}
	if mtpIsPath(path) { // Handy/Tablet: virtuell über die Shell spiegeln
		return p.loadMtp(path, focus)
	}
	if adbIsPath(path) { // Android per ADB (USB-Debugging)
		return p.loadAdb(path, focus)
	}
	if idevIsPath(path) { // iPhone/iPad über libimobiledevice (AFC)
		return p.loadIdev(path, focus)
	}
	if img, inner, ok := discSplit(path); ok { // in einem CD-/DVD-Image
		return p.loadDisc(path, img, inner, focus)
	}
	if root, id, wide := localAggType(path); id != "" { // Sammelansicht (Laufwerk oder Benutzerordner)
		return p.loadLocalAgg(path, root, id, wide, focus)
	}
	if p.tree {
		if _, err := rdStat(path); err != nil {
			return err
		}
		p.loadTree(path)
		return nil
	}
	list, err := rdDir(path)
	if err != nil && len(list) == 0 {
		return err
	}
	marks := map[string]bool{}
	if samePath(path, p.path) {
		for _, e := range p.entries {
			if e.mark {
				marks[e.name] = true
			}
		}
	}
	p.path = path
	p.entries = nil
	if _, ok := parentDir(path); ok {
		p.entries = append(p.entries, entry{name: "..", dir: true, up: true, size: -1})
	} else if filepath.VolumeName(path) != "" || lxIs(path) {
		p.entries = append(p.entries, entry{name: "..", dir: true, up: true, size: -1}) // -> Computer
	}
	for _, d := range list {
		e := entry{name: d.Name(), dir: d.IsDir(), size: -1, mark: marks[d.Name()]}
		if in, err := d.Info(); err == nil {
			e.mtime = in.ModTime()
			if in.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				e.link = true
				if t, err := rdStat(filepath.Join(path, e.name)); err == nil {
					e.dir = t.IsDir()
				}
			}
			if !e.dir {
				e.size = in.Size()
			}
			e.hidden, e.system, e.readonly, e.created = fileMeta(in)
			if x, ok := in.(lxInfo); ok {
				e.created = x.in.birth
			}
			if strings.HasPrefix(e.name, ".") && e.name != ".." {
				e.hidden = true
			}
		}
		p.entries = append(p.entries, e)
	}
	p.order()
	if !p.tree && isDriveRoot(path) {
		if q := hideEmpty(path, quickEntries(path)); len(q) > 0 {
			ins := 0
			if len(p.entries) > 0 && p.entries[0].up {
				ins = 1
			}
			p.entries = append(p.entries[:ins:ins], append(q, p.entries[ins:]...)...)
		}
	}
	p.cur, p.top = min(p.cur, max(len(p.entries)-1, 0)), 0
	p.focus(focus)
	return nil
}

// isDriveRoot erkennt die Wurzel eines Laufwerks (z. B. C:\ oder /).
func isDriveRoot(path string) bool {
	if lxIs(path) {
		return lxIsRoot(path)
	}
	c := filepath.Clean(path)
	return c == filepath.VolumeName(c)+string(filepath.Separator)
}

// quickEntries liefert die Sonderauswahl für dieses Laufwerk: Desktop, Dokumente,
// Downloads, Bilder und den Benutzerordner — aber nur, wenn sie dort vorhanden sind.
//
// Zuerst das eigene Profil (gleicher Pfad wie auf C:, nur auf diesem Laufwerk).
// Auf einer anderen Windows-Platte (z. B. ausgebaute Systemplatte) werden
// zusätzlich deren eigene Benutzerprofile unter \Users gesucht – dort heißt der
// Benutzer ja meist anders als auf diesem PC.
//
// Nur ein Benutzer: „» Downloads“ (wie bisher bei C:). Mehrere Benutzer: nach
// Ordnerart gruppiert mit Namen dahinter – „» Downloads Anna“, „» Downloads Ben“.
// Zum Schluss „» Benutzer“: die Übersicht aller Benutzerordner (\Users).
func quickEntries(drivePath string) []entry {
	if lxIs(drivePath) {
		return lxQuick(lxRoot(drivePath))
	}
	vol := filepath.VolumeName(filepath.Clean(drivePath))
	root := vol + string(filepath.Separator)
	var profs []string
	own := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		own = vol + strings.TrimPrefix(home, filepath.VolumeName(home))
		if fi, err := os.Stat(lp(own)); err == nil && fi.IsDir() {
			profs = append(profs, own)
		}
	}
	if sys := os.Getenv("SystemDrive"); sys == "" || !strings.EqualFold(sys, vol) {
		// nicht die eigene Systemplatte: die Profile, die wirklich darauf liegen
		for _, prof := range windowsProfiles(root) {
			if !strings.EqualFold(filepath.Clean(prof), filepath.Clean(own)) {
				profs = append(profs, prof)
			}
		}
	}
	if !isLocalDisk(root) { // Netz und CD: keine Benutzerordner
		profs = nil
	}
	named := len(profs) > 1
	var out []entry
	for _, d := range quickDefs {
		for _, prof := range profs {
			full := firstDir(prof, d.subs)
			if full == "" {
				continue
			}
			label := "» " + d.label
			if named {
				label += " " + filepath.Base(prof)
			}
			out = append(out, entry{name: label, dir: true, quick: true, path: full, size: -1})
		}
	}
	// Sammelsuche über das ganze Laufwerk (Systemlaufwerke und alle festen bzw.
	// USB-Laufwerke)
	if len(profs) > 0 || isDisk(root) {
		for _, ag := range driveAggDefs {
			out = append(out, entry{name: ag.label, dir: true, quick: true, path: filepath.Join(root, ag.label), size: -1})
		}
	}
	for _, ag := range localAggDefs {
		for _, prof := range profs {
			label := ag.label
			if named {
				label += " " + filepath.Base(prof)
			}
			out = append(out, entry{name: label, dir: true, quick: true, path: filepath.Join(prof, ag.label), size: -1})
		}
	}
	// „» Benutzer“ führt in die Übersicht aller Benutzerordner (C:\Users),
	// nicht in ein einzelnes Profil – darum immer nur ein Eintrag, ohne Namen.
	if len(profs) > 0 {
		if users := filepath.Dir(profs[0]); firstDir(users, []string{""}) != "" {
			out = append(out, entry{name: "» Benutzer", dir: true, quick: true, path: users, size: -1})
		}
	}
	return out
}

// quickDefs: die Ordner der Sonderauswahl; bei mehreren möglichen Namen gewinnt
// der erste vorhandene (Windows 7–11, dann XP deutsch/englisch).
var quickDefs = []struct {
	label string
	subs  []string
}{
	{"Desktop", []string{"Desktop"}},
	{"Eigene Dateien", []string{"Documents", "Eigene Dateien", "My Documents"}},
	{"Downloads", []string{"Downloads"}},
}

// Sammelansichten – wie „★ Alle Bilder“ bei Android: alle Dateien einer Art
// aus allen Unterordnern in einer Liste.
//
// driveAggDefs durchsuchen das ganze Laufwerk (ohne Windows-, Programm- und
// Systemordner), localAggDefs nur den Benutzerordner.
var driveAggDefs = []struct{ label, id string }{
	{"★ Bilder", "img"},
	{"★ Videos", "vid"},
	{"★ Audios", "aud"},
	{"★ Alle Dokumente", "doc"},
	{"★ Alle PDFs", "pdf"},
	{"★ Alle Archive", "arc"},
}

var localAggDefs = []struct{ label, id string }{
	{"★ Eigene Bilder", "img"},
	{"★ Eigene Videos", "vid"},
	{"★ Eigene Musik", "aud"},
	{"★ Dokumente", "doc"},
	{"★ PDF-Dokumente", "pdf"},
}

// localAggType erkennt den (virtuellen) Pfad einer Sammelansicht:
// C:\★ Bilder (ganzes Laufwerk, wide) bzw. <Benutzerordner>\★ Eigene Bilder.
func localAggType(path string) (root, id string, wide bool) {
	if isDevicePath(path) {
		return "", "", false
	}
	base := filepath.Base(path)
	for _, d := range driveAggDefs {
		if base == d.label {
			return filepath.Dir(path), d.id, true
		}
	}
	for _, d := range localAggDefs {
		if base == d.label {
			return filepath.Dir(path), d.id, false
		}
	}
	return "", "", false
}

func isLocalAgg(path string) bool { _, id, _ := localAggType(path); return id != "" }

// Bei der Suche über das ganze Laufwerk ausgelassen (nur direkt unter der
// Wurzel und nur die reinen Windows-/Systemordner – dort liegen Zehntausende
// Symbole und Systemklänge). Alle anderen Ordner, auch eigene direkt unter der
// Wurzel, und Dateien in der Wurzel selbst werden durchsucht. Windows.old wird durchsucht (alte Benutzerdaten), nur dessen
// Windows- und Programmordner nicht.
var driveSkipRoot = map[string]bool{"windows": true, "program files": true, "program files (x86)": true,
	"programdata": true, "$recycle.bin": true, "system volume information": true, "recovery": true,
	"$winreagent": true, "$windows.~ws": true, "$windows.~bt": true, "$getcurrent": true, "$sysreset": true,
	"config.msi": true, "msocache": true, "boot": true, "efi": true, "winnt": true,
	"perflogs": true, "intel": true, "amd": true, "nvidia": true, "swsetup": true, "inetpub": true} // Treiber und Protokolle
var oldWinSkip = map[string]bool{"windows": true, "program files": true, "program files (x86)": true, "programdata": true}

// In diesen Ordnern wird nicht gesucht: Programmdaten und Zwischenspeicher
// (dort liegen Zehntausende Symbol-/Vorschaubilder, die niemand sucht).
var aggSkipDirs = map[string]bool{"appdata": true, "anwendungsdaten": true, "application data": true,
	"lokale einstellungen": true, "local settings": true, "node_modules": true, "$recycle.bin": true}

// mediaSkipDir: Den Ordner name in parent lässt die Sammelsuche ab root aus.
func mediaSkipDir(root, parent, name string, wide bool) bool {
	l := strings.ToLower(name)
	if aggSkipDirs[l] || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "linux-headers-") || sysDir(parent, name) || lxSkipRoot[name] && lxTree(parent) {
		return true
	}
	if !wide {
		return false
	}
	if lxIs(root) {
		return lxSkipDir(root, parent, name)
	}
	if samePath(parent, root) && (driveSkipRoot[l] || runtime.GOOS != "windows" && (l == "proc" || l == "sys" || l == "dev")) {
		return true
	}
	return strings.EqualFold(filepath.Base(parent), "windows.old") && oldWinSkip[l]
}

// walkMedia durchläuft root mit den Regeln der Sammelsuche und ruft fn für
// jede Datei auf (full = Pfad ohne \\?\-Präfix). wide: ganzes Laufwerk, dann
// werden zusätzlich die Windows-/Systemordner unter der Wurzel ausgelassen.
// stop (darf nil sein) bricht ab.
func walkMedia(root string, wide bool, stop func() bool, fn func(full string, d fs.DirEntry)) {
	base := lp(root)
	filepath.WalkDir(base, func(fp string, d fs.DirEntry, err error) error {
		if stop != nil && stop() {
			return filepath.SkipAll
		}
		if err != nil {
			if d != nil && d.IsDir() && fp != base {
				return fs.SkipDir // kein Zugriff: überspringen
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if fp != base && mediaSkipDir(base, filepath.Dir(fp), name, wide) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil
		}
		fn(filepath.Join(root, strings.TrimPrefix(fp, base)), d)
		return nil
	})
}

// loadLocalAgg füllt die Spalte mit allen Dateien der Art id unter root
// (wide: ganzes Laufwerk, ohne Windows-/Programm-/Systemordner). Gibt es einen
// aktuellen Hintergrund-Index, kommt die Liste sofort von dort; nachgeprüft wird
// dann im Hintergrund.
func (p *panel) loadLocalAgg(path, root, id string, wide bool, focus string) error {
	if fi, err := rdStat(root); err != nil || !fi.IsDir() {
		return fmt.Errorf("Ordner nicht gefunden: %s", root)
	}
	found, ok := indexLookup(root, id, wide)
	if !ok { // kein Index: gerade gesucht oder jetzt direkt suchen
		if !samePath(aggReady.root, root) || aggReady.root == "" {
			r := newIdxRun(driveInfo{root: root}, wide)
			r.all(func() bool { return false })
			aggReady.files = r.files
		}
		found = idxEntries(aggReady.files, root, id, "")
		aggReady.root, aggReady.files = "", nil
	}
	indexRequest(volumeRoot(root)) // im Hintergrund nachprüfen (höchstens alle 2 Minuten)
	p.path = path
	head, found := p.banded(id, found)
	p.entries = append([]entry{{name: "..", dir: true, up: true, size: -1}}, found...)
	p.order()
	p.entries = slices.Insert(p.entries, 1, head)
	p.cur, p.top = 0, 0
	p.focus(focus)
	return nil
}

// firstDir liefert den ersten vorhandenen Unterordner von base ("" = base selbst).
func firstDir(base string, subs []string) string {
	for _, sub := range subs {
		full := base
		if sub != "" {
			full = filepath.Join(base, sub)
		}
		if fi, err := rdStat(full); err == nil && fi.IsDir() {
			return full
		}
	}
	return ""
}

// windowsProfiles sucht auf einer Windows-Platte die echten Benutzerprofile:
// Ordner unter \Users (bzw. bei XP „Dokumente und Einstellungen“) mit NTUSER.DAT
// oder Desktop – ohne Default, Public, All Users und ohne Verknüpfungen.
func windowsProfiles(root string) []string {
	skip := map[string]bool{"default": true, "default user": true, "all users": true, "public": true,
		"defaultuser0": true, "defaultapppool": true, "administrator.default": true, "localservice": true,
		"networkservice": true, "lokaler dienst": true, "netzwerkdienst": true}
	for _, dir := range []string{"Users", "Benutzer", "Dokumente und Einstellungen", "Documents and Settings"} {
		base := filepath.Join(root, dir)
		if fi, err := os.Lstat(lp(base)); err != nil || !fi.IsDir() {
			continue // fehlt oder ist nur eine Verknüpfung (Vista+: Documents and Settings -> Users)
		}
		ents, err := os.ReadDir(lp(base))
		if err != nil {
			continue
		}
		var out []string
		for _, e := range ents {
			name := e.Name()
			if skip[strings.ToLower(name)] || strings.HasPrefix(name, ".") || e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 || !e.IsDir() {
				continue
			}
			prof := filepath.Join(base, name)
			if exists(filepath.Join(prof, "NTUSER.DAT")) || exists(filepath.Join(prof, "Desktop")) {
				out = append(out, prof)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func exists(p string) bool { _, err := rdStat(p); return err == nil }

// headRegion: ein anklickbarer Spaltenkopf.
type headRegion struct {
	x1, x2 int
	key    string
}

// setSort stellt die Sortierung ein, jeweils in der üblichen Richtung: Name
// A→Z, Größe größte zuerst, Datum neueste zuerst, Uhrzeit früheste zuerst.
func (p *panel) setSort(key string) {
	p.sort = key
	p.desc = key == "size" || key == "time"
}

// clickSort: Klick auf einen Spaltenkopf – neue Spalte in der üblichen
// Richtung, dieselbe Spalte noch einmal = Richtung umdrehen.
func (p *panel) clickSort(key string) {
	if p.sort == key {
		p.desc = !p.desc
	} else {
		p.setSort(key)
	}
}

func secOfDay(t time.Time) int { return t.Hour()*3600 + t.Minute()*60 + t.Second() }

func (p *panel) order() {
	if p.sort == "none" {
		return
	}
	slices.SortStableFunc(p.entries, func(a, b entry) int {
		if a.up != b.up {
			return map[bool]int{true: -1, false: 1}[a.up]
		}
		if a.dir != b.dir {
			return map[bool]int{true: -1, false: 1}[a.dir]
		}
		an, bn := strings.ToLower(a.name), strings.ToLower(b.name)
		c := 0
		switch p.sort {
		case "name", "":
			c = cmp.Compare(an, bn)
		case "ext":
			c = cmp.Compare(filepath.Ext(an), filepath.Ext(bn))
		case "time":
			c = a.mtime.Compare(b.mtime)
		case "size":
			c = cmp.Compare(a.size, b.size)
		case "clock": // nur die Uhrzeit, egal an welchem Tag
			if c = cmp.Compare(secOfDay(a.mtime), secOfDay(b.mtime)); c == 0 {
				c = a.mtime.Compare(b.mtime)
			}
		}
		if p.desc {
			c = -c
		}
		if c == 0 {
			c = cmp.Compare(an, bn)
		}
		return c
	})
}

func (p *panel) focus(name string) {
	for i, e := range p.entries {
		if name != "" && strings.EqualFold(e.name, name) {
			p.cur = i
			return
		}
	}
}

func (p *panel) current() *entry {
	if p.cur < len(p.entries) {
		return &p.entries[p.cur]
	}
	return nil
}

// chosen: markierte Einträge, sonst der unter dem Cursor.
func (p *panel) chosen() []entry {
	var out []entry
	for _, e := range p.entries {
		if e.mark && !e.quick {
			out = append(out, e)
		}
	}
	if e := p.current(); len(out) == 0 && e != nil && !e.up && !e.quick {
		out = append(out, *e)
	}
	return out
}

func (e entry) sizeText() string {
	switch {
	case e.up:
		return "◄OBEN►"
	case e.quick:
		return "◄GEHE►"
	case e.dir && e.size < 0:
		return "◄ORDNER►"
	}
	if e.size < 0 { // am Handy noch nicht abgefragt
		return "–"
	}
	return thousands(e.size)
}

func thousands(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	if len(s) > 12 {
		return human(n)
	}
	return s
}

// cols: Spaltenzahl der Kurzansicht.
func (p *panel) cols(w int) int {
	if p.brief && !p.tree && p.path != computerPath {
		return max((w-1)/22, 1)
	}
	return 1
}

// wheel: so viele Einträge rückt das Mausrad weiter.
func (p *panel) wheel() int {
	if p.thumbs {
		return max(p.gcols, 1)
	}
	return 3
}

func (a *app) rows() int { return max(a.h-9, 1) }

func (a *app) drawPanel(i int) {
	p := a.p[i]
	if !p.thumbs {
		sums.ask(i, nil, a.jobsActive() > 0 || a.copying())
	}
	x0, w := a.panelX(i)
	h := a.h - 2
	fr := colFrame
	line := func(y int, l, m, r string) { a.ghost(x0, y, l+strings.Repeat(m, w-2)+r, fr) }
	line(0, "╔", "═", "╗")
	for y := 1; y < h-1; y++ {
		line(y, "║", " ", "║")
	}
	line(h-1, "╚", "═", "╝")
	line(h-3, "╟", "─", "╢")
	shown := p.path
	if shown == computerPath {
		shown = "Computer (Laufwerke)"
	}
	tmax := w - 6
	// Verlauf-Button links in der Kopfzeile: springt zu den letzten Arbeitsordnern.
	btn := " Verlauf▾ "
	bx := x0 + 2
	net := " Netzwerk "
	nx := bx + runewidth.StringWidth(btn) + 1
	drv := " Laufwerke "
	if w < 64 {
		drv = " LW "
	}
	dx := nx + runewidth.StringWidth(net) + 1
	minTx := dx + runewidth.StringWidth(drv) + 1
	title := " " + tail(shown, max(min(tmax, x0+w-minTx-3), 8)) + " "
	tx := x0 + (w-runewidth.StringWidth(title))/2
	if tx < minTx { // nicht unter den Verlauf-Button rutschen
		tx = minTx
	}
	if i == a.act {
		a.solid(tx, 0, title, colBlack, colTitle)
	} else {
		a.ghost(tx, 0, title, colTitle)
	}
	a.histZone[i] = [2]int{bx, bx + runewidth.StringWidth(btn)}
	a.tip(bx, 0, runewidth.StringWidth(btn), menuHelps["Arbeitsverlauf ..."])
	a.tip(nx, 0, runewidth.StringWidth(net), menuHelps["Netzwerk: Computer suchen ..."])
	a.tip(dx, 0, runewidth.StringWidth(drv), menuHelps["Laufwerksübersicht"])
	if i == a.act {
		a.solid(bx, 0, btn, colBlack, colMark)
		a.solid(nx, 0, net, colBlack, colMark)
		a.solid(dx, 0, drv, colBlack, colMark)
	} else {
		a.ghost(bx, 0, btn, colMark)
		a.ghost(nx, 0, net, colMark)
		a.ghost(dx, 0, drv, colMark)
	}
	a.netZone[i] = [2]int{nx, nx + runewidth.StringWidth(net)}
	a.drvZone[i] = [2]int{dx, dx + runewidth.StringWidth(drv)}
	if a.h < 12 {
		return
	}
	a.drawDriveBar(i)
	if p.info {
		a.drawInfo(x0+2, w-4, i)
		return
	}
	if p.thumbs {
		a.drawThumbs(i)
		return
	}
	rows, cols := a.rows(), p.cols(w)
	det := a.columns(i) // nil = nur Namen
	p.fitCols(det)
	page := rows * cols
	// Passen jetzt mehr Einträge ins Fenster, rückt die Liste nach, statt Spalten leer zu lassen.
	p.top = clamp(min(p.top, max(len(p.entries)-page, 0)), p.cur-page+1, p.cur)
	cw := (w - 1) / cols
	for c := range cols {
		x := x0 + 1 + c*cw
		n := cw - 1
		if c == cols-1 {
			n = w - 2 - c*cw
		}
		if c > 0 {
			for y := 2; y < h-3; y++ {
				a.ghost(x-1, y, "│", fr)
			}
			a.ghost(x-1, h-3, "┴", fr)
		}
		if det == nil { // nur Namen: ein Kopf je Fenster
			if c == 0 {
				p.heads = p.heads[:0]
				t := "Name"
				if p.path == computerPath {
					t = fit(p.head, n)
				} else if p.sort == "name" {
					t += map[bool]string{false: "▲", true: "▼"}[p.desc]
				}
				a.cell(x, 2, n, n, t, 0, colMark, colBlack)
				if p.path != computerPath {
					p.heads = append(p.heads, headRegion{x, x + n, "name"})
				}
			} else {
				a.cell(x, 2, n, n, "Name", 0, colMark, colBlack)
			}
		} else {
			a.drawColumns(i, det, h)
		}
		for r := range rows {
			k := p.top + c*rows + r
			if k >= len(p.entries) {
				break
			}
			e := p.entries[k]
			fg := colText
			if e.dir {
				fg = colDir
			}
			if e.system {
				fg = colSystem
			} else if e.hidden {
				fg = colHidden
			}
			if e.mark {
				fg = colMark
			}
			bg, line := colBlack, fr
			if k == p.cur && i == a.act {
				bg = colCursor
				if !e.mark {
					fg = hex(0xFFFFFF)
				}
				line = fg
			}
			if det == nil {
				a.nameCell(p, k, x, bodyY+r, n, n, fg, bg)
			} else {
				a.drawEntry(p, k, det, bodyY+r, fg, bg, line)
			}
		}
	}
	// Scroll-Markierung am rechten Rand: Pfeile zeigen, dass oben bzw. unten
	// noch mehr Einträge sind (sonst sieht man längere Listen leicht nicht).
	if p.top > 0 {
		a.ghost(x0+w-1, bodyY, "▲", colMark)
	}
	if p.top+page < len(p.entries) {
		a.ghost(x0+w-1, bodyY+rows-1, "▼", colMark)
	}
	a.drawFoot(i)
}

const fullText = " Alle Spalten zeigen "

// drawFoot: was unter Liste und Symbolen steht.
func (a *app) drawFoot(i int) {
	p := a.p[i]
	x0, w := a.panelX(i)
	h, room := a.h-2, w-6
	a.zoomX[i] = 0
	if p.thumbs && w >= 40 {
		room -= zoomBarW + 1
		a.drawZoomBar(i, x0+w-2-zoomBarW, h-3)
	} else if p.brief && !p.tree && p.path != computerPath && w >= 40 { // der Weg zurück
		n := runewidth.StringWidth(fullText)
		room -= n + 1
		a.zoomX[i] = x0 + w - 2 - n
		a.solid(a.zoomX[i], h-3, fullText, colBlack, colMark)
		a.tip(a.zoomX[i], h-3, n, "Hier stehen gerade nur die Namen. Ein Klick zeigt wieder Typ, Größe, Datum und Uhrzeit.")
	}
	// Laufwerks-Info in der sonst leeren Trennlinie unten: Größe, freier Platz, Tempo.
	if foot := a.driveFoot(p); foot != "" {
		a.ghost(x0+2, h-3, " "+runewidth.Truncate(foot, room, "~")+" ", colText)
		if !isDevicePath(p.path) {
			if foot := diskFoot(p.disk); foot != "" {
				a.ghost(x0+2, h-1, " "+runewidth.Truncate(foot, w-6, "~")+" ", colText)
			}
		}
	}
	// Statuszeile
	var n int
	var sum int64
	for _, e := range p.entries {
		if e.mark {
			n++
			sum += max(e.size, 0)
		}
	}
	if n > 0 {
		a.ghost(x0+1, h-2, fit(fmt.Sprintf(" %s in %d markierten Einträgen", human(sum), n), w-2), colMark)
	} else if e := p.current(); e != nil {
		t := ""
		if !e.mtime.IsZero() {
			t = e.mtime.Format("02.01.06 15:04")
		}
		right := e.sizeText() + " " + t
		rw := runewidth.StringWidth(right)
		a.ghost(x0+1, h-2, fit(e.name, w-3-rw), colText)
		a.ghost(x0+w-1-rw, h-2, right, colText)
	}
}

// driveFoot: knappe Laufwerks-Angabe für die untere Trennlinie.
func (a *app) driveFoot(p *panel) string {
	if mtpIsPath(p.path) || adbIsPath(p.path) || idevIsPath(p.path) {
		return a.deviceCapText(p.path)[min(3, len(a.deviceCapText(p.path))):] // " · 32 GB (12 GB frei)" ohne führendes " · "
	}
	var free, total int64
	root := ""
	for _, d := range a.drives {
		if samePath(p.path, d.root) || isInside(p.path, d.root) {
			free, total, root = d.free, d.total, d.root
		}
	}
	if total <= 0 {
		return ""
	}
	name := strings.TrimRight(root, `:\/`)
	if x := lxOf(root); x != nil {
		name = x.name
	}
	parts := []string{strings.TrimSpace("Partition "+name) + ": " + human(total), human(free) + " frei"}
	if p.disk.whole == 0 || p.disk.ram { // dann fehlt die Zeile darunter, siehe diskFoot
		parts = []string{p.disk.media(), human(total), human(free) + " frei"}
	}
	if r := a.footRate(root); r != "" {
		parts = append(parts, r)
	} else if pr, ok := a.cfg.Profiles[p.disk.key]; ok && pr.Rate > 0 {
		parts = append(parts, "~"+human(int64(pr.Rate))+"/s")
	}
	return strings.Join(parts, " · ")
}

// diskFoot: die ganze Platte, auf der die Partition liegt, für den unteren Rahmen.
func diskFoot(d diskInfo) string {
	if d.whole == 0 || d.ram {
		return ""
	}
	return strings.TrimRight("Ganze Platte: "+human(d.whole)+" · "+d.media()+" · "+d.model, " ·")
}

// footRate: läuft eine Kopie auf diesem Laufwerk, ihr erreichtes Tempo (Schreiben,
// sonst Lesen). "" = keine.
func (a *app) footRate(root string) string {
	if root == "" {
		return ""
	}
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	for _, t := range a.jobs {
		if t.j == nil {
			continue
		}
		if isInside(t.dst, root) || samePath(t.dst, root) {
			if r := t.j.wr.read().rate(); r > 0 {
				return human(int64(r)) + "/s schreiben"
			}
		}
		for _, src := range t.src {
			if isInside(src.path, root) || samePath(src.path, root) {
				if r := t.j.rd.read().rate(); r > 0 {
					return human(int64(r)) + "/s lesen"
				}
			}
		}
	}
	return ""
}

func (a *app) drawInfo(x, w, i int) {
	o := a.p[1-i]
	if a.infoPath != o.path {
		a.infoPath, a.infoDisk = o.path, inspectDisk(o.path)
	}
	if t := time.Now(); a.infoPath != a.spacePath || a.jobsActive() > 0 && t.Sub(a.spaceAt) > 2*time.Second {
		a.spacePath, a.spaceAt = a.infoPath, t
		a.spaceFree, a.spaceAll = freeSpace(o.path)
	}
	free, total := a.spaceFree, a.spaceAll
	files, dirs := 0, 0
	var sum int64
	for _, e := range o.entries {
		if e.up {
		} else if e.dir {
			dirs++
		} else {
			files++
			sum += max(e.size, 0)
		}
	}
	lines := []string{"Medusa Commander " + version, credit, "", a.infoDisk.describe(),
		human(total) + " gesamt", human(free) + " frei", "",
		fmt.Sprintf("%d Dateien, %d Ordner", files, dirs), human(sum) + " in diesem Ordner", ""}
	if pr, ok := a.cfg.Profiles[a.infoDisk.key]; ok {
		lines = append(lines, "Autotest vom "+pr.Tested+":",
			fmt.Sprintf("Empfohlen: %d gleichzeitig, kleine: %d", pr.Workers, pr.SmallWorkers),
			fmt.Sprintf("Grenze: %d schreiben, %d lesen", pr.MaxWrite, pr.MaxRead),
			fmt.Sprintf("Blockgröße %d MB", pr.BlockMB))
		if pr.CacheGB > 0 {
			lines = append(lines, fmt.Sprintf("Einbruch nach %.1f GB, Pause %d s", pr.CacheGB, pr.RestSec))
		}
	} else {
		lines = append(lines, "Noch kein Autotest (F2)")
	}
	for k, l := range lines {
		if k+2 < a.h-6 {
			a.ghost(x, 2+k, fit(l, w), colText)
		}
	}
}
