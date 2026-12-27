package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
	"medusa2/tcl"
)

// popup zeigt ein Menü an Position (px,py) und liefert die Wahl (-1 = Esc).
func (a *app) popup(px, py int, items []string) int {
	w := 0
	for _, s := range items {
		w = max(w, runewidth.StringWidth(s))
	}
	w += 4
	px = clamp(px, 0, max(a.w-w, 0))
	py = clamp(py, 1, max(a.h-len(items)-3, 1))
	sel := 0
	for {
		a.draw()
		bx, by, iw := a.boxAt("", px, py, w, len(items)+2, colDlg)
		for i, s := range items {
			fg, bg := colDlgTx, colDlg
			if s == "" {
				a.solid(bx, by+i, strings.Repeat("─", iw), colDlgFr, colDlg)
				continue
			}
			if i == sel {
				fg, bg = colBlack, colTitle
			}
			a.solid(bx, by+i, fit(s, iw), fg, bg)
			a.tip(bx, by+i, iw, menuHelp(s))
		}
		a.keepOut = rect{px, py, w, len(items) + 2}
		step := func(d int) {
			for sel = (sel + d + len(items)) % len(items); items[sel] == ""; sel = (sel + d + len(items)) % len(items) {
			}
		}
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10:
				return -1
			case tcl.KeyEnter:
				if items[sel] != "" {
					return sel
				}
			case tcl.KeyUp:
				step(-1)
			case tcl.KeyDown:
				step(1)
			}
		case *tcl.EventMouse:
			mx, my := ev.Position()
			inside := mx >= bx && mx < bx+iw && my >= by && my < by+len(items)
			if ev.Buttons()&tcl.Button1 != 0 {
				if inside && items[my-by] != "" {
					return my - by
				}
				if !inside {
					return -1
				}
			} else if ev.Buttons() == 0 && inside && items[my-by] != "" { // Mauszeiger bewegt sich
				sel = my - by
			}
		}
	}
}

const (
	markAllText = "Alles markieren"
	unmarkText  = "Alle Markierungen aufheben"
)

// markAll markiert alle Dateien und Ordner der Spalte oder hebt alles auf. „..“,
// Laufwerke, Medusas eigene Verknüpfungen (» Bilder) und Verweise auf andere Ordner
// bleiben frei. Im Verzeichnisbaum gilt es nur für die Ordner neben dem Cursor.
func (p *panel) markAll(on bool) (n int) {
	dir := func(e *entry) string { return strings.ToLower(filepath.Dir(p.full(*e))) }
	at := ""
	if c := p.current(); p.tree && c != nil {
		at = dir(c)
	}
	for i := range p.entries {
		e := &p.entries[i]
		e.mark = on && !e.up && !e.quick && !e.drive && !(e.link && e.dir) && (!p.tree || dir(e) == at)
		if e.mark {
			n++
		}
	}
	return n
}

// contextEmpty ist das Rechtsklick-Menü für eine freie Stelle der Spalte.
func (a *app) contextEmpty(i, px, py int) {
	switch a.popup(px, py, []string{markAllText, unmarkText, "", "Neuer Ordner ...", "Dateien sortieren ...", onlyMenu, "", "Aktualisieren"}) {
	case 0:
		a.p[i].markAll(true)
	case 1:
		a.p[i].markAll(false)
	case 3:
		a.mkdir()
	case 4:
		a.organize()
	case 5:
		a.act = i
		a.organizeSome(a.here(), px, py)
	case 7:
		a.reload()
	}
}

// contextDrive ist das Rechtsklick-Menü für einen Buchstaben der Laufwerksleiste.
func (a *app) contextDrive(i int, d driveInfo, px, py int) {
	a.act = i
	switch a.popup(px, py, []string{"Öffnen", "Dateien sortieren ...", onlyMenu}) {
	case 0:
		a.enter(a.p[i], d.root, "")
	case 1:
		a.organizeFrom([]source{{path: d.root}})
	case 2:
		a.organizeSome([]source{{path: d.root}}, px, py)
	}
}

