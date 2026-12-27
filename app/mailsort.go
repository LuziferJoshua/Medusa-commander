package app

import (
	"path/filepath"
	"slices"
	"strings"
)

// E-Mails beim Sortieren: einzelne Nachrichten und Postfachdateien, dazu die Ordner der
// Mailprogramme als Ganzes. Anlagen stecken in den Dateien oder liegen im selben Ordner.
// .ost von Outlook fehlt mit Absicht: Die Datei lässt sich nur mit dem alten Konto öffnen.

const kindMail = "E-Mails"

var mailExt = setOf(".eml", ".emlx", ".msg", ".pst", ".mbox", ".mbx", ".dbx", ".nws", ".olm")

// mailHomes: Hier legen Mailprogramme ihre Daten im Benutzerordner ab, oft versteckt.
var mailHomes = []struct {
	dir, name string
	how       int
}{
	{"AppData/Roaming/Thunderbird/Profiles", "Thunderbird", mailProfiles},
	{"AppData/Roaming/Mozilla/SeaMonkey/Profiles", "SeaMonkey", mailProfiles},
	{"AppData/Local/Microsoft/Outlook", "Outlook", mailFiles},
	{"AppData/Local/Microsoft/Windows Live Mail", "Windows Live Mail", mailWhole},
	{"AppData/Roaming/eM Client", "eM Client", mailWhole},
	{"AppData/Roaming/The Bat!", "The Bat!", mailWhole},
	{".thunderbird", "Thunderbird", mailProfiles},
	{".var/app/org.mozilla.Thunderbird/.thunderbird", "Thunderbird (Flatpak)", mailProfiles},
	{"snap/thunderbird/common/.thunderbird", "Thunderbird (Snap)", mailProfiles},
	{".local/share/evolution/mail", "Evolution", mailWhole},
	{".var/app/org.gnome.Evolution/data/evolution/mail", "Evolution (Flatpak)", mailWhole},
	{".local/share/local-mail", "KMail", mailWhole},
}

const (
	mailProfiles = iota // jeder Unterordner ein Profil
	mailWhole           // der Ordner selbst
	mailFiles           // nur die Postfachdateien darin
)

// isMailProfile: ein Profil von Thunderbird oder SeaMonkey.
func isMailProfile(names []string) bool {
	return slices.Contains(names, "prefs.js") && (slices.Contains(names, "Mail") || slices.Contains(names, "ImapMail"))
}

// isMailDir: Postfächer von Thunderbird. Sie haben keine Endung, daneben liegt je eine .msf.
func isMailDir(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		m, ok := strings.CutSuffix(n, ".msf")
		return ok && slices.Contains(names, m)
	})
}

// mailLock: Damit merkt Thunderbird, dass es läuft. Mitkopiert störte es nur.
func mailLock(p sortPart) bool {
	n := filepath.Base(p.path)
	return n == "parent.lock" || n == ".parentlock" || n == "lock"
}

// mailAt nennt die Ordner von Mailprogrammen im Benutzerordner path. names ist sein Inhalt.
func mailAt(path string, names []string, fn func(dir, name string, how int) error) error {
	for _, h := range mailHomes {
		first, _, _ := strings.Cut(h.dir, "/")
		if !slices.Contains(names, first) {
			continue
		}
		dir := filepath.Join(path, filepath.FromSlash(h.dir))
		if h.how != mailProfiles {
			if exists(dir) {
				if err := fn(dir, h.name, h.how); err != nil {
					return err
				}
			}
			continue
		}
		list, _ := rdDir(dir)
		for _, d := range list {
			if p := filepath.Join(dir, d.Name()); d.IsDir() && isMailProfile(dirNames(p)) {
				if err := fn(p, h.name+" "+d.Name(), mailWhole); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
