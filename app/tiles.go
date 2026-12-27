package app

import (
	"cmp"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/image/draw"

	"medusa2/tcl"
)

// Ansicht „Große Symbole“: Jede Datei bekommt eine gleich große Kachel. Die App legt
// nur fest, wo welche Kachel liegt, die GPU-Ebene (tilesgpu.go) malt Bild oder Symbol.

const (
	// TileRune steht in jeder Zelle einer Kachel. Liegt ein Fenster davor, ist das Zeichen
	// dort weg, und die Kachel wird an der Stelle nicht gemalt.
	TileRune = '\uE0F0'
)

// Arten von Platzhaltern
const (
	TileFile = iota
	TileDir
	TileUp
	TileStar
	TileDrive
	TileImage
	TileVideo
	TileAudio
	TileText
	TilePDF
	TileArchive
	TileProgram
	TileCode
	TileDisc
)

// tileSizes: die Stufen fürs Scrollrad. w und h: kleinste Kachel samt Abstand und Name,
// name: Zeilen für den Namen, font: Schriftgröße im Vergleich zu den Listen.
var tileSizes = []struct {
	w, h, name int
	font       float64
}{
	{11, 4, 1, 0.62}, {13, 5, 1, 0.68}, {16, 6, 1, 0.76}, {19, 7, 1, 0.88}, {22, 9, 1, 1},
	{29, 12, 2, 1.1}, {38, 16, 2, 1.2}, {52, 22, 2, 1.35}, {74, 32, 2, 1.5},
}

const tileNormal = 4

func (a *app) tileStep() int { return clamp(tileNormal+a.cfg.TileZoom, 0, len(tileSizes)-1) }

// wheelIdle: Mausrad, während keine Voransicht offen ist.
func (a *app) wheelIdle(i, x, y, dir int, scroll bool) {
	p := a.p[i]
	a.still = true
	if !p.thumbs || scroll {
		p.cur = clamp(p.cur+dir*p.wheel(), 0, max(len(p.entries)-1, 0))
		return
	}
	k := a.indexAt(i, x, y)
	old := a.tileStep()
	a.cfg.TileZoom = clamp(old-dir, 0, len(tileSizes)-1) - tileNormal
	if a.tileStep() == old || k < 0 {
		return
	}
	p.cur = k // was unter der Maus lag, bleibt in dieser Zeile
	_, w := a.panelX(i)
	cols, _, _, th := a.tileGrid(w)
	p.top = max(k/cols-(y-bodyY)/th, 0) * cols
}

type Tile struct {
	Path       string // Bild, das hineingehört, "" = nur das Symbol
	Kind       int
	Ext        string
	X, Y, W, H int // in Zellen, mit Namen
	Pic        int // so viele Zeilen davon für das Bild
	Name       string
	NameH      int     // Zeilen für den Namen, ganz unten
	Font       float64 // Schriftgröße im Vergleich zu den Listen
	Fg, Bg     tcl.Color
	Solid      bool  // Name auf farbigem Grund (Cursor)
	Stamp      int64 // Zeit und Größe der Datei: anders = überschrieben
}

var (
	tileMu   sync.Mutex
	tileList []Tile
	tileVer  atomic.Int64 // steigt, wenn sich etwas an den Bildern ändert
)

// Tiles: die Kacheln, die gerade zu sehen sind.
func Tiles() ([]Tile, int64) {
	tileMu.Lock()
	defer tileMu.Unlock()
	return tileList, tileVer.Load()
}

func setTiles(l []Tile) {
	tileMu.Lock()
	tileList = l
	tileMu.Unlock()
}

var tileKinds = func() map[string]int {
	m := map[string]int{}
	for k, s := range map[int]string{
		TileText:    ".txt .rtf .doc .docx .odt .md .log .nfo .csv .xls .xlsx .ods .ppt .pptx .odp .epub .mobi .azw .azw3 .eml .msg .ini .cfg .conf .srt .sub .vcf",
		TileProgram: ".exe .msi .com .scr .appimage .deb .rpm .dll .sys .lnk",
		TileCode:    ".html .htm .mht .xml .json .js .ts .css .php .py .go .c .cpp .h .cs .java .rs .sh .bat .cmd .ps1 .vbs .lua .sql .yml .yaml",
		TileDisc:    ".bin .cue",
		TilePDF:     ".pdf",
	} {
		for _, x := range strings.Fields(s) {
			m[x] = k
		}
	}
	return m
}()

