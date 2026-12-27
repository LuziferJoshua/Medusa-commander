package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattn/go-runewidth"
	"medusa2/tcl"
)

func human(n int64) string {
	f, i := float64(n), 0
	for ; f >= 1000 && i < 4; i++ {
		f /= 1024
	}
	u := []string{"B", "KB", "MB", "GB", "TB"}[i]
	if i == 0 || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, u)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", f, u), ".", ",", 1)
}

// fit bringt s auf genau w Spalten; zu lange Texte enden mit einer Tilde.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) > w {
		s = runewidth.Truncate(s, w, "~")
	}
	return runewidth.FillRight(s, w)
}

// tail kürzt vorne, damit der Dateiname sichtbar bleibt.
func tail(s string, w int) string {
	r := []rune(s)
	for len(r) > 0 && runewidth.StringWidth(string(r)) > w-1 {
		r = r[1:]
	}
	if len(r) < len([]rune(s)) {
		return "~" + string(r)
	}
	return s
}

func printable(r rune) rune {
	if r < 32 || r == 127 || r >= 0x80 && r < 0xA0 {
		return '.'
	}
	return r
}

// ghost schreibt Text ohne eigene Hintergrundgrafik. Die Zellen sind einfarbig
// dunkel; der GPU-Teil zeichnet sie halbdurchsichtig über die 3D-Würmer.
func (a *app) ghost(x, y int, s string, fg tcl.Color) int {
	return a.solid(x, y, s, fg, colBlack)
}

func (a *app) solid(x, y int, s string, fg, bg tcl.Color) int {
	st := tcl.StyleDefault.Foreground(fg).Background(bg)
	for _, r := range s {
		r = printable(r)
		a.s.SetContent(x, y, r, nil, st)
		x += max(runewidth.RuneWidth(r), 1)
	}
	return x
}

// box zeichnet ein Dialogfenster in die Mitte und liefert die Innenfläche.
func (a *app) box(title string, w, h int, bg tcl.Color) (int, int, int) {
	w, h = min(w, a.w-2), min(h, a.h-1)
	x, y := (a.w-w)/2, max((a.h-h)/2, 0)
	return a.boxAt(title, x, y, w, h, bg)
}

func (a *app) boxAt(title string, x, y, w, h int, bg tcl.Color) (int, int, int) {
	for i := range h {
		l, m, r := "║", " ", "║"
		if i == 0 {
			l, m, r = "╔", "═", "╗"
		} else if i == h-1 {
			l, m, r = "╚", "═", "╝"
		}
		a.solid(x, y+i, l+strings.Repeat(m, w-2)+r, colDlgFr, bg)
		if y+i+1 < a.h && x+w < a.w { // Schatten wie im Original
			a.solid(x+w, y+i+1, " ", colText, colBlack)
		}
	}
	if y+h < a.h {
		a.solid(x+1, y+h, strings.Repeat(" ", w), colText, colBlack)
	}
	if title != "" {
		t := " " + title + " "
		a.solid(x+(w-runewidth.StringWidth(t))/2, y, t, colTitle, bg)
	}
	return x + 2, y + 1, w - 4
}

// menuOpen: ein Menü oder Fenster ist offen (alle warten über next auf Eingaben,
// nur die Hauptansicht nicht). Dann bleibt die Regler-Leiste des Hintergrunds zu.
var menuOpen atomic.Bool

// HudBlocked: darf die Regler-Leiste an dieser Zelle gerade nicht erscheinen?
func HudBlocked(cx, cy int) bool {
	if menuOpen.Load() {
		return true
	}
	if on, _, x, y, w, h := PreviewState(); on && cx >= x-2 && cx < x+w+2 && cy >= y-1 && cy < y+h+3 {
		return true // Voransicht: Dort liegt der Tonknopf
	}
	x, y := int(stripX.Load()), int(stripY.Load())
	return y > 0 && cy >= y && cx >= x // die Warteschlange liegt dort
}

var stripX, stripY atomic.Int32 // linke obere Ecke der Warteschlangen-Leiste (0 = keine)

