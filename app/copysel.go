package app

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"medusa2/tcl"
)

// „GANZES MEDIUM KOPIEREN“: Alle Dateien, nur Medien oder einzelne Ordner.

const copySelTitle = "Vom Handy kopieren"

func (a *app) copySelect(path, target string) {
	switch a.choose(copySelTitle, "Alle Dateien\n  Der ganze Speicher, so vollständig wie möglich.\n\n"+
		"Nur Medien\n  Bilder, Videos, Audio, Dokumente, PDF, Messenger, Downloads,\n"+
		"  Programmier- und KI-Dateien, Telefonnummern. Was davon, wählst\n  du im nächsten Fenster.\n"+
		"  Nicht dabei: App-Daten, Spiele und unbekannte Dateiarten.\n\n"+
		"Ordner auswählen\n  Du hakst an, was kopiert wird.", false, "Alle Dateien", "Nur Medien", "Ordner auswählen") {
	case 0:
		src := []source{{path: path}}
		if adbIsTop(path) { // nur die Speicher, nicht das Android-System drumherum
			src = nil
			for _, st := range adbRoots(adbSerial(path)) {
				src = append(src, source{path: adbPrefix + adbSerial(path) + st.path})
			}
		}
		a.copyFlow(src, target, false, false)
	case 1:
		a.copyMediaAsk(path, target)
	case 2:
		if src := a.pickFolders(path); len(src) > 0 {
			if dst, ok := a.copySelTarget(fmt.Sprintf("%d ausgewählte Ordner sichern nach:", len(src)), target); ok {
				a.copyFolders(src, dst)
			}
		}
	}
}

// copyMediaAsk fragt Arten, Ablage und Ziel ab und kopiert dann. false = abgebrochen.
func (a *app) copyMediaAsk(path, target string) bool {
	how := tuneOwn
	for {
		if !a.mediaForm() {
			return false
		}
		var ok bool
		if how, ok = a.mediaHow(path); ok { // Esc: zurück zur Auswahl der Arten
			break
		}
	}
	dst, ok := a.copySelTarget("Ausgewählte Medien sichern nach:", target)
	if !ok {
		return false
	}
	var tune *phoneTune
	switch how {
	case tuneUse:
		t := a.cfg.Tune[tuneKey(path)]
		tune = &t
	case tuneTest:
		if tune, ok = a.tuneAsk(path, dst); !ok {
			return false
		}
	}
	a.copyMedia(path, dst, tune)
	return true
}

func (a *app) copySelTarget(label, target string) (string, bool) {
	dst := a.abs(target)
	if !a.cfg.AutoCopy {
		in, ok := a.input(copySelTitle, label, dst)
		if !ok {
			return "", false
		}
		dst = a.abs(in)
	}
	return dst, a.phoneTo(dst)
}

// phoneTo: Vom Handy schreiben Windows oder adb selbst, und beide kennen Linux nicht.
func (a *app) phoneTo(dst string) bool {
	if lxIs(dst) {
		a.message("Linux-Partition", "Direkt vom Handy geht das noch nicht.\nBitte erst auf den PC kopieren und von dort mit F5 auf die Linux-Partition.")
		return false
	}
	return true
}

// mtpItemJob kopiert den Eintrag path nach local (Zielpfad einschließlich Name).
func mtpItemJob(dst, path, local, vars, args string) mtpJob {
	dev, segs := mtpDeviceName(path), mtpSegments(path)
	parent, item := segs[:len(segs)-1], segs[len(segs)-1]
	return mtpJob{name: item, script: psHead() + psNavigate(dev, parent) +
		"$it=$null; foreach($i in $f.Items()){ if($i.Name -eq " + psQuote(item) + "){ $it=$i; break } }\nif($it -eq $null){ exit 1 }\n" +
		mtpCopyTreeFunc() + vars + psAt(parent) + "CopyTree $it (Fit " + psQuote(filepath.Dir(local)) + " " + psQuote(filepath.Base(local)) + " 200)" + args + "\nRunPlan\n" + psStillThere(dev, segs), dst: dst, full: fullOf(segs)}
}

// mtpRoots: die Speicher des Handys (oder der eine, in dem man steht).
func (a *app) mtpRoots(path string) (src []source) {
	gone := false
	a.busy(copySelTitle, func(stop func() bool, show func(string)) error {
		a.mtpReady(mtpDeviceName(path), stop, show)
		if gone = stop(); !gone {
			src = mtpExpand([]source{{path: path}})
		}
		return nil
	})
	if gone {
		return nil
	}
	if len(src) == 0 {
		a.message(copySelTitle, "Kein Speicher sichtbar. Bitte am Handy entsperren und\n„Dateiübertragung (MTP)“ wählen.")
	}
	return src
}

