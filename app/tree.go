package app

import (
	"cmp"
	"fmt"
	"path/filepath"
	"time"

	"github.com/mattn/go-runewidth"
	"slices"
	"strings"
)

// Verzeichnisbaum: dieselbe Liste wie im Fenster, nur mit Einrückung.
// Der Ordner unter dem Cursor gilt als aktueller Ordner des Fensters.

func (p *panel) full(e entry) string {
	if e.path != "" {
		return e.path
	}
	if adbIsPath(p.path) { // filepath.Join würde adb:// und Gerätepfade verfälschen
		return adbJoin(p.path, e.name)
	}
	if mtpIsPath(p.path) {
		return mtpJoin(p.path, e.name)
	}
	if idevIsPath(p.path) {
		return idevJoin(p.path, e.name)
	}
	return filepath.Join(p.path, e.name)
}

func (p *panel) toggleTree(drives []driveInfo) {
	if p.tree {
		p.tree = false
		p.load(p.path, "")
		p.cur = 0
		return
	}
	p.roots = nil
	names := driveNames(drives, p.disks)
	for i, d := range drives {
		if names[i] == "" {
			names[i] = d.root + " " + d.label
		}
		p.roots = append(p.roots, entry{name: strings.TrimSpace(names[i]), path: d.root, dir: true, drive: true, size: -1})
	}
	p.tree, p.info = true, false
	p.loadTree(p.path)
}

// loadTree baut den Baum neu auf und klappt ihn bis path auf.
func (p *panel) loadTree(path string) {
	p.entries = slices.Clone(p.roots)
	p.cur, p.top = 0, 0
	for {
		next := -1
		for i := p.cur; i < len(p.entries); i++ {
			if e := p.entries[i]; samePath(e.path, path) || isInside(path, e.path) {
				next = i
			}
		}
		if next < 0 {
			break
		}
		p.cur = next
		if samePath(p.entries[next].path, path) || p.entries[next].open {
			break
		}
		p.expand()
		if !p.entries[next].open {
			break
		}
	}
	p.follow()
}

func (p *panel) follow() {
	if e := p.current(); p.tree && e != nil {
		p.path = e.path
	}
}