func (a *app) next() tcl.Event {
	menuOpen.Store(true)
	a.drawTip()
	a.hidePreview() // sie läge sonst über dem Fenster und seinen Knöpfen
	a.s.Show()
	a.regions, a.keepOut = a.regions[:0], rect{}
	for {
		ev := a.s.PollEvent()
		switch e := ev.(type) {
		case *tcl.EventResize:
			a.resize(e)
		case *tcl.EventMouse:
			x, y := e.Position()
			if x != a.mouseX || y != a.mouseY {
				a.mouseX, a.mouseY, a.mouseAt, a.still = x, y, time.Now(), false
				a.armHover() // sonst zeichnet bei ruhender Maus niemand die Erklärung
			}
		}
		if ev == nil {
			return tcl.NewEventInterrupt(nil)
		}
		return ev
	}
}

func (a *app) resize(*tcl.EventResize) {
	a.w, a.h = a.s.Size()
}

// wordWrap bricht eine zu lange Zeile an Leerzeichen um. Nur was gar keines hat,
// etwa ein langer Pfad, wird mittendrin getrennt.
func wordWrap(l string, most int) (out []string) {
	for runewidth.StringWidth(l) > most {
		head := runewidth.Truncate(l, most+1, "")
		i := strings.LastIndex(head, " ")
		if i <= 0 || strings.TrimSpace(head[:i]) == "" || runewidth.StringWidth(head[:i]) < most/3 {
			return append(out, strings.Split(runewidth.Wrap(l, most), "\n")...)
		}
		out = append(out, strings.TrimRight(l[:i], " "))
		l = strings.TrimLeft(l[i:], " ")
	}
	return append(out, l)
}

// choose: Meldung mit Schaltflächen; -1 bei Esc.
func (a *app) choose(title, text string, danger bool, buttons ...string) int {
	return a.chooseLinks(title, text, danger, nil, buttons...)
}

// choiceCheck: über den Knöpfen eine Auswahl zum Klicken und Scrollen und darunter ein
// Häkchen. a.check gilt nur für das nächste Fenster.
type choiceCheck struct {
	label, help string
	on          bool
	opts        []string // die Auswahl
	optHelps    []string
	sel         int
}

func (c *choiceCheck) turn(d int) { c.sel = (c.sel + d + len(c.opts)) % len(c.opts) }

func (c *choiceCheck) width() int {
	w := runewidth.StringWidth(c.label) + 4
	for _, o := range c.opts {
		w = max(w, runewidth.StringWidth(o)+6)
	}
	return w
}

const chooseLink = 1000 // ab hier meldet chooseLinks die angeklickte Zeile des Textes

