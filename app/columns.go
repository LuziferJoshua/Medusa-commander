package app

import (
	"slices"
	"strings"
	"time"

	"medusa2/tcl"

	"github.com/mattn/go-runewidth"
)

// Spalten der Dateiliste: Die Trennlinien lassen sich mit der Maus ziehen, zwei
// Spaltenköpfe durch Ziehen tauschen, mit Rechtsklick aus- und einblenden. Auch die Linie zwischen den beiden Fenstern
// ist verschiebbar. Eine Spalte, die schmaler ist als in der Grundstellung, zeigt
// ihren Text gestaucht.

type colDef struct {
	key, title string
	w          int // Vorgabe; „Name“ bekommt immer den Rest
}

var colDefs = [5]colDef{{"name", "Name", 0}, {"ext", "Typ", 4}, {"size", "Größe", 12}, {"time", "Datum", 8}, {"clock", "Zeit", 8}}

const (
	nameMin  = 8
	paneMin  = 30     // so schmal darf ein Fenster werden
	splitAll = 100000 // a.cfg.Split: Anteil des linken Fensters
)

// colPos: Spalte id steht bei x und ist w Zellen breit; v Zeichen passen hinein.
type colPos struct{ id, x, w, v int }

func colLeast(id int) int {
	if id == 0 {
		return nameMin
	}
	return (colDefs[id].w*10 + squeezeMax - 1) / squeezeMax // gestaucht noch ganz zu sehen
}

// colOrder liefert eine gültige Reihenfolge, notfalls die normale.
func colOrder(o [5]int) [5]int {
	var seen [5]bool
	for _, id := range o {
		if id < 0 || id > 4 || seen[id] {
			return [5]int{0, 1, 2, 3, 4}
		}
		seen[id] = true
	}
	return o
}

// colLayout verteilt n Zellen, samt Trennlinien, auf die Spalten ids. Ist zu wenig
// Platz, geben die breitesten zuerst ab.
func colLayout(ids []int, set [5]int, n int) []int {
	w := make([]int, len(ids))
	n -= len(ids) - 1
	name := 0
	for i, id := range ids {
		if id == 0 {
			name = i
			continue
		}
		if w[i] = max(set[id], colLeast(id)); set[id] <= 0 {
			w[i] = colDefs[id].w
		}
		n -= w[i]
	}
	for n < nameMin {
		big := -1
		for i := range w {
			if i != name && w[i] > colLeast(ids[i]) && (big < 0 || w[i] > w[big]) {
				big = i
			}
		}
		if big < 0 {
			break
		}
		w[big]--
		n++
	}
	w[name] = max(n, 1)
	return w
}

// colDrag verschiebt die Linie rechts von Spalte j um d Zellen. Sie schiebt die
// Nachbarn vor sich her, bis alle ihre kleinste Breite haben.
func colDrag(ids, from []int, j, d int) []int {
	w := slices.Clone(from)
	take := func(from, step, to int) {
		d = max(d, -d)
		for k := from; k >= 0 && k < len(w) && d > 0; k += step {
			t := min(d, max(w[k]-colLeast(ids[k]), 0))
			w[k] -= t
			w[to] += t
			d -= t
		}
	}
	if d > 0 {
		take(j+1, 1, j)
	} else if d < 0 {
		take(j, -1, j+1)
	}
	return w
}

// colShown: die eingeblendeten Spalten in ihrer Reihenfolge. Der Name ist immer dabei.
func (c *config) colShown(i int) (ids []int) {
	for _, id := range colOrder(c.ColOrder[i]) {
		if id == 0 || !c.ColHide[i][id] {
			ids = append(ids, id)
		}
	}
	return ids
}

