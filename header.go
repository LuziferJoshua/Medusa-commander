package main

import (
	_ "embed"
	"image"
	"image/color"
	"math"
	"strings"
	"unicode/utf8"

	"medusa2/app"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

//go:embed assets/serif-bold.ttf
var serifBoldTTF []byte

// logo ist das Zeichen im Logo: ein fettes Psi.
const logo = "Ψ"

// Gold mit Horizont-Linie wie bei poliertem Metall (oben hell, Mitte dunkler Knick).
var goldStops = []struct {
	t float64
	c color.RGBA
}{
	{0.00, color.RGBA{255, 246, 196, 255}},
	{0.28, color.RGBA{246, 211, 110, 255}},
	{0.50, color.RGBA{196, 142, 40, 255}},
	{0.54, color.RGBA{132, 84, 16, 255}},
	{0.74, color.RGBA{214, 164, 58, 255}},
	{1.00, color.RGBA{255, 230, 150, 255}},
}

func goldAt(t float64) color.RGBA {
	for i := 1; i < len(goldStops); i++ {
		a, b := goldStops[i-1], goldStops[i]
		if t <= b.t {
			f := (t - a.t) / (b.t - a.t)
			mix := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*f) }
			return color.RGBA{mix(a.c.R, b.c.R), mix(a.c.G, b.c.G), mix(a.c.B, b.c.B), 255}
		}
	}
	return goldStops[len(goldStops)-1].c
}

// goldText rendert s als goldenes 3D-Relief: Schlagschatten, mehrere Lagen
// dunkle Bronze als Tiefe, heller Lichtkante und die Vorderseite mit Metallverlauf.
func goldText(s string, face *text.GoTextFace, depth int, stretch float64) *ebiten.Image {
	w, h := text.Measure(s, face, 0)
	w *= stretch // in die Breite gezogen
	pad := depth + 4
	W, H := int(math.Ceil(w))+2*pad, int(math.Ceil(h))+2*pad
	mask := ebiten.NewImage(W, H)
	op := &text.DrawOptions{}
	op.GeoM.Scale(stretch, 1)
	op.GeoM.Translate(float64(pad-2), float64(pad-2))
	text.Draw(mask, s, face, op)

	// Vorderseite: Goldverlauf nur dort, wo die Schrift ist
	grad := image.NewRGBA(image.Rect(0, 0, 1, H))
	top, bot := float64(pad-2), float64(pad-2)+h
	for y := 0; y < H; y++ {
		grad.SetRGBA(0, y, goldAt(math.Max(0, math.Min(1, (float64(y)-top)/(bot-top)))))
	}
	gimg := ebiten.NewImageFromImage(grad)
	front := ebiten.NewImage(W, H)
	front.DrawImage(mask, nil)
	gop := &ebiten.DrawImageOptions{Blend: ebiten.BlendSourceIn}
	gop.GeoM.Scale(float64(W), 1)
	front.DrawImage(gimg, gop)

	out := ebiten.NewImage(W, H)
	tint := func(dx, dy float64, r, g, b, a float32) {
		o := &ebiten.DrawImageOptions{}
		o.GeoM.Translate(dx, dy)
		o.ColorScale.Scale(r*a, g*a, b*a, a)
		out.DrawImage(mask, o)
	}
	tint(float64(depth)+2, float64(depth)+3, 0, 0, 0, 0.55) // Schlagschatten
	for d := depth; d >= 1; d-- {                           // Tiefe: dunkle Bronze, nach vorn heller
		f := float32(d) / float32(depth)
		tint(float64(d), float64(d), 0.42-0.18*f, 0.26-0.13*f, 0.04, 1)
	}
	tint(-1, -1, 1, 0.97, 0.80, 0.85) // Lichtkante oben links
	out.DrawImage(front, nil)
	mask.Deallocate()
	front.Deallocate()
	gimg.Deallocate()
	return out
}

