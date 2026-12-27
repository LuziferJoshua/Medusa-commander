package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"

	"medusa2/tcl"
)

// Vollständiges Kopierprotokoll: nach der Kopie jede Datei mit ihrem Ergebnis.

// In dieser Reihenfolge steht die Liste, wenn nach Status sortiert ist: Was Arbeit
// macht, kommt zuerst.
const (
	stBad     uint8 = iota // die Platte kann eine Stelle nicht lesen, oder Prüfsumme falsch
	stRead                 // Lesen gescheitert, die Datei selbst kann in Ordnung sein
	stGone                 // Quelle verschwunden
	stNoDst                // Ziel nicht gefunden
	stWrite                // Schreibfehler
	stFull                 // Platte voll
	stBig                  // größer, als das Dateisystem erlaubt
	stDirFull              // kein Eintrag mehr frei (FAT)
	stLock                 // kein Zugriff
	stLong                 // Name geht am Ziel nicht
	stDeep                 // Pfad zu lang, das Ziel liegt tiefer
	stErr                  // anderer Fehler
	stOpen                 // Kopie abgebrochen, bevor diese Datei fertig war
	stOverOld              // ersetzt, die Quelle war älter
	stOverNew              // ersetzt, die Quelle war neuer
	stOver                 // ersetzt, gleich alt, andere Größe
	stKeepNew              // Ziel behalten, die Quelle ist neuer
	stKeepOld              // Ziel behalten, die Quelle ist älter
	stKeep                 // Ziel behalten, gleich alt, andere Größe
	stDup                  // mit Nummer neben die vorhandene gelegt
	stOut                  // Verknüpfung oder nicht lesbar
	stSys                  // gehört Windows
	stKind                 // Art unbekannt (nur Sortieren)
	stWhole                // Programm- oder Projektordner (nur Sortieren)
	stEmpty                // 0 Byte
	stOff                  // Art abgewählt (nur Sortieren)
	stNoShow               // anderes Video (nur „Serien sortieren“ und „Filme sortieren“)
	stNew                  // neu kopiert
	stTwin                 // gleicher Inhalt liegt schon am Ziel (nur Sortieren)
	stPlaced               // liegt schon richtig (nur Sortieren)
	stSame                 // lag schon gleich am Ziel
	stStates
)

var stText = [stStates]string{
	stBad: "DATEI DEFEKT", stRead: "LESEFEHLER", stGone: "QUELLE NICHT GEFUNDEN", stNoDst: "ZIEL NICHT GEFUNDEN", stWrite: "SCHREIBFEHLER",
	stFull: "PLATTE VOLL", stBig: "DATEI ZU GROSS", stDirFull: "ORDNER VOLL", stLock: "KEIN ZUGRIFF", stLong: "NAME ZU LANG", stDeep: "PFAD ZU LANG", stErr: "FEHLER", stOpen: "nicht kopiert",
	stOverOld: "ersetzt, Quelle älter", stOverNew: "ersetzt, Quelle neuer", stOver: "ersetzt, andere Größe",
	stKeepNew: "blieb, Quelle neuer", stKeepOld: "blieb, Quelle älter", stKeep: "blieb, andere Größe",
	stDup: "Duplikat, neuer Name", stOut: "ausgelassen", stSys: "Systemdatei, aus", stKind: "Art unbekannt",
	stWhole: "Ordner blieb ganz", stEmpty: "leer (0 Byte)", stOff: "Art abgewählt", stNoShow: "nicht gesucht", stNew: "kopiert", stTwin: "Inhalt schon da", stPlaced: "liegt schon richtig", stSame: "identisch, schon da",
}