// mediaForm: Welche Arten kommen mit? Die Wahl bleibt gemerkt.
func (a *app) mediaForm() bool {
	off := maps.Clone(a.cfg.MediaOff)
	if off == nil {
		off = map[string]bool{}
	}
	off["sms"] = mediaIsOff(off, "sms")
	var fs []field
	for _, k := range mediaSorts {
		fs = append(fs, field{k.label, func() string {
			if off[k.id] {
				return "–  nein"
			}
			return "✔  ja"
		}, func(int) { off[k.id] = !off[k.id] }, k.help})
	}
	for {
		if !a.form("Nur Medien: Was soll mit?", []string{"Umschalten mit Pfeil links/rechts, Leertaste oder Klick"}, fs, "weiter") {
			return false
		}
		n := 0
		for _, k := range mediaSorts {
			if !off[k.id] {
				n++
			}
		}
		if n > 0 {
			break
		}
		a.message(copySelTitle, "Bitte mindestens eine Art auswählen.")
	}
	a.cfg.MediaOff = off
	a.cfg.save()
	return true
}

// mediaHow: Wie wird kopiert, und wie liegt es am Ziel?
func (a *app) mediaHow(path string) (how int, ok bool) {
	off, sorted, same, deep := a.cfg.NoMtpPlan, a.cfg.MediaSort, a.cfg.SortSame, a.cfg.sortDeep()
	cat := !a.cfg.NoSortCat
	key := ""
	var fs []field
	info := []string{"Umschalten mit Pfeil links/rechts, Leertaste oder Klick"}
	if mtpIsPath(path) {
		key = phoneKey(mtpDeviceName(path))
		off = off || a.cfg.PlanOff[key]
	}
	was := off
	info = append(info, "", "Ordner vorher orchestrieren: dauert am Anfang länger, ist aber", "besser für die Übertragung und am Ende doch schneller.",
		"Normales Kopieren: ohne Fahrplan, ohne voriges Einlesen der Ordner.")
	fs = append(fs, field{"Ablauf", func() string {
		if off {
			return "normales Kopieren, ohne Fahrplan"
		}
		return "Ordner vorher orchestrieren (Standard)"
	}, func(int) { off = !off }, "Orchestrieren: erst alle Ordner vorlesen, die Ordner am Ziel anlegen, dann Ordner für Ordner kopieren. Normales Kopieren: gleich loslegen."})
	fs = append(fs, field{"Ablage am Ziel", func() string {
		if sorted {
			return "Dateien sortieren"
		}
		return "Standard"
	}, func(int) { sorted = !sorted }, "Standard: Ordner wie am Handy. Dateien sortieren: Bilder, Videos, Audio usw., darin ein Ordner je Jahr, keine Handy- oder Programmordner. Jede Datei kommt gleich in ihren Ordner. Gleiche Namen werden per Hash verglichen: gleicher Inhalt bleibt einmal. Was bei anderem Inhalt geschieht, steht unter „Gleicher Name am Ziel“."})
	fs = append(fs, field{"Nach Medienkategorie ordnen", func() string {
		switch {
		case !sorted:
			return "–  (nur bei „Dateien sortieren“)"
		case cat:
			return "ja (Standard)"
		}
		return "nein"
	}, func(int) { cat = !cat }, "Nur bei „Dateien sortieren“. Trennt nach Herkunft: Bilder, darin Kamera-Bilder, WhatsApp-Bilder, Download-Bilder, KI-Bilder, Screenshots und Sonstige Bilder. Ebenso bei Videos, Audio, Dokumenten, PDFs und Archiven. Medusa erkennt das am Ordner und am Namen, Screenshots auch am Bildschirmformat. Bilder und Videos unter 320 x 240 Punkten und Audio unter einer Minute kommen nach Kleine Bilder, Kleine Videos und Kleine Audios."})
	fs = append(fs, field{"Ordner nach Datum", func() string {
		switch {
		case !sorted:
			return "–  (nur bei „Dateien sortieren“)"
		case deep < 0:
			return "keine, nur nach Typ"
		case deep == 1:
			return "Jahr und Monat"
		case deep == 2:
			return "Jahr, Monat und Tag"
		}
		return "nur Jahr (Standard)"
	}, func(d int) { deep = (deep+1+d+4)%4 - 1 }, "Nur bei „Dateien sortieren“. Nur Jahr: zum Beispiel Bilder, darin 2024. Jahr und Monat: Bilder, darin 2024, darin 05 Mai. Jahr, Monat und Tag: darin noch ein Ordner mit dem Datum, zum Beispiel 2024-05-03. Nur nach Typ: alle Bilder in einen Ordner, alle Videos in einen und so weiter, ohne Jahr."})
	sf := sameField(&same)
	sf.help = "Nur bei „Dateien sortieren“. " + sf.help
	fs = append(fs, sf)
	noKick := a.cfg.NoAdbKick
	if adbIsPath(path) {
		fs = append(fs, kickField(&noKick))
	}
	last, known := a.cfg.Tune[tuneKey(path)]
	touched := false // „meine Einstellung“ ausgesucht: dann nach den Werten fragen
	if known && a.cfg.TuneUse {
		how = tuneUse
	}
	fs = append(fs, field{"Geschwindigkeit", func() string {
		switch how {
		case tuneUse:
			return "optimale Werte, gemessen am " + last.Date
		case tuneTest:
			return "individuell ermitteln (Test)"
		}
		return "meine Einstellung"
	}, func(d int) {
		touched = true
		if how = (how + d + 3) % 3; how == tuneUse && !known {
			how = (how + d + 3) % 3
		}
	}, "Bleibt gespeichert, bis du es änderst. Meine Einstellung: Beim Auswählen fragt Medusa nach deinen Werten. Individuell ermitteln: Vor der Kopie misst Medusa mit Dateien vom Handy, wie viele auf einmal am schnellsten sind, ob Abwarten nötig ist und welche Pause passt, getrennt für kleine (1 bis 200 KB) und große (um 40 MB). Du siehst alle Werte vor dem Kopieren. Dauert ein bis zwei Minuten."})
	for {
		if !a.form("Nur Medien: Wie soll kopiert werden?", info, fs, "weiter") {
			return 0, false
		}
		if how != tuneOwn || !touched || a.ownForm(adbIsPath(path)) {
			break
		}
	}
	a.cfg.MediaSort, a.cfg.SortSame = sorted, same
	a.cfg.NoSortCat, a.cfg.NoAdbKick = !cat, noKick
	a.cfg.SortType, a.cfg.SortMonth, a.cfg.SortDay = deep < 0, deep > 0, deep == 2
	a.cfg.TuneUse = how == tuneUse || how == tuneTest
	if off != was {
		if off {
			a.cfg.NoMtpPlan = true
		} else {
			a.cfg.NoMtpPlan = false
			m := maps.Clone(a.cfg.PlanOff) // hing dort einmal, soll es aber wieder versuchen
			delete(m, key)
			a.cfg.PlanOff = m
		}
	}
	a.cfg.save()
	return how, true
}

