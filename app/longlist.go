package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"medusa2/tcl"
)

// Dateien, deren Name am Ziel nicht geht: Nach der Kopie kommt eine Liste, in der
// man sie selbst umbenennt. Danach werden sie unter dem neuen Namen kopiert.

var errBadName = errors.New("Name am Ziel nicht erlaubt")

func badName(f *fileItem) error {
	return fmt.Errorf("%w %s", errBadName, overText(filepath.Base(f.dst)))
}

// nameFits prüft vor dem Kopieren, ob das Ziel so einen langen Namen annimmt. Sonst
// fiele es erst auf, wenn die ganze Datei schon drüben ist.
func nameFits(dst string) bool {
	name := filepath.Base(dst)
	if nameLen(name) > maxName {
		return false
	}
	if byteLen(name) <= maxName {
		return true
	}
	f, err := os.OpenFile(lp(dst), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666) // nur Umlaute: kommt aufs Laufwerk an
	if err != nil {
		return os.IsExist(err) || !isNameErr(err) && !os.IsNotExist(err)
	}
	f.Close()
	os.Remove(lp(dst))
	return true
}

// tooMuch: so viele Zeichen ist der Name zu lang. Netzlaufwerke mit Linux zählen
// Bytes, dort gelten Umlaute doppelt.
func tooMuch(name string) int { return max(nameLen(name), byteLen(name)) - maxName }

func overText(name string) string {
	switch n := tooMuch(name); {
	case n > 1:
		return fmt.Sprintf("(%d Zeichen zu viel)", n)
	case n == 1:
		return "(1 Zeichen zu viel)"
	}
	return "(Zeichen oder Länge)"
}

// shortName schlägt einen Namen vor, der passt. Die Endung bleibt.
func shortName(name string) string {
	name = safeName(name)
	x := filepath.Ext(name)
	if len(x) > 40 {
		x = ""
	}
	return strings.TrimRight(cutName(strings.TrimSuffix(name, x), maxName-len(x), byteLen), " .") + x
}

// checkName: Was spricht gegen den neuen Namen? "" = nichts. used: Ziele, die in dieser
// Liste schon vergeben sind (klein geschrieben).
func checkName(f *fileItem, name string, used map[string]bool) string {
	switch {
	case safeName(name) != name:
		return "Diese Zeichen sind nicht erlaubt: \\ / : * ? \" < > |  Auch ein Punkt am Ende geht nicht."
	case tooMuch(name) > 0:
		return "Der Name ist noch zu lang " + overText(name) + "."
	case name == filepath.Base(f.dst):
		return "Das ist der alte Name, der am Ziel nicht geht."
	}
	src, dst := filepath.Join(filepath.Dir(f.src), name), filepath.Join(filepath.Dir(f.dst), name)
	if used[strings.ToLower(dst)] {
		return "Diesen Namen hast du schon einer anderen Datei gegeben."
	}
	if _, err := os.Lstat(lp(src)); err == nil && !samePath(src, f.src) {
		return "In diesem Ordner gibt es schon eine Datei mit diesem Namen."
	}
	if _, err := os.Lstat(lp(dst)); err == nil {
		return "Am Ziel gibt es schon eine Datei mit diesem Namen."
	}
	return ""
}

// freeShort: der hinten gekürzte Name, notfalls mit Nummer. "" = Kürzen hilft nicht.
func freeShort(f *fileItem, used map[string]bool) string {
	old := filepath.Base(f.dst)
	if tooMuch(old) <= 0 {
		return ""
	}
	short := shortName(old)
	x := filepath.Ext(short)
	name := short
	for n := 2; n < 1000; n++ {
		if checkName(f, name, used) == "" {
			return name
		}
		tail := fmt.Sprintf(" (%d)%s", n, x)
		name = cutName(strings.TrimSuffix(short, x), maxName-len(tail), byteLen) + tail
	}
	return ""
}

func longLines(files []fileItem, w int) []string {
	items := make([]string, len(files))
	for i, f := range files {
		n := filepath.Base(f.dst)
		note := overText(n)
		r := w - runewidth.StringWidth(note) - 2
		if x := filepath.Ext(n); runewidth.StringWidth(n) > r && len(x) < 10 { // die Endung bleibt zu sehen
			n = runewidth.Truncate(strings.TrimSuffix(n, x), r-len(x), "~") + x
		}
		items[i] = " " + runewidth.FillRight(n, r) + " " + note
	}
	return items
}

// fixGroup fasst die Kopien aus einer Liste zusammen: am Ende eine Meldung statt
// einer je Datei. Geschützt durch jobsMu.
type fixGroup struct {
	pending, files int
	bytes          int64
	closed         bool
}