// colMenu: Rechtsklick auf die Spaltenköpfe.
func (a *app) colMenu(i, x, y int) {
	for {
		var items []string
		for id := 1; id < 5; id++ {
			items = append(items, map[bool]string{false: "✓ ", true: "  "}[a.cfg.ColHide[i][id]]+colDefs[id].title)
		}
		k := a.popup(x, y, append(items, "", "Alles wieder normal"))
		switch {
		case k >= 0 && k < 4:
			a.cfg.ColHide[i][k+1] = !a.cfg.ColHide[i][k+1]
		case k == 5:
			a.cfg.ColHide[i], a.cfg.ColW[i], a.cfg.ColOrder[i] = [5]bool{}, [5]int{}, [5]int{}
			a.p[i].extHand = ""
		}
		a.cfg.save()
		if k < 0 || k == 5 { // sonst offen lassen, falls noch mehr umgeschaltet wird
			return
		}
	}
}

// columns: wo die Spalten im Fenster i gerade stehen. nil = Ansicht ohne Spalten.
func (a *app) columns(i int) (c []colPos) {
	p := a.p[i]
	if p.brief || p.tree || p.info || p.thumbs || p.path == computerPath { // Laufwerksliste: ganze Breite
		return nil
	}
	x, w := a.panelX(i)
	ids := a.cfg.colShown(i)
	x++
	set := a.cfg.ColW[i]
	if n := p.extWidth(); n > colDefs[1].w && p.extHand != p.path { // nur in diesem Ordner breiter
		set[1] = max(set[1], n)
	}
	for k, cw := range colLayout(ids, set, w-2) {
		base := colDefs[ids[k]].w
		if ids[k] == 0 {
			base = a.nameBase(i, ids)
		}
		c = append(c, colPos{ids[k], x, cw, squeeze(cw, base)})
		x += cw + 1
	}
	return c
}

// fitCols: Wird eine Spalte schmaler, geht zuerst der leere Platz neben dem Text weg. Gestaucht
// wird erst, wenn der breiteste Eintrag nicht mehr hineinpasst.
func (p *panel) fitCols(cols []colPos) {
	if !slices.ContainsFunc(cols, func(c colPos) bool { return c.id != 0 && c.v > c.w }) {
		return
	}
	size, big := 0, int64(0)
	for i := range p.entries {
		e := &p.entries[i]
		if e.up || e.quick || e.dir && e.size < 0 {
			size = max(size, runewidth.StringWidth(e.sizeText()))
			continue
		}
		big = max(big, e.size)
	}
	size = max(size, len(thousands(big)))
	if big >= 1e9 { // ab da wechselt die Schreibweise, davor ist sie am längsten
		size = max(size, len("999.999.999"))
	}
	for i := range cols {
		c := &cols[i]
		need := map[string]int{"ext": colDefs[1].w, "size": size, "time": len("02.01.06"), "clock": len("15:04:05")}[colDefs[c.id].key]
		if c.id != 0 {
			c.v = max(c.w, min(c.v, need))
		}
	}
}

const extMax = 8 // breiter wird die Spalte „Typ“ nicht von selbst, längere Endungen werden gestaucht

// extWidth: Platz für die Endungen in diesem Ordner, meist reichen vier Zeichen.
func (p *panel) extWidth() int {
	if len(p.entries) == 0 {
		return colDefs[1].w
	}
	if p.extOf == &p.entries[0] && p.extN == len(p.entries) {
		return p.extW
	}
	p.extW, p.extOf, p.extN = colDefs[1].w, &p.entries[0], len(p.entries)
	for i := range p.entries {
		e := &p.entries[i]
		k := strings.LastIndexByte(e.name, '.')
		if n := len(e.name) - k - 1; k < 0 || e.dir || n <= p.extW || n > extMax*squeezeMax/10 {
			continue // ganz lange sind keine Endungen, eher ein Punkt mitten im Namen
		}
		if x := e.name[k+1:]; !strings.Contains(x, " ") {
			p.extW = min(max(p.extW, runewidth.StringWidth(x)), extMax)
		}
	}
	return p.extW
}