func (a *app) copyMedia(path, dst string, tune *phoneTune) {
	plan := newMediaPlan(a.cfg.MediaOff)
	var sorts *sorter
	base := dst // hierhin wird kopiert
	if a.cfg.MediaSort {
		dev := "adb " + adbSerial(path)
		if mtpIsPath(path) {
			dev = phoneKey(mtpDeviceName(path))
		}
		sorts = newSorter(dst, dev)
		sorts.rule, sorts.deep, sorts.cat = a.cfg.SortSame, a.cfg.sortDeep(), !a.cfg.NoSortCat
		if n := sorts.elsewhere(); n > 0 {
			switch a.choose("Nur Medien: Neue Ordnung", fmt.Sprintf("Im Ziel liegen von früher rund %s Dateien, die anders\ngeordnet sind als jetzt eingestellt.\n\nSollen sie in die neuen Ordner umziehen? Sie werden nur\nverschoben, nicht noch einmal kopiert.", thousands(int64(n))), false, "Umziehen", "So lassen", "Abbrechen") {
			case 0:
				sorts.flat = true
			case 1:
				sorts.note("L\t" + sorts.layout())
			default:
				return
			}
		}
		base = sorts.stage
	}
	var dirs []string   // Zielordner der Speicher
	var copied []string // ganze Speicher am Handy (USB-Debugging)
	many := false       // mehrere Speicher (SD-Karte): dann auch in den Ordnern je Art getrennt
	homeOf := func(d string) func(string) string {
		return func(kind string) string {
			if many {
				return filepath.Join(base, kind, filepath.Base(d))
			}
			return filepath.Join(base, kind)
		}
	}
	after := func(name string, serial func() string) afterCopy {
		return func(stop func() bool, show func(string)) string {
			if plan.on["pdf"] && plan.on["chat"] && sorts == nil {
				show("PDFs aus den Messengern werden in „" + pdfDir + "“ zusammengestellt ...")
				for _, d := range dirs {
					pdfCollect(d, homeOf(d)(pdfDir), stop)
				}
			}
			if !plan.on["tel"] && !plan.on["sms"] {
				return ""
			}
			for left := adbG.resting(time.Now()); left > 0 && !stop(); left = adbG.resting(time.Now()) {
				show(fmt.Sprintf("Telefonnummern: USB-Debugging macht Pause, weiter in %d s", int(left.Seconds())+1))
				time.Sleep(500 * time.Millisecond)
			}
			serial, out := serial(), ""
			if plan.on["sms"] {
				show("SMS und MMS werden gelesen ...")
				out = saveMessages(serial, name, dst, stop, show)
			}
			if !plan.on["tel"] {
				return out
			}
			if out != "" {
				out = "\n\n" + out
			}
			show("Telefonnummern werden gesammelt ...")
			in := append(slices.Clone(dirs), filepath.Join(dst, pdfDir))
			if sorts != nil {
				in = append(dirs, filepath.Join(dst, "Kontakte"))
			}
			return savePhones(serial, name, dst, in, copied, stop) + out
		}
	}
	if adbIsPath(path) {
		serial, name := adbSerial(path), adbModel(adbSerial(path))
		var st []adbStorage
		if u := adbUnixPath(path); u == "/" || u == "" {
			if st = adbStorages(serial); len(st) == 0 {
				st = []adbStorage{{"Interner Speicher", "/sdcard"}}
			}
		} else {
			st = []adbStorage{{adbLocalName(u), u}}
		}
		many = len(st) > 1
		var jobs []adbJob
		for _, s := range st {
			d := filepath.Join(base, safeName(s.name))
			dirs, copied = append(dirs, d), append(copied, s.path)
			jobs = append(jobs, adbJob{remote: s.path, local: d, home: homeOf(d), media: &plan, dst: dst, sort: sorts, tune: a.jobTune(serial, s.path, many, tune)})
		}
		a.adbCopy("Nur Medien (USB-Debugging)", serial, false, jobs, after(name, func() string { return serial }))
		return
	}
	src := a.mtpRoots(path)
	if len(src) == 0 {
		return
	}
	many = len(src) > 1
	dev := mtpDeviceName(path)
	var jobs []mtpJob
	for _, s := range src {
		segs := mtpSegments(s.path)
		d := filepath.Join(append([]string{base}, safeNames(segs)...)...)
		dirs = append(dirs, d)
		mode, rel := rune(mediaPick), ""
		for i := range segs[1:] { // schon in einem Unterordner: dessen Art gilt
			rel = strings.Join(segs[1:i+2], "/")
			mode = plan.sub(mode, rel)
		}
		if mode == mediaSkip {
			mode = mediaPick
		}
		vars := plan.vars(homeOf(d)) + sorts.vars() + "$mroot=" + psQuote(d) + "\n"
		j := mtpItemJob(dst, s.path, d, vars, fmt.Sprintf(" '%c' %s", mode, psQuote(rel)))
		if !plan.on["chat"] { // Messenger-Ordner fehlen dann im Verzeichnis
			j.full = ""
		}
		j.sort, j.tune = sorts, tune
		jobs = append(jobs, j)
	}
	a.mtpCopyJobs("Nur Medien (MTP)", dev, src, false, jobs, after(dev, func() string { return adbSerialOf(dev) }))
}