// chooseLinks: links nennt die Zeilen von text, die man anklicken kann.
func (a *app) chooseLinks(title, text string, danger bool, links map[int]bool, buttons ...string) int {
	check := a.check
	a.check = nil
	extra := 0
	if check != nil {
		extra = 4
	}
	sel := 0
	prevBtn := tcl.Button1 | tcl.ButtonSecondary // öffnender Klick zählt nicht
	bg := colDlg
	if danger {
		bg = colRed
	}
	var lines []string
	var from []int // Zeile im Fenster → Zeile im Text
	for n, l := range strings.Split(text, "\n") {
		for _, p := range wordWrap(l, max(min(a.w-8, 76), 10)) {
			lines, from = append(lines, p), append(from, n)
		}
	}
	w := 0
	for _, l := range lines {
		w = max(w, runewidth.StringWidth(l))
	}
	all, off, hidden := lines, 0, 0
	if top := max(a.h-7-extra, 2); len(all) > top { // zu lang: blättern
		hidden = len(all) - top + 1
		w = max(w, 40)
	}
	scroll := func(d int) { off = clamp(off+d, 0, hidden) }
	linkAt := func(i int) int { // Zeile im Fenster → anklickbare Zeile im Text oder -1
		if i < 0 || i >= len(all)-hidden || !links[from[i+off]] {
			return -1
		}
		return from[i+off]
	}
	bw := 0
	for _, b := range buttons {
		bw += runewidth.StringWidth(b) + 6
	}
	if check != nil {
		w = max(w, check.width())
	}
	w = max(w, bw, runewidth.StringWidth(title)+4) + 4
	for {
		if hidden > 0 {
			n := len(all) - hidden
			hint := fmt.Sprintf("▲▼ blättern (Pfeile, Mausrad), Zeile %d bis %d von %d", off+1, off+n, len(all))
			lines = append(slices.Clone(all[off:off+n]), hint)
		}
		a.draw()
		x, y, iw := a.box(title, w, len(lines)+5+extra, bg)
		for i, l := range lines {
			fg := colDlgTx
			if n := linkAt(i); n >= 0 {
				fg = colMark
				a.tip(x, y+1+i, iw, "Ein Klick zeigt die Dateien dazu.")
			}
			a.solid(x, y+1+i, fit(l, iw), fg, bg)
		}
		by := y + len(lines) + 2 + extra
		cy := y + len(lines) + 4
		if check != nil {
			ow := check.width()
			a.solid(x, cy-2, "◄ "+fit(check.opts[check.sel], ow-4)+" ►", colBlack, colMark)
			a.tip(x, cy-2, ow, check.optHelps[check.sel]+"\nUmstellen: klicken, Mausrad oder Pfeile auf und ab.")
			a.solid(x, cy, "["+map[bool]string{true: "✔", false: " "}[check.on]+"] "+check.label, colMark, bg)
			a.tip(x, cy, runewidth.StringWidth(check.label)+4, check.help)
		}
		bx := x + (iw-bw)/2
		zones := make([][2]int, len(buttons)) // x-Bereiche der Knöpfe für Klicks
		for i, b := range buttons {
			fg, bb := colDlgTx, bg
			if i == sel {
				fg, bb = colBlack, colTitle
			}
			start := bx
			bx = a.solid(bx, by, "[ "+b+" ]", fg, bb) + 2
			zones[i] = [2]int{start, bx - 2}
			if h := btnHelp(title, b); len(buttons) > 1 { // „OK“ allein erklärt sich selbst
				a.tip(start, by, bx-2-start, h)
			}
		}
		a.keepOut = rect{x - 2, y - 1, iw + 4, len(lines) + 5 + extra}
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			if check != nil && (ev.Key() == tcl.KeyUp || ev.Key() == tcl.KeyDown) {
				check.turn(map[bool]int{true: -1, false: 1}[ev.Key() == tcl.KeyUp])
				continue
			}
			if check != nil && ev.Key() == tcl.KeyRune && (ev.Rune() == ' ' || ev.Rune() == 'i' || ev.Rune() == 'I') {
				check.on = !check.on
				continue
			}
			if hidden > 0 {
				d := map[tcl.Key]int{tcl.KeyUp: -1, tcl.KeyDown: 1, tcl.KeyPgUp: -10, tcl.KeyPgDn: 10}[ev.Key()]
				if d != 0 {
					scroll(d)
					continue
				}
			}
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10:
				return -1
			case tcl.KeyEnter:
				return sel
			case tcl.KeyLeft, tcl.KeyBacktab, tcl.KeyUp:
				sel = (sel + len(buttons) - 1) % len(buttons)
			case tcl.KeyRight, tcl.KeyTab, tcl.KeyDown:
				sel = (sel + 1) % len(buttons)
			}
		case *tcl.EventMouse:
			mx, my := ev.Position()
			btn := ev.Buttons()
			press1 := btn&tcl.Button1 != 0 && prevBtn&tcl.Button1 == 0
			press2 := btn&tcl.ButtonSecondary != 0 && prevBtn&tcl.ButtonSecondary == 0
			prevBtn = btn
			if check != nil && btn&(tcl.WheelUp|tcl.WheelDown) != 0 {
				check.turn(map[bool]int{true: -1, false: 1}[btn&tcl.WheelUp != 0])
				continue
			}
			if check != nil && press1 && my == cy-2 && mx >= x && mx < x+check.width() {
				check.turn(map[bool]int{true: -1, false: 1}[mx < x+2])
				continue
			}
			if check != nil && press1 && my == cy && mx >= x && mx < x+runewidth.StringWidth(check.label)+4 {
				check.on = !check.on
				continue
			}
			if n := linkAt(my - y - 1); press1 && n >= 0 && mx >= x && mx < x+iw {
				return chooseLink + n
			}
			if btn&tcl.WheelUp != 0 {
				scroll(-3)
			}
			if btn&tcl.WheelDown != 0 {
				scroll(3)
			}
			if press2 { // Rechtsklick = abbrechen
				return -1
			}
			for i, z := range zones {
				if my == by && mx >= z[0] && mx < z[1] {
					if btn&tcl.Button1 != 0 {
						return i
					}
					sel = i
				}
			}
		}
	}
}

