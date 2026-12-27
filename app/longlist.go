package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"medusa2/tcl"
)

// Dateien, deren Name am Ziel nicht geht: Nach der Kopie kommt eine Liste, in der
// man sie selbst umbenennt. Danach werden sie unter dem neuen Namen kopiert.

var errBadName = errors.New("Name geht auf dem Ziellaufwerk nicht")

func badName(f *fileItem) error {
	return fmt.Errorf("%w: %s", errBadName, f.driveWhy(filepath.Base(f.dst)))
}

// nameFits prüft vor dem Kopieren, ob das Ziel so einen langen Namen annimmt. Sonst
// fiele es erst auf, wenn die ganze Datei schon drüben ist.
func nameFits(dst string) bool {
	if lxIs(dst) {
		return byteLen(filepath.Base(dst)) <= extNameMax
	}
	dir, name := filepath.Split(dst)
	most := volOf(dir).nameMax(name)
	if nameLen(name) > most {
		return false
	}
	if byteLen(name) <= most {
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

// maxPath: so lang darf ein ganzer Pfad sein, damit das Betriebssystem ihn auch wieder
// öffnen kann. Medusa könnte unter Windows längere schreiben, aber der Explorer und die
// meisten Programme kämen dann nicht heran. Linux zählt Bytes.
var maxPath = map[bool]int{true: 259, false: 4095}[runtime.GOOS == "windows"]

var errLongPath = errors.New("zu lang wegen tieferer Ordnerstruktur am Ziel")

// pathRule: Der Pfad soll am Ziel lesbar bleiben. War er schon in der Quelle zu lang,
// wird trotzdem kopiert, sonst fehlte die Datei in der Sicherung.
func (f *fileItem) pathRule() bool {
	return (nameLen(f.src) <= maxPath || lxIs(f.src)) && !isDevicePath(f.dst) && !lxIs(f.dst)
}

// deep: Der Name selbst geht, aber mit dem tieferen Ordner am Ziel wird es zu lang.
func (f *fileItem) deep() bool {
	dir, name := filepath.Split(f.dst)
	return nameLen(f.dst) > maxPath && f.pathRule() && nameLen(name) <= volOf(dir).nameMax(name)
}

func checkPath(f *fileItem) error {
	if f.deep() {
		return fmt.Errorf("%w: %d von höchstens %d Zeichen", errLongPath, nameLen(f.dst), maxPath)
	}
	return nil
}

// room: so lang darf der Name am Ziel höchstens sein.
func (f *fileItem) room(name string) int {
	dir := filepath.Dir(f.dst)
	n := volOf(dir).nameMax(name)
	if f.pathRule() {
		n = min(n, maxPath-nameLen(dir)-1)
	}
	return n
}

// over: so viele Zeichen ist der Name zu lang. Netzlaufwerke mit Linux zählen
// Bytes, dort gelten Umlaute doppelt.
func (f *fileItem) over(name string) int {
	dir := filepath.Dir(f.dst)
	v := volOf(dir)
	n := nameLen(name) - f.room(name)
	if !v.fat && v.fs != "UDF" { // die zählen immer Zeichen
		n = max(n, byteLen(name)-v.nameMax(name))
	}
	return n
}

func (f *fileItem) overText(name string) string {
	n := f.over(name)
	if n < 1 {
		return "(Zeichen nicht erlaubt)"
	}
	why := "Ziellaufwerk"
	if f.deep() {
		why = "tieferer Ordner"
	}
	return fmt.Sprintf("(%d zu viel: %s)", n, why)
}

// driveWhy: Was hat das Ziellaufwerk gegen den Namen?
func (f *fileItem) driveWhy(name string) string {
	v := volOf(filepath.Dir(f.dst))
	if f.over(name) < 1 {
		return "ein Zeichen darin ist dort nicht erlaubt"
	}
	unit := "Zeichen"
	if !v.fat && nameLen(name) <= v.nameMax(name) {
		unit = "Bytes, Umlaute zählen doppelt" // Netzlaufwerk mit Linux
	}
	t := fmt.Sprintf("zu lang wegen Ziellaufwerk: %s erlaubt höchstens %d %s je Name", cmp.Or(v.title(), "es"), v.nameMax(name), unit)
	if q := volOf(filepath.Dir(f.src)); q.fs != "" && q.fs != v.fs {
		t += fmt.Sprintf(", die Quelle (%s) bis %d", q.title(), q.nameMax(name))
	}
	return t
}

// shortName schlägt einen Namen mit höchstens n Zeichen vor. Die Endung bleibt.
func shortName(name string, n int) string {
	name = safeName(name)
	x := filepath.Ext(name)
	if len(x) > 40 {
		x = ""
	}
	return strings.TrimRight(cutName(strings.TrimSuffix(name, x), max(n-len(x), 0), byteLen), " .") + x
}

// lostExt: die alte Endung, wenn sie dem neuen Namen fehlt.
func lostExt(f *fileItem, name string) string {
	x := filepath.Ext(f.dst)
	if len(x) < 2 || len(x) > 10 || strings.Contains(x, " ") || strings.EqualFold(filepath.Ext(name), x) {
		return ""
	}
	return x
}

// checkName: Was spricht gegen den neuen Namen? "" = nichts. used: Ziele, die in dieser
// Liste schon vergeben sind (klein geschrieben).
func checkName(f *fileItem, name string, used map[string]bool) string {
	switch {
	case safeName(name) != name:
		return "Diese Zeichen sind nicht erlaubt: \\ / : * ? \" < > |  Auch ein Punkt am Ende geht nicht."
	case f.over(name) > 0:
		if f.deep() {
			return fmt.Sprintf("Noch %d Zeichen zu lang wegen tieferer Ordnerstruktur am Ziel.", f.over(name))
		}
		return fmt.Sprintf("Noch %d Zeichen %s.", f.over(name), f.driveWhy(name))
	case lostExt(f, name) != "":
		return "Die Endung " + lostExt(f, name) + " fehlt. Ohne sie weiß Windows nicht, womit es die Datei öffnen soll."
	case name == filepath.Base(f.dst):
		return "Das ist der alte Name, der am Ziel nicht geht."
	}
	src, dst := filepath.Join(filepath.Dir(f.src), name), filepath.Join(filepath.Dir(f.dst), name)
	if used[strings.ToLower(dst)] {
		return "Diesen Namen hast du schon einer anderen Datei gegeben."
	}
	if _, err := rdLstat(src); err == nil && !samePath(src, f.src) {
		return "In diesem Ordner gibt es schon eine Datei mit diesem Namen."
	}
	if _, err := rdLstat(dst); err == nil {
		return "Am Ziel gibt es schon eine Datei mit diesem Namen."
	}
	return ""
}

// freeShort: der hinten gekürzte Name, notfalls mit Nummer. "" = Kürzen hilft nicht.
func freeShort(f *fileItem, used map[string]bool) string {
	old := filepath.Base(f.dst)
	if f.over(old) <= 0 || f.room(old) < len(filepath.Ext(old))+3 {
		return ""
	}
	short := shortName(old, f.room(old))
	x := filepath.Ext(short)
	name := short
	for n := 2; n < 1000; n++ {
		if checkName(f, name, used) == "" {
			return name
		}
		tail := fmt.Sprintf(" (%d)%s", n, x)
		name = cutName(strings.TrimSuffix(short, x), max(f.room(old)-len(tail), 1), byteLen) + tail
	}
	return ""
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

// longItem: eine Datei mit zu langem Namen und der Auftrag, aus dem sie stammt.
type longItem struct {
	fileItem
	t *task
}

// longReady liefert die gesammelten Dateien, sobald kein Kopierauftrag mehr läuft oder
// wartet und alle Meldungen gezeigt sind.
func (a *app) longReady() []longItem {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	if len(a.jobs) > 0 || len(a.jobReports) > 0 {
		return nil
	}
	l := a.longWait
	a.longWait = nil
	return l
}

// longRow: eine Zeile der Liste. Erst wird umbenannt, dann auf Knopfdruck kopiert.
type longRow struct {
	longItem
	name string // neuer Name, "" = noch keiner
	copy *task  // die Kopie dazu, nil = noch nicht gestartet
	out  bool   // soll nicht mit
	kept bool   // Quelle ließ sich nicht umbenennen
}

const (
	rowLong   = iota // Name zu lang
	rowReady         // umbenannt, Knopf „Kopieren“
	rowWait          // wartet, bis die Datei davor fertig ist
	rowRun           // wird kopiert
	rowDone          // fertig
	rowFailed        // Fehler, Knopf „Nochmal“
	rowOut           // ausgelassen
)

func (a *app) rowState(r *longRow) int {
	if r.out {
		return rowOut
	}
	if r.copy == nil {
		if r.name == "" {
			return rowLong
		}
		return rowReady
	}
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	switch t := r.copy; {
	case t.done && (len(t.j.errs) > 0 || t.j.cancelled.Load()):
		return rowFailed
	case t.done:
		return rowDone
	case t.j != nil:
		return rowRun
	}
	if !slices.Contains(a.jobs, r.copy) { // aus der Warteschlange genommen
		return rowFailed
	}
	return rowWait
}

// rowText: was rechts neben dem Namen steht. button = darauf lässt sich drücken.
func (a *app) rowText(r *longRow, w int) (text string, button bool) {
	switch a.rowState(r) {
	case rowLong:
		return r.overText(filepath.Base(r.dst)), false
	case rowReady:
		return "[ Kopieren ]", true
	case rowWait:
		return "wartet ...", false
	case rowRun:
		j := a.jobOf(r.copy)
		done := j.done.Load()
		how := j.why(time.Now())
		if how == "" {
			how = human(int64(r.copy.avg.rate())) + "/s"
		}
		pct := 100
		if r.size > 0 {
			pct = clamp(int(done*100/r.size), 0, 100)
		}
		return fit(bar(max(w-20, 5), done, r.size)+fmt.Sprintf(" %3d%%  %s", pct, how), w), false
	case rowDone:
		return "✓ fertig", false
	case rowOut:
		return "ausgelassen", false
	}
	why := "abgebrochen"
	if j := a.jobOf(r.copy); j != nil && j.plan.res != nil && j.plan.res[0] != stOpen {
		why = stText[j.plan.res[0]]
	}
	return "✗ " + why + " [ Nochmal ]", true
}

// usedNames: Ziele, die andere Zeilen schon belegen.
func usedNames(rows []*longRow, self *longRow) map[string]bool {
	used := map[string]bool{}
	for _, r := range rows {
		if r != self && r.name != "" && !r.out {
			used[strings.ToLower(filepath.Join(filepath.Dir(r.dst), r.name))] = true
		}
	}
	return used
}

// copyRow benennt die Quelle um und reiht die Kopie ein. Die Warteschlange nimmt immer
// nur einen Auftrag auf einmal, so läuft auch bei vielen schnellen Klicks Datei für Datei.
func (a *app) copyRow(r *longRow, g *fixGroup) {
	f, ok := renameSource(r.fileItem, r.name)
	r.fileItem, r.kept = f, !ok
	a.jobsMu.Lock()
	g.pending++
	a.jobsMu.Unlock()
	r.copy = &task{verb: r.t.verb, label: shorten(r.name, 30), plan: &plan{files: []fileItem{f}, bytes: f.size}, opt: r.t.opt, dst: r.t.dst, group: g}
	a.enqueue(r.copy)
}

// columnName kürzt einen Namen für die Spalte in der Mitte: Anfang und Ende bleiben zu
// sehen, denn gekürzt oder nummeriert wird hinten.
func columnName(n string, w int) string {
	if runewidth.StringWidth(n) > w {
		end := w / 3
		n = runewidth.Truncate(n, w-end, "~") + strings.TrimPrefix(tail(n, end), "~")
	}
	return fit(n, w)
}

// fixNames zeigt die Liste, wenn alle Aufträge fertig sind.
func (a *app) fixNames(files []longItem) {
	defer a.wake(250 * time.Millisecond)()
	g := &fixGroup{}
	rows := make([]*longRow, len(files))
	for i, f := range files {
		rows[i] = &longRow{longItem: f}
	}
	defer func() {
		a.jobsMu.Lock()
		if g.closed = true; g.pending == 0 {
			g.files = 0 // alles war schon in der Liste zu sehen
		}
		a.jobsMu.Unlock()
		a.reload()
	}()
	count := func(state int) (n int) {
		for _, r := range rows {
			if a.rowState(r) == state {
				n++
			}
		}
		return n
	}
	rename := func(r *longRow) {
		if st := a.rowState(r); st == rowWait || st == rowRun || st == rowDone {
			return
		}
		if name := a.askShort(&r.fileItem, r.name, usedNames(rows, r)); name != "" {
			r.name, r.copy, r.out = name, nil, false
		}
	}
	press := func(r *longRow) {
		switch a.rowState(r) {
		case rowLong, rowOut:
			rename(r)
		case rowReady, rowFailed:
			a.copyRow(r, g)
		}
	}
	// omit lässt eine Datei aus oder nimmt sie wieder dazu.
	omit := func(r *longRow) {
		if st := a.rowState(r); st == rowOut || st == rowLong || st == rowReady || st == rowFailed {
			if r.out = !r.out; !r.out && usedNames(rows, r)[strings.ToLower(filepath.Join(filepath.Dir(r.dst), r.name))] {
				r.name = "" // der Name ist inzwischen vergeben
			}
		}
	}
	shortAll := func() {
		left := 0
		for _, r := range rows {
			if a.rowState(r) == rowLong {
				if r.name = freeShort(&r.fileItem, usedNames(rows, r)); r.name == "" {
					left++
				}
			}
		}
		if left > 0 {
			a.message("Zu lange Namen", fmt.Sprintf("Bei %d Dateien hilft Kürzen nicht. Bitte selbst umbenennen, es stört ein Sonderzeichen, oder der Zielordner liegt zu tief.", left))
		}
	}
	copyAll := func() {
		for _, r := range rows {
			if a.rowState(r) == rowReady {
				a.copyRow(r, g)
			}
		}
	}
	leave := func() bool {
		n := count(rowReady)
		if n == 0 {
			return true
		}
		switch a.choose("Zu lange Namen", fmt.Sprintf("Umbenannt, aber noch nicht kopiert: %d", n), false, "Jetzt kopieren", "Zurück zur Liste", "Verwerfen") {
		case 0:
			copyAll()
			return true
		case 2:
			return true
		}
		return false
	}
	deep := 0
	for _, r := range rows {
		if r.deep() {
			deep++
		}
	}
	banner := "" // damit klar ist, woran es liegt
	switch {
	case deep == len(rows):
		r := rows[0]
		banner = "Alle Dateien dieser Liste: zu lang wegen tieferer Ordnerstruktur am Ziel."
		switch a.choose("Zielordner liegt zu tief", fmt.Sprintf("Alle %d Dateien sind zu lang wegen tieferer Ordnerstruktur am Ziel.\n\nIn der Quelle passen sie, am Ziel hätte zum Beispiel diese %d statt höchstens %d Zeichen, Ordner mitgezählt:\n%s",
			len(rows), nameLen(r.dst), maxPath, r.dst), false, "Alle automatisch kürzen", "Einzeln entscheiden", "Alle überspringen") {
		case 0:
			shortAll()
		case 2:
			return
		}
	case deep > 0:
		banner = fmt.Sprintf("%d Dateien: zu lang wegen tieferer Ordnerstruktur, %d Dateien: wegen Ziellaufwerk.", deep, len(rows)-deep)
	default:
		banner = "Alle Dateien dieser Liste: Der Name geht auf dem Ziellaufwerk nicht."
	}
	sel, top := 0, 0
	prev := tcl.Button1 | tcl.ButtonSecondary // öffnender Klick zählt nicht
	for {
		a.draw()
		sel = clamp(sel, 0, len(rows)-1)
		type button struct {
			text      string
			run       func()
			row, from int
			to        int
		}
		closing := false
		skipText := "F8 Auslassen"
		if rows[sel].out {
			skipText = "F8 Doch nehmen"
		}
		buttons := []*button{{text: "F2 Name ändern", run: func() { rename(rows[sel]) }}, {text: "F5 Alle automatisch kürzen", run: shortAll}, {text: "F6 Alle kopieren", run: copyAll},
			{text: skipText, run: func() { omit(rows[sel]) }}, {text: "Esc Schließen", run: func() { closing = leave() }}}
		width := clamp(a.w-4, 40, 130)
		bx, lines := 0, 0
		for _, b := range buttons { // passt die Reihe nicht, kommt eine zweite
			n := runewidth.StringWidth(b.text) + 2
			if bx > 0 && bx+n > width-4 {
				bx, lines = 0, lines+1
			}
			b.row, b.from, b.to = lines, bx, bx+n
			bx += n + 2
		}
		over := 0
		if banner != "" {
			over = 2
		}
		vis := clamp(a.h-9-lines-over, 1, len(rows))
		top = clamp(top, max(sel-vis+1, 0), sel)
		x, y, w := a.boxTips(fmt.Sprintf("Zu lange Namen: %d von %d kopiert", count(rowDone), len(rows)-count(rowOut)), width, vis+lines+over+6, colDlg)
		if banner != "" {
			a.solid(x, y, fit(banner, w), colWarn, colDlg)
			y += over
		}
		right := clamp(w*2/5, 24, 44)
		nameW := w - right - 2
		for k := range vis {
			r := rows[top+k]
			st := a.rowState(r)
			fg, bg := colDlgTx, colDlg
			if top+k == sel {
				fg, bg = colBlack, colTitle
			}
			name := r.name
			if name == "" {
				name = filepath.Base(r.dst)
			}
			a.solid(x, y+k, " "+columnName(name, nameW)+" ", fg, bg)
			t, button := a.rowText(r, right)
			fg, bg = colMark, colDlg
			switch st {
			case rowRun, rowDone:
				fg = colTitle
			case rowWait:
				fg = colDlgTx
			case rowOut:
				fg = colDim
			case rowFailed:
				fg = colWarn
			}
			a.solid(x+nameW+2, y+k, strings.Repeat(" ", right), fg, bg)
			if button {
				fg, bg = colBlack, colMark
			}
			a.solid(x+nameW+2, y+k, runewidth.Truncate(t, right, "~"), fg, bg)
			a.tip(x, y+k, w, listHelp("Zu lange Namen", ""))
		}
		r := rows[sel]
		info := "Ordner: " + tail(filepath.Dir(r.src), w-10)
		if a.rowState(r) == rowLong && !r.deep() {
			info = r.driveWhy(filepath.Base(r.dst))
		} else if a.rowState(r) == rowLong {
			info = fmt.Sprintf("Am Ziel %d von höchstens %d Zeichen, in der Quelle nur %d, je mit Ordner.", nameLen(r.dst), maxPath, nameLen(r.src))
		}
		if j := a.jobOfRow(r); r.kept {
			info = "Die Quelle ließ sich nicht umbenennen, nur die Kopie bekommt den neuen Namen."
		} else if j != nil && a.rowState(r) == rowFailed && len(j.errs) > 0 {
			info = tail(j.errs[0], w)
		}
		a.solid(x, y+vis, fit(info, w), colDim, colDlg)
		for _, b := range buttons {
			b.row, b.from, b.to = b.row+y+vis+2, b.from+x, b.to+x
			a.solid(b.from, b.row, " "+b.text+" ", colBlack, colTitle)
			a.tip(b.from, b.row, b.to-b.from, btnHelp("Zu lange Namen", strings.SplitN(b.text, " ", 2)[1]))
		}
		a.keepOut = rect{x - 2, y - over - 1, w + 4, vis + lines + over + 6}
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10:
				buttons[len(buttons)-1].run()
			case tcl.KeyF2:
				buttons[0].run()
			case tcl.KeyF5:
				shortAll()
			case tcl.KeyF6:
				copyAll()
			case tcl.KeyF8, tcl.KeyDelete:
				omit(rows[sel])
			case tcl.KeyEnter:
				press(rows[sel])
			case tcl.KeyUp:
				sel--
			case tcl.KeyDown:
				sel++
			case tcl.KeyPgUp:
				sel -= vis
			case tcl.KeyPgDn:
				sel += vis
			case tcl.KeyHome:
				sel = 0
			case tcl.KeyEnd:
				sel = len(rows) - 1
			}
		case *tcl.EventMouse:
			btn := ev.Buttons()
			click := btn&tcl.Button1 != 0 && prev&tcl.Button1 == 0
			prev = btn
			mx, my := ev.Position()
			switch {
			case btn&tcl.WheelUp != 0:
				sel--
			case btn&tcl.WheelDown != 0:
				sel++
			case click && my > y+vis:
				for _, b := range buttons {
					if my == b.row && mx >= b.from && mx < b.to {
						b.run()
						break
					}
				}
			case click && my >= y && my < y+vis && mx >= x && mx < x+w:
				k := top + my - y
				dbl := k == sel && a.lastClickK == k && time.Since(a.lastClick) < 800*time.Millisecond
				sel = k
				a.lastClick, a.lastClickK, a.lastClickP = time.Now(), k, -9
				if _, button := a.rowText(rows[k], right); button && mx >= x+nameW+2 {
					press(rows[k])
				} else if dbl {
					rename(rows[k])
				}
			}
		}
		if closing {
			return
		}
	}
}

func (a *app) jobOfRow(r *longRow) *job {
	if r.copy == nil {
		return nil
	}
	return a.jobOf(r.copy)
}

// askShort fragt nach dem neuen Namen, bis er passt. "" = abgebrochen.
func (a *app) askShort(f *fileItem, name string, used map[string]bool) string {
	if name == "" {
		name = filepath.Base(f.dst)
	}
	label := "Neuer Name (mit Endung):"
	if f.deep() {
		label = fmt.Sprintf("Zu lang wegen tieferer Ordnerstruktur: Platz für %d Zeichen\n%s", max(f.room(name), 0), label)
	} else if f.over(filepath.Base(f.dst)) > 0 {
		label = fmt.Sprintf("Zu lang wegen Ziellaufwerk: Platz für %d Zeichen\n%s", f.room(name), label)
	}
	for {
		in, ok := a.inputNote("Umbenennen", label, name, func(s string) string {
			if f.room(s) < 1 {
				return "!Der Zielordner allein ist schon zu lang. Bitte höher kopieren."
			}
			if n := f.over(s); n > 0 {
				return fmt.Sprintf("!zu lang, noch %d Zeichen zu viel", n)
			} else if safeName(s) != s {
				return "!Nicht erlaubt: \\ / : * ? \" < > |  und ein Punkt am Ende"
			}
			if x := lostExt(f, s); x != "" {
				return "!Die Endung " + x + " fehlt"
			}
			return fmt.Sprintf("passt, %d Zeichen frei", -f.over(s))
		})
		if !ok {
			return ""
		}
		why := checkName(f, in, used)
		if why == "" {
			return in
		}
		a.message("Name nicht angenommen", why+"\n\nBitte noch ändern. Mit Esc kommst du zurück zur Liste, ohne etwas umzubenennen.")
		name = in
	}
}

// renameSource benennt die Quelldatei um. Geht das nicht (ok false), bekommt nur die
// Kopie den neuen Namen.
func renameSource(f fileItem, name string) (out fileItem, ok bool) {
	src := filepath.Join(filepath.Dir(f.src), name)
	if lxIs(f.src) { // dort wird nichts umbenannt
		f.dst, f.conflict, f.dir = filepath.Join(filepath.Dir(f.dst), name), false, 0
		return f, false
	}
	if _, err := os.Lstat(lp(src)); samePath(src, f.src) || os.IsNotExist(err) && os.Rename(lp(f.src), lp(src)) == nil {
		if ok = true; !samePath(src, f.src) {
			indexMoved(f.src, src)
			f.src = src
		}
	}
	f.dst, f.conflict, f.dir = filepath.Join(filepath.Dir(f.dst), name), false, 0
	return f, ok
}