// buildBrand setzt Logo und Programmnamen zu einem Bild zusammen.
func (g *game) buildBrand() *ebiten.Image {
	src, err := text.NewGoTextFaceSource(bytesReader(serifBoldTTF))
	if err != nil {
		return nil
	}
	logo := goldText(logo, &text.GoTextFace{Source: src, Size: g.top * 1.05}, 4, 1)
	name := goldText("Medusa Commander 2.0", &text.GoTextFace{Source: src, Size: g.top * 0.62}, 2, 1.4) // Schriftzug 40 % breiter gezogen
	lw, lh := logo.Bounds().Dx(), logo.Bounds().Dy()
	nw, nh := name.Bounds().Dx(), name.Bounds().Dy()
	gap := int(g.cellW * 0.4)
	out := ebiten.NewImage(lw+gap+nw, max(lh, nh))
	out.DrawImage(logo, nil)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(lw+gap), float64(max(lh, nh)-nh)/2+float64(lh-nh)*0.06)
	out.DrawImage(name, op)
	logo.Deallocate()
	name.Deallocate()
	return out
}

// drawHeader zeichnet die Kopfzeile: dunkles Band, feine Goldlinie und in der
// Mitte das Psi-Logo mit dem Programmnamen.
func (g *game) drawHeader(screen *ebiten.Image) {
	sw := float32(g.w)
	vector.DrawFilledRect(screen, 0, 0, sw, float32(g.top), color.RGBA{3, 6, 5, 200}, false)
	vector.StrokeLine(screen, 0, float32(g.top)-0.5, sw, float32(g.top)-0.5, 1, color.RGBA{150, 110, 40, 150}, false)
	if g.brand == nil {
		g.brand = g.buildBrand()
		if g.brand == nil {
			return
		}
	}
	b := g.brand.Bounds()
	sc := g.top / float64(b.Dy()) * 1.18 // Logo darf leicht über das Band hinausragen
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Scale(sc, sc)
	op.GeoM.Translate(math.Round((float64(g.w)-float64(b.Dx())*sc)/2), (g.top-float64(b.Dy())*sc)/2) // mittig
	op.Filter = ebiten.FilterLinear
	screen.DrawImage(g.brand, op)
	g.drawSignature(screen, float64(b.Dx())*sc)
	if n := app.BgNotice(); n != "" {
		g.drawNotice(screen, n, (float64(g.w)-float64(b.Dx())*sc)/2)
	} else if s := app.BuildStamp(); float64(g.w) > 80*g.cellW { // Stand links, damit man sieht, welche Version läuft
		g.txt(screen, "Stand "+s, g.cellW*1.2, (g.top-g.cellH)/2, color.RGBA{110, 130, 115, 255})
	}
}

// drawNotice zeigt links in der Kopfzeile, für wen die Grafik gerade ruht. n beginnt mit
// der längsten Fassung, genommen wird die erste, die bis right passt.
func (g *game) drawNotice(screen *ebiten.Image, n string, right float64) {
	x := g.cellW * 2.2
	l := strings.Split(n, "\n")
	s := l[len(l)-1]
	for _, t := range l {
		if x+float64(utf8.RuneCountInString(t)+1)*g.cellW < right {
			s = t
			break
		}
	}
	vector.DrawFilledCircle(screen, float32(g.cellW*1.3), float32(g.top/2), float32(g.cellH*0.2), hudFill, true)
	g.txt(screen, s, x, (g.top-g.cellH)/2, hudFill)
}

// drawSignature setzt die Signatur rechts in die Kopfzeile, Zeichen für Zeichen
// mit Verlauf grün -> gold. Ist das Fenster zu schmal, entfällt sie.
func (g *game) drawSignature(screen *ebiten.Image, brandW float64) {
	sig, from, to := app.Signature()
	rs := []rune(sig)
	w := float64(len(rs)) * g.cellW
	x := float64(g.w) - w - g.cellW*1.2
	g.sigX = 0
	if x < (float64(g.w)+brandW)/2+g.cellW*2 { // würde in Logo/Namen laufen
		return
	}
	g.sigX = x
	y := (g.top - g.cellH) / 2
	for i, r := range rs {
		t := float32(i) / float32(len(rs)-1)
		op := &text.DrawOptions{}
		op.GeoM.Translate(x+float64(i)*g.cellW, y)
		op.ColorScale.SetR((float32(from[0]) + (float32(to[0])-float32(from[0]))*t) / 255)
		op.ColorScale.SetG((float32(from[1]) + (float32(to[1])-float32(from[1]))*t) / 255)
		op.ColorScale.SetB((float32(from[2]) + (float32(to[2])-float32(from[2]))*t) / 255)
		text.Draw(screen, string(r), g.face, op)
	}
}