func (a *app) message(title, text string) { a.choose(title, text, false, "OK") }
func (a *app) fault(err error) {
	if err != nil && err != errCancelled {
		a.choose("Fehler", err.Error(), true, "OK")
	}
}

type lineEdit struct {
	r     []rune
	pos   int
	fresh bool // erste Eingabe ersetzt den Vorschlag, wie im Original
}

func (e *lineEdit) set(s string) { e.r = []rune(s); e.pos = len(e.r); e.fresh = false }
func (e *lineEdit) insert(s string) {
	if e.fresh {
		e.set("")
	}
	ins := []rune(s)
	e.r = append(e.r[:e.pos:e.pos], append(ins, e.r[e.pos:]...)...)
	e.pos += len(ins)
}
func (e *lineEdit) key(k *tcl.EventKey) bool {
	switch k.Key() {
	case tcl.KeyRune:
		if k.Modifiers()&tcl.ModAlt != 0 && k.Modifiers()&tcl.ModCtrl == 0 {
			return false
		}
		e.insert(string(k.Rune()))
	case tcl.KeyBackspace, tcl.KeyBackspace2:
		if e.pos > 0 {
			e.r = append(e.r[:e.pos-1], e.r[e.pos:]...)
			e.pos--
		}
	case tcl.KeyDelete:
		if e.pos < len(e.r) {
			e.r = append(e.r[:e.pos], e.r[e.pos+1:]...)
		}
	case tcl.KeyLeft:
		e.pos = max(e.pos-1, 0)
	case tcl.KeyRight:
		e.pos = min(e.pos+1, len(e.r))
	case tcl.KeyHome:
		e.pos = 0
	case tcl.KeyEnd:
		e.pos = len(e.r)
	default:
		return false
	}
	e.fresh = false
	return true
}

// view liefert den sichtbaren Ausschnitt und die Cursorspalte darin.
func (e *lineEdit) view(w int) (string, int) {
	from := 0
	for from < e.pos && runewidth.StringWidth(string(e.r[from:e.pos])) >= w {
		from++
	}
	return fit(string(e.r[from:]), w), runewidth.StringWidth(string(e.r[from:e.pos]))
}

func (a *app) input(title, label, value string) (string, bool) {
	return a.inputOpt(title, label, value, false)
}

// hintBar zeichnet eine Hinweiszeile mit anklickbarem "Enter" und "Esc".
// Liefert die x-Bereiche (für Mausklicks) auf Zeile y.
// boxTips: wie box, rückt aber etwas nach links, wenn sonst rechts kein Platz für
// die Erklärungen wäre.
func (a *app) boxTips(title string, w, h int, bg tcl.Color) (int, int, int) {
	const room, least = 40, 27
	w, h = min(w, a.w-2), min(h, a.h-1)
	x := (a.w - w) / 2
	if a.w-w >= least {
		x = min(x, max(a.w-w-room, 0))
	}
	return a.boxAt(title, x, max((a.h-h)/2, 0), w, h, bg)
}

func (a *app) hintBar(x, y int, enterLabel string) (ez [2]int, sz [2]int) {
	e0 := x
	x = a.solid(x, y, " Enter ", colBlack, colTitle)
	ez = [2]int{e0, x}
	x = a.solid(x, y, " "+enterLabel+"    ", colDim, colDlg)
	s0 := x
	x = a.solid(x, y, " Esc ", colBlack, colTitle)
	sz = [2]int{s0, x}
	end := a.solid(x, y, " abbrechen", colDim, colDlg)
	a.tip(ez[0], y, s0-ez[0], startHelp(enterLabel))
	a.tip(s0, y, end-s0, helpEsc)
	return
}