// tileKind: welches Symbol zu einem Eintrag passt.
func tileKind(e *entry) int {
	x := strings.ToLower(filepath.Ext(e.name))
	switch {
	case e.up:
		return TileUp
	case e.drive:
		return TileDrive
	case e.quick && strings.HasPrefix(e.name, "★"):
		return TileStar
	case e.dir:
		return TileDir
	case discExts[x] || vmExts[x]:
		return TileDisc
	case tileKinds[x] != 0:
		return tileKinds[x]
	case aggExt["img"][x]:
		return TileImage
	case isVideoPath(e.name):
		return TileVideo
	case isAudio(e.name) || aggExt["aud"][x]:
		return TileAudio
	case aggExt["arc"][x]:
		return TileArchive
	case aggExt["doc"][x]:
		return TileText
	}
	return TileFile
}

func tileExt(e *entry) string {
	x := strings.ToUpper(strings.TrimPrefix(filepath.Ext(e.name), "."))
	if e.dir || e.up || len(x) > 5 || strings.ContainsAny(x, " ") {
		return ""
	}
	return x
}

// tileGrid: Spalten, Zeilen und Maße der Kacheln in einem Fenster der Breite w.
func (a *app) tileGrid(w int) (cols, rows, tw, th int) {
	s := tileSizes[a.tileStep()]
	cols, rows = max((w-2)/s.w, 1), max(a.rows()/s.h, 1)
	return cols, rows, (w - 2) / cols, a.rows() / rows
}

// indexAt: der Eintrag unter der Maus, -1 = keiner.
func (a *app) indexAt(i, mx, my int) int {
	p := a.p[i]
	if p.info || my < bodyY || my >= bodyY+a.rows() {
		return -1
	}
	x0, w := a.panelX(i)
	k := 0
	if p.thumbs {
		cols, rows, tw, th := a.tileGrid(w)
		c, r := (mx-x0-1)/tw, (my-bodyY)/th
		if mx <= x0 || c >= cols || r >= rows {
			return -1
		}
		k = p.top + r*cols + c
	} else {
		cw := (w - 1) / p.cols(w)
		k = p.top + min((mx-x0)/cw, p.cols(w)-1)*a.rows() + my - bodyY
	}
	if k < 0 || k >= len(p.entries) {
		return -1
	}
	return k
}

// drawThumbs zeichnet das Fenster als Raster großer Symbole mit Bildvorschau.
func (a *app) drawThumbs(i int) {
	p := a.p[i]
	x0, w := a.panelX(i)
	cols, rows, tw, th := a.tileGrid(w)
	size := tileSizes[a.tileStep()]
	p.gcols, p.grows = cols, rows
	p.top = clamp(p.top/cols, p.cur/cols-rows+1, p.cur/cols) * cols
	for idx := range cols * rows {
		k := p.top + idx
		if k >= len(p.entries) {
			break
		}
		e := &p.entries[k]
		x, y := x0+1+(idx%cols)*tw, bodyY+(idx/cols)*th
		t := Tile{Kind: tileKind(e), Ext: tileExt(e), X: x, Y: y, W: tw - 1, H: th, NameH: size.name, Font: size.font, Name: e.name}
		if th > 6 { // eine Zeile Abstand zur nächsten Reihe
			t.H--
		}
		t.Pic = t.H - t.NameH
		if full := p.full(*e); !e.dir && !e.up && (isImage(e.name) || isDoc(e.name)) && !isDevicePath(p.path) && a.previewOK(full) {
			t.Path, t.Stamp = full, tileStamp(e)
		}
		for cy := t.Y; cy < t.Y+t.H; cy++ {
			for cx := t.X; cx < t.X+t.W; cx++ {
				a.s.SetContent(cx, cy, TileRune, nil, tcl.StyleDefault)
			}
		}
		t.Fg, t.Bg = colText, colBlack
		switch {
		case k == p.cur && i == a.act:
			t.Fg, t.Bg, t.Solid = colBlack, colCursor, true
		case e.mark:
			t.Fg = colMark
		case e.system:
			t.Fg = colSystem
		case e.hidden:
			t.Fg = colHidden
		case e.dir:
			t.Fg = colDir
		}
		a.tiles = append(a.tiles, t)
	}
	if i == a.act || !a.p[a.act].thumbs {
		a.tileStock(p)
	}
	if p.top > 0 {
		a.ghost(x0+w-1, bodyY, "▲", colMark)
	}
	if p.top+cols*rows < len(p.entries) {
		a.ghost(x0+w-1, bodyY+a.rows()-1, "▼", colMark)
	}
}