func safeNames(l []string) (out []string) {
	for _, s := range l {
		out = append(out, safeName(s))
	}
	return out
}

// adbSerialOf: Ist dasselbe Handy auch über USB-Debugging erreichbar?
func adbSerialOf(dev string) string {
	var ready []string
	for _, s := range adbDeviceStates() {
		if s.state == "device" {
			ready = append(ready, s.serial)
		}
	}
	nodes, id := usbNodes(), mtpUsbID(dev)
	for _, s := range ready {
		if parts, seen := usbMtpOf(nodes, s); seen && id != "" {
			for _, n := range parts {
				if strings.EqualFold(n.id, id) && len(ready) == 1 {
					return s
				}
			}
		}
	}
	if l, err := mtpSeenNow(); err == nil && len(l) == 1 && len(ready) == 1 { // nur ein Handy am PC
		return ready[0]
	}
	return ""
}

// copyFolders kopiert ausgewählte Ordner an dieselbe Stelle, an die sie auch
// „Alle Dateien“ legt. Schon Kopiertes wird deshalb übersprungen.
func (a *app) copyFolders(src []source, dst string) {
	if adbIsPath(src[0].path) {
		var jobs []adbJob
		for _, s := range src {
			u := adbUnixPath(s.path)
			local := adbLocalName(u)
			for _, r := range []string{"/sdcard", "/storage/"} {
				if rest, ok := strings.CutPrefix(u, r); ok && strings.Contains(strings.Trim(rest, "/"), "/") || ok && r == "/sdcard" && rest != "" {
					root, sub := r, rest
					if r == "/storage/" {
						vol, more, _ := strings.Cut(rest, "/")
						root, sub = r+vol, more
					}
					local = filepath.Join(append([]string{adbLocalName(root)}, safeNames(strings.Split(strings.Trim(sub, "/"), "/"))...)...)
					break
				}
			}
			jobs = append(jobs, adbJob{remote: u, local: filepath.Join(dst, local), dst: dst})
		}
		a.adbCopy("Ausgewählte Ordner (USB-Debugging)", adbSerial(src[0].path), false, jobs)
		return
	}
	var jobs []mtpJob
	for _, s := range src {
		jobs = append(jobs, mtpItemJob(dst, s.path, filepath.Join(append([]string{dst}, safeNames(mtpSegments(s.path))...)...), "", ""))
	}
	a.mtpCopyJobs("Ausgewählte Ordner (MTP)", mtpDeviceName(src[0].path), src, false, jobs)
}

