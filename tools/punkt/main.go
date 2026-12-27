// Punkt-Reparatur: gibt Dateien und Ordnern, die Windows anzeigt, aber weder
// löschen noch umbenennen kann (Punkt oder Leerzeichen am Ende), einen brauchbaren
// Namen, oder löscht einen Ordner mit solchen Dateien ganz (wipe.go).
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type fixer struct {
	seen, fixed, broken, long, failed int
	log                               strings.Builder
	last                              time.Time
}

func (f *fixer) say(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	fmt.Print("\r" + s + strings.Repeat(" ", max(0, 70-len([]rune(s)))) + "\n")
	f.log.WriteString(s + "\r\n")
}

// walk geht dir durch. Ein Ordner bekommt zuerst selbst den richtigen Namen, damit
// danach auch der Weg zu seinem Inhalt stimmt.
func (f *fixer) walk(dir string) {
	es, err := os.ReadDir(raw(dir))
	if err != nil {
		f.failed++
		f.say("  nicht lesbar: %s (%v)", dir, plainErr(err))
	}
	for _, e := range es {
		f.seen++
		if time.Since(f.last) > 300*time.Millisecond {
			f.last = time.Now()
			fmt.Printf("\r  %d angesehen, %d repariert ...", f.seen, f.fixed)
		}
		name := e.Name()
		p := strings.TrimSuffix(dir, sep) + sep + name
		if e.IsDir() {
			if n := strings.ToLower(name); n == "$recycle.bin" || n == "system volume information" {
				continue
			}
			f.walk(f.one(dir, name, p, true))
			continue
		}
		f.one(dir, name, p, false)
	}
}

const sep = string(filepath.Separator)

// one gibt den Pfad zurück, unter dem es danach zu finden ist.
func (f *fixer) one(dir, name, p string, isDir bool) string {
	st, err := os.Lstat(raw(p))
	if err != nil { // steht im Verzeichnis, ist aber nicht da
		f.broken++
		f.say("  ⚠ steht nur noch im Verzeichnis: %q (%v)", p, plainErr(err))
		return p
	}
	if !bad(name) {
		if !plainOK(p) {
			if len([]rune(p)) >= 248 {
				f.long++
				return p
			}
			f.broken++
			f.say("  ⚠ Name sieht gut aus, Windows findet sie trotzdem nicht: %q", p)
		}
		return p
	}
	good := strings.TrimRight(name, ". ")
	if good == "" {
		good = "ohne Namen"
	}
	if strings.TrimSpace(good) != good {
		good = strings.TrimSpace(good)
	}
	if device(good) {
		good = "_" + good
	}
	if !isDir && filepath.Ext(good) == "" {
		good += sniff(raw(p), good)
	}
	x := filepath.Ext(good)
	if isDir {
		x = ""
	}
	for i := 1; i < 10000; i++ {
		to := good
		if i > 1 {
			to = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(good, x), i, x)
		}
		q := strings.TrimSuffix(dir, sep) + sep + to
		if _, err := os.Lstat(raw(q)); err == nil {
			continue
		}
		if err := move(raw(p), raw(q)); err != nil {
			f.failed++
			f.say("  ⚠ ging nicht: %q (%v)", p, plainErr(err))
			return p
		}
		now, err := os.Lstat(raw(q))
		if err != nil || now.Size() != st.Size() && !isDir || !plainOK(q) && len([]rune(q)) < 248 {
			f.failed++
			f.say("  ⚠ umbenannt, aber noch auffällig: %q", q)
			return q
		}
		f.fixed++
		f.say("  %q  →  %s", name, to)
		return q
	}
	return p
}

// bad: Windows nimmt so einen Namen auf dem normalen Weg nicht an.
func bad(name string) bool {
	return strings.TrimRight(name, ". ") != name || strings.HasPrefix(name, " ") || device(name)
}