// nameBase: Breite der Namensspalte in der Grundstellung (Fenster gleich breit,
// die anderen Spalten wie vorgegeben).
func (a *app) nameBase(i int, ids []int) int {
	n := a.w / 2
	if i == 1 {
		n = a.w - n
	}
	n -= 2 + len(ids) - 1
	for _, id := range ids {
		n -= colDefs[id].w
	}
	return max(n, nameMin)
}

// panelX: linke Kante und Breite eines Fensters.
func (a *app) panelX(i int) (int, int) {
	l := a.w / 2
	if s := a.cfg.Split; s > 0 && a.w >= 2*paneMin {
		l = clamp((a.w*s+splitAll/2)/splitAll, paneMin, a.w-paneMin)
	}
	if i == 0 {
		return 0, l
	}
	return l, a.w - l
}

func (a *app) paneAt(x int) int {
	if l, _ := a.panelX(1); x >= l {
		return 1
	}
	return 0
}

// ---- Text, der nicht hineinpasst ----

// cell schreibt s in w Zellen. Alle Zeilen einer Spalte sind gleich groß: normal,
// solange die Spalte ihre Grundbreite hat, sonst im selben Maß gestaucht. v sagt,
// wie viele Zeichen dabei hineinpassen (v <= w: normal). Zu langer Text endet mit
// einer Tilde. align: -1 links, 0 Mitte, 1 rechts.
func (a *app) cell(x, y, w, v int, s string, align int, fg, bg tcl.Color) {
	if w <= 0 {
		return
	}
	v = max(v, w)
	s = strings.Map(printable, s)
	if runewidth.StringWidth(s) > v {
		s = runewidth.Truncate(s, v, "~")
	}
	n := runewidth.StringWidth(s)
	left := 0
	if align == 0 {
		left = (v - n) / 2
	} else if align > 0 {
		left = v - n
	}
	if v > w && n > 0 {
		a.s.SetSpan(x, y, w, v, strings.Repeat(" ", left)+s, tcl.StyleDefault.Foreground(fg).Background(bg), false)
		return
	}
	a.solid(x, y, fit(strings.Repeat(" ", left)+s, w), fg, bg)
}

// squeeze: so viele Zeichen stehen in w Zellen, wenn die Grundbreite base ist. Enger
// als auf squeezeMax wird nicht gestaucht, das könnte niemand mehr lesen.
func squeeze(w, base int) int { return max(w, min(base, w*squeezeMax/10)) }

const squeezeMax = 25 // Zehntel: höchstens 2,5 Zeichen je Zelle

// ---- Ziehen mit der Maus ----

const (
	dragSplit = iota + 1 // Linie zwischen den Fenstern
	dragLine             // Trennlinie rechts von Spalte j
	dragHead             // Spaltenkopf j
	dragZoom             // Größenregler unter den Symbolen
)

type dragState struct {
	kind, i, j int
	x, at      int   // wo angefasst, und wo dabei die Linie stand
	w          []int // Breiten beim Anfassen
	to         int   // dragHead: Spalte unter dem Zeiger
	moved      bool
}

// gripAt: Was lässt sich an dieser Stelle verschieben?
func (a *app) gripAt(x, y int) (kind, i, j int) {
	h := a.h - 2
	if a.hidden || a.w < 2*paneMin || a.h < 16 || y < 1 || y >= h || a.p[0] == nil || a.p[1] == nil {
		return
	}
	if a.queueRow >= 0 && y >= a.queueRow && x >= a.queueX {
		return
	}
	if l, _ := a.panelX(1); x == l || x == l-1 {
		return dragSplit, 0, 0
	}
	if y < bodyY-1 || y >= h-3 {
		return
	}
	i = a.paneAt(x)
	cols := a.columns(i)
	for j, c := range cols {
		if j < len(cols)-1 && x == c.x+c.w {
			return dragLine, i, j
		}
	}
	return 0, 0, 0
}