// TileLabel kürzt einen Namen auf n Zeichen je Zeile. Die Endung bleibt stehen: Eine
// Dokumentseite verrät nicht, ob sie aus Word oder einem PDF kommt.
func TileLabel(name string, n, lines int) (out []string) {
	r := []rune(name)
	for i, c := range r {
		r[i] = printable(c)
	}
	n = max(n, 3)
	if most := n * lines; len(r) > most {
		x := []rune(filepath.Ext(string(r)))
		if len(x) > 6 || len(x)+3 > most {
			x = nil
		}
		r = append(append(r[:most-len(x)-1:most-len(x)-1], '~'), x...)
	}
	for ; len(r) > n; r = r[n:] {
		out = append(out, string(r[:n]))
	}
	return append(out, string(r))
}

// ---- Verkleinerte Bilder, im Hintergrund geladen ----

const (
	tileKeep  = 160 << 20 // Speicher für fertige Bilder
	tileLoads = 2
)

// tileEdge: Bilder gibt es in drei Größen, sonst bräuchten Hunderte kleine Kacheln zu
// viel Speicher.
func tileEdge(px int) int {
	switch {
	case px <= 160:
		return 160
	case px <= 480:
		return 480
	}
	return 960
}

// tileStamp ändert sich, wenn eine Datei überschrieben wurde.
func tileStamp(e *entry) int64 { return e.mtime.UnixNano()*31 + e.size }

type tileWant struct {
	path  string
	stamp int64
}

type tileImg struct {
	stamp int64
	img   *image.RGBA
	done  bool
	edge  int // gewünschte Größe
	used  int64
}

var tileCache = struct {
	sync.Mutex
	m     map[string]*tileImg
	todo  []string
	busy  int
	tick  int64
	bytes int
	// Der Rest des Ordners, auf Vorrat geladen, wenn sonst nichts zu tun ist
	edge     int
	ahead    []tileWant
	aheadKey string
	dir      string
	paused   bool
	kept     int64 // so viel davon liegt schon auf der Platte
	stocking bool
}{m: map[string]*tileImg{}}

// TilePicture: das verkleinerte Bild für eine Kachel mit px Bildpunkten. done=false: wird
// noch geladen (img ist dann nil oder das bisherige), img=nil und done: nicht lesbar.
func TilePicture(path string, px int, stamp int64) (img *image.RGBA, done bool) {
	c := &tileCache
	c.Lock()
	defer c.Unlock()
	c.tick++
	t, edge := c.m[path], tileEdge(px)
	c.edge = edge
	if t == nil {
		t = &tileImg{stamp: stamp}
		c.m[path] = t
	}
	if t.edge != edge && (t.edge == 0 || t.done && t.img != nil) || t.done && t.stamp != stamp {
		t.edge, t.done, t.stamp = edge, false, stamp
		c.todo = append(c.todo, path)
		tileStart()
	}
	t.used = c.tick
	return t.img, t.done
}

func tileStart() { // gesperrt aufrufen
	if c := &tileCache; c.busy < tileLoads {
		c.busy++
		go tileWork()
	}
}

