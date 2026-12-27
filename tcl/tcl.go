// Package tcl ist eine schlanke tcell-Ersatzschicht: ein Zeichenraster im
// Speicher + Ereigniswarteschlange. Gerendert und gefüttert wird es von der
// Ebiten-GUI (GPU), damit der komplette Medusa-1.0-Code unverändert läuft.
package tcl

import "sync"

// ---- Farben ----

type Color int32

const colValid = 1 << 24

func NewRGBColor(r, g, b int32) Color {
	return Color(colValid | (r&255)<<16 | (g&255)<<8 | (b & 255))
}
func NewHexColor(v int32) Color { return NewRGBColor(v>>16, v>>8, v) }
func (c Color) RGB() (int32, int32, int32) {
	return int32(c>>16) & 255, int32(c>>8) & 255, int32(c) & 255
}
func (c Color) Valid() bool { return c&colValid != 0 }

type Style struct {
	Fg, Bg Color
}

var StyleDefault = Style{}

func (s Style) Foreground(c Color) Style { s.Fg = c; return s }
func (s Style) Background(c Color) Style { s.Bg = c; return s }

// ---- Tasten / Modifier / Maus ----

type Key int16
type ModMask int16
type ButtonMask int16

const (
	KeyRune Key = 2000 + iota
	KeyBacktab
	KeyDelete
	KeyInsert
	KeyHome
	KeyEnd
	KeyPgUp
	KeyPgDn
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
)

const (
	KeyEnter      Key = 13
	KeyTab        Key = 9
	KeyEscape     Key = 27
	KeyBackspace  Key = 8
	KeyBackspace2 Key = 127
	KeyCtrlE      Key = 5
	KeyCtrlG      Key = 7
	KeyCtrlJ      Key = 10
	KeyCtrlL      Key = 12
	KeyCtrlO      Key = 15
	KeyCtrlP      Key = 16
	KeyCtrlR      Key = 18
	KeyCtrlT      Key = 20
	KeyCtrlA      Key = 1
	KeyCtrlU      Key = 21
	KeyCtrlW      Key = 23
	KeyCtrlX      Key = 24
)

const (
	KeyF1 Key = 2100 + iota
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
)

const (
	ModShift ModMask = 1 << iota
	ModCtrl
	ModAlt
	ModMeta
)

const (
	Button1 ButtonMask = 1 << iota
	Button2
	Button3
	WheelUp
	WheelDown
	WheelLeft
	WheelRight
)

const (
	ButtonPrimary   = Button1
	ButtonSecondary = Button2
	ButtonMiddle    = Button3
)

// EnableMouse-Flags (werden ignoriert, Maus ist immer an)
type MouseFlags int

const (
	MouseButtonEvents MouseFlags = 1 << iota
	MouseMotionEvents
)

// ---- Ereignisse ----

type Event interface{}

type EventKey struct {
	key Key
	ru  rune
	mod ModMask
}

func NewEventKey(k Key, ru rune, m ModMask) *EventKey { return &EventKey{k, ru, m} }
func (e *EventKey) Key() Key                          { return e.key }
func (e *EventKey) Rune() rune                        { return e.ru }
func (e *EventKey) Modifiers() ModMask                { return e.mod }

type EventMouse struct {
	x, y int
	btn  ButtonMask
	mod  ModMask
}

func NewEventMouse(x, y int, b ButtonMask, m ModMask) *EventMouse { return &EventMouse{x, y, b, m} }
func (e *EventMouse) Position() (int, int)                        { return e.x, e.y }
func (e *EventMouse) Buttons() ButtonMask                         { return e.btn }
func (e *EventMouse) Modifiers() ModMask                          { return e.mod }

type EventResize struct{ w, h int }

func (e *EventResize) Size() (int, int) { return e.w, e.h }

type EventInterrupt struct{ v any }

func NewEventInterrupt(v any) *EventInterrupt { return &EventInterrupt{v} }
func (e *EventInterrupt) Data() any           { return e.v }

// ---- Zelle & Bildschirm ----

type Cell struct {
	Ru rune
	St Style
	// Text über mehrere Zellen, der nicht ins Raster passt: Jede seiner N Zellen
	// trägt ihn ganz und ihre Nummer. Wird eine überschrieben, bleibt der Rest richtig.
	Span     string
	At, N, V int16 // Nummer, Anzahl der Zellen, und so viele Zeichen fassen sie
	Run      bool  // Lauftext
}

type Screen interface {
	Init() error
	Fini()
	SetStyle(Style)
	EnableMouse(...MouseFlags)
	DisableMouse()
	Size() (int, int)
	SetContent(x, y int, r rune, combo []rune, st Style)
	SetSpan(x, y, n, v int, s string, st Style, run bool)
	Show()
	Sync()
	Clear()
	ShowCursor(x, y int)
	HideCursor()
	PollEvent() Event
	PostEvent(Event) error
	HasPendingEvent() bool
	Suspend() error
	Resume() error
}

