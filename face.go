package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/jpeg"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

//go:embed assets/gesicht.jpg
var faceJPG []byte

// faceImage: das Medusa-Gesicht mit durchsichtigem Rand. Das Schwarz um die Schlangen
// herum verschwindet, im Gesicht selbst bleibt es deckend.
func faceImage() *ebiten.Image {
	src, err := jpeg.Decode(bytes.NewReader(faceJPG))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			r, g, bl, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			lum := (0.3*float64(r) + 0.6*float64(g) + 0.1*float64(bl)) / 65535
			fx, fy := (float64(x)/float64(w)-0.507)/0.20, (float64(y)/float64(h)-0.50)/0.25
			a := math.Min(1, max(lum*5, 1-smoothstep(0.75, 1.25, math.Hypot(fx, fy))))
			i := img.PixOffset(x, y)
			put := func(k int, v uint32) { img.Pix[i+k] = uint8(float64(v>>8) * a) }
			put(0, r)
			put(1, g)
			put(2, bl)
			img.Pix[i+3] = uint8(255 * a)
		}
	}
	return ebiten.NewImageFromImage(img)
}

// drawFace malt es groß in die Mitte.
func (g *game) drawFace(dst *ebiten.Image) {
	if g.face3D == nil {
		if g.face3D = faceImage(); g.face3D == nil {
			return
		}
	}
	sw, sh := float64(dst.Bounds().Dx()), float64(dst.Bounds().Dy())
	b := g.face3D.Bounds()
	sc := min(sh*1.12, sw*0.95) / float64(b.Dy())
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Scale(sc, sc)
	op.GeoM.Translate((sw-float64(b.Dx())*sc)/2, sh*0.5-float64(b.Dy())*sc*0.47)
	op.ColorScale.Scale(0.70, 0.78, 0.72, 1) // etwas dunkler und grünlich, damit die Schrift lesbar bleibt
	dst.DrawImage(g.face3D, op)
}