func (p *panel) expand() {
	e := p.current()
	if e == nil || e.open || e.link {
		return
	}
	list, _ := rdDir(e.path)
	var kids []entry
	for _, d := range list {
		if !d.IsDir() || e.drive && systemNames[strings.ToLower(d.Name())] {
			continue
		}
		k := entry{name: d.Name(), path: filepath.Join(e.path, d.Name()), dir: true, size: -1, depth: e.depth + 1}
		if in, err := d.Info(); err == nil {
			k.mtime = in.ModTime()
		}
		kids = append(kids, k)
	}
	slices.SortFunc(kids, func(a, b entry) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	e.open = true
	p.entries = slices.Insert(p.entries, p.cur+1, kids...)
}

// collapse klappt zu; ist nichts offen, geht es zum übergeordneten Ordner.
func (p *panel) collapse() {
	e := p.current()
	if e == nil {
		return
	}
	if !e.open {
		for i := p.cur - 1; i >= 0; i-- {
			if p.entries[i].depth < e.depth {
				p.cur = i
				return
			}
		}
		return
	}
	e.open = false
	end := p.cur + 1
	for end < len(p.entries) && p.entries[end].depth > e.depth {
		end++
	}
	p.entries = slices.Delete(p.entries, p.cur+1, end)
}

// driveBar liefert die Spalten der Laufwerksbuchstaben in Zeile 1.
func (a *app) driveBar(i int) []int {
	x0, w := a.panelX(i)
	var xs []int
	for n := range a.drives {
		if x := x0 + 2 + n*3; x+3 < x0+w-18 {
			xs = append(xs, x)
		}
	}
	return xs
}

// driveDisk liefert (gepuffert) die Laufwerksdaten inkl. SMART-Zustand.
func (a *app) driveDisk(root string) diskInfo { return a.driveDiskIn(root, 0) }

// driveDiskSoon: fürs Zeichnen. Antwortet die Platte nicht gleich, geht es ohne ihre Werte
// weiter, und sie erscheinen, sobald sie da sind.
func (a *app) driveDiskSoon(root string) diskInfo { return a.driveDiskIn(root, 150*time.Millisecond) }

type diskLook struct {
	at   time.Time
	done chan struct{}
	late bool
	d    diskInfo
}

// driveDiskIn wartet höchstens most auf die Werte der Platte, 0 = bis sie da sind.
func (a *app) driveDiskIn(root string, most time.Duration) diskInfo {
	key := filepath.VolumeName(root)
	if lxIs(root) {
		key = lxRoot(root)
	}
	if key == "" {
		key = root
	}
	a.diskMu.Lock()
	if d, ok := a.diskByRoot[key]; ok {
		a.diskMu.Unlock()
		return d
	}
	q := a.diskLooks[key]
	if q == nil {
		q = &diskLook{at: time.Now(), done: make(chan struct{})}
		if a.diskLooks == nil {
			a.diskLooks = map[string]*diskLook{}
		}
		a.diskLooks[key] = q
		go func() {
			q.d = inspectDisk(root)
			slowDrive("Platte", root, q.at)
			a.diskMu.Lock()
			if a.diskLooks[key] == q { // sonst wurde sie inzwischen abgezogen
				if delete(a.diskLooks, key); a.diskByRoot == nil {
					a.diskByRoot = map[string]diskInfo{}
				}
				a.diskByRoot[key] = q.d
			}
			late := q.late
			a.diskMu.Unlock()
			if close(q.done); late {
				a.queueDevRefresh()
			}
		}()
	}
	a.diskMu.Unlock()
	if most == 0 {
		<-q.done
		return q.d
	}
	select {
	case <-q.done:
		return q.d
	case <-time.After(time.Until(q.at.Add(most))):
	}
	a.diskMu.Lock()
	defer a.diskMu.Unlock()
	select {
	case <-q.done:
		return q.d
	default:
	}
	if d, ok := a.diskByRoot[key]; ok {
		return d
	}
	q.late = true
	return diskInfo{number: -1, health: healthUnknown}
}

func (a *app) drawDriveBar(i int) {
	p := a.p[i]
	x0, w := a.panelX(i)
	lastX := x0 + 2
	for n, x := range a.driveBar(i) {
		d := a.drives[n]
		if lxIs(d.root) || d.kind == "MTP" || d.kind == "ADB" || d.kind == "APPLE" { // Gerät hervorheben (kein Laufwerksbuchstabe)
			l := "#"
			if r := []rune(d.label); len(r) > 0 {
				l = strings.ToUpper(string(r[0]))
			}
			if lxIs(d.root) {
				l = "L"
			}
			bg := colTitle
			if !(samePath(p.path, d.root) || isInside(p.path, d.root)) {
				bg = blend(colTitle, colBlack, 0.45)
			}
			a.solid(x, 1, " "+l+" ", colBlack, bg)
			lastX = x + 3
			continue
		}
		t := " " + d.root[:1] + " "
		active := samePath(p.path, d.root) || isInside(p.path, d.root)
		bg, known := healthColor(a.driveDiskSoon(d.root).health)
		switch {
		case known:
			box := bg
			if !active {
				box = blend(bg, colBlack, 0.5) // andere Spalte etwas gedämpft
			}
			a.solid(x, 1, t, textOn(box), box)
		case active:
			a.solid(x, 1, t, colBlack, colMark)
		default:
			a.ghost(x, 1, t, colTitle)
		}
		lastX = x + 3
	}
	// Laufwerkseigenschaften der eigenen Spalte, rechtsbündig.
	if vol := cmp.Or(lxRootOr(p.path), filepath.VolumeName(p.path)); vol != p.diskVol || p.disk.key == "" {
		if p.disk = a.driveDiskSoon(p.path); p.disk.key != "" {
			p.diskVol = vol
		}
	}
	if mtpIsPath(p.path) || adbIsPath(p.path) || idevIsPath(p.path) {
		p.diskVol, p.disk = "", diskInfo{}
	}
	head := a.driveHeadline(p)
	if hw := runewidth.StringWidth(head); hw > 0 && x0+w-2-hw > lastX+1 {
		a.ghost(x0+w-2-hw, 1, head, colText)
	} else if head != "" {
		a.ghost(lastX+1, 1, fit(head, max(x0+w-2-lastX-1, 0)), colText)
	}
}

// driveHeadline fasst Typ, Bus, Größe, freien Platz und Testtempo zusammen.
func (a *app) driveHeadline(p *panel) string {
	if mtpIsPath(p.path) {
		if root, id := aggType(p.path); id != "" {
			if s := phoneNote(root); s != "" {
				return s
			}
		}
		return "MTP-Gerät · " + mtpDeviceName(p.path) + a.deviceCapText(p.path) + " · Datei für Datei"
	}
	if adbIsPath(p.path) {
		return "Android (ADB) · " + adbSerial(p.path) + a.deviceCapText(p.path) + " · rekursives Kopieren"
	}
	if idevIsPath(p.path) {
		return "Apple · " + idevUDID(p.path) + a.deviceCapText(p.path) + " · Fotos/Videos & Backup"
	}
	var free, total int64
	for _, d := range a.drives {
		if samePath(p.path, d.root) || isInside(p.path, d.root) {
			free, total = d.free, d.total
		}
	}
	parts := []string{p.disk.media()}
	if c := p.disk.connText(); c != "" {
		parts = append(parts, c)
	}
	if p.disk.smr() {
		parts[0] += " [SMR]"
	}
	if total > 0 {
		parts = append(parts, human(total), human(free)+" frei")
	}
	if pr, ok := a.cfg.Profiles[p.disk.key]; ok && pr.Rate > 0 {
		parts = append(parts, "~"+human(int64(pr.Rate))+"/s")
	} else if total > 0 {
		parts = append(parts, "F2: Test")
	}
	if p.disk.health != healthUnknown {
		parts = append(parts, "Zustand: "+p.disk.healthWord())
	}
	return strings.Join(parts, " · ")
}

func treeName(e entry) string {
	s := "+ "
	if e.open {
		s = "- "
	}
	return fmt.Sprint(strings.Repeat("│ ", e.depth), s, e.name)
}

// deviceCapText liefert " · 64 GB / 12 GB frei" für ein Gerät, wenn bekannt.
func (a *app) deviceCapText(path string) string {
	for _, d := range a.drives {
		if (samePath(path, d.root) || isInside(path, d.root)) && d.total > 0 {
			return " · " + human(d.total) + " / " + human(d.free) + " frei"
		}
	}
	return ""
}
