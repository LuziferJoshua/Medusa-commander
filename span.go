package main

import (
	"image"
	"math"

	"medusa2/app"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"github.com/mattn/go-runewidth"
)

// drawSpan zeichnet einen Text, der nicht im Raster steht: waagerecht gestaucht
// oder als Lauftext. x ist die erste noch sichtbare Zelle davon; zurück
// kommt die erste Zelle dahinter.
func (g *game) drawSpan(screen *ebiten.Image, x, y, gw int) (next int) {
	c := g.cells[y*gw+x]
	for next = x + 1; next < gw; next++ {
		if d := g.cells[y*gw+next]; d.Span != c.Span || int(d.At) != int(c.At)+next-x || d.N != c.N {
			break
		}
	}
	x0 := float64(x-int(c.At)) * g.cellW // wo der Text beginnt
	y0 := g.top + float64(y)*g.cellH
	dst := screen
	if c.Run || c.At > 0 || next-x < int(c.N) { // nur in den eigenen Zellen zeichnen
		dst = screen.SubImage(image.Rect(int(math.Ceil(float64(x)*g.cellW)), int(y0), int(float64(next)*g.cellW), int(math.Ceil(y0+g.cellH)))).(*ebiten.Image)
	}
	img := g.narrow(c.Span, int(c.N), int(c.V))
	r, gg, b := c.St.Fg.RGB()
	draw := func(dx float64) {
		op := &ebiten.DrawImageOptions{}
		op.GeoM.Translate(math.Round(x0)+dx, math.Round(y0))
		op.ColorScale.Scale(float32(r)/255, float32(gg)/255, float32(b)/255, 1)
		dst.DrawImage(img, op)
	}
	if !c.Run {
		draw(0)
		return next
	}
	cw := g.cellW * float64(c.N) / float64(c.V) // Breite eines Zeichens
	draw(-math.Round(app.RunOffset() * cw))
	return next
}

type narrowKey struct {
	s    string
	n, v int
}

const (
	inkPart = 0.74 // Anteil eines Buchstabens an seiner Zelle, der Rest ist Abstand
	gapMin  = 2.0  // Mindestabstand zwischen zwei Buchstaben in Bildpunkten
)

// narrow zeichnet den Text aus den Umrissen der Buchstaben, v Zeichen auf n Zellen,
// in Weiß: Buchstaben, Striche und Abstände werden schmaler, die Abstände aber nur
// bis gapMin. Ein verkleinertes Bild der Schrift wäre dagegen verwaschen. Fertige
// Bilder werden aufgehoben.
func (g *game) narrow(s string, n, v int) *ebiten.Image {
	key := narrowKey{s, n, v}
	if img := g.narrowed[key]; img != nil {
		return img
	}
	if len(g.narrowed) >= 600 {
		for _, img := range g.narrowed {
			img.Deallocate()
		}
		g.narrowed = nil
	}
	if g.narrowed == nil {
		g.narrowed = map[narrowKey]*ebiten.Image{}
	}
	step, scale := narrowStep(g.cellW, n, v)
	var p vector.Path
	x := 0.0
	for _, r := range s {
		w := float64(max(runewidth.RuneWidth(r), 1)) * step
		if r != ' ' {
			var raw vector.Path
			text.AppendVectorPath(&raw, string(r), g.face, nil)
			o := &vector.AddPathOptions{}
			o.GeoM.Scale(scale, 1)
			o.GeoM.Translate(x+(w-w/step*g.cellW*scale)/2, 0) // mittig in seinem Platz
			p.AddPath(&raw, o)
		}
		x += w
	}
	img := ebiten.NewImage(max(int(math.Ceil(x)), 1), int(math.Ceil(g.cellH)))
	vector.FillPath(img, &p, nil, &vector.DrawPathOptions{AntiAlias: true})
	g.narrowed[key] = img
	return img
}

// narrowStep: Platz je Zeichen in Bildpunkten, und wie schmal der Buchstabe wird.
func narrowStep(cellW float64, n, v int) (step, scale float64) {
	step = cellW * float64(n) / float64(v)
	gap := max(step*(1-inkPart), min(gapMin, cellW*(1-inkPart)))
	return step, (step - gap) / (cellW * inkPart)
}