// context ist das Rechtsklick-Menü für den Eintrag unter dem Cursor.
func (a *app) context(i, px, py int) {
	a.act = i
	p := a.p[i]
	e := p.current()
	if e == nil || e.up {
		return
	}
	if e.quick { // Verknüpfungen: Löschen, Umbenennen usw. passen hier nicht
		if e.path == aggBandMark {
			a.bandMenu(p)
		} else if e.path != copyAllMarker {
			a.message(strings.TrimSpace(strings.TrimLeft(e.name, "»★ ")), "Das ist eine Verknüpfung. Zum Öffnen bitte doppelklicken.")
		} else if a.choose("Ganzes Medium kopieren", "Zum Kopieren des ganzen Mediums bitte doppelklicken.\n\nKopiert wird in den Ordner der anderen Spalte:\n"+tail(a.p[1-i].path, 60), false, "OK", "Jetzt kopieren") == 1 {
			a.copyWholeMedium()
		}
		return
	}
	other := a.p[1-i].path
	items := []string{markAllText, unmarkText, "", "Ansehen", "Bearbeiten", "",
		"Kopieren  → " + tail(other, 24), "Verschieben → " + tail(other, 24), "Dateien sortieren ...", "",
		"Umbenennen", "Durchnummerieren ...", "Attribute ändern ...", "Senden an ...", "", "Löschen", "", "Eigenschaften"}
	path := p.full(*e)
	media := !e.dir && !isPhonePath(path) && canPreview(path) && !isImage(path) && !isDoc(path)
	if media {
		off := a.cfg.NoVideoSound
		if isAudio(path) {
			off = a.cfg.NoAudioPrev
		}
		items = append(items, "", "Ton in der Voransicht: "+map[bool]string{false: "an (ausschalten)", true: "aus (einschalten)"}[off])
	}
	if !e.dir && isVideo(path) {
		if !media {
			items = append(items, "")
		}
		items = append(items, fixItem)
	}
	if !e.dir && !e.up && !isPhonePath(path) {
		if !media && !isVideo(path) {
			items = append(items, "")
		}
		items = append(items, salvMenu)
	}
	if !isPhonePath(path) {
		items = append(items, "", onlyMenu)
	}
	n := a.popup(px, py, items)
	if n >= 0 && n < len(items) && items[n] == onlyMenu {
		var src []source
		for _, e := range p.chosen() {
			src = append(src, source{path: p.full(e)})
		}
		if len(src) > 0 {
			a.organizeSome(src, px, py)
		}
		return
	}
	if n >= 0 && n < len(items) && items[n] == salvMenu {
		a.salvageChosen(p)
		return
	}
	if n >= 0 && n < len(items) && items[n] == fixItem {
		a.fixVideos(p)
		return
	}
	switch n {
	case 0:
		p.markAll(true)
	case 1:
		p.markAll(false)
	case 3:
		a.viewOrEnter()
	case 4:
		if lxIs(p.path) {
			a.message("Linux-Partition", "Andere Programme kommen nicht an diese Datei heran.\nBitte mit F5 herauskopieren, bearbeiten und wieder zurückkopieren.")
		} else if !e.dir && !a.readOnly(p.path) {
			a.fault(openWith(p.full(*e), true))
		}
	case 6:
		a.copyChosen(false)
	case 7:
		a.copyChosen(true)
	case 8:
		a.organizeChosen(p)
	case 10:
		a.renameEntry(p, p.current())
	case 11:
		a.numberFiles(p)
	case 12:
		a.attributes(p)
	case 13:
		a.sendToMenu(p, px, py)
	case 15:
		a.remove()
	case 17:
		a.properties(p)
	case 19:
		if isAudio(path) {
			a.cfg.NoAudioPrev = !a.cfg.NoAudioPrev
			a.cfg.save()
		} else {
			a.toggleSound()
		}
	}
}

func (a *app) renameEntry(p *panel, e *entry) {
	if e == nil || e.up {
		return
	}
	if a.readOnly(p.path) {
		return
	}
	n, ok := a.input("Umbenennen", "Neuer Name (mit Endung):", e.name)
	if !ok || n == e.name {
		return
	}
	if strings.ContainsAny(n, `\/:*?"<>|`) {
		a.message("Umbenennen", "Der Name enthält ein unerlaubtes Zeichen.")
		return
	}
	dir := filepath.Dir(p.full(*e))
	if _, err := rdLstat(filepath.Join(dir, n)); err == nil {
		a.message("Umbenennen", "Ein Eintrag mit diesem Namen gibt es schon.")
		return
	}
	if err := fsRename(p.full(*e), filepath.Join(dir, n)); err != nil {
		a.fault(err)
		return
	}
	a.recordWork(dir)
	indexMoved(p.full(*e), filepath.Join(dir, n))
	a.reload()
	p.focus(n)
}

var numberOrders = []string{"Name (A–Z)", "Endung, dann Name", "Größe aufsteigend", "Größe absteigend",
	"Änderungsdatum", "Erstellungs-/Kopierdatum"}