// report ist fällig, wenn die Liste zu ist und alles kopiert wurde (jobsMu gehalten).
func (g *fixGroup) report() (jobReport, bool) {
	if !g.closed || g.pending > 0 || g.files == 0 {
		return jobReport{}, false
	}
	t := fmt.Sprintf("%d umbenannte Dateien", g.files)
	if g.files == 1 {
		t = "1 umbenannte Datei"
	}
	return jobReport{title: "Fertig: " + t, text: t + " kopiert, " + human(g.bytes)}, true
}

// fixNames zeigt die Liste nach der Kopie. Wer einen neuen Namen bekommt, verschwindet
// aus der Liste und wird sofort kopiert.
func (a *app) fixNames(t *task, files []fileItem) {
	defer a.wake(250 * time.Millisecond)()
	files = slices.Clone(files)
	used, g := map[string]bool{}, &fixGroup{}
	defer func() {
		a.jobsMu.Lock()
		g.closed = true
		if r, ok := g.report(); ok {
			a.jobReports = append(a.jobReports, r)
		}
		a.jobsMu.Unlock()
	}()
	kept := 0
	start := func(i int, name string) {
		f, ok := renameSource(files[i], name)
		if !ok {
			kept++
		}
		used[strings.ToLower(f.dst)] = true
		files = slices.Delete(files, i, i+1)
		a.jobsMu.Lock()
		g.pending++
		a.jobsMu.Unlock()
		a.enqueue(&task{verb: t.verb, label: shorten(name, 30), plan: &plan{files: []fileItem{f}, bytes: f.size}, opt: t.opt, dst: t.dst, group: g})
	}
	tell := func() {
		if kept > 0 {
			a.message("Zu lange Namen", fmt.Sprintf("In der Quelle nicht umbenannt (gesperrt oder schreibgeschützt): %d\nDort bleibt der alte Name, nur die Kopie bekommt den neuen.", kept))
		}
		kept = 0
	}
	for sel := 0; len(files) > 0; {
		all := false
		n := a.list(fmt.Sprintf("Zu lange Namen: noch %d nicht kopiert", len(files)),
			"Enter = umbenennen   F5 = alle automatisch kürzen   Esc = fertig", longLines(files, clamp(a.w-8, 40, 110)), min(sel, len(files)-1),
			func(k *tcl.EventKey, s int) bool {
				sel, all = s, k.Key() == tcl.KeyF5
				return all
			})
		switch {
		case all:
			if a.choose("Zu lange Namen", fmt.Sprintf("Alle %d Namen hinten kürzen, bis sie passen?\n\nDie Endung bleibt. Medusa benennt auch die Dateien in der Quelle um und kopiert sie dann.", len(files)), false,
				"Alle kürzen", "Abbrechen") != 0 {
				continue
			}
			for i := 0; i < len(files); {
				if name := freeShort(&files[i], used); name != "" {
					start(i, name)
				} else {
					i++
				}
			}
			if tell(); len(files) > 0 {
				a.message("Zu lange Namen", fmt.Sprintf("Bei %d Dateien hilft Kürzen nicht. Bitte selbst umbenennen, meist stört ein Sonderzeichen.", len(files)))
			}
		case n < 0:
			return
		default:
			sel = n
			if name := a.askShort(&files[n], used); name != "" {
				start(n, name)
				tell()
			}
		}
	}
}

// askShort fragt nach dem neuen Namen, bis er passt. "" = abgebrochen.
func (a *app) askShort(f *fileItem, used map[string]bool) string {
	name := filepath.Base(f.dst)
	for {
		in, ok := a.inputNote("Umbenennen und kopieren", "Neuer Name (mit Endung):", name, func(s string) string {
			if n := tooMuch(s); n > 0 {
				return "noch " + strings.Trim(overText(s), "()")
			}
			return fmt.Sprintf("passt, %d Zeichen frei", -tooMuch(s))
		})
		if !ok {
			return ""
		}
		why := checkName(f, in, used)
		if why == "" {
			return in
		}
		a.message("Umbenennen", why)
		name = in
	}
}

// renameSource benennt die Quelldatei um. Geht das nicht (ok false), bekommt nur die
// Kopie den neuen Namen.
func renameSource(f fileItem, name string) (out fileItem, ok bool) {
	src := filepath.Join(filepath.Dir(f.src), name)
	if _, err := os.Lstat(lp(src)); samePath(src, f.src) || os.IsNotExist(err) && os.Rename(lp(f.src), lp(src)) == nil {
		if ok = true; !samePath(src, f.src) {
			indexMoved(f.src, src)
			f.src = src
		}
	}
	f.dst, f.conflict, f.dir = filepath.Join(filepath.Dir(f.dst), name), false, 0
	return f, ok
}