func (a *app) inputOpt(title, label, value string, allowEmpty bool) (string, bool) {
	return a.inputLine(title, label, value, allowEmpty, false, nil)
}

// inputNote: wie input, darunter steht laufend, was note zur Eingabe sagt. Mit „!“ am
// Anfang erscheint es als Warnung.
func (a *app) inputNote(title, label, value string, note func(string) string) (string, bool) {
	return a.inputLine(title, label, value, false, false, note)
}

// inputSecret: wie input, zeigt aber nur Punkte (Kennwörter).
func (a *app) inputSecret(title, label string) (string, bool) {
	return a.inputLine(title, label, "", true, true, nil)
}

func (a *app) inputLine(title, label, value string, allowEmpty, secret bool, note func(string) string) (string, bool) {
	warn := ""
	var more []string
	if l := strings.Split(label, "\n"); len(l) > 1 { // erste Zeile: Hinweis, letzte: Beschriftung, dazwischen Text
		warn, more, label = l[0], l[1:len(l)-1], l[len(l)-1]
	}
	e := lineEdit{}
	e.set(value)
	e.fresh = true
	if note != nil { // hier wird gekürzt: gleich vor der Endung löschen
		e.fresh = false
		e.pos = len([]rune(strings.TrimSuffix(value, filepath.Ext(value))))
	}
	defer a.s.HideCursor()
	for {
		a.draw()
		x, y, w := a.box(title, 70, 7+len(more), colDlg)
		top := y
		if warn != "" {
			a.solid(x, y, fit(warn, w), colWarn, colDlg)
		}
		for _, l := range more {
			y++
			a.solid(x, y, fit(l, w), colDlgTx, colDlg)
		}
		a.solid(x, y+1, fit(label, w), colDlgTx, colDlg)
		s, c := e.view(w)
		if secret {
			dots := lineEdit{r: []rune(strings.Repeat("•", len(e.r))), pos: e.pos}
			s, c = dots.view(w)
		}
		a.solid(x, y+2, s, colDir, colField)
		if note != nil {
			t, bad := strings.CutPrefix(note(strings.TrimSpace(string(e.r))), "!")
			fg := colTitle
			if bad {
				fg = colWarn
			}
			a.solid(x, y+3, fit(t, w), fg, colDlg)
		}
		a.s.ShowCursor(x+c, y+2)
		ez, sz := a.hintBar(x, y+4, "weiter")
		a.tip(x, y+1, w, inputHelp(label))
		a.tip(x, y+2, w, inputHelp(label))
		a.keepOut = rect{x - 2, top - 1, w + 4, 7 + len(more)}
		done := func() (string, bool, bool) {
			if secret {
				return string(e.r), true, true
			}
			if v := strings.TrimSpace(string(e.r)); v != "" || allowEmpty {
				return v, true, true
			}
			return "", false, false
		}
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10:
				return "", false
			case tcl.KeyEnter:
				if v, ok, go2 := done(); go2 {
					return v, ok
				}
			default:
				if a.psi && ev.Key() == tcl.KeyCtrlP { // das Zeichen fehlt auf der Tastatur
					ev = tcl.NewEventKey(tcl.KeyRune, 'Ψ', 0)
				}
				e.key(ev)
			}
		case *tcl.EventMouse:
			if ev.Buttons()&tcl.Button1 != 0 {
				mx, my := ev.Position()
				if my == y+4 && mx >= ez[0] && mx < ez[1] {
					if v, ok, go2 := done(); go2 {
						return v, ok
					}
				}
				if my == y+4 && mx >= sz[0] && mx < sz[1] {
					return "", false
				}
			}
		}
	}
}

type field struct {
	label  string
	value  func() string
	change func(delta int)
	help   string
}

// formHit: Klick in „< Wert >“. Links von der Mitte verringert, rechts davon
// erhöht. col zählt ab dem „<“, width ist die Breite bis einschließlich „>“.
// Ein Klick auf den Namen oder weit rechts daneben wählt die Zeile nur aus.
func formHit(col, width int) int {
	switch {
	case col < -1 || col > width+1:
		return 0
	case col*2 < width:
		return -1
	}
	return 1
}