// numberFiles hängt an die gewählten Dateien eine laufende Nummer an, in einer
// vom Benutzer bestimmten Reihenfolge. Beispiel: e.bat → e1.bat, e2.bat ...
func (a *app) numberFiles(p *panel) {
	if a.readOnly(p.path) {
		return
	}
	var files []entry
	for _, e := range p.chosen() {
		if !e.dir && !e.up {
			files = append(files, e)
		}
	}
	if len(files) == 0 {
		a.message("Durchnummerieren", "Keine Dateien gewählt. Erst mit Einfg/Leertaste markieren oder den Cursor auf eine Datei stellen.")
		return
	}
	ord := a.list("Durchnummerieren – Reihenfolge", "Wonach sollen die Nummern vergeben werden?", numberOrders, 0, nil)
	if ord < 0 {
		return
	}
	base, ok := a.inputOpt("Durchnummerieren", fmt.Sprintf("%d Dateien. Gemeinsamer Name (leer = jeden Dateinamen behalten):", len(files)), "", true)
	if !ok {
		return
	}
	sort.SliceStable(files, func(x, y int) bool {
		a2, b2 := files[x], files[y]
		switch ord {
		case 1:
			if ex, ey := strings.ToLower(filepath.Ext(a2.name)), strings.ToLower(filepath.Ext(b2.name)); ex != ey {
				return ex < ey
			}
		case 2:
			return a2.size < b2.size
		case 3:
			return a2.size > b2.size
		case 4:
			return a2.mtime.Before(b2.mtime)
		case 5:
			return a2.created.Before(b2.created)
		}
		return strings.ToLower(a2.name) < strings.ToLower(b2.name)
	})
	width := len(fmt.Sprint(len(files)))
	type ren struct{ from, to string }
	var plan []ren
	seen := map[string]bool{}
	for i, f := range files {
		stem := strings.TrimSuffix(f.name, filepath.Ext(f.name))
		if base != "" {
			stem = base
		}
		name := fmt.Sprintf("%s%0*d%s", stem, width, i+1, filepath.Ext(f.name))
		if seen[strings.ToLower(name)] {
			a.message("Durchnummerieren", "Dadurch entstünden gleiche Namen. Bitte einen gemeinsamen Namen angeben.")
			return
		}
		seen[strings.ToLower(name)] = true
		plan = append(plan, ren{p.full(f), filepath.Join(p.path, name)})
	}
	prev := ""
	for i := 0; i < len(plan) && i < 6; i++ {
		prev += filepath.Base(plan[i].from) + "  →  " + filepath.Base(plan[i].to) + "\n"
	}
	if len(plan) > 6 {
		prev += "...\n"
	}
	if a.choose("Durchnummerieren", fmt.Sprintf("%d Dateien umbenennen?\n\n%s", len(plan), prev), false, "Umbenennen", "Abbrechen") != 0 {
		return
	}
	// In zwei Schritten über Zwischennamen, damit sich nichts gegenseitig überschreibt.
	fails := 0
	var ch idxChange
	defer func() { ch.apply() }()
	old := make([]string, len(plan))
	for i := range plan {
		ch.files(plan[i].from, plan[i].to)
		old[i] = plan[i].from
		tmp := addName(plan[i].from, fmt.Sprintf(".mcren%d~", i))
		if fsRename(plan[i].from, tmp) != nil {
			fails++
			plan[i].from = ""
			continue
		}
		plan[i].from = tmp
	}
	for i, r := range plan {
		if r.from == "" {
			continue
		}
		if err := fsRename(r.from, r.to); err != nil {
			fsRename(r.from, old[i]) // alten Namen zurück
			fails++
		}
	}
	a.reload()
	if fails > 0 {
		a.message("Durchnummerieren", fmt.Sprintf("%d Dateien konnten nicht umbenannt werden (gesperrt oder schreibgeschützt).", fails))
	}
}

func (a *app) sendToMenu(p *panel, px, py int) {
	var paths []string
	for _, e := range p.chosen() {
		paths = append(paths, p.full(e))
	}
	if len(paths) == 0 {
		return
	}
	entries := sendToEntries()
	items := []string{"E-Mail-Anhang (Standardprogramm)"}
	for _, s := range entries {
		items = append(items, s.name)
	}
	n := a.popup(px, py, items)
	if n < 0 {
		return
	}
	if n == 0 {
		a.fault(mapiSend(paths))
		return
	}
	a.fault(sendToRun(entries[n-1].target, paths))
}

func attrText(e entry) string {
	var s []string
	if e.readonly {
		s = append(s, "schreibgeschützt")
	}
	if e.hidden {
		s = append(s, "versteckt")
	}
	if e.system {
		s = append(s, "System")
	}
	if len(s) == 0 {
		return "normal"
	}
	return strings.Join(s, ", ")
}

func dateText(t time.Time) string {
	if t.IsZero() {
		return "unbekannt"
	}
	return t.Format("02.01.2006 15:04:05")
}