// tileStock merkt vor, was im Ordner noch fehlt. Während einer Kopie ruht das.
func (a *app) tileStock(p *panel) {
	c := &tileCache
	c.Lock()
	defer c.Unlock()
	c.paused = a.jobsActive() > 0 || a.copying()
	if c.edge == 0 { // noch nichts gemalt
		return
	}
	if key := fmt.Sprint(p.path, "|", len(p.entries), "|", c.edge); key != c.aheadKey && !isDevicePath(p.path) {
		if dir := p.path + "|" + fmt.Sprint(len(p.entries)); dir != c.dir && len(p.entries) > 0 && !isLocalAgg(p.path) && !inImage(p.path) && !p.tree {
			c.dir = dir
			names := map[string]bool{}
			for _, e := range p.entries {
				names[strings.ToLower(e.name)] = true
			}
			go thumbs.prune(p.path, names)
		}
		c.aheadKey, c.ahead, c.kept = key, nil, 0
		for i := range p.entries { // erst was nach unten folgt, dann von vorn
			e := &p.entries[(p.top+i)%len(p.entries)]
			if !e.dir && !e.up && (isImage(e.name) || isDoc(e.name)) {
				c.ahead = append(c.ahead, tileWant{p.full(*e), tileStamp(e)})
			}
		}
	}
	if len(c.ahead) > 0 && !c.paused && !c.stocking {
		tileStart()
	}
}

// nextAhead: das nächste auf Vorrat, "" = nichts zu tun. Gesperrt aufrufen.
func nextAhead() string {
	c := &tileCache
	for !c.paused && !c.stocking && len(c.ahead) > 0 && c.bytes < tileKeep*3/4 {
		path, stamp := c.ahead[0].path, c.ahead[0].stamp
		c.ahead = c.ahead[1:]
		if t := c.m[path]; t == nil || t.done && (t.img != nil && t.edge != c.edge || t.stamp != stamp) {
			if t == nil {
				t = &tileImg{}
				c.m[path] = t
			}
			t.edge, t.done, t.stamp = c.edge, false, stamp
			return path
		}
	}
	return ""
}

// nextDisk: Ist der Arbeitsspeicher voll, kommt der Rest des Ordners nur noch auf die
// Platte, höchstens die Hälfte des Platzes dort. Gesperrt aufrufen.
func nextDisk() string {
	c := &tileCache
	if c.paused || c.stocking || len(c.ahead) == 0 || !Focused.Load() || c.bytes < tileKeep*3/4 {
		return ""
	}
	path := c.ahead[0].path
	c.ahead = c.ahead[1:]
	kept := c.kept
	c.stocking = true
	c.Unlock()
	ok := thumbs.roomFor(path, kept)
	c.Lock()
	if c.stocking = false; !ok {
		c.ahead = nil
		return ""
	}
	return path
}

// tileTrim vergisst die am längsten nicht gezeigten Bilder. Gesperrt aufrufen.
func tileTrim() {
	c := &tileCache
	if c.bytes <= tileKeep {
		return
	}
	var l []string
	for k, t := range c.m {
		if t.done {
			l = append(l, k)
		}
	}
	slices.SortFunc(l, func(a, b string) int { return cmp.Compare(c.m[a].used, c.m[b].used) })
	seen := tilesSeen()
	for _, k := range l {
		if c.bytes <= tileKeep*3/4 {
			break
		}
		if t := c.m[k]; !seen[k] {
			if t.img != nil {
				c.bytes -= len(t.img.Pix)
			}
			delete(c.m, k)
		}
	}
}

func tilesSeen() map[string]bool {
	m := map[string]bool{}
	l, _ := Tiles()
	for _, t := range l {
		m[t.Path] = true
	}
	return m
}