// form: Werte mit den Pfeiltasten einstellen, Enter startet.
func (a *app) form(title string, info []string, fs []field, start string) bool {
	sel, typed, dec := 0, 0, ""
	prevBtn := tcl.Button1 | tcl.ButtonSecondary // öffnender Klick zählt nicht, und je Klick nur ein Schritt
	const col = 30                               // Breite der Namensspalte
	type row struct {
		field int
		label string
		value bool // der Wert steht in der letzten Zeile des Namens
	}
	var rows []row // lange Namen dürfen mit \n über mehrere Zeilen gehen
	for i, f := range fs {
		parts := strings.Split(f.label, "\n")
		for n, s := range parts {
			rows = append(rows, row{i, s, n == len(parts)-1})
		}
	}
	off := 0
	for {
		a.draw()
		// Ist das Fenster zu niedrig, rollen die Zeilen mit der Auswahl.
		vis := clamp(a.h-1-len(info)-6, min(len(rows), 3), len(rows))
		for i, r := range rows {
			if r.field == sel {
				off = clamp(off, i-vis+1, i)
			}
		}
		off = clamp(off, 0, len(rows)-vis)
		x, y, w := a.boxTips(title, 76, len(info)+vis+6, colDlg)
		for i, l := range info {
			c := colDlgTx
			if strings.HasPrefix(l, "!") {
				l, c = l[1:], colMark
			}
			a.solid(x, y+i, fit(l, w), c, colDlg)
		}
		if a.formDraw != nil {
			a.formDraw(x, y+len(info)-2, w)
		}
		y += len(info) + 1
		for i, r := range rows[off : off+vis] {
			f, value := fs[r.field], ""
			if r.value {
				value = "< " + f.value() + " >"
			}
			fg, bg := colDlgTx, colDlg
			if r.field == sel {
				fg, bg = colBlack, colTitle
			}
			a.solid(x, y+i, fit(" "+r.label, col)+fit(value, w-col), fg, bg)
			a.tip(x, y+i, w, f.help)
		}
		if off > 0 {
			a.solid(x+w-1, y, "▲", colMark, colDlg)
		}
		if off+vis < len(rows) {
			a.solid(x+w-1, y+vis-1, "▼", colMark, colDlg)
		}
		a.keepOut = rect{x - 2, y - len(info) - 2, w + 4, len(info) + vis + 6}
		fieldTop := y
		hx := a.solid(x, y+vis+1, "Pfeile/Klick ändern   ", colDim, colDlg)
		ez, sz := a.hintBar(hx, y+vis+1, start)
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			if set := a.formDec[strings.TrimSpace(fs[sel].label)]; set != nil { // Zahl mit Komma
				c, back := ev.Rune(), ev.Key() == tcl.KeyBackspace || ev.Key() == tcl.KeyBackspace2
				if c == '.' {
					c = ','
				}
				digit := c >= '0' && c <= '9'
				if digit || back || c == ',' && !strings.Contains(dec, ",") {
					switch {
					case back:
						dec = dec[:max(len(dec)-1, 0)]
					case len(dec) >= 5:
						dec = string(c)
					default:
						dec += string(c)
					}
					if v, err := strconv.ParseFloat(strings.TrimSuffix(strings.Replace(dec, ",", ".", 1), "."), 64); err == nil && v > 0 {
						set(v)
					}
					continue
				}
			}
			dec = ""
			if set := a.formNum[strings.TrimSpace(fs[sel].label)]; set != nil { // Zahl eintippen
				if c := ev.Rune(); c >= '0' && c <= '9' {
					if typed = typed*10 + int(c-'0'); typed > 9999 {
						typed = int(c - '0')
					}
					set(typed)
					continue
				} else if ev.Key() == tcl.KeyBackspace || ev.Key() == tcl.KeyBackspace2 {
					typed /= 10
					set(typed)
					continue
				}
			}
			typed = 0
			switch {
			case ev.Key() == tcl.KeyEscape || ev.Key() == tcl.KeyF10:
				return false
			case ev.Key() == tcl.KeyEnter:
				return true
			case ev.Key() == tcl.KeyUp || ev.Key() == tcl.KeyBacktab:
				sel = (sel + len(fs) - 1) % len(fs)
			case ev.Key() == tcl.KeyDown || ev.Key() == tcl.KeyTab:
				sel = (sel + 1) % len(fs)
			case ev.Key() == tcl.KeyLeft || ev.Rune() == '-':
				fs[sel].change(-1)
			case ev.Key() == tcl.KeyRight || ev.Rune() == '+' || ev.Rune() == ' ':
				fs[sel].change(1)
			}
		case *tcl.EventMouse:
			click := ev.Buttons()&tcl.Button1 != 0 && prevBtn&tcl.Button1 == 0
			prevBtn = ev.Buttons()
			if b := ev.Buttons(); b&tcl.WheelUp != 0 {
				sel = max(sel-1, 0)
			} else if b&tcl.WheelDown != 0 {
				sel = min(sel+1, len(fs)-1)
			}
			if !click {
				break
			}
			typed, dec = 0, ""
			mx, my := ev.Position()
			hy := y + vis + 1
			switch {
			case my == hy && mx >= ez[0] && mx < ez[1]:
				return true
			case my == hy && mx >= sz[0] && mx < sz[1]:
				return false
			case my >= fieldTop && my < fieldTop+vis && mx >= x && mx < x+w:
				r := rows[off+my-fieldTop]
				sel = r.field
				if !r.value {
					break
				}
				if d := formHit(mx-x-col, min(runewidth.StringWidth("< "+fs[sel].value()+" >"), w-col)); d != 0 {
					fs[sel].change(d)
				}
			}
		}
	}
}

