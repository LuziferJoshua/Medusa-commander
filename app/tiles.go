package app

import (
	"image"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/image/draw"

	"medusa2/tcl"
)

// Ansicht „Große Symbole“: Jede Datei bekommt eine gleich große Kachel. Die App legt
// nur fest, wo welche Kachel liegt, die GPU-Ebene (tilesgpu.go) malt Bild oder Symbol.

const (
	tileW, tileH = 22, 9 // kleinste Kachel samt Abstand und Name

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

type Tile struct {
	Path       string // Bild, das hineingehört, "" = nur das Symbol
	Kind       int
	Ext        string
	X, Y, W, H int // in Zellen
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
		TileDisc:    ".iso .img .bin .nrg .mdf .cue .ccd .mds .vhd .vhdx .vmdk .vdi",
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
	cols, rows = max((w-2)/tileW, 1), max(a.rows()/tileH, 1)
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
	p.gcols, p.grows = cols, rows
	p.top = clamp(p.top/cols, p.cur/cols-rows+1, p.cur/cols) * cols
	for idx := range cols * rows {
		k := p.top + idx
		if k >= len(p.entries) {
			break
		}
		e := &p.entries[k]
		x, y := x0+1+(idx%cols)*tw, bodyY+(idx/cols)*th
		t := Tile{Kind: tileKind(e), Ext: tileExt(e), X: x + 1, Y: y, W: tw - 2, H: th - 2}
		if full := p.full(*e); !e.dir && !e.up && isImage(e.name) && !isDevicePath(p.path) && a.previewOK(full) {
			t.Path = full
		}
		for cy := t.Y; cy < t.Y+t.H; cy++ {
			for cx := t.X; cx < t.X+t.W; cx++ {
				a.s.SetContent(cx, cy, TileRune, nil, tcl.StyleDefault)
			}
		}
		a.tiles = append(a.tiles, t)
		fg := colText
		switch {
		case e.system:
			fg = colSystem
		case e.hidden:
			fg = colHidden
		case e.dir:
			fg = colDir
		}
		label := fit(" "+runewidthTruncate(e.name, tw-2)+" ", tw-1)
		switch {
		case k == p.cur && i == a.act:
			a.solid(x, y+th-2, label, colBlack, colCursor)
		case e.mark:
			a.ghost(x, y+th-2, label, colMark)
		default:
			a.ghost(x, y+th-2, label, fg)
		}
	}
	if p.top > 0 {
		a.ghost(x0+w-1, bodyY, "▲", colMark)
	}
	if p.top+cols*rows < len(p.entries) {
		a.ghost(x0+w-1, bodyY+a.rows()-1, "▼", colMark)
	}
}

// ---- Verkleinerte Bilder, im Hintergrund geladen ----

const (
	tileMax   = 480 // längste Kante in Bildpunkten
	tileKeep  = 200
	tileLoads = 2
)

type tileImg struct {
	img  *image.RGBA
	done bool
	used int64
}

var tileCache = struct {
	sync.Mutex
	m    map[string]*tileImg
	todo []string
	busy int
	tick int64
}{m: map[string]*tileImg{}}

// TilePicture: das verkleinerte Bild. done=false: wird noch geladen, img=nil und done:
// nicht lesbar.
func TilePicture(path string) (img *image.RGBA, done bool) {
	c := &tileCache
	c.Lock()
	defer c.Unlock()
	c.tick++
	t := c.m[path]
	if t == nil {
		for k, o := range c.m { // die ältesten vergessen
			if len(c.m) < tileKeep {
				break
			}
			if o.done && o.used < c.tick-tileKeep/2 {
				delete(c.m, k)
			}
		}
		t = &tileImg{}
		c.m[path] = t
		c.todo = append(c.todo, path)
		if c.busy < tileLoads {
			c.busy++
			go tileWork()
		}
	}
	t.used = c.tick
	return t.img, t.done
}

func tileWork() {
	c := &tileCache
	c.Lock()
	defer c.Unlock()
	for len(c.todo) > 0 {
		path := c.todo[len(c.todo)-1] // zuletzt gewünscht = gerade zu sehen
		c.todo = c.todo[:len(c.todo)-1]
		c.Unlock()
		img := tileDecode(path)
		c.Lock()
		if t := c.m[path]; t != nil {
			t.img, t.done = img, true
		}
		tileVer.Add(1)
		wake()
	}
	c.busy--
}

func tileDecode(path string) (out *image.RGBA) {
	defer func() {
		if recover() != nil { // defekte Bilder dürfen nicht abstürzen
			out = nil
		}
	}()
	f, err := openAny(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	if m := max(w, h); m > tileMax {
		w, h = max(w*tileMax/m, 1), max(h*tileMax/m, 1)
	}
	out = image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(out, out.Bounds(), src, src.Bounds(), draw.Src, nil)
	return out
}

// tileForget: nach Strg+R oder einer Änderung neu laden.
func tileForget() {
	c := &tileCache
	c.Lock()
	c.m, c.todo = map[string]*tileImg{}, nil
	c.Unlock()
	tileVer.Add(1)
}