// properties zeigt Eigenschaften; bei Ordnern mit Anzahl der Dateien und Größe.
func (a *app) properties(p *panel) {
	es := p.chosen()
	if len(es) == 0 {
		return
	}
	var sum int64
	var files, dirs int
	err := a.busy("Berechne Größe ...", func(stop func() bool, show func(string)) error {
		for _, e := range es {
			full := p.full(e)
			if !e.dir {
				files++
				sum += e.size
				continue
			}
			if adbIsPath(full) || mtpIsPath(full) || idevIsPath(full) {
				st, err := deviceDirStat(full, stop, show) // Geräteordner: rekursiv summieren (gecacht)
				if err != nil {
					return err
				}
				sum += st.sum
				files += st.files
				dirs += st.dirs
				continue
			}
			err := rdWalk(full, func(_ string, d os.DirEntry, err error) error {
				if stop() {
					return errCancelled
				}
				if err != nil {
					return nil
				}
				if d.IsDir() {
					dirs++
				} else {
					files++
					if in, e := d.Info(); e == nil {
						sum += in.Size()
					}
				}
				show(fmt.Sprintf("%d Dateien, %s", files, human(sum)))
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		a.fault(err)
		return
	}
	var lines []string
	if len(es) == 1 {
		e := es[0]
		typ := "Datei"
		if e.dir {
			typ = "Ordner"
		} else if x := filepath.Ext(e.name); x != "" {
			typ = strings.ToUpper(strings.TrimPrefix(x, ".")) + "-Datei"
		}
		lines = []string{"Name:      " + e.name, "Ort:       " + p.path, "Typ:       " + typ, ""}
		if e.dir {
			lines = append(lines, fmt.Sprintf("Inhalt:    %d Dateien, %d Ordner", files, dirs))
		}
		lines = append(lines,
			fmt.Sprintf("Größe:     %s (%s Bytes)", human(sum), thousands(sum)),
			"", "Erstellt:  "+dateText(e.created), "Geändert:  "+dateText(e.mtime),
			"Attribute: "+attrText(e))
	} else {
		lines = []string{fmt.Sprintf("%d Einträge gewählt", len(es)), "",
			fmt.Sprintf("Enthält:  %d Dateien, %d Ordner", files, dirs),
			fmt.Sprintf("Größe:    %s (%s Bytes)", human(sum), thousands(sum))}
	}
	a.message("Eigenschaften", strings.Join(lines, "\n"))
}

// attributes ändert die Datei-/Ordner-Attribute (schreibgeschützt, versteckt,
// System). Manche Änderungen – vor allem an Systemdateien – brauchen Admin.
func (a *app) attributes(p *panel) {
	if lxIs(p.path) {
		a.message("Attribute", "Diese Merkmale gibt es nur unter Windows, nicht auf einer Linux-Partition.")
		return
	}
	if a.readOnly(p.path) {
		return
	}
	es := p.chosen()
	if len(es) == 0 {
		return
	}
	ro, hidden, system, _ := getAttr(p.full(es[0]))
	canWrite := writable(p.full(es[0]))
	who := "als Administrator"
	if !isAdmin() {
		who = "als normaler Benutzer (manche Attribute brauchen Admin)"
	}
	info := []string{fmt.Sprintf("%d Eintrag/Einträge", len(es)), "Du arbeitest " + who}
	if len(es) == 1 {
		info = []string{es[0].name, "Du arbeitest " + who,
			"Zugriff: " + map[bool]string{true: "beschreibbar", false: "schreibgeschützt oder kein Schreibrecht"}[canWrite]}
	}
	fs := []field{
		{"Schreibgeschützt", func() string { return onOff(ro) }, func(int) { ro = !ro },
			"Schreibgeschützt: die Datei kann nicht verändert oder gelöscht werden, bis der Schutz entfernt wird.\n⚠ Programme können dann nicht mehr in diese Datei speichern."},
		{"Versteckt", func() string { return onOff(hidden) }, func(int) { hidden = !hidden },
			"Versteckt: erscheint im Explorer normalerweise nicht. Medusa zeigt sie trotzdem (in eigener Farbe).\n⚠ Im Explorer und in vielen Programmen findest du sie danach nicht mehr."},
		{"System", func() string { return onOff(system) }, func(int) { system = !system },
			"System: markiert die Datei als Systemdatei. Ändern braucht meist Administratorrechte.\n⚠ Bei Dateien von Windows bitte nichts ändern, sonst startet Windows vielleicht nicht mehr. Eigene Dateien mit diesem Zeichen lassen viele Programme aus, auch bei Sicherungen."},
	}
	if !a.form("Attribute ändern", info, fs, "anwenden") {
		return
	}
	var fail []string
	for _, e := range es {
		if err := setAttr(p.full(e), ro, hidden, system); err != nil {
			fail = append(fail, e.name)
		}
	}
	a.reload()
	if len(fail) > 0 {
		msg := fmt.Sprintf("%d Einträge ließen sich nicht ändern (Rechte fehlen).", len(fail))
		if !isAdmin() {
			msg += "\nTipp: Medusa als Administrator starten (Rechtsklick auf das Symbol)."
		}
		a.message("Attribute", msg)
	}
}