// list: Auswahlfenster. key bekommt nicht behandelte Tasten; true beendet.
func (a *app) list(title, hint string, items []string, sel int, key func(*tcl.EventKey, int) bool) int {
	return a.listLive(title, hint, items, sel, key, nil)
}

// listLive holt die Zeilen vor jedem Zeichnen neu. Liefert fresh false, passt die
// Liste nicht mehr, und es kommt -2 zurück.
func (a *app) listLive(title, hint string, items []string, sel int, key func(*tcl.EventKey, int) bool, fresh func() ([]string, bool)) int {
	top := 0
	prevBtn := tcl.Button1 | tcl.ButtonSecondary // öffnender Klick zählt nicht
	w := runewidth.StringWidth(hint)
	for _, i := range items {
		w = max(w, runewidth.StringWidth(i))
	}
	for {
		if fresh != nil {
			now, ok := fresh()
			if !ok {
				return -2
			}
			items = now
			for _, i := range items {
				w = max(w, runewidth.StringWidth(i))
			}
		}
		a.draw()
		rows := max(min(len(items), a.h-6), 1)
		top = clamp(top, sel-rows+1, max(sel, 0))
		x, y, iw := a.boxTips(title, w+4, rows+3, colDlg)
		for i := range rows {
			if top+i >= len(items) {
				break
			}
			fg, bg := colDlgTx, colDlg
			if top+i == sel {
				fg, bg = colBlack, colTitle
			}
			a.solid(x, y+i, fit(items[top+i], iw), fg, bg)
			a.tip(x, y+i, iw, listHelp(title, items[top+i]))
		}
		a.keepOut = rect{x - 2, y - 1, iw + 4, rows + 3}
		a.solid(x, y+rows, fit(hint, iw), colDim, colDlg)
		n := len(items)
		switch ev := a.next().(type) {
		case *tcl.EventMouse:
			mx, my := ev.Position()
			btn := ev.Buttons()
			press1 := btn&tcl.Button1 != 0 && prevBtn&tcl.Button1 == 0
			press2 := btn&tcl.ButtonSecondary != 0 && prevBtn&tcl.ButtonSecondary == 0
			prevBtn = btn
			inside := mx >= x && mx < x+iw && my >= y && my < y+rows
			switch {
			case press2: // Rechtsklick schließt
				return -1
			case btn&tcl.WheelUp != 0:
				sel = max(sel-1, 0)
			case btn&tcl.WheelDown != 0:
				sel = max(min(sel+1, n-1), 0)
			case inside:
				k := top + (my - y)
				if k < n {
					dbl := a.lastClickK == k && time.Since(a.lastClick) < 800*time.Millisecond
					sel = k
					a.lastClick, a.lastClickK, a.lastClickP = time.Now(), k, -9
					if dbl && btn&tcl.Button1 != 0 {
						return sel // Doppelklick = auswählen
					}
				}
			case press1: // Klick außerhalb der Liste schließt
				return -1
			}
			continue
		case *tcl.EventKey:
			switch ev.Key() {
			case tcl.KeyEscape, tcl.KeyF10:
				return -1
			case tcl.KeyEnter:
				if n > 0 {
					return sel
				}
			case tcl.KeyUp:
				sel = max(sel-1, 0)
			case tcl.KeyDown:
				sel = max(min(sel+1, n-1), 0)
			case tcl.KeyPgUp:
				sel = max(sel-rows, 0)
			case tcl.KeyPgDn:
				sel = max(min(sel+rows, n-1), 0)
			case tcl.KeyHome:
				sel = 0
			case tcl.KeyEnd:
				sel = max(n-1, 0)
			default:
				if key != nil && n > 0 && key(ev, sel) {
					return -1
				}
			}
		default:
			continue
		}
	}
}