// dragStart: linke Taste gedrückt. done = Der Klick bedeutet sonst nichts mehr.
func (a *app) dragStart(x, y int) (done bool) {
	if p, z := a.p[a.paneAt(x)], a.zoomX[a.paneAt(x)]; !a.hidden && p.brief && !p.thumbs && z > 0 && y == a.h-5 && x >= z && x < z+runewidth.StringWidth(fullText) {
		p.brief = false
		return true
	}
	if i := a.paneAt(x); !a.hidden && a.p[i].thumbs && a.onZoomBar(i, x, y) {
		switch at := x - a.zoomX[i]; {
		case at < 3:
			a.setTileStep(a.tileStep() - 1)
		case at >= zoomBarW-3:
			a.setTileStep(a.tileStep() + 1)
		default:
			a.zoomTo(i, x)
			a.drag = dragState{kind: dragZoom, i: i, x: x, moved: true}
			return true
		}
		a.cfg.save()
		return true
	}
	kind, i, j := a.gripAt(x, y)
	if kind != 0 {
		twice := a.gripKind == kind && a.gripI == i && a.gripJ == j && time.Since(a.gripTime) < 800*time.Millisecond
		a.gripKind, a.gripI, a.gripJ, a.gripTime = kind, i, j, time.Now()
		if twice && (kind == dragSplit || y == bodyY-1) { // Doppelklick: wieder normal
			if kind == dragSplit {
				a.cfg.Split = 0
			} else {
				a.cfg.ColW[i], a.p[i].extHand = [5]int{}, ""
			}
			a.gripTime = time.Time{}
			a.cfg.save()
			return true
		}
	}
	switch kind {
	case dragSplit:
		l, _ := a.panelX(1)
		a.drag = dragState{kind: kind, x: x, at: l}
		return true
	case dragLine:
		a.drag = dragState{kind: kind, i: i, j: j, x: x}
		for _, c := range a.columns(i) {
			a.drag.w = append(a.drag.w, c.w)
		}
		return y == bodyY-1 // in der Liste wählt der Klick trotzdem die Datei aus
	}
	if y != bodyY-1 || a.hidden {
		return false
	}
	i = a.paneAt(x)
	for j, h := range a.p[i].heads {
		if !a.p[i].info && x >= h.x1 && x < h.x2 {
			a.drag = dragState{kind: dragHead, i: i, j: j, to: j, x: x}
			return true
		}
	}
	return false
}

func (a *app) dragMove(x int) {
	d := &a.drag
	if x == d.x && !d.moved {
		return
	}
	d.moved = true
	switch d.kind {
	case dragZoom:
		a.zoomTo(d.i, x)
	case dragSplit:
		l := clamp(d.at+x-d.x, paneMin, a.w-paneMin)
		a.cfg.Split = max((l*splitAll+a.w/2)/a.w, 1)
	case dragLine:
		ids := a.cfg.colShown(d.i)
		for k, w := range colDrag(ids, d.w, d.j, x-d.x) {
			if ids[k] == 1 {
				if w == d.w[k] { // nur für diesen Ordner breiter: nicht als Einstellung merken
					continue
				}
				a.p[d.i].extHand = a.p[d.i].path
			}
			if ids[k] != 0 {
				a.cfg.ColW[d.i][ids[k]] = w
			}
		}
	case dragHead:
		d.to = d.j
		for k, c := range a.columns(d.i) {
			if x >= c.x && x < c.x+c.w {
				d.to = k
			}
		}
	}
}

// dragEnd: losgelassen. Ein Spaltenkopf ohne Bewegung ist ein Klick: sortieren.
func (a *app) dragEnd() {
	d := a.drag
	a.drag = dragState{}
	p := a.p[d.i]
	switch {
	case d.kind != dragHead:
		if d.moved {
			a.cfg.save()
		}
	case d.to != d.j:
		o, ids := colOrder(a.cfg.ColOrder[d.i]), a.cfg.colShown(d.i)
		from, to := slices.Index(o[:], ids[d.j]), slices.Index(o[:], ids[d.to])
		o[from], o[to] = o[to], o[from]
		a.cfg.ColOrder[d.i] = o
		a.cfg.save()
	case d.j < len(p.heads):
		a.act = d.i
		p.clickSort(p.heads[d.j].key)
		a.reload()
	}
}

