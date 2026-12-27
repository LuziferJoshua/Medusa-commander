package app

import (
	"maps"
	"strings"
)

// Die Auswahl vor „Dateien sortieren“: Welche Arten kommen mit?

type sortPick struct {
	label string
	kinds []string // Ordner der ersten Ebene, siehe sortKindPC
	help  string
}

var sortPicks = func() (l []sortPick) {
	ext := func(x ...string) string { return "Zum Beispiel " + strings.Join(x, ", ") + "." }
	add := func(label, kind, help string) { l = append(l, sortPick{label, []string{kind}, help}) }
	add("Bilder", "Bilder", ext("jpg", "png", "heic", "webp", "gif", "Kamera-Rohbilder"))
	add("Videos", "Videos", ext("mp4", "mkv", "mov", "avi", "webm"))
	add("Musik und Audio", "Audio", ext("mp3", "flac", "m4a", "wav", "Sprachnachrichten"))
	add("Dokumente", "Dokumente", ext("Word", "Excel", "PowerPoint", "OpenOffice", "txt", "E-Books"))
	add("PDFs", pdfDir, "Alle PDF-Dateien.")
	add("3D-Druck & CAD", "3D-Druck & CAD", ext("stl", "gcode", "3mf", "obj", "step", "blend", "dwg", "dxf")+" Auch die eigenen Formate der Hersteller: Prusa, Anycubic, Elegoo, Creality, FlashForge, Formlabs, UltiMaker, MakerBot, SolidWorks, Inventor, Fusion, CATIA, Rhino und viele andere.")
	add("Laser, Plotter & CNC", kindCraft, ext("LightBurn", "EZCAD", "RDWorks", "xTool", "plt", "hpgl", "Silhouette Studio", "nc", "Vectric")+" Dazu Stickdateien wie dst und pes.")
	add("Grafik & Design", kindDesign, ext("Illustrator", "Photoshop", "InDesign", "CorelDRAW", "Affinity", "GIMP", "svg", "eps")+" Auch Paletten, Pinsel und Farbprofile.")
	add("BIOS & Firmware", kindFirm, ext("cap", "rom", "uf2", "hex", "fw")+" Für Mainboards, 3D-Drucker, Router und andere Geräte. Eine .bin zählt dazu, wenn Name, Ordner oder Inhalt darauf hinweisen.")
	add("Archive", "Archive", ext("zip", "rar", "7z", "tar.gz")+" Archive in mehreren Teilen (part1.rar, r00, 7z.001), wie sie von Filehostern kommen, bleiben zusammen in einem Ordner.")
	add("Download-Listen", kindLoad, ext("dlc", "ccf", "rsdf", "nzb", "torrent")+" Für JDownloader und andere Ladeprogramme. Halb geladene Dateien bleiben liegen. Anfangs aus.")
	add("GitHub & Projekte", kindGit, "Geklonte Projekte, geladene ZIPs von GitHub, GitLab & Co. und eigene Programmier-Projekte. Jeder Ordner bleibt ganz, auch mit Bildern und Texten darin. Anfangs aus, dann bleiben die Ordner liegen, und die ZIPs kommen zu den Archiven.")
	add("Installationspakete", "Installationsdateien", "Für Windows und Linux. "+ext("Setup-Programme (exe)", "msi", "deb", "rpm", "AppImage", "flatpak")+" Anfangs aus.")
	add("Treiber", kindDrv, "Treiberpakete als ganze Ordner und Setup-Dateien, in deren Namen Treiber oder Driver steht. Ist ein Laufwerk mit Windows ganz ausgewählt, kommen auch die dort eingerichteten Treiber mit, nach Geräteart sortiert. Dazu legt Medusa „"+drvTool+"“ in den Ordner: Ein Doppelklick zeigt alle Treiber zum Abhaken und richtet sie ein. Gut für alte Rechner, deren Treiber es nirgends mehr gibt. Anfangs aus.")
	add("Portable Programme", kindPort, "Ordner mit einem Programm, das ohne Setup läuft. Der ganze Ordner kommt mit und bleibt zusammen, auch Bilder und Texte darin. Anfangs aus.\n⚠ Nach dem Verschieben zeigen alte Verknüpfungen auf dem Desktop ins Leere.")
	add("Android-Programme", sortApps, ext("apk", "xapk", "obb"))
	add("Disk-Images", kindDisc, ext("iso", "img", "bin/cue", "nrg")+" Was aus mehreren Dateien besteht, bleibt zusammen.")
	add("Virtuelle Rechner", kindVM, ext("VirtualBox", "VMware", "Hyper-V", "QEMU")+"\n⚠ Verschobene virtuelle Rechner muss man in ihrem Programm neu hinzufügen.")
	l = append(l, sortPick{"Kontakte und Chats", []string{"Kontakte", "Chat-Sicherungen", "Sticker"}, "Kontaktdateien (vcf), Kalender (ics), Chat-Sicherungen und Sticker aus WhatsApp & Co."})
	add("KI-Modelle (LLM)", kindAI, ext("gguf", "safetensors", "onnx", "ckpt")+" Modellordner von LM Studio und Hugging Face bleiben ganz. Aus Ollama bekommt jedes Modell seinen eigenen Ordner, mit derselben Einteilung wie dort, man kann es also zurückkopieren. Steht eine Datei in keiner Liste von Ollama, richtet sich Medusa nach dem Namen in der Datei und nach Datum und Uhrzeit. Anfangs aus.\n⚠ Oft viele Gigabyte. Aus Ollama wird nur kopiert, nie verschoben.")
	add("E-Mails", kindMail, ext("eml", "msg", "pst", "mbox")+" Dazu die ganzen Postfächer von Thunderbird, Evolution, eM Client und anderen, mit allen Anlagen. Das Mailprogramm vorher schließen. Anfangs aus.\n⚠ In einem Thunderbird-Profil stecken auch die gespeicherten Kennwörter. Aus dem Programmordner wird nur kopiert, nie verschoben. Outlook-Dateien mit der Endung .ost bleiben liegen, sie lassen sich woanders nicht öffnen.")
	add("Schriften", "Schriften", ext("ttf", "otf", "woff", "PostScript", "Mac-Schriften", "FontLab", "Glyphs")+" Anfangs aus, davon hat jedes System Hunderte.")
	add("Programmieren", "Programmieren & KI", "Quelltexte, Webseiten und Einstellungen. "+ext("py", "js", "h", "cpp", "json", "html")+" Anfangs aus, davon hat vor allem Linux Zehntausende.")
	return l
}()

