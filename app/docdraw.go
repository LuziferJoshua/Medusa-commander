package app

import (
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Vorschau von Dokumenten: Die Leser (docread.go, docole.go) liefern eine Seite aus
// Absätzen, Tabellen und Bildern, hier wird sie gemalt. Maße in Punkt (1/72 Zoll).

type docRun struct {
	s    string
	b, i bool
	size float64 // 0 = 11
}

type docBlock struct {
	runs   []docRun
	align  int // 0 links, 1 mittig, 2 rechts
	indent float64
	table  [][]string
	img    image.Image
	imgW   float64
	gap    float64 // Abstand danach
}

// docBox: ein Kasten auf einer Folie.
type docBox struct {
	x, y, w, h float64
	blocks     []docBlock
	img        image.Image
}

type docPage struct {
	w, h   float64 // 0 = A4
	margin float64
	mono   bool
	blocks []docBlock
	boxes  []docBox
}

const (
	docMaxBlocks = 300
	docMaxRows   = 90
	docMaxCols   = 24
)

func (p *docPage) add(b docBlock) bool {
	p.blocks = append(p.blocks, b)
	return len(p.blocks) < docMaxBlocks
}

func (p *docPage) empty() bool {
	for _, b := range p.blocks {
		if b.img != nil || len(b.table) > 0 {
			return false
		}
		for _, r := range b.runs {
			if strings.TrimSpace(r.s) != "" {
				return false
			}
		}
	}
	return len(p.boxes) == 0
}

type faceKey struct {
	style int // 0 normal, 1 fett, 2 kursiv, 3 beides, 4 feste Breite
	size  int // in 1/4 Bildpunkten
}

var (
	docFontMu sync.Mutex // Schriften vertragen keine zwei Maler gleichzeitig
	docFaces  = map[faceKey]font.Face{}
	docFonts  = sync.OnceValue(func() (l [5]*opentype.Font) {
		for i, b := range [][]byte{goregular.TTF, gobold.TTF, goitalic.TTF, gobolditalic.TTF, gomono.TTF} {
			l[i], _ = opentype.Parse(b)
		}
		return l
	})
)

func docFace(style int, px float64) font.Face {
	k := faceKey{style, max(int(px*4), 4)}
	if f := docFaces[k]; f != nil {
		return f
	}
	if len(docFaces) > 60 {
		clear(docFaces)
	}
	f, err := opentype.NewFace(docFonts()[style], &opentype.FaceOptions{Size: float64(k.size) / 4, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	docFaces[k] = f
	return f
}

type docPen struct {
	dst  *image.RGBA
	k    float64 // Bildpunkte je Punkt
	mono bool
}

// render malt die Seite so, dass die längere Seite px Bildpunkte hat.
func (p *docPage) render(px int) *image.RGBA {
	docFontMu.Lock()
	defer docFontMu.Unlock()
	w, h := p.w, p.h
	if w <= 0 || h <= 0 || w > 1e5 || h > 1e5 {
		w, h = 595, 842
	}
	k := float64(px) / max(w, h)
	dst := image.NewRGBA(image.Rect(0, 0, max(int(w*k), 1), max(int(h*k), 1)))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	pen := docPen{dst, k, p.mono}
	m := p.margin
	if m == 0 {
		m = 48
	}
	pen.flow(p.blocks, m, m, w-2*m, h-m*0.6)
	for _, b := range p.boxes {
		if b.img != nil {
			pen.picture(b.img, b.x, b.y, b.w, b.h)
		}
		pen.flow(b.blocks, b.x+4, b.y+4, b.w-8, h)
	}
	return dst
}

func (p docPen) picture(img image.Image, x, y, w, h float64) {
	r := image.Rect(int(x*p.k), int(y*p.k), int((x+w)*p.k), int((y+h)*p.k))
	if r.Dx() > 0 && r.Dy() > 0 && r.Dx() < 20000 && r.Dy() < 20000 {
		draw.ApproxBiLinear.Scale(p.dst, r, img, img.Bounds(), draw.Over, nil)
	}
}

func (p docPen) text(s string, f font.Face, x, y float64) {
	d := font.Drawer{Dst: p.dst, Src: image.NewUniform(color.RGBA{25, 25, 30, 255}), Face: f, Dot: fixed.Point26_6{X: fixed.Int26_6(x * p.k * 64), Y: fixed.Int26_6(y * p.k * 64)}}
	d.DrawString(s)
}

type docWord struct {
	s     string
	f     font.Face
	w     float64
	size  float64
	space bool
	nl    bool
}

func (p docPen) words(runs []docRun) (out []docWord, size float64) {
	for _, r := range runs {
		sz := r.size
		if sz <= 0 {
			sz = 11
		}
		sz = min(max(sz, 5), 120)
		style := 0
		if r.b {
			style |= 1
		}
		if r.i {
			style |= 2
		}
		if p.mono {
			style = 4
		}
		f := docFace(style, sz*p.k)
		if f == nil {
			continue
		}
		size = max(size, sz)
		put := func(s string, space, nl bool) {
			out = append(out, docWord{s, f, float64(font.MeasureString(f, s)) / 64 / p.k, sz, space, nl})
		}
		from := 0
		for i, c := range r.s {
			if c != ' ' && c != '\n' && c != '\t' {
				continue
			}
			if i > from {
				put(r.s[from:i], false, false)
			}
			switch c {
			case '\n':
				put("", false, true)
			case '\t':
				put("    ", true, false)
			default:
				put(" ", true, false)
			}
			from = i + 1
		}
		if from < len(r.s) {
			put(r.s[from:], false, false)
		}
	}
	return out, size
}

// flow setzt Absätze untereinander, bis unten kein Platz mehr ist.
func (p docPen) flow(blocks []docBlock, x, y, w, bottom float64) {
	for _, b := range blocks {
		if y >= bottom || w < 10 {
			return
		}
		switch {
		case b.img != nil:
			iw, ih := float64(b.img.Bounds().Dx()), float64(b.img.Bounds().Dy())
			if iw <= 0 || ih <= 0 {
				continue
			}
			bw := b.imgW
			if bw <= 0 {
				bw = iw * 0.75
			}
			bw = min(bw, w)
			p.picture(b.img, x, y, bw, bw*ih/iw)
			y += bw*ih/iw + 6
			continue
		case len(b.table) > 0:
			y = p.table(b.table, x, y, w, bottom) + 8
			continue
		}
		l, size := p.words(b.runs)
		if len(l) == 0 {
			y += 13
			continue
		}
		width := max(w-b.indent, 20)
		for len(l) > 0 && y < bottom {
			n, sum, high := 0, 0.0, 0.0
			for n < len(l) && !l[n].nl {
				if sum+l[n].w > width && n > 0 && !l[n].space {
					break
				}
				sum, high = sum+l[n].w, max(high, l[n].size)
				n++
			}
			if high == 0 {
				high = size
			}
			if n == 1 && l[0].w > width { // ein Wort breiter als die Zeile: teilen
				r := []rune(l[0].s)
				if m := max(int(float64(len(r))*width/l[0].w), 1); m < len(r) {
					rest := l[0]
					rest.s, rest.w = string(r[m:]), l[0].w*float64(len(r)-m)/float64(len(r))
					l[0].s, l[0].w = string(r[:m]), l[0].w-rest.w
					l = append([]docWord{l[0], rest}, l[1:]...)
					sum = l[0].w
				}
			}
			at := x + b.indent
			switch b.align {
			case 1:
				at += max(width-sum, 0) / 2
			case 2:
				at += max(width-sum, 0)
			}
			y += high * 1.25
			for _, o := range l[:n] {
				if !o.space {
					p.text(o.s, o.f, at, y-high*0.25)
				}
				at += o.w
			}
			l = l[n:]
			if len(l) > 0 && l[0].nl {
				l = l[1:]
			}
			for len(l) > 0 && l[0].space && n > 0 {
				l = l[1:]
			}
		}
		y += b.gap
	}
}

func (p docPen) line(x0, y0, x1, y1 float64) {
	r := image.Rect(int(x0*p.k), int(y0*p.k), max(int(x1*p.k), int(x0*p.k)+1), max(int(y1*p.k), int(y0*p.k)+1))
	draw.Draw(p.dst, r, image.NewUniform(color.RGBA{185, 190, 195, 255}), image.Point{}, draw.Src)
}

const tableSize = 8.5

func colWidths(rows [][]string, f font.Face, k float64) (wide []float64) {
	for _, r := range rows {
		for i, c := range r {
			if i >= len(wide) {
				wide = append(wide, 14)
			}
			wide[i] = max(wide[i], min(float64(font.MeasureString(f, cutRunes(c, 60)))/64/k+6, 170))
		}
	}
	return wide
}

func tableWidth(rows [][]string) (sum float64) {
	docFontMu.Lock()
	defer docFontMu.Unlock()
	for _, w := range colWidths(rows, docFace(0, tableSize*4), 4) {
		sum += w
	}
	return sum
}

func (p docPen) table(rows [][]string, x, y, w, bottom float64) float64 {
	const rowH = 12.5
	f := docFace(0, tableSize*p.k)
	if f == nil {
		return y
	}
	wide := colWidths(rows, f, p.k)
	sum := 0.0
	for _, c := range wide {
		sum += c
	}
	if sum > w && sum < w*1.6 { // passt fast: alle Spalten etwas schmaler
		for i := range wide {
			wide[i] *= w / sum
		}
	}
	top := y
	var edges []float64
	at := x
	for _, c := range wide {
		if at >= x+w-1 {
			break
		}
		edges = append(edges, at)
		at = min(at+c, x+w)
	}
	edges = append(edges, at)
	for _, r := range rows {
		if y+rowH > bottom {
			break
		}
		for i, c := range r {
			if i+1 >= len(edges) {
				break
			}
			cw := edges[i+1] - edges[i] - 5
			c = cutRunes(strings.ReplaceAll(c, "\n", " "), 80)
			for n := []rune(c); len(n) > 0 && float64(font.MeasureString(f, c))/64/p.k > cw; c = string(n) {
				n = n[:len(n)-1]
			}
			p.text(c, f, edges[i]+3, y+rowH-3.5)
		}
		y += rowH
		p.line(x, y, at, y)
	}
	p.line(x, top, at, top)
	for _, e := range edges {
		p.line(e, top, e, y)
	}
	return y
}

func cutRunes(s string, n int) string {
	if r := []rune(s[:min(len(s), n*4)]); len(r) > n {
		return string(r[:n])
	}
	return s[:min(len(s), n*4)]
}

func ptOf(emu float64) float64 { return math.Round(emu/12700*10) / 10 }