// pickNode ist ein Ordner in der Auswahl.
type pickNode struct {
	path, name  string
	depth       int
	on, open    bool
	kids        []*pickNode
	read, empty bool
}

// flatten: die sichtbaren Zeilen.
func pickFlat(l []*pickNode) (out []*pickNode) {
	for _, n := range l {
		out = append(out, n)
		if n.open {
			out = append(out, pickFlat(n.kids)...)
		}
	}
	return out
}

// pickSet hakt einen Ordner samt sichtbarer Unterordner an oder ab.
func pickSet(n *pickNode, on bool) {
	n.on = on
	for _, k := range n.kids {
		pickSet(k, on)
	}
}

// pickTidy: Wird ein Unterordner abgewählt, gilt auch der Ordner darüber nicht
// mehr als ganz gewählt.
func pickTidy(l []*pickNode) {
	for _, n := range l {
		pickTidy(n.kids)
		for _, k := range n.kids {
			if !k.on {
				n.on = false
			}
		}
	}
}

func pickSome(n *pickNode) bool {
	for _, k := range n.kids {
		if k.on || pickSome(k) {
			return true
		}
	}
	return false
}

// pickChosen: die obersten angehakten Ordner.
func pickChosen(l []*pickNode) (out []source) {
	for _, n := range l {
		if n.on {
			out = append(out, source{path: n.path})
		} else {
			out = append(out, pickChosen(n.kids)...)
		}
	}
	return out
}

func (n *pickNode) line() string {
	box, arrow := "[ ]", "►"
	switch {
	case n.on:
		box = "[X]"
	case pickSome(n):
		box = "[-]"
	}
	switch {
	case n.empty:
		arrow = " "
	case n.open:
		arrow = "▼"
	}
	return strings.Repeat("   ", n.depth) + arrow + " " + box + " " + n.name
}

func (a *app) pickRead(path string, depth int) (l []*pickNode, err error) {
	err = a.busy("Ordner werden gelesen ...", func(stop func() bool, show func(string)) error {
		type res struct {
			l   []mtpEntry
			err error
		}
		c := make(chan res, 1)
		go func() { x, e := deviceListing(path); c <- res{x, e} }()
		for {
			select {
			case r := <-c:
				for _, e := range r.l {
					if e.dir {
						p := mtpJoin(path, e.name)
						if adbIsPath(path) {
							p = adbJoin(path, e.name)
						}
						l = append(l, &pickNode{path: p, name: e.name, depth: depth})
					}
				}
				return r.err
			case <-time.After(100 * time.Millisecond):
				if stop() {
					return errCancelled
				}
			}
		}
	})
	return l, err
}