// grid ist die konkrete, von Ebiten gelesene Umsetzung.
type Grid struct {
	mu         sync.Mutex
	w, h       int
	cells      []Cell // hier zeichnet das Programm (verdeckt)
	curX, curY int
	// Das zuletzt mit Show() fertig gemeldete Bild. Nur das liest die Grafik –
	// so sieht sie nie ein halb gezeichnetes Bild (kein Flackern).
	fw, fh   int
	front    []Cell
	fcx, fcy int
	events   chan Event
	quit     chan struct{}
	def      Style
}

func New(w, h int) *Grid {
	g := &Grid{w: w, h: h, events: make(chan Event, 256), quit: make(chan struct{}), curX: -1, curY: -1, fcx: -1, fcy: -1}
	g.cells = make([]Cell, w*h)
	return g
}

func (g *Grid) Init() error               { return nil }
func (g *Grid) Fini()                     { close(g.quit) }
func (g *Grid) SetStyle(s Style)          { g.def = s }
func (g *Grid) EnableMouse(...MouseFlags) {}
func (g *Grid) DisableMouse()             {}
func (g *Grid) Clear() {
	g.mu.Lock()
	for i := range g.cells {
		g.cells[i] = Cell{Ru: ' ', St: g.def}
	}
	g.mu.Unlock()
}

func (g *Grid) Size() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.w, g.h
}

func (g *Grid) SetContent(x, y int, r rune, combo []rune, st Style) {
	g.mu.Lock()
	if x >= 0 && y >= 0 && x < g.w && y < g.h {
		g.cells[y*g.w+x] = Cell{Ru: r, St: st}
	}
	g.mu.Unlock()
}

// SetSpan legt einen Text auf n Zellen, so gestaucht, dass v Zeichen hineinpassen.
func (g *Grid) SetSpan(x, y, n, v int, s string, st Style, run bool) {
	g.mu.Lock()
	for i := range n {
		if x+i >= 0 && y >= 0 && x+i < g.w && y < g.h {
			g.cells[y*g.w+x+i] = Cell{Ru: ' ', St: st, Span: s, At: int16(i), N: int16(n), V: int16(v), Run: run}
		}
	}
	g.mu.Unlock()
}

// Show meldet das Bild als fertig: erst jetzt wird es angezeigt.
func (g *Grid) Show() {
	g.mu.Lock()
	g.fw, g.fh = g.w, g.h
	g.front = append(g.front[:0], g.cells...)
	g.fcx, g.fcy = g.curX, g.curY
	g.mu.Unlock()
}
func (g *Grid) Sync()               { g.Show() }
func (g *Grid) ShowCursor(x, y int) { g.mu.Lock(); g.curX, g.curY = x, y; g.mu.Unlock() }
func (g *Grid) HideCursor()         { g.mu.Lock(); g.curX, g.curY = -1, -1; g.mu.Unlock() }
func (g *Grid) Suspend() error      { return nil }
func (g *Grid) Resume() error       { return nil }

func (g *Grid) PollEvent() Event {
	select {
	case e := <-g.events:
		return e
	case <-g.quit:
		return nil
	}
}
func (g *Grid) PostEvent(e Event) error {
	select {
	case g.events <- e:
	default:
	}
	return nil
}
func (g *Grid) HasPendingEvent() bool { return len(g.events) > 0 }

// Snapshot liefert der GUI das aktuelle Raster zum Zeichnen.
func (g *Grid) Snapshot(dst []Cell) (w, h, cx, cy int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	copy(dst, g.front)
	return g.fw, g.fh, g.fcx, g.fcy
}
func (g *Grid) CellCount() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.cells) }

// Resize ändert die Rastergröße (von der GUI bei Fenstergröße aufgerufen).
func (g *Grid) Resize(w, h int) {
	g.mu.Lock()
	if w == g.w && h == g.h {
		g.mu.Unlock()
		return
	}
	g.w, g.h = w, h
	g.cells = make([]Cell, w*h)
	for i := range g.cells {
		g.cells[i] = Cell{Ru: ' ', St: g.def}
	}
	g.mu.Unlock()
	g.PostEvent(&EventResize{w, h})
}

func (g *Grid) Push(e Event) { g.PostEvent(e) }

// Snapshot2 kopiert das Raster in dst (passt die Größe an) und liefert w,h,Cursor.
func (g *Grid) Snapshot2(dst *[]Cell) (w, h, cx, cy int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(*dst) != len(g.front) {
		*dst = make([]Cell, len(g.front))
	}
	copy(*dst, g.front)
	return g.fw, g.fh, g.fcx, g.fcy
}