var stWhy = [stStates]string{
	stOpen:    "Die Kopie wurde vorher abgebrochen.",
	stOverOld: "Am Ziel lag eine neuere Datei, sie wurde mit der älteren aus der Quelle überschrieben.",
	stOverNew: "Die Quelle war aktueller, die ältere Datei am Ziel wurde überschrieben.",
	stOver:    "Am Ziel lag eine gleich alte Datei mit anderer Größe, sie wurde überschrieben.",
	stKeepNew: "Verschiedene Daten: Die Quelle ist neuer, die Datei am Ziel blieb trotzdem.",
	stKeepOld: "Verschiedene Daten: Die Datei am Ziel ist neuer und blieb.",
	stKeep:    "Verschiedene Daten bei gleichem Datum, die Datei am Ziel blieb.",
	stDup:     "Am Ziel gab es den Namen schon mit anderem Inhalt. Beide sind jetzt da.",
	stSys:     "Gehört Windows und bleibt immer, wo sie ist.",
	stKind:    "Medusa kennt diese Dateiart nicht, sie blieb liegen.",
	stWhole:   "Gehört zu einem Programm oder Projekt und blieb zusammen.",
	stEmpty:   "Da ist nichts drin, meist ein abgebrochener Download. Sie wurde nicht kopiert, bitte die Quelle prüfen.",
	stOff:     "Diese Dateiart war in der Auswahl ausgeschaltet, die Datei blieb liegen.",
	stNoShow:  "Das Video gehörte nicht zu dem, was gesucht war (Serien oder Filme), und blieb liegen.",
	stNew:     "Fertig.",
	stTwin:    "Eine Datei mit genau demselben Inhalt liegt schon am Ziel.",
	stPlaced:  "Liegt schon im richtigen Ordner.",
	stSame:    "Lag schon mit gleicher Größe und gleichem Datum am Ziel.",
}

func stateIsErr(s uint8) bool { return s < stOpen }

var (
	errRead  = errors.New("Lesefehler")
	errWrite = errors.New("Schreibfehler")
	errCheck = errors.New("PRÜFSUMMENFEHLER: Kopie weicht von der Quelle ab")
)

// errState ordnet einen Fehler ein.
func errState(err error) uint8 {
	switch {
	case errors.Is(err, errSourceGone):
		return stGone
	case errors.Is(err, errBadName):
		return stLong
	case errors.Is(err, errLongPath):
		return stDeep
	case errors.Is(err, errTooBig):
		return stBig
	case errors.Is(err, errDirFull):
		return stDirFull
	case isDiskFull(err):
		return stFull
	case errors.Is(err, os.ErrPermission) || isLocked(err):
		return stLock
	case errors.Is(err, errWrite):
		return stWrite
	case errors.Is(err, errCheck) || isDefect(err) && !isShaky(err):
		return stBad
	case errors.Is(err, errRead) || isDefect(err):
		return stRead
	case errors.Is(err, os.ErrNotExist):
		return stNoDst
	}
	return stErr
}

// skipItem: eine Datei, die gar nicht erst in den Auftrag kam. Es können Hunderttausende
// sein, deshalb nur der Name und die Nummer des Ordners.
type skipItem struct {
	name  string // bei dir < 0 mit Pfad
	size  int64
	dir   int32
	state uint8
}

func (p *plan) skip(src string, size int64, dir int, state uint8) {
	if p.keepSkips {
		name := src
		if dir >= 0 {
			name = filepath.Base(src)
		}
		p.skips = append(p.skips, skipItem{name, size, int32(dir), state})
	}
}

// kept: Am Ziel liegt eine andere Datei f, sie bleibt.
func (p *plan) kept(f *fileItem, dir int) {
	if p.keepSkips {
		if p.skipWhy == nil {
			p.skipWhy = map[int]string{}
		}
		p.skipWhy[len(p.skips)] = f.versus()
		p.skip(f.src, f.size, dir, f.byAge(stKeepNew, stKeepOld, stKeep))
	}
}

// byAge wählt danach, ob die Quelle neuer, älter oder gleich alt ist wie das Ziel.
func (f *fileItem) byAge(newer, older, same uint8) uint8 {
	switch d := f.mtime.Sub(f.oldTime); {
	case d > 2*time.Second:
		return newer
	case d < -2*time.Second:
		return older
	}
	return same
}

func (f *fileItem) versus() string {
	const day = "02.01.2006 15:04:05"
	return fmt.Sprintf("Quelle %s vom %s, Ziel %s vom %s", human(f.size), f.mtime.Format(day), human(f.oldSize), f.oldTime.Format(day))
}