func device(name string) bool {
	b, _, _ := strings.Cut(strings.ToUpper(name), ".")
	b = strings.TrimSpace(b)
	switch b {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	return len(b) == 4 && (strings.HasPrefix(b, "COM") || strings.HasPrefix(b, "LPT")) && b[3] >= '1' && b[3] <= '9'
}

// sniff erkennt am Anfang der Datei, was sie ist, "" = unbekannt.
func sniff(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := make([]byte, 512)
	n, _ := io.ReadFull(f, h)
	h = h[:n]
	at := func(i int, s string) bool { return len(h) >= i+len(s) && string(h[i:i+len(s)]) == s }
	up := strings.ToUpper(name)
	switch {
	case at(0, "OggS"):
		if bytes.Contains(h, []byte("OpusHead")) {
			return ".opus"
		}
		return ".ogg"
	case at(0, "ID3"):
		return ".mp3"
	case at(0, "#!AMR"):
		return ".amr"
	case at(0, "RIFF") && at(8, "WAVE"):
		return ".wav"
	case at(0, "RIFF") && at(8, "WEBP"):
		return ".webp"
	case at(4, "ftypM4A"), at(4, "ftyp") && (strings.HasPrefix(up, "AUD") || strings.HasPrefix(up, "PTT")):
		return ".m4a"
	case at(4, "ftyp3g"):
		return ".3gp"
	case at(4, "ftyp"):
		return ".mp4"
	case at(0, "\xff\xd8\xff"):
		return ".jpg"
	case at(0, "\x89PNG"):
		return ".png"
	case at(0, "GIF8"):
		return ".gif"
	case at(0, "%PDF"):
		return ".pdf"
	case len(h) > 3 && h[0] == 0xff && h[1]&0xf6 == 0xf0:
		return ".aac"
	case len(h) > 3 && h[0] == 0xff && h[1]&0xe0 == 0xe0 && h[1]&6 != 0 && h[2]>>4 != 15:
		return ".mp3"
	}
	return ""
}

func main() {
	fmt.Print("\n  Punkt-Reparatur\n  ===============\n\n  Für Dateien, die Windows anzeigt, aber nicht löschen oder umbenennen kann.\n\n")
	in := bufio.NewReader(os.Stdin)
	ask := func(q string) string {
		fmt.Print(q)
		l, _ := in.ReadString('\n')
		return strings.TrimSpace(l)
	}
	dir := ""
	if len(os.Args) > 1 {
		dir = strings.Join(os.Args[1:], " ")
	} else {
		fmt.Print("  Bitte im Fenster den Ordner auswählen ...\n")
		dir = pick()
	}
	dir = strings.TrimSpace(strings.Trim(strings.TrimSpace(dir), `"`))
	if len(dir) > 3 {
		dir = strings.TrimRight(dir, `\/`)
	}
	if dir == "" {
		fmt.Print("\n  Kein Ordner ausgewählt, es wurde nichts verändert.\n")
	} else {
		fmt.Printf("\n  Ordner: %s\n\n  1 = Reparieren: Namen berichtigen, der Inhalt bleibt erhalten\n  2 = Löschen: diesen Ordner mit ALLEM darin endgültig löschen\n\n", dir)
		switch ask("  Bitte 1 oder 2 tippen und Enter drücken: ") {
		case "1":
			fmt.Println()
			run(dir)
		case "2":
			wipeAsk(dir, ask)
		default:
			fmt.Print("\n  Abgebrochen, es wurde nichts verändert.\n")
		}
	}
	ask("\n  Enter drücken zum Schließen.")
}

func run(dir string) *fixer {
	f := &fixer{}
	f.say("  Ordner: %s", dir)
	f.walk(dir)
	f.say("")
	f.say("  Fertig: %d angesehen, %d repariert, %d gingen nicht.", f.seen, f.fixed, f.failed)
	if f.broken > 0 {
		f.say("  ⚠ %d Einträge sind anders beschädigt, nicht durch den Namen.", f.broken)
		f.say("    Bitte ein Foto davon schicken. Weg bekommst du sie mit 2 = Löschen.")
	}
	if f.long > 0 {
		f.say("  %d haben einen sehr langen Pfad (über 248 Zeichen), das ist kein Fehler.", f.long)
	}
	if f.fixed > 0 && f.failed+f.broken == 0 {
		f.say("  Jetzt im Explorer F5 drücken. Danach geht Löschen wieder ganz normal.")
	}
	if f.fixed+f.failed+f.broken == 0 {
		f.say("  In diesem Ordner gibt es keine solchen Dateien.")
	}
	f.report()
	return f
}

func (f *fixer) report() {
	exe, _ := os.Executable()
	for _, d := range []string{filepath.Dir(exe), os.TempDir()} {
		p := filepath.Join(d, "Punkt-Reparatur.txt")
		if os.WriteFile(p, []byte("\ufeff"+f.log.String()), 0o644) == nil {
			fmt.Printf("  Bericht: %s\n", p)
			break
		}
	}
}
