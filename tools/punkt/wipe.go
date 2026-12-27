package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Löschen: erst auf dem direkten Weg, an der Namensprüfung von Windows vorbei. Hilft
// das nicht, wird die Datei nachgestellt: eine leere mit demselben Namen darüber
// schreiben, dann diese löschen.

type wiper struct {
	fixer
	files, dirs, gone, trick int
	bytes                    int64
	left                     []string
}

var eraseFn = erase

func badPath(dir string) bool {
	for _, p := range strings.Split(dir, sep) {
		if p != "" && bad(p) {
			return true
		}
	}
	return false
}

// keep: Ordner, die dieses Programm nie löscht.
func keep(dir string) string {
	d := strings.ToLower(filepath.Clean(dir))
	if filepath.Dir(d) == d || len(d) <= 3 {
		return "Das ist ein ganzes Laufwerk."
	}
	for _, v := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "USERPROFILE", "PUBLIC", "APPDATA", "LOCALAPPDATA"} {
		w := strings.ToLower(filepath.Clean(os.Getenv(v)))
		if w == "." {
			continue
		}
		if d == w || strings.HasPrefix(w, d+sep) {
			return "Diesen Ordner braucht Windows."
		}
		if (v == "SystemRoot" || strings.HasPrefix(v, "Program")) && strings.HasPrefix(d, w+sep) {
			return "Dieser Ordner gehört zu Windows oder zu einem Programm."
		}
	}
	if h := strings.ToLower(os.Getenv("USERPROFILE")); h != "" && filepath.Dir(d) == h {
		return "Das ist ein persönlicher Ordner wie Dokumente oder Desktop."
	}
	return ""
}

func wipeAsk(dir string, ask func(string) string) *wiper {
	if why := keep(dir); why != "" {
		fmt.Printf("\n  %s Das löscht dieses Programm nicht.\n", why)
		return nil
	}
	if st, err := os.Lstat(raw(dir)); err != nil || !st.IsDir() {
		fmt.Print("\n  Diesen Ordner gibt es nicht.\n")
		return nil
	}
	w := &wiper{}
	w.count(dir)
	fmt.Printf("\n\n  ⚠ Endgültig löschen, OHNE Papierkorb:\n    %s\n    %d Dateien in %d Unterordnern, %.1f MB\n\n", dir, w.files, w.dirs, float64(w.bytes)/1e6)
	if !strings.EqualFold(ask("  Zum Löschen das Wort  ja  tippen und Enter drücken: "), "ja") {
		fmt.Print("\n  Abgebrochen, es wurde nichts gelöscht.\n")
		return nil
	}
	fmt.Println()
	w.say("  Gelöscht wird: %s", dir)
	w.dir(dir)
	w.say("")
	w.say("  Fertig: %d Dateien gelöscht, davon %d erst nach dem Überschreiben.", w.gone, w.trick)
	if len(w.left) == 0 {
		w.say("  Der Ordner ist weg. Im Explorer F5 drücken.")
	} else {
		w.say("  ⚠ %d ließen sich nicht löschen. Bitte ein Foto davon schicken:", len(w.left))
		for _, l := range w.left[:min(len(w.left), 12)] {
			w.say("    %s", l)
		}
	}
	w.report()
	return w
}

func (w *wiper) count(dir string) {
	es, _ := os.ReadDir(raw(dir))
	for _, e := range es {
		if e.IsDir() {
			w.dirs++
			w.count(dir + sep + e.Name())
			continue
		}
		w.files++
		if i, err := e.Info(); err == nil {
			w.bytes += i.Size()
		}
	}
}

// listed: Steht name noch im Verzeichnis? Das zählt, nicht ob er sich öffnen lässt.
func listed(dir string) map[string]bool {
	m := map[string]bool{}
	es, _ := os.ReadDir(raw(dir))
	for _, e := range es {
		m[e.Name()] = true
	}
	return m
}

func (w *wiper) dir(dir string) {
	es, _ := os.ReadDir(raw(dir))
	why := map[string]error{}
	n := 0
	for _, e := range es {
		p := dir + sep + e.Name()
		if e.IsDir() {
			w.dir(p)
			continue
		}
		n++
		if time.Since(w.last) > 300*time.Millisecond {
			w.last = time.Now()
			fmt.Printf("\r  %d von %d ...", w.gone+n, w.files)
		}
		why[e.Name()] = eraseFn(raw(p))
	}
	there := listed(dir)
	for _, e := range es { // zweiter Versuch: nachstellen, überschreiben, löschen
		name := e.Name()
		if e.IsDir() || !there[name] {
			continue
		}
		w.trick++
		ways := []string{raw(dir + sep + name)}
		if !device(name) && !badPath(dir) { // sonst träfe der normale Weg einen anderen Ordner
			ways = append(ways, dir+sep+name)
		}
		for _, p := range ways {
			if err := blank(p); err != nil {
				why[name] = err
			}
			if err := eraseFn(p); err != nil {
				why[name] = err
			}
			if there = listed(dir); !there[name] {
				break
			}
		}
	}
	for _, e := range es {
		if name := e.Name(); there[name] && !e.IsDir() {
			w.trick--
			n--
			w.left = append(w.left, fmt.Sprintf("%q (%v)", dir+sep+name, plainErr(why[name])))
		}
	}
	w.gone += n
	if err := eraseDir(raw(dir)); err != nil && len(w.left) == 0 {
		w.left = append(w.left, fmt.Sprintf("%q (%v)", dir, plainErr(err)))
	}
}