// pickFolders zeigt die Ordner des Handys zum Anhaken.
func (a *app) pickFolders(path string) []source {
	if mtpIsPath(path) {
		if len(a.mtpRoots(path)) == 0 {
			return nil
		}
	}
	top, err := a.pickRead(path, 0)
	if err != nil && err != errCancelled {
		a.fault(err)
	}
	if err != nil {
		return nil
	}
	if len(top) == 0 {
		a.message(copySelTitle, "Hier gibt es keine Ordner.")
		return nil
	}
	sel := 0
	toggle := func(n *pickNode) {
		pickSet(n, !n.on)
		pickTidy(top)
	}
	fold := func(n *pickNode, open bool) {
		if open && !n.read {
			kids, e := a.pickRead(n.path, n.depth+1)
			if e != nil {
				return
			}
			n.kids, n.read, n.empty = kids, true, len(kids) == 0
			if n.on {
				pickSet(n, true)
			}
		}
		n.open = open && !n.empty
	}
	prev := tcl.Button1 | tcl.ButtonSecondary
	first := 0
	for {
		rows := pickFlat(top)
		sel = clamp(sel, 0, len(rows)-1)
		chosen := pickChosen(top)
		a.draw()
		h := max(min(len(rows), a.h-9), 1)
		first = clamp(first, sel-h+1, sel)
		first = clamp(first, 0, max(len(rows)-h, 0))
		w := min(70, a.w-6)
		x, y, iw := a.box("Ordner auswählen", w, h+4, colDlg)
		for i := range h {
			if first+i >= len(rows) {
				break
			}
			fg, bg := colDlgTx, colDlg
			if first+i == sel {
				fg, bg = colBlack, colTitle
			}
			a.solid(x, y+i, fit(rows[first+i].line(), iw), fg, bg)
		}
		a.solid(x, y+h, fit("Leertaste = anhaken   → = aufklappen   ← = zuklappen   * = alle", iw), colDim, colDlg)
		go1, stop1 := "[ Kopieren ]", "[ Abbrechen ]"
		num := fmt.Sprintf("%d Ordner gewählt", len(chosen))
		if len(chosen) == 1 {
			num = "1 Ordner gewählt"
		}
		by := y + h + 2
		a.solid(x, by, fit(num, iw), colDlgTx, colDlg)
		cx := x + iw - len(stop1)
		gx := cx - len(go1) - 2
		bg := colTitle
		if len(chosen) == 0 {
			bg = colDim
		}
		a.solid(gx, by, go1, colBlack, bg)
		a.solid(cx, by, stop1, colDlgTx, colDlg)
		switch ev := a.next().(type) {
		case *tcl.EventMouse:
			mx, my := ev.Position()
			btn := ev.Buttons()
			click := btn&tcl.Button1 != 0 && prev&tcl.Button1 == 0
			right := btn&tcl.ButtonSecondary != 0 && prev&tcl.ButtonSecondary == 0
			prev = btn
			switch {
			case right:
				return nil
			case btn&tcl.WheelUp != 0:
				sel--
			case btn&tcl.WheelDown != 0:
				sel++
			case click && my == by && mx >= gx && mx < gx+len(go1) && len(chosen) > 0:
				return chosen
			case click && my == by && mx >= cx && mx < cx+len(stop1):
				return nil
			case click && my >= y && my < y+h && mx >= x && mx < x+iw && first+my-y < len(rows):
				sel = first + my - y
				if n := rows[sel]; mx < x+3*n.depth+2 {
					fold(n, !n.open)
				} else {
					toggle(n)
				}
			}
		case *tcl.EventKey:
			n := rows[sel]
			switch {
			case ev.Key() == tcl.KeyEscape || ev.Key() == tcl.KeyF10:
				return nil
			case ev.Key() == tcl.KeyEnter:
				if len(chosen) > 0 {
					return chosen
				}
				toggle(n)
			case ev.Key() == tcl.KeyUp:
				sel--
			case ev.Key() == tcl.KeyDown:
				sel++
			case ev.Key() == tcl.KeyPgUp:
				sel -= h
			case ev.Key() == tcl.KeyPgDn:
				sel += h
			case ev.Key() == tcl.KeyHome:
				sel = 0
			case ev.Key() == tcl.KeyEnd:
				sel = len(rows) - 1
			case ev.Key() == tcl.KeyRight:
				fold(n, true)
			case ev.Key() == tcl.KeyLeft:
				fold(n, false)
			case ev.Rune() == ' ':
				toggle(n)
				sel++
			case ev.Rune() == '*':
				all := len(chosen) != len(top)
				for _, t := range top {
					pickSet(t, all)
				}
			}
		}
	}
}
