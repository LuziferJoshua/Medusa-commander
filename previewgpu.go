package main

import (
	"image"
	"math"

	"medusa2/app"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// drawPreview zeichnet die Bildvorschau als echtes, scharfes Bild über die GPU
// in den von der App gemeldeten Zellbereich (statt grober Blockzeichen).
func (g *game) drawPreview(screen *ebiten.Image) {
	on, path, px, py, pw, ph := app.PreviewState()
	if !on || pw <= 0 || ph <= 0 {
		return
	}
	dx := float64(px) * g.cellW
	dy := g.top + float64(py)*g.cellH
	dw := float64(pw) * g.cellW
	dh := float64(ph) * g.cellH
	vector.DrawFilledRect(screen, float32(dx), float32(dy), float32(dw), float32(dh), prevBG, false)
	var img *ebiten.Image
	if app.IsVideo(path) {
		img = g.videoImage(path)
	} else if app.IsDoc(path) {
		img = g.docImage(path)
	} else {
		img = g.loadPreview(path)
	}
	if img == nil {
		return
	}
	if app.IsDoc(path) { // hineingezoomt: nur ein Ausschnitt
		c, b := app.PreviewCrop(), img.Bounds()
		at := func(f float64, n int) int { return int(math.Round(f * float64(n))) }
		img = img.SubImage(image.Rect(at(c[0], b.Dx()), at(c[1], b.Dy()), at(c[2], b.Dx()), at(c[3], b.Dy())).Add(b.Min)).(*ebiten.Image)
	}
	iw, ih := img.Bounds().Dx(), img.Bounds().Dy()
	if iw == 0 || ih == 0 {
		return
	}
	sc := math.Min(dw/float64(iw), dh/float64(ih)) // Seitenverhältnis wahren
	op := &ebiten.DrawImageOptions{}
	op.Filter = ebiten.FilterLinear
	op.GeoM.Scale(sc, sc)
	op.GeoM.Translate(dx+(dw-float64(iw)*sc)/2, dy+(dh-float64(ih)*sc)/2)
	screen.DrawImage(img, op)
}

// videoImage: das aktuelle Bild der laufenden Video-Voransicht. Die Textur wird
// nur bei einem neuen Bild beschrieben, nicht neu angelegt.
func (g *game) videoImage(path string) *ebiten.Image {
	if g.vidPath != path { // anderes Video: altes Bild nicht weiter zeigen
		g.vidPath, g.vidSeq = path, -1
		if g.vidImg != nil {
			g.vidImg.Deallocate()
			g.vidImg = nil
		}
	}
	seq := app.VideoFrame(path, g.vidSeq, func(frame *image.RGBA) {
		w, h := frame.Rect.Dx(), frame.Rect.Dy()
		if g.vidImg == nil || g.vidImg.Bounds().Dx() != w || g.vidImg.Bounds().Dy() != h {
			if g.vidImg != nil {
				g.vidImg.Deallocate()
			}
			g.vidImg = ebiten.NewImage(w, h)
		}
		g.vidImg.WritePixels(frame.Pix)
	})
	if seq == 0 {
		return nil
	}
	g.vidSeq = seq
	return g.vidImg
}

// docImage: die gemalte Seite eines Dokuments, nil = noch nicht fertig.
func (g *game) docImage(path string) *ebiten.Image {
	if img := g.spinImage(path); img != nil {
		return img
	}
	src := app.DocPicture(path)
	if src == nil {
		return nil
	}
	if g.docTex.src != src {
		if g.docTex.img != nil {
			g.docTex.img.Deallocate()
		}
		g.docTex = tileTex{src, ebiten.NewImageFromImage(src)}
	}
	return g.docTex.img
}

// spinImage: ein 3D-Modell, das sich dreht, nil = steht still.
func (g *game) spinImage(path string) *ebiten.Image {
	seq := app.SpinFrame(path, g.spinSeq, func(f *image.RGBA) {
		if g.spinTex == nil || g.spinTex.Bounds().Size() != f.Rect.Size() {
			if g.spinTex != nil {
				g.spinTex.Deallocate()
			}
			g.spinTex = ebiten.NewImage(f.Rect.Dx(), f.Rect.Dy())
		}
		g.spinTex.WritePixels(f.Pix)
	})
	if seq == 0 {
		if g.spinTex != nil {
			g.spinTex.Deallocate()
			g.spinTex = nil
		}
		g.spinSeq = 0
		return nil
	}
	g.spinSeq = seq
	return g.spinTex
}

func (g *game) loadPreview(path string) *ebiten.Image {
	if g.prevCache == nil {
		g.prevCache = map[string]*ebiten.Image{}
	}
	if im, ok := g.prevCache[path]; ok {
		return im
	}
	if len(g.prevCache) > 8 {
		g.prevCache = map[string]*ebiten.Image{}
	}
	var im *ebiten.Image
	if f, err := app.OpenAny(path); err == nil { // auch aus CD-/DVD-Images
		if src, _, err := image.Decode(f); err == nil {
			im = ebiten.NewImageFromImage(src)
		}
		f.Close()
	}
	g.prevCache[path] = im // auch nil merken -> kein Neuversuch jeden Frame
	return im
}