// sortOffNow: die abgewählten Arten, anfangs Projekte, Programme, Treiber, KI-Modelle, E-Mails, Schriften und Quelltexte.
func (c *config) sortOffNow() map[string]bool {
	off := map[string]bool{"Download-Listen": true, "GitHub & Projekte": true, "Installationspakete": true, "Treiber": true, "Portable Programme": true, "KI-Modelle (LLM)": true, "E-Mails": true, "Schriften": true, "Programmieren": true}
	maps.Copy(off, c.SortOff) // was dort noch fehlt, ist eine neue Art
	return off
}

// sortForm fragt, was mitkommt. Die Wahl bleibt gemerkt. false = abgebrochen.
func (a *app) sortForm(other *bool) bool {
	off, rest := a.cfg.sortOffNow(), *other
	yes := func(on bool) string {
		if on {
			return "✔  ja"
		}
		return "–  nein"
	}
	media := map[string]bool{"Bilder": true, "Videos": true, "Musik und Audio": true}
	quick := 0
	names := []string{"eigene", "nur Bilder, Videos und Musik", "alle Arten", "nur Bilder", "keine"}
	fs := []field{{"Schnellauswahl", func() string { return names[quick] }, func(d int) {
		quick = (quick + d + len(names)) % len(names)
		if quick == 0 {
			off = (&config{}).sortOffNow()
			return
		}
		for _, k := range sortPicks {
			off[k.label] = !(quick == 1 && media[k.label] || quick == 2 || quick == 3 && k.label == "Bilder")
		}
	}, "Setzt alle Arten auf einmal. Danach lässt sich jede einzeln umschalten. „eigene“ = alles außer Projekten, Programmen, Treibern, KI-Modellen, E-Mails, Schriften und Programmier-Dateien."}}
	for _, k := range sortPicks {
		fs = append(fs, field{k.label, func() string { return yes(!off[k.label]) }, func(int) { off[k.label] = !off[k.label] }, k.help})
	}
	fs = append(fs, field{"Unbekannte Dateien", func() string { return yes(rest) }, func(int) { rest = !rest },
		"Dateiarten, die Medusa nicht zuordnen kann, etwa Spielstände oder einzelne Programme. Sie kommen in den Ordner „" + sortOther + "“."})
	for {
		if !a.form("Dateien sortieren: Was soll mit?", []string{"Umschalten mit Pfeil links/rechts, Leertaste oder Klick", "Systemdateien und Ordner des Betriebssystems bleiben immer liegen."}, fs, "weiter") {
			return false
		}
		n := 0
		for _, k := range sortPicks {
			if !off[k.label] {
				n++
			}
		}
		if n > 0 || rest {
			break
		}
		a.message("Dateien sortieren", "Bitte mindestens eine Art auswählen.")
	}
	a.cfg.SortOff, *other = off, rest
	a.cfg.save()
	return true
}

// sortOffKinds: die abgewählten Ordner der ersten Ebene.
func sortOffKinds(off map[string]bool) map[string]bool {
	m := map[string]bool{}
	for _, k := range sortPicks {
		for _, n := range k.kinds {
			m[n] = off[k.label]
		}
	}
	return m
}

// sortOffText fasst die Auswahl in wenigen Worten zusammen.
func sortOffText(off map[string]bool) string {
	var on []string
	for _, k := range sortPicks {
		if !off[k.label] {
			on = append(on, k.label)
		}
	}
	switch {
	case len(on) == len(sortPicks):
		return "alle Arten"
	case len(on) > 3:
		return itoa(len(on)) + " von " + itoa(len(sortPicks)) + " Arten"
	}
	return strings.Join(on, ", ")
}
