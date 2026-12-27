package app

import (
	"fmt"
	"time"

	"medusa2/tcl"
)

// watchDrives beobachtet im Hintergrund die Laufwerke. Taucht ein neues Gerät
// auf (USB-Stick, Speicherkarte, externe Platte, Handy im Datenträgermodus),
// fragt Medusa bei jedem Anstecken, ob es getestet werden soll, auch bei schon
// bekannten. Während kopiert wird, fragt es nicht (siehe plugin.go).
func (a *app) watchDrives() {
	seen := map[string]bool{}
	var roots []string
	for _, d := range listDrives() {
		if d.kind == "Wechsel" || d.kind == "Fest" || d.kind == "CD/DVD" || lxIs(d.root) {
			roots = append(roots, d.root)
		}
		seen[d.root] = true // Startzustand: vorhandene Laufwerke nicht abfragen
	}
	awakeApply(quietDrives())
	go thumbs.sweep(roots)
	n := 0
	phones := plugWatch{}
	var copied time.Time
	for !a.quit {
		time.Sleep(2 * time.Second)
		if a.copying() {
			copied = time.Now()
		}
		busy := time.Since(copied) < copyRest
		if n++; n%4 == 0 {
			noteNoDrive()
		}
		cur := quietDrives()
		now, wait := plugKeys(cur)
		if len(now)+len(phones) > 0 {
			nodes := usbNodes()
			for _, k := range phones.step(time.Now(), now, nodes, wait) {
				if !phones.samePhoneAsked(k, nodes) {
					a.queuePhoneTest(plug{k, busy})
				}
			}
		}
		live := map[string]bool{}
		changed := false
		for _, d := range cur {
			live[d.root] = true
			if seen[d.root] {
				continue
			}
			seen[d.root] = true
			idxRetry(d.root)
			changed = true // neues Laufwerk/Gerät -> Computer-Ansicht auffrischen
			if lxIs(d.root) || d.kind == "CD/DVD" || d.kind == "Netz" || d.kind == "?" || d.kind == "MTP" || d.kind == "ADB" || d.kind == "APPLE" {
				a.maybeArchivePrompt(d) // Handy/Tablet: evtl. „Archiv aktualisieren?" anbieten
				continue                // Geräte (Handy/Tablet) sind keine testbaren Datenträger
			}
			in := inspectDisk(d.root)
			if _, known := a.cfg.Profiles[in.key]; known && busy {
				continue // bekannt, und gerade wird kopiert: nicht fragen
			}
			a.queueNewDrive(d.root)
		}
		for r := range seen { // abgesteckte Laufwerke vergessen -> Wiederanstecken wird erkannt
			if !live[r] {
				delete(seen, r)
				changed = true
			}
		}
		thumbs.present(live, time.Now())
		// Hat sich die Geräteliste geändert (z. B. ein Handy asynchron erkannt),
		// die Ansicht auffrischen, damit es sofort erscheint/verschwindet.
		if changed {
			go awakeApply(cur)
			a.queueDevRefresh()
		}
	}
}

func (a *app) queueNewDrive(root string) {
	a.driveMu.Lock()
	a.pendingDrives = append(a.pendingDrives, root)
	a.driveMu.Unlock()
	if a.s != nil {
		a.s.PostEvent(tcl.NewEventInterrupt(nil)) // Hauptschleife aufwecken
	}
}

func (a *app) popNewDrive() (string, bool) {
	if a.copying() {
		return "", false // bleibt vorgemerkt
	}
	a.driveMu.Lock()
	defer a.driveMu.Unlock()
	if len(a.pendingDrives) == 0 {
		return "", false
	}
	r := a.pendingDrives[0]
	a.pendingDrives = a.pendingDrives[1:]
	return r, true
}

// newDriveDialog fragt für ein angestecktes Gerät: Schnell, Ausführlich oder
// kein Test. Ein bekanntes behält dann seine Werte, ein neues wird als "immer nur 1 Datei gleichzeitig"
// gemerkt (sicher für Handys/USB/Speicherkarten).
func (a *app) newDriveDialog(root string) {
	var label string
	found := false
	for _, d := range listDrives() {
		if samePath(d.root, root) {
			label, found = d.label, true
			break
		}
	}
	if !found {
		return // schon wieder abgesteckt
	}
	in := inspectDisk(root)
	old, known := a.cfg.Profiles[in.key]
	body := fmt.Sprintf("%s %s  (%s)\n\n"+
		"Gerät jetzt vermessen, damit Medusa das beste Tempo kennt?\n"+
		"\"Schnell\" dauert ~1 min, \"Ausführlich\" misst auch den Cache-Einbruch.\n\n"+
		"Tipp: Für ein genaues Ergebnis andere Programme schließen (vor allem den\n"+
		"Webbrowser) und den Computer während des Tests in Ruhe lassen.\n\n"+
		"Ohne Test kopiert Medusa sicherheitshalber nur EINE Datei gleichzeitig –\n"+
		"gut für Handys, USB-Sticks und Speicherkarten, die bei mehreren\n"+
		"gleichzeitig abschmieren oder verweigern.\n\n"+
		"Die Wahl wird für dieses Gerät gemerkt (auch beim Wiederanstecken).",
		root, label, in.describe())
	title := "Neues Laufwerk erkannt"
	if known {
		title = "Laufwerk angesteckt"
		body = fmt.Sprintf("%s %s  (%s)\nZuletzt getestet: %s\n\n"+
			"Jetzt neu vermessen? \"Schnell\" dauert ~1 min, \"Ausführlich\" misst auch\n"+
			"den Cache-Einbruch. Bei \"Nein\" gelten die gemerkten Werte weiter.",
			root, label, in.describe(), old.lastText())
	}
	switch a.choose(title, body, false, "Schnell", "Ausführlich", "Nein") {
	case 0:
		a.benchAll("Laufwerkstest", []string{root}, false, false)
	case 1:
		a.benchAll("Laufwerkstest (ausführlich)", []string{root}, true, false)
	default: // Nein oder Esc: ein neues als Einzel-Gerät merken
		if known {
			return
		}
		if a.cfg.Profiles == nil {
			a.cfg.Profiles = map[string]profile{}
		}
		pr := a.cfg.Profiles[in.key]
		pr.Single = true
		pr.Workers, pr.SmallWorkers, pr.BurstWorkers, pr.SustainWorkers = 1, 1, 1, 1
		if pr.BlockMB == 0 {
			pr.BlockMB = 16
		}
		pr.Tested = time.Now().Format("02.01.2006")
		a.cfg.Profiles[in.key] = pr
		noteProfile(in.key, pr)
		a.cfg.save()
	}
	a.drives = listDrives()
	a.reload()
}

// lastText: Ergebnis des letzten Tests in einer Zeile.
func (p profile) lastText() string {
	if p.SeqRead+p.SingleRate == 0 {
		return "noch nie (1 Datei nach der anderen)"
	}
	s := "am " + p.Tested
	if p.SeqRead > 0 {
		s += ", liest " + mbs(p.SeqRead)
	}
	if p.SingleRate > 0 {
		s += ", schreibt " + mbs(p.SingleRate)
	}
	return s
}
