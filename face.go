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
	sc := min(sh*1.12, sw*0.95) / float64(b.Dy()) * (1 + 0.05*g.faceWork)
	op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
	op.GeoM.Scale(sc, sc)
	op.GeoM.Translate((sw-float64(b.Dx())*sc)/2, sh*0.5-float64(b.Dy())*sc*0.47)
	op.ColorScale.Scale(0.70, 0.78, 0.72, 1) // etwas dunkler und grünlich, damit die Schrift lesbar bleibt
	dst.DrawImage(g.face3D, op)
	if g.faceWork > 0.02 {
		g.drawEyes(dst, op.GeoM, sc)
	}
}

// drawEyes: Die Augen pulsieren blau, solange Medusa arbeitet.
func (g *game) drawEyes(dst *ebiten.Image, geo ebiten.GeoM, sc float64) {
	const n = 128
	if g.eyeGlow == nil {
		img := image.NewRGBA(image.Rect(0, 0, n, n))
		for y := range n {
			for x := range n {
				d := math.Hypot(float64(x)+0.5-n/2, float64(y)+0.5-n/2) / (n / 2)
				v := math.Pow(max(0, 1-d), 2.4) // weicher Schein
				core := math.Exp(-d * d * 60)   // heller Kern
				i := img.PixOffset(x, y)
				img.Pix[i] = uint8(255 * min(1, 0.10*v+0.55*core))
				img.Pix[i+1] = uint8(255 * min(1, 0.45*v+0.75*core))
				img.Pix[i+2] = uint8(255 * min(1, 1.00*v+core))
				img.Pix[i+3] = img.Pix[i+2]
			}
		}
		g.eyeGlow = ebiten.NewImageFromImage(img)
	}
	// langsamer Puls (gut 2 s) mit einem feinen Schimmern darüber
	puls := 0.62 + 0.30*math.Sin(g.eyeT*2.8) + 0.08*math.Sin(g.eyeT*11)
	for _, ex := range [2]float64{430, 603} {
		x, y := geo.Apply(ex, 461)
		s := sc * (1.5 + 0.35*puls)
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear, Blend: ebiten.BlendLighter}
		op.GeoM.Translate(-n/2, -n/2)
		op.GeoM.Scale(s, s)
		op.GeoM.Translate(x, y)
		op.ColorScale.ScaleAlpha(float32(puls * g.faceWork))
		dst.DrawImage(g.eyeGlow, op)
	}
}