type copyLog struct {
	p       *plan
	title   string
	move    bool     // verschoben statt kopiert
	n       int      // Zeilen insgesamt: Dateien, Übersprungenes, Hinweise
	notes   []string // Hinweise beim Einlesen und Fehler bei Ordnern
	order   []int32
	rank    []int32 // Platz jedes Ordners im Alphabet
	col     int
	down    bool
	checked bool // „Kopie prüfen“ war an
	first   int  // dieser Status steht zuerst, -1 = keiner
	count   [stStates]int
}

const (
	logState = iota
	logSize
	logName
	logDir
	logCols
)

func newCopyLog(p *plan, title string, move bool, dirErrs []string) *copyLog {
	l := &copyLog{p: p, title: title, move: move, first: -1}
	l.notes = append(slices.Clone(p.problems), dirErrs...)
	l.n = len(p.files) + len(p.skips) + len(l.notes)
	l.order = make([]int32, l.n)
	for i := range l.order {
		l.order[i] = int32(i)
		l.count[l.state(i)]++
	}
	l.sort(logState, false)
	return l
}

func (l *copyLog) state(i int) uint8 {
	p := l.p
	if i < len(p.files) {
		f := &p.files[i]
		s := p.res[f.id]
		if s == stNew && !strings.EqualFold(filepath.Base(f.src), filepath.Base(f.dst)) {
			return stDup
		}
		if s == stNew && f.conflict {
			return f.byAge(stOverNew, stOverOld, stOver)
		}
		return s
	}
	if i -= len(p.files); i < len(p.skips) {
		return p.skips[i].state
	}
	if i -= len(p.skips); i < len(p.problems) {
		return stOut
	}
	return stErr
}

func (l *copyLog) size(i int) int64 {
	p := l.p
	if i < len(p.files) {
		return p.files[i].size
	}
	if i -= len(p.files); i < len(p.skips) {
		return p.skips[i].size
	}
	return -1
}

// path: Ordner und Name in der Quelle. Hinweise haben nur einen Namen.
func (l *copyLog) path(i int) (dir, name string) {
	p := l.p
	if i < len(p.files) {
		d, n := filepath.Split(p.files[i].src)
		return filepath.Clean(d), n
	}
	if i -= len(p.files); i < len(p.skips) {
		if s := &p.skips[i]; s.dir >= 0 {
			return p.dirs[s.dir].src, s.name
		}
		d, n := filepath.Split(p.skips[i].name)
		return filepath.Clean(d), n
	}
	return "", l.notes[i-len(p.skips)]
}

func (l *copyLog) name(i int) string {
	p := l.p
	if i < len(p.files) {
		return filepath.Base(p.files[i].src)
	}
	if k := i - len(p.files); k < len(p.skips) && p.skips[k].dir >= 0 {
		return p.skips[k].name
	}
	_, n := l.path(i)
	return n
}

// dirRank ordnet Dateien nach Ordnern, ohne Pfade zu vergleichen.
func (l *copyLog) dirRank(i int) int32 {
	p, d := l.p, -1
	if i < len(p.files) {
		d = p.files[i].dir
	} else if k := i - len(p.files); k < len(p.skips) {
		d = int(p.skips[k].dir)
	}
	if d < 0 || d >= len(l.rank) {
		return -1
	}
	return l.rank[d]
}

// why: Grund und Ziel, steht unter der Liste.
func (l *copyLog) why(i int) (reason, target string) {
	p, s := l.p, l.state(i)
	if i < len(p.files) {
		f := &p.files[i]
		reason = cmp.Or(p.reasons[f.id], stWhy[s])
		switch s {
		case stOverNew, stOverOld, stOver:
			reason += " " + f.versus() + "."
		case stDup:
			reason += " Neuer Name: " + filepath.Base(f.dst)
		case stNew:
			if reason == stWhy[stNew] && l.move {
				reason = "Fertig verschoben."
			} else if reason == stWhy[stNew] {
				reason = "Fertig kopiert."
			}
			if l.checked {
				reason += " Mit der Quelle verglichen, stimmt überein."
			}
		}
		if s > stOpen && nameLen(f.dst) > maxPath { // war schon in der Quelle so
			reason += fmt.Sprintf(" Der Pfad hat über %d Zeichen, wie schon in der Quelle: Der Explorer kann die Datei nicht öffnen.", maxPath)
		}
		return reason, f.dst
	}
	if i -= len(p.files); i < len(p.skips) {
		reason = stWhy[s]
		if t := p.skipWhy[i]; t != "" {
			reason += " " + t + "."
		}
		if k := &p.skips[i]; k.dir >= 0 && s != stSys {
			target = filepath.Join(p.dirs[k.dir].dst, k.name)
		}
	}
	return reason, target
}

