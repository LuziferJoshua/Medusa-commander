package main

import (
	"image"
	"image/color"
	"math"

	"medusa2/app"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// Kacheln der Ansicht „Große Symbole“, scharf über die Grafikkarte.

type tileTex struct {
	src *image.RGBA
	img *ebiten.Image
}

func (g *game) drawTiles(screen *ebiten.Image, gw, gh int) {
	tiles, _ := app.Tiles()
	if len(tiles) == 0 {
		if len(g.tileTex) > 0 {
			g.dropTiles(nil)
		}
		return
	}
	keep := map[string]bool{}
	for _, t := range tiles {
		keep[t.Path] = true
		free := func(x, y int) bool {
			return x >= 0 && y >= 0 && x < gw && y < gh && g.cells[y*gw+x].Ru == app.TileRune
		}
		rect := func(x0, y0, x1, y1 int) image.Rectangle {
			return image.Rect(int(float64(x0)*g.cellW), int(g.top+float64(y0)*g.cellH), int(float64(x1)*g.cellW), int(g.top+float64(y1)*g.cellH))
		}
		all := true
		for y := t.Y; y < t.Y+t.H && all; y++ {
			for x := t.X; x < t.X+t.W && all; x++ {
				all = free(x, y)
			}
		}
		r := rect(t.X, t.Y, t.X+t.W, t.Y+t.H)
		if all {
			g.drawTile(screen, t, r)
			continue
		}
		for y := t.Y; y < t.Y+t.H; y++ { // ein Fenster liegt davor: nur die freien Stücke
			for x := t.X; x < t.X+t.W; x++ {
				if !free(x, y) {
					continue
				}
				x1 := x
				for x1 < t.X+t.W && free(x1, y) {
					x1++
				}
				g.drawTile(screen.SubImage(rect(x, y, x1, y+1)).(*ebiten.Image), t, r)
				x = x1
			}
		}
	}
	sum := 0
	for _, t := range g.tileTex {
		sum += len(t.src.Pix)
	}
	if sum > 200<<20 {
		g.dropTiles(keep)
	}
}

func (g *game) dropTiles(keep map[string]bool) {
	for k, t := range g.tileTex {
		if !keep[k] {
			t.img.Deallocate()
			delete(g.tileTex, k)
		}
	}
}

func (g *game) tileImage(path string, px int, stamp int64) *ebiten.Image {
	src, _ := app.TilePicture(path, px, stamp)
	if src == nil {
		return nil
	}
	if t := g.tileTex[path]; t != nil {
		if t.src == src {
			return t.img
		}
		t.img.Deallocate()
	}
	if g.tileTex == nil {
		g.tileTex = map[string]*tileTex{}
	}
	t := &tileTex{src, ebiten.NewImageFromImage(src)}
	g.tileTex[path] = t
	return t.img
}

var tileCol = map[int]color.RGBA{
	app.TileFile: {150, 160, 155, 255}, app.TileDir: {232, 190, 70, 255}, app.TileUp: {232, 190, 70, 255},
	app.TileStar: {250, 210, 80, 255}, app.TileDrive: {130, 190, 200, 255}, app.TileImage: {90, 190, 140, 255},
	app.TileVideo: {225, 110, 90, 255}, app.TileAudio: {190, 130, 230, 255}, app.TileText: {110, 170, 235, 255},
	app.TilePDF: {230, 80, 80, 255}, app.TileArchive: {205, 160, 100, 255}, app.TileProgram: {120, 205, 215, 255},
	app.TileCode: {150, 210, 110, 255}, app.TileDisc: {180, 190, 215, 255},
}

// tileFont: Schriftgröße eines Namens. Kleiner als 11,5 Bildpunkte wird sie nie, sonst
// kann man sie nicht mehr lesen.
func tileFont(list, factor float64) float64 {
	return max(list*factor, min(list, 11.5))
}

func (g *game) drawName(dst *ebiten.Image, t app.Tile, r image.Rectangle) {
	size := tileFont(g.face.Size, t.Font)
	f := &text.GoTextFace{Source: g.src, Size: size}
	cw := size * g.cellW / g.face.Size
	high := size * 1.2
	lines := max(int(float64(r.Dy())/high), 1)
	l := app.TileLabel(t.Name, int((float64(r.Dx())-4)/cw), lines)
	br, bg, bb := t.Bg.RGB()
	back := color.RGBA{0, 0, 0, 130}
	if t.Solid {
		back = color.RGBA{uint8(br), uint8(bg), uint8(bb), 255}
	}
	h := min(high*float64(len(l))+2, float64(r.Dy()))
	vector.DrawFilledRect(dst, float32(r.Min.X), float32(r.Min.Y), float32(r.Dx()), float32(h), back, false)
	fr, fg, fb := t.Fg.RGB()
	for i, s := range l {
		op := &text.DrawOptions{}
		op.GeoM.Translate(float64(r.Min.X)+2, float64(r.Min.Y)+high*float64(i))
		op.ColorScale.ScaleWithColor(color.RGBA{uint8(fr), uint8(fg), uint8(fb), 255})
		text.Draw(dst, s, f, op)
	}
}

// drawTile malt eine Kachel nach r: das Bild oder einen gleich großen Platzhalter, darunter
// den Namen.
func (g *game) drawTile(dst *ebiten.Image, t app.Tile, r image.Rectangle) {
	g.drawName(dst, t, image.Rect(r.Min.X, r.Min.Y+r.Dy()*(t.H-t.NameH)/t.H, r.Max.X, r.Max.Y))
	r.Max.Y = r.Min.Y + r.Dy()*t.Pic/t.H - 2
	x, y, w, h := float32(r.Min.X), float32(r.Min.Y), float32(r.Dx()), float32(r.Dy())
	vector.DrawFilledRect(dst, x, y, w, h, color.RGBA{8, 14, 12, 215}, false)
	c := tileCol[t.Kind]
	edge := color.RGBA{c.R / 3, c.G / 3, c.B / 3, 255}
	if t.Path != "" {
		if img := g.tileImage(t.Path, max(r.Dx(), r.Dy()), t.Stamp); img != nil {
			iw, ih := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
			sc := math.Min(float64(w)/iw, float64(h)/ih)
			op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
			op.GeoM.Scale(sc, sc)
			op.GeoM.Translate(float64(x)+(float64(w)-iw*sc)/2, float64(y)+(float64(h)-ih*sc)/2)
			dst.DrawImage(img, op)
			g.drawSize(dst, t, x+w-(w-float32(iw*sc))/2, y+h-(h-float32(ih*sc))/2, w, h)
			return
		}
	}
	vector.StrokeRect(dst, x+1, y+1, w-2, h-2, 1.5, edge, false)
	g.drawSymbol(dst, t, x+w/2, y+h/2, h*0.76, c)
	g.drawSize(dst, t, x+w-2, y+h-2, w, h)
}

// drawSize schreibt die Größe schwarz auf ein kleines helles Schild, dessen Ecke unten
// rechts bei x, y liegt: So ist sie auch auf dunklen Bildern zu lesen.
func (g *game) drawSize(dst *ebiten.Image, t app.Tile, x, y, w, h float32) {
	if t.Size == "" {
		return
	}
	f := &text.GoTextFace{Source: g.src, Size: max(tileFont(g.face.Size, t.Font)*0.72, 10)}
	tw, th := text.Measure(t.Size, f, 0)
	bw, bh := float32(tw)+6, float32(th)
	if bw > w*0.8 || bh > h*0.4 { // winzige Kachel: Das Bild geht vor
		return
	}
	x, y = x-bw-2, y-bh-2
	vector.DrawFilledRect(dst, x, y, bw, bh, color.RGBA{205, 210, 200, 215}, false)
	op := &text.DrawOptions{}
	op.GeoM.Translate(math.Round(float64(x)+3), math.Round(float64(y)))
	op.ColorScale.ScaleWithColor(color.RGBA{0, 0, 0, 255})
	text.Draw(dst, t.Size, f, op)
}

func (g *game) drawSymbol(dst *ebiten.Image, t app.Tile, cx, cy, s float32, c color.RGBA) {
	dark := color.RGBA{c.R / 5, c.G / 5, c.B / 5, 255}
	mid := color.RGBA{uint8(int(c.R) * 3 / 5), uint8(int(c.G) * 3 / 5), uint8(int(c.B) * 3 / 5), 255}
	fill := func(col color.RGBA, pts ...float32) { // Vieleck, Punkte von -0,5 bis 0,5
		var p vector.Path
		for i := 0; i+1 < len(pts); i += 2 {
			if px, py := cx+pts[i]*s, cy+pts[i+1]*s; i == 0 {
				p.MoveTo(px, py)
			} else {
				p.LineTo(px, py)
			}
		}
		p.Close()
		op := &vector.DrawPathOptions{AntiAlias: true}
		op.ColorScale.ScaleWithColor(col)
		vector.FillPath(dst, &p, nil, op)
	}
	box := func(col color.RGBA, x0, y0, x1, y1 float32) { fill(col, x0, y0, x1, y0, x1, y1, x0, y1) }
	dot := func(col color.RGBA, x, y, r float32) {
		vector.DrawFilledCircle(dst, cx+x*s, cy+y*s, r*s, col, true)
	}
	line := func(col color.RGBA, x0, y0, x1, y1, b float32) {
		vector.StrokeLine(dst, cx+x0*s, cy+y0*s, cx+x1*s, cy+y1*s, b*s, col, true)
	}
	word := func(txt string, y, size float32, col color.RGBA) {
		f := &text.GoTextFace{Source: g.src, Size: float64(size * s)}
		tw, th := text.Measure(txt, f, 0)
		op := &text.DrawOptions{}
		op.GeoM.Translate(float64(cx)-tw/2, float64(cy+y*s)-th/2)
		op.ColorScale.ScaleWithColor(col)
		text.Draw(dst, txt, f, op)
	}
	switch t.Kind {
	case app.TileDir, app.TileUp:
		fill(mid, -0.62, -0.38, -0.2, -0.38, -0.1, -0.27, 0.62, -0.27, 0.62, 0.38, -0.62, 0.38)
		fill(c, -0.62, -0.14, 0.62, -0.14, 0.62, 0.4, -0.62, 0.4)
		if t.Kind == app.TileUp {
			fill(dark, 0, -0.04, 0.2, 0.16, 0.07, 0.16, 0.07, 0.32, -0.07, 0.32, -0.07, 0.16, -0.2, 0.16)
		}
		return
	case app.TileStar:
		var p []float32
		for i := range 10 {
			a, r := float64(i)*math.Pi/5-math.Pi/2, 0.5
			if i%2 == 1 {
				r = 0.21
			}
			p = append(p, float32(math.Cos(a)*r), float32(math.Sin(a)*r))
		}
		fill(c, p...)
		return
	case app.TileDrive:
		box(mid, -0.6, -0.28, 0.6, 0.28)
		box(dark, -0.52, -0.2, 0.52, 0.06)
		dot(c, 0.45, 0.17, 0.05)
		box(c, -0.52, 0.14, 0.1, 0.2)
		return
	case app.TileDisc:
		dot(c, 0, -0.06, 0.4)
		dot(mid, 0, -0.06, 0.17)
		dot(dark, 0, -0.06, 0.07)
		if t.Ext != "" {
			word(t.Ext, 0.46, 0.17, c)
		}
		return
	}
	// Blatt mit umgeknickter Ecke
	fill(dark, -0.36, -0.5, 0.16, -0.5, 0.36, -0.3, 0.36, 0.5, -0.36, 0.5)
	for _, l := range [][4]float32{{-0.36, -0.5, 0.16, -0.5}, {0.16, -0.5, 0.36, -0.3}, {0.36, -0.3, 0.36, 0.5}, {0.36, 0.5, -0.36, 0.5}, {-0.36, 0.5, -0.36, -0.5},
		{0.16, -0.5, 0.16, -0.3}, {0.16, -0.3, 0.36, -0.3}} {
		line(c, l[0], l[1], l[2], l[3], 0.025)
	}
	switch t.Kind {
	case app.TileImage:
		dot(c, -0.13, -0.18, 0.07)
		fill(c, -0.28, 0.16, -0.08, -0.08, 0.04, 0.06, 0.12, -0.03, 0.28, 0.16)
	case app.TileVideo:
		fill(c, -0.13, -0.2, 0.2, -0.01, -0.13, 0.18)
	case app.TileAudio:
		dot(c, -0.11, 0.11, 0.075)
		dot(c, 0.13, 0.06, 0.075)
		line(c, -0.045, 0.11, -0.045, -0.2, 0.03)
		line(c, 0.195, 0.06, 0.195, -0.25, 0.03)
		line(c, -0.045, -0.18, 0.195, -0.23, 0.07)
	case app.TileText, app.TilePDF:
		for i := range 5 {
			y := -0.22 + 0.09*float32(i)
			line(c, -0.26, y, map[bool]float32{false: 0.26, true: 0.06}[i == 4], y, 0.028)
		}
	case app.TileArchive:
		for i := range 7 {
			x := float32(-0.05)
			if i%2 == 1 {
				x = 0.01
			}
			box(c, x, -0.44+0.08*float32(i), x+0.05, -0.38+0.08*float32(i))
		}
		box(c, -0.07, 0.12, 0.07, 0.24)
	case app.TileProgram:
		box(c, -0.26, -0.22, 0.26, 0.2)
		box(dark, -0.23, -0.12, 0.23, 0.17)
		line(c, -0.17, -0.05, -0.08, 0.02, 0.03)
		line(c, -0.08, 0.02, -0.17, 0.09, 0.03)
		line(c, -0.03, 0.1, 0.12, 0.1, 0.03)
	case app.TileCode:
		line(c, -0.12, -0.14, -0.25, -0.01, 0.035)
		line(c, -0.25, -0.01, -0.12, 0.12, 0.035)
		line(c, 0.12, -0.14, 0.25, -0.01, 0.035)
		line(c, 0.25, -0.01, 0.12, 0.12, 0.035)
		line(c, 0.05, -0.18, -0.05, 0.16, 0.03)
	default:
		if t.Ext == "" {
			word("?", 0, 0.4, c)
		}
	}
	if t.Ext != "" {
		word(t.Ext, 0.35, 0.19, c)
	}
}