// drawTip zeigt nach 1,5 s Verweilen eine Erklärungsblase zum Element unter dem Zeiger.
func (a *app) drawTip() {
	if time.Since(a.mouseAt) < 1500*time.Millisecond {
		return
	}
	for _, r := range a.regions {
		if a.mouseY == r.y && a.mouseX >= r.x && a.mouseX < r.x+r.w {
			if a.keepOut.w > 0 {
				l, b := bubbleBeside(a.w, a.h, a.keepOut, a.mouseY, r.text)
				a.bubble(l, b)
			} else {
				a.drawBubble(a.mouseX, a.mouseY, r.text)
			}
			a.tipShown = true
			return
		}
	}
}

// drawBubble malt eine kleine Sprechblase nahe (mx,my).
func (a *app) drawBubble(mx, my int, text string) {
	wrapW := min(max(a.w/2, 24), 52)
	lines, size := bubbleWrap(text, wrapW+4)
	w, h := size.w, size.h
	x := mx + 2
	if x+w > a.w {
		x = max(a.w-w, 0)
	}
	y := my + 1
	if y+h > a.h-1 {
		y = max(my-h, 0)
	}
	a.bubble(lines, rect{x, y, w, h})
}

func (a *app) bubble(lines []string, b rect) {
	x, y, w, h := b.x, b.y, b.w, b.h
	for r := 0; r < h; r++ {
		l, m, rr := "║", " ", "║"
		if r == 0 {
			l, m, rr = "╭", "─", "╮"
		} else if r == h-1 {
			l, m, rr = "╰", "─", "╯"
		}
		a.solid(x, y+r, l+strings.Repeat(m, w-2)+rr, colMark, colDlg)
	}
	c := colDlgTx
	for i, l := range lines {
		if strings.HasPrefix(l, "⚠") { // die Folgen, bis zum Ende
			c = colMark
		}
		a.solid(x+2, y+1+i, l, c, colDlg)
	}
}

type region struct {
	x, y, w int
	text    string
}

// tip merkt sich für diese Bildschirmausgabe, dass (x..x+w, y) einen Hilfetext hat.
func (a *app) tip(x, y, w int, text string) {
	if text != "" {
		a.regions = append(a.regions, region{x, y, w, text})
	}
}

// splash zeigt SOFORT (vor einer blockierenden Geräte-Abfrage) einen Hinweis,
// damit das Fenster beim ersten Öffnen eines Geräts nicht leer/eingefroren wirkt.
func (a *app) splash(msg string) {
	w := runewidth.StringWidth(msg) + 6
	x, y, iw := a.box("Bitte warten", w, 5, colDlg)
	a.solid(x, y+1, fit(msg, iw), colDlgTx, colDlg)
	a.s.Show()
}
