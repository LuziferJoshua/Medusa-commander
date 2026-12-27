package app

import (
	"os"
	"path/filepath"
	"strings"

	"medusa2/tcl"
)

// archiveTarget fragt vor einer Komplett-Sicherung, ob in ein Geräte-Archiv
// gesichert werden soll. Existiert das Archiv (Ordner mit dem Gerätenamen)
// bereits, lautet die Frage „aktualisieren?". Rückgabe: Zielordner, ob
// Archivmodus, und ok=false bei Abbruch.
func (a *app) archiveTarget(deviceName, base string) (target string, archive bool, ok bool) {
	arc := filepath.Join(base, safeName(deviceName))
	exists := false
	if fi, e := os.Stat(lp(arc)); e == nil && fi.IsDir() {
		exists = true
	}
	var title, body, yes string
	if exists {
		title = "Geräte-Archiv aktualisieren"
		yes = "Archiv aktualisieren"
		body = "Archiv „" + deviceName + "“ gefunden.\n\n" +
			"Möchten Sie das Archiv aktualisieren?\n" +
			"Es werden nur NEUE und geänderte Dateien ergänzt – vorhandene\n" +
			"(gleich große) werden geprüft und nicht erneut kopiert."
	} else {
		title = "Geräte-Archiv anlegen"
		yes = "Archiv anlegen"
		body = "Archivverzeichnis „" + deviceName + "“ anlegen?\n\n" +
			"JA: Es wird ein Ordner mit dem Gerätenamen angelegt. Beim nächsten\n" +
			"Anschließen wird nur noch ergänzt (nur neue/geänderte Dateien),\n" +
			"statt alles neu zu kopieren. So kannst du für mehrere Altgeräte\n" +
			"eigene Archive führen, die sich fortlaufend aktualisieren."
	}
	switch a.choose(title, body, false, yes, "Normal sichern", "Abbrechen") {
	case 0:
		a.rememberArchive(deviceName, arc) // für Auto-Aktualisierung beim nächsten Anschließen
		return arc, true, true
	case 1:
		return base, false, true
	default:
		return "", false, false
	}
}

// rememberArchive merkt sich den Archivordner eines Geräts in der Konfiguration.
func (a *app) rememberArchive(deviceName, path string) {
	if a.cfg.Archives == nil {
		a.cfg.Archives = map[string]string{}
	}
	if a.cfg.Archives[deviceName] != path {
		a.cfg.Archives[deviceName] = path
		a.cfg.save()
	}
}

type archiveHit struct{ name, path, dev string }

func (a *app) queueArchivePrompt(name, path, dev string) {
	a.driveMu.Lock()
	for _, h := range a.pendingArchives {
		if h.name == name { // schon in der Warteschlange
			a.driveMu.Unlock()
			return
		}
	}
	a.pendingArchives = append(a.pendingArchives, archiveHit{name, path, dev})
	a.driveMu.Unlock()
	if a.s != nil {
		a.s.PostEvent(tcl.NewEventInterrupt(nil))
	}
}

func (a *app) popArchivePrompt() (archiveHit, bool) {
	a.driveMu.Lock()
	defer a.driveMu.Unlock()
	if len(a.pendingArchives) == 0 {
		return archiveHit{}, false
	}
	h := a.pendingArchives[0]
	a.pendingArchives = a.pendingArchives[1:]
	return h, true
}

// maybeArchivePrompt prüft bei einem neu erkannten Gerät, ob dafür schon ein
// Archiv existiert – wenn ja, wird eine Aktualisierungs-Frage angestoßen. Ohne
// passendes Archiv passiert nichts (keine Nachfrage).
func (a *app) maybeArchivePrompt(d driveInfo) {
	var name string
	switch d.kind {
	case "MTP":
		name = mtpDeviceName(d.root)
	case "ADB":
		if !adbIsStorageRoot(d.root) { // Stammverzeichnis bzw. nicht freigegeben
			return
		}
		name = adbModel(adbSerial(d.root))
	default:
		return
	}
	if name == "" || a.cfg.Archives == nil {
		return
	}
	arc, ok := a.cfg.Archives[name]
	if !ok {
		return
	}
	if fi, e := os.Stat(lp(arc)); e != nil || !fi.IsDir() {
		return // Archivordner gibt es nicht mehr
	}
	a.queueArchivePrompt(name, arc, d.root)
}

// archiveUpdateDialog fragt beim Anschließen, ob das vorhandene Archiv jetzt
// aktualisiert werden soll, und startet ggf. die inkrementelle Sicherung.
func (a *app) archiveUpdateDialog(h archiveHit) {
	here := false
	for _, d := range listDrives() {
		if d.root == h.dev {
			here = true
			break
		}
	}
	if !here {
		return // Gerät schon wieder weg
	}
	body := "Für „" + h.name + "“ gibt es bereits ein Archiv:\n" + h.path + "\n\n" +
		"Jetzt aktualisieren? Es werden nur neue/geänderte Dateien ergänzt."
	if a.choose("Geräte-Archiv gefunden", body, false, "Archiv aktualisieren", "Später") != 0 {
		return
	}
	switch {
	case mtpIsPath(h.dev):
		a.backupMtpRun(mtpDeviceName(h.dev), h.path)
	case adbIsPath(h.dev):
		a.backupAdbRun(adbSerial(h.dev), h.path)
	}
}

// adbModel liefert einen lesbaren Gerätenamen (ro.product.model), sonst die Seriennummer.
func adbModel(serial string) string {
	out, err := adbRun("-s", serial, "shell", "getprop", "ro.product.model")
	m := strings.TrimSpace(out)
	if err != nil || m == "" {
		return serial
	}
	return strings.ReplaceAll(m, "_", " ")
}