// cmpFold vergleicht ohne Groß- und Kleinschreibung und ohne Speicher anzufordern.
func cmpFold(a, b string) int {
	for a != "" && b != "" {
		x, n := utf8.DecodeRuneInString(a)
		y, m := utf8.DecodeRuneInString(b)
		if x != y {
			if c := cmp.Compare(unicode.ToLower(x), unicode.ToLower(y)); c != 0 {
				return c
			}
		}
		a, b = a[n:], b[m:]
	}
	return cmp.Compare(len(a), len(b))
}

// sort ordnet nach einer Spalte. Innerhalb gleicher Werte bleibt die Reihenfolge davor.
func (l *copyLog) sort(col int, down bool) {
	l.col, l.down = col, down
	defer l.lift()
	var less func(a, b int32) int
	switch col {
	case logState: // Zählen statt Vergleichen, auch bei Hunderttausenden sofort da
		var at [stStates]int
		sum := 0
		for k := range at {
			if down {
				k = int(stStates) - 1 - k
			}
			at[k] = sum
			sum += l.count[k]
		}
		out := make([]int32, l.n)
		for _, i := range l.order {
			s := l.state(int(i))
			out[at[s]] = i
			at[s]++
		}
		l.order = out
		return
	case logSize:
		less = func(a, b int32) int { return cmp.Compare(l.size(int(a)), l.size(int(b))) }
	case logName:
		less = func(a, b int32) int { return cmpFold(l.name(int(a)), l.name(int(b))) }
	case logDir:
		if l.rank == nil {
			dirs := l.p.dirs
			ix := make([]int32, len(dirs))
			for i := range ix {
				ix[i] = int32(i)
			}
			slices.SortFunc(ix, func(a, b int32) int { return cmpFold(dirs[a].src, dirs[b].src) })
			l.rank = make([]int32, len(dirs))
			for r, i := range ix {
				l.rank[i] = int32(r)
			}
		}
		less = func(a, b int32) int {
			x, y := l.dirRank(int(a)), l.dirRank(int(b))
			if x < 0 && y < 0 { // ohne Ordnernummer: einzelne Dateien und Sortieren
				d, _ := l.path(int(a))
				e, _ := l.path(int(b))
				return cmp.Or(cmpFold(d, e), cmpFold(l.name(int(a)), l.name(int(b))))
			}
			return cmp.Or(cmp.Compare(x, y), cmpFold(l.name(int(a)), l.name(int(b))))
		}
	}
	slices.SortStableFunc(l.order, func(a, b int32) int {
		if down {
			return less(b, a)
		}
		return less(a, b)
	})
}

// lift holt den gewählten Status nach oben, die Reihenfolge bleibt sonst.
func (l *copyLog) lift() {
	if l.first < 0 {
		return
	}
	out := make([]int32, 0, l.n)
	for _, want := range []bool{true, false} {
		for _, i := range l.order {
			if (int(l.state(int(i))) == l.first) == want {
				out = append(out, i)
			}
		}
	}
	l.order = out
}

// states: welche Vermerke vorkommen, -1 (Alle) voran.
func (l *copyLog) states() []int {
	out := []int{-1}
	for s, n := range l.count {
		if n > 0 {
			out = append(out, s)
		}
	}
	return out
}

func (l *copyLog) chip(s int) string {
	if s < 0 {
		return " Alle " + thousands(int64(l.n)) + " "
	}
	return " " + stText[s] + " " + thousands(int64(l.count[s])) + " "
}

// pacer beschleunigt das Rollen, solange die Taste gedrückt bleibt oder das Rad weiterläuft.
// Mehr als eine Seite je Bild gibt es nie: So war jede Zeile einmal zu sehen.
type pacer struct {
	dir, run, spent int
	last, frame     time.Time
}