func tileWork() {
	c := &tileCache
	c.Lock()
	defer c.Unlock()
	for {
		path, stock, disk := "", false, false
		if n := len(c.todo); n > 0 {
			path = c.todo[n-1] // zuletzt gewünscht = gerade zu sehen
			c.todo = c.todo[:n-1]
		} else if path = nextAhead(); path == "" {
			if path = nextDisk(); path == "" {
				break
			}
			stock, disk = true, true
		} else {
			stock = true
		}
		t := c.m[path]
		if !disk && (t == nil || t.done) {
			continue
		}
		if !stock && !tilesSeen()[path] { // schon weitergeblättert: beim nächsten Mal
			if t.img != nil {
				c.bytes -= len(t.img.Pix)
			}
			delete(c.m, path)
			continue
		}
		edge := c.edge
		if !disk {
			edge = t.edge
		}
		c.stocking = c.stocking || stock
		c.Unlock()
		var img *image.RGBA
		var kept int64
		if disk { // passt nicht mehr in den Arbeitsspeicher: nur auf die Platte
			if mod, size, err := statAny(path); err == nil && !thumbs.has(path, edge, mod, size) {
				_, kept = tileMake(path, edge)
			}
		} else {
			img, kept = tileMake(path, edge)
		}
		c.Lock()
		if stock {
			c.stocking = false
			c.kept += kept
		}
		if disk {
			continue
		}
		if c.m[path] == t {
			if t.img != nil {
				c.bytes -= len(t.img.Pix)
			}
			if img != nil {
				c.bytes += len(img.Pix)
			}
			t.img, t.done = img, true
			tileTrim()
		}
		tileVer.Add(1)
		wake()
	}
	c.busy--
}

// tileMake holt das Bild aus dem Vorschau-Speicher oder malt es und legt es dort ab.
// kept: so viele Bytes kamen auf der Platte dazu.
func tileMake(path string, edge int) (img *image.RGBA, kept int64) {
	mod, size, err := statAny(path)
	if err != nil {
		return nil, 0
	}
	for _, e := range []int{160, 480, 960} { // ein größeres tut es auch
		if e < edge {
			continue
		}
		img, in, ok := thumbs.get(path, e, mod, size)
		if ok && in.slow {
			return nil, 0
		}
		if ok {
			return shrink(img, edge, true), 0
		}
	}
	img, slow := tileDecode(path, edge)
	return img, thumbs.put(path, edge, mod, size, img, thumbInfo{slow: slow})
}

func shrink(src *image.RGBA, edge int, fine bool) *image.RGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	m := max(w, h)
	if m <= edge {
		return src
	}
	out := image.NewRGBA(image.Rect(0, 0, max(w*edge/m, 1), max(h*edge/m, 1)))
	draw.BiLinear.Scale(out, out.Rect, src, src.Rect, draw.Src, nil)
	return out
}

func tileDecode(path string, edge int) (out *image.RGBA, slow bool) {
	defer func() {
		if recover() != nil { // defekte Bilder dürfen nicht abstürzen
			out = nil
		}
	}()
	var src image.Image
	if isDoc(path) {
		img, _, err := docRender(path, max(edge, 480))
		if err != nil {
			return nil, err == errDocSlow
		}
		if edge >= 480 {
			return img, false
		}
		src = img
	} else {
		f, err := openAny(path)
		if err != nil {
			return nil, false
		}
		defer f.Close()
		if src, _, err = image.Decode(f); err != nil {
			return nil, false
		}
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return nil, false
	}
	if m := max(w, h); m > edge {
		w, h = max(w*edge/m, 1), max(h*edge/m, 1)
	}
	out = image.NewRGBA(image.Rect(0, 0, w, h))
	if isDoc(path) { // Schrift nicht zu Pünktchen zerhacken
		draw.BiLinear.Scale(out, out.Bounds(), src, src.Bounds(), draw.Src, nil)
	} else {
		draw.ApproxBiLinear.Scale(out, out.Bounds(), src, src.Bounds(), draw.Src, nil)
	}
	return out, false
}

// tileForget: nach Strg+R oder einer Änderung neu laden.
func tileForget() {
	c := &tileCache
	c.Lock()
	c.m, c.todo, c.bytes, c.ahead, c.aheadKey = map[string]*tileImg{}, nil, 0, nil, ""
	c.Unlock()
	tileVer.Add(1)
}

// tileRest: Ist keine Symbolansicht mehr offen, wird auch nichts mehr auf Vorrat geladen.
func tileRest() {
	c := &tileCache
	c.Lock()
	c.ahead, c.aheadKey = nil, ""
	c.Unlock()
}