// ---- Zeichnen ----

// drawColumns zeichnet Köpfe und Trennlinien. h = Höhe des Fensters.
func (a *app) drawColumns(i int, cols []colPos, h int) {
	p := a.p[i]
	p.heads = p.heads[:0]
	for j, c := range cols {
		d := colDefs[c.id]
		if j < len(cols)-1 {
			fg := colFrame
			if a.drag.kind == dragLine && a.drag.i == i && a.drag.j == j {
				fg = colMark
			}
			for y := 2; y < h-3; y++ {
				a.ghost(c.x+c.w, y, "│", fg)
			}
			a.ghost(c.x+c.w, h-3, "┴", fg)
		}
		t := d.title
		if p.sort == d.key { // Pfeil: ▲ aufsteigend, ▼ absteigend
			t += map[bool]string{false: "▲", true: "▼"}[p.desc]
		}
		fg, bg := colMark, colBlack
		if a.drag.kind == dragHead && a.drag.i == i && a.drag.moved {
			if j == a.drag.j {
				fg, bg = colBlack, colMark
			} else if j == a.drag.to {
				fg, bg = colBlack, colTitle
			}
		}
		a.cell(c.x, 2, c.w, squeeze(c.w, runewidth.StringWidth(t)), t, 0, fg, bg)
		p.heads = append(p.heads, headRegion{c.x, c.x + c.w, d.key})
	}
}

// drawEntry zeichnet eine Zeile der Liste mit allen Spalten.
func (a *app) drawEntry(p *panel, k int, cols []colPos, y int, fg, bg, line tcl.Color) {
	e := p.entries[k]
	for j, c := range cols {
		switch colDefs[c.id].key {
		case "name":
			a.nameCell(p, k, c.x, y, c.w, c.v, fg, bg)
		case "ext":
			t, v := extText(e), c.v
			if n := runewidth.StringWidth(t); n > v { // selten (torrent, blend): nur diese Zeile kleiner
				v = max(v, squeeze(c.w, n))
			}
			a.cell(c.x, y, c.w, v, t, -1, fg, bg)
		case "size":
			a.cell(c.x, y, c.w, c.v, e.sizeText(), 1, fg, bg)
		case "time", "clock":
			t := ""
			if !e.mtime.IsZero() {
				t = e.mtime.Format(map[int]string{3: "02.01.06", 4: "15:04:05"}[c.id])
			}
			a.cell(c.x, y, c.w, c.v, t, -1, fg, bg)
		}
		if j < len(cols)-1 {
			a.solid(c.x+c.w, y, "│", line, bg)
		}
	}
}

// extText: die Dateiendung ohne Punkt (exe, py, jpeg).
func extText(e entry) string {
	if e.dir || e.up || e.quick {
		return ""
	}
	i := strings.LastIndexByte(e.name, '.')
	if i < 0 {
		return ""
	}
	return strings.ToLower(e.name[i+1:])
}

func shownName(p *panel, e entry) string {
	if p.tree {
		return treeName(e)
	}
	if e.link {
		return "@" + e.name
	}
	return e.name
}

func (a *app) nameCell(p *panel, k, x, y, w, v int, fg, bg tcl.Color) {
	name := shownName(p, p.entries[k])
	if a.run.p == p && a.run.k == k && a.run.name == name && runewidth.StringWidth(name) > v {
		a.s.SetSpan(x, y, w, v, strings.Map(printable, name), tcl.StyleDefault.Foreground(fg).Background(bg), true)
		return
	}
	if n := runewidth.StringWidth(name); a.cfg.SquashNames && n > v {
		v = max(v, squeeze(w, n))
	}
	a.cell(x, y, w, v, name, -1, fg, bg)
}