func (p *pacer) step(dir, base, page int, now time.Time) int {
	if dir != p.dir || now.Sub(p.last) > 250*time.Millisecond {
		p.run = 0
	}
	p.dir, p.last = dir, now
	n := min(base<<min(p.run/12, 12), max(page, 1))
	p.run++
	if now.Sub(p.frame) >= 20*time.Millisecond {
		p.frame, p.spent = now, 0
	}
	n = min(n, max(page, 1)-p.spent)
	p.spent += n
	return n * dir
}

var logHelps = [logCols]string{
	"Klick sortiert nach dem Ergebnis, Fehler zuerst. Noch ein Klick dreht die Reihenfolge um.",
	"Klick sortiert nach der Größe. Noch ein Klick dreht die Reihenfolge um.",
	"Klick sortiert nach dem Dateinamen. Noch ein Klick dreht die Reihenfolge um.",
	"Klick sortiert nach dem Ordner in der Quelle. Noch ein Klick dreht die Reihenfolge um.",
}

func stColor(s uint8) tcl.Color {
	switch {
	case s <= stOpen:
		return colWarn
	case s < stNew:
		return colMark
	case s == stNew:
		return colDir
	}
	return colText
}

// showCopyLog zeigt die Liste. text ist die Zusammenfassung der Kopie.
func (a *app) showCopyLog(l *copyLog, text string) {
	top, sel := 0, 0
	prev := tcl.Button1 | tcl.ButtonSecondary // öffnender Klick zählt nicht
	drag := false
	var pace pacer
	chipFree := false // von Hand gerollt, nicht zur Auswahl zurückspringen
	chipAt := 0       // so viele Vermerke sind links hinausgerollt
	states := l.states()
	text, _, _ = strings.Cut(text, "\n") // der Rest steht in der Liste
	by := func(col int) {
		down := col == l.col && !l.down
		if l.n < 50000 || col == logState {
			l.sort(col, down)
		} else {
			a.busy("Sortiere", func(_ func() bool, show func(string)) error {
				show(thousands(int64(l.n)) + " Dateien")
				l.sort(col, down)
				return nil
			})
		}
		sel, top = 0, 0
	}
	pick := func(s int) {
		if l.first == s {
			return
		}
		l.first, chipFree = s, false
		l.sort(logState, false)
		sel, top = 0, 0
		if k := slices.Index(states, s); k < chipAt {
			chipAt = k
		}
	}
	for {
		for y := range a.h {
			a.ghost(0, y, strings.Repeat(" ", a.w), colText)
		}
		rows := max(a.h-9, 1) // Titel, Kopie, Leiste, Spalten, vier Zeilen Einzelheiten, Tasten
		sel = clamp(sel, 0, max(l.n-1, 0))
		if sel < top {
			top = sel
		}
		top = clamp(max(top, sel-rows+1), 0, max(l.n-rows, 0))
		a.solid(0, 0, fit(" Kopierprotokoll – "+l.title, a.w), colBlack, colCursor)
		a.ghost(1, 1, fit(text, a.w-2), colText)
		// Leiste: Welcher Vermerk soll zuerst kommen?
		a.solid(0, 2, strings.Repeat(" ", a.w), colDim, colDlg)
		type spot struct{ from, to, state int }
		var spots []spot
		for {
			spots = spots[:0]
			x := a.solid(0, 2, " Zuerst: ", colDim, colDlg)
			if chipAt > 0 {
				x = a.solid(x, 2, "◄ ", colMark, colDlg)
			}
			seen := false
			for k := chipAt; k < len(states); k++ {
				t := l.chip(states[k])
				if x+runewidth.StringWidth(t)+3 > a.w {
					break
				}
				fg, bg := colDlgTx, colField
				if states[k] == l.first {
					fg, bg, seen = colBlack, colTitle, true
				} else if states[k] >= 0 && stateIsErr(uint8(states[k])) {
					fg = colWarn
				}
				e := a.solid(x, 2, t, fg, bg)
				spots = append(spots, spot{x, e, states[k]})
				a.tip(x, 2, e-x, "Klick holt diese Dateien nach oben, die anderen folgen darunter. Das Mausrad rollt diese Leiste.")
				x = a.solid(e, 2, " ", colDim, colDlg)
			}
			if chipAt+len(spots) < len(states) {
				a.solid(a.w-2, 2, "►", colMark, colDlg)
				if !seen && !chipFree && len(spots) > 0 && slices.Index(states, l.first) >= chipAt+len(spots) {
					chipAt++
					a.solid(0, 2, strings.Repeat(" ", a.w), colDim, colDlg)
					continue
				}
			}
			break
		}
		const wState, wSize = 23, 10
		rest := max(a.w-wState-wSize-5, 20)
		wName := rest * 60 / 100
		xs := [logCols + 1]int{1, 1 + wState, 1 + wState + wSize + 1, 1 + wState + wSize + 2 + wName, a.w - 1}
		for c, n := range []string{"Status", "Größe", "Name", "Ordner"} {
			if c == l.col {
				n += map[bool]string{false: "▲", true: "▼"}[l.down]
			}
			a.solid(xs[c], 3, fit(n, xs[c+1]-xs[c]), colTitle, colDlg)
			a.tip(xs[c], 3, xs[c+1]-xs[c], logHelps[c])
		}
		for y := 0; y < rows && top+y < l.n; y++ {
			i := int(l.order[top+y])
			st, size := l.state(i), ""
			if n := l.size(i); n >= 0 {
				size = human(n)
			}
			dir, name := l.path(i)
			if dir == "" { // Hinweis: braucht die ganze Breite
				name = fit(name, a.w-1-xs[logName])
			} else {
				if x := filepath.Ext(name); runewidth.StringWidth(name) > wName && len(x) < 10 {
					name = runewidth.Truncate(strings.TrimSuffix(name, x), wName-len(x), "~") + x
				}
				name = fit(name, wName) + " " + fit(tail(dir, xs[logCols]-xs[logDir]), xs[logCols]-xs[logDir])
			}
			line := fit(stText[st], wState) + runewidth.FillLeft(size, wSize) + " " + name
			if top+y == sel {
				a.solid(0, 4+y, fit(" "+line, a.w-1), colBlack, colTitle)
			} else {
				a.ghost(1, 4+y, strings.TrimRight(line, " "), stColor(st))
			}
		}
		if l.n > rows { // Rollbalken
			at := top * (rows - 1) / max(l.n-rows, 1)
			for y := range rows {
				c := "│"
				if y == at {
					c = "█"
				}
				a.ghost(a.w-1, 4+y, c, colFrame)
			}
			a.tip(a.w-1, 4, 1, "")
		}
		if l.n > 0 {
			i := int(l.order[sel])
			dir, name := l.path(i)
			reason, target := l.why(i)
			a.solid(0, a.h-5, fit(" "+tail(filepath.Join(dir, name), a.w-2), a.w), colDlgTx, colDlg)
			if target != "" {
				target = "→ " + tail(target, a.w-4)
			}
			a.solid(0, a.h-4, fit(" "+target, a.w), colDlgTx, colDlg)
			lines := append(wordWrap(reason, a.w-2), "", "")
			for k := range 2 {
				a.solid(0, a.h-3+k, fit(" "+lines[k], a.w), colDir, colDlg)
			}
		}
		pos := ""
		if l.n > 0 {
			pos = fmt.Sprintf(" %s/%s ", thousands(int64(sel+1)), thousands(int64(l.n)))
		}
		a.solid(0, a.h-1, fit(" Tab Vermerk zuerst   ◄/► Spalte sortieren   Leertaste umdrehen   Bild▲▼ Seite   Esc zu", a.w-len(pos))+pos, colBlack, colCursor)
		a.keepOut = rect{0, 0, a.w, a.h}

		switch ev := a.next().(type) {
		case *tcl.EventKey:
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10, tcl.KeyEnter:
				return
			case tcl.KeyUp:
				sel += pace.step(-1, 1, rows, time.Now())
			case tcl.KeyDown:
				sel += pace.step(1, 1, rows, time.Now())
			case tcl.KeyPgUp:
				sel, top = sel-rows, max(top-rows, 0)
			case tcl.KeyPgDn:
				sel, top = sel+rows, min(top+rows, max(l.n-rows, 0))
			case tcl.KeyHome:
				sel = 0
			case tcl.KeyEnd:
				sel = l.n - 1
			case tcl.KeyLeft:
				by((l.col + logCols - 1) % logCols)
			case tcl.KeyRight:
				by((l.col + 1) % logCols)
			case tcl.KeyTab, tcl.KeyBacktab:
				k := slices.Index(states, l.first) + 1
				if ev.Key() == tcl.KeyBacktab {
					k += len(states) - 2
				}
				pick(states[k%len(states)])
			case tcl.KeyRune:
				if ev.Rune() == ' ' {
					by(l.col)
				}
			}
		case *tcl.EventMouse:
			btn := ev.Buttons()
			press := btn&tcl.Button1 != 0 && prev&tcl.Button1 == 0
			press2 := btn&tcl.ButtonSecondary != 0 && prev&tcl.ButtonSecondary == 0
			prev = btn
			mx, my := ev.Position()
			if btn&tcl.Button1 == 0 {
				drag = false
			}
			switch {
			case press2:
				return
			case btn&(tcl.WheelUp|tcl.WheelDown) != 0 && my == 2:
				d := 1
				if btn&tcl.WheelUp != 0 {
					d = -1
				}
				if d < 0 || chipAt+len(spots) < len(states) {
					chipAt, chipFree = clamp(chipAt+d, 0, len(states)-1), true
				}
			case btn&(tcl.WheelUp|tcl.WheelDown) != 0:
				d := 1
				if btn&tcl.WheelUp != 0 {
					d = -1
				}
				d = pace.step(d, 3, rows, time.Now())
				top = clamp(top+d, 0, max(l.n-rows, 0))
				sel = clamp(sel, top, top+rows-1)
			case press && my == 2:
				if chipAt > 0 && mx < spots[0].from {
					chipAt, chipFree = chipAt-1, true
				} else if chipAt+len(spots) < len(states) && mx >= a.w-3 {
					chipAt, chipFree = chipAt+1, true
				}
				for _, c := range spots {
					if mx >= c.from && mx < c.to {
						pick(c.state)
						break
					}
				}
			case press && mx == a.w-1 && my >= 4 && my < 4+rows, drag:
				drag = true
				top = clamp(my-4, 0, rows-1) * max(l.n-rows, 0) / max(rows-1, 1)
				sel = clamp(sel, top, top+rows-1)
			case press && my == 3:
				for c := range logCols {
					if mx >= xs[c] && mx < xs[c+1] {
						by(c)
						break
					}
				}
			case press && my >= 4 && my < 4+rows && top+my-4 < l.n:
				sel = top + my - 4
			}
		}
	}
}

// ---- Ergebnis je Datei während der Kopie ----

// number gibt jeder Datei ihre Nummer, sobald die Reihenfolge feststeht.
func (p *plan) number() {
	p.res, p.resMu = make([]uint8, len(p.files)), &sync.Mutex{}
	for i := range p.files {
		p.files[i].id = int32(i)
		p.res[i] = stOpen
	}
}

// result merkt sich das Ergebnis. Jede Datei hat nur ein Kopierer in Arbeit.
func (p *plan) result(f *fileItem, state uint8, why string) {
	if int(f.id) >= len(p.res) {
		return
	}
	p.res[f.id] = state
	if why != "" {
		p.resMu.Lock()
		if p.reasons == nil {
			p.reasons = map[int32]string{}
		}
		p.reasons[f.id] = why
		p.resMu.Unlock()
	}
}

func (t *task) copyLog(title string) *copyLog {
	l := newCopyLog(t.plan, title, t.opt.Move, t.j.dirErrs)
	l.checked = t.opt.Verify
	return l
}

func (j *job) failDir(dir string, err error) {
	if errors.Is(err, errCancelled) {
		return
	}
	j.fail(dir, err)
	j.mu.Lock()
	j.dirErrs = append(j.dirErrs, "Ordner "+dir+": "+err.Error())
	j.mu.Unlock()
}

func protoField(off *bool) field {
	return field{"Kopierprotokoll zeigen", func() string { return onOff(!*off) },
		func(int) { *off = !*off },
		"Zeigt danach jede einzelne Datei mit ihrem Ergebnis, zum Beispiel kopiert, identisch, ersetzt, als Duplikat, ausgelassen oder defekt. Oben wählst du, was zuerst kommt. Sortieren geht nach Status, Größe, Name und Ordner. Aus: Es kommt nur die Fertig-Meldung."}
}
