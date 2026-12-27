package main

import (
	"fmt"
	"image/color"
	"math"

	"medusa2/app"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

var (
	hudBG   = color.RGBA{6, 14, 11, 205}
	hudTrk  = color.RGBA{40, 70, 58, 255}
	hudFill = color.RGBA{90, 220, 150, 255}
	hudKnob = color.RGBA{170, 245, 195, 255}
	hudTxt  = color.RGBA{150, 230, 175, 255}
)

func (g *game) txt(dst *ebiten.Image, s string, x, y float64, c color.RGBA) {
	op := &text.DrawOptions{}
	op.GeoM.Translate(x, y)
	op.ColorScale.SetR(float32(c.R) / 255)
	op.ColorScale.SetG(float32(c.G) / 255)
	op.ColorScale.SetB(float32(c.B) / 255)
	text.Draw(dst, s, g.face, op)
}

func (g *game) drawHUD(screen *ebiten.Image) {
	trackW := 200.0
	rightMargin := 28.0
	infoW := 430.0 // Platz rechts für "100%  820 Würmer  144 FPS  FPS-Limit"
	x0 := float64(g.w) - rightMargin - infoW - trackW
	if x0 < 92 {
		x0 = 92
	}
	yDens := float64(g.h) - g.cellH*2.0
	yDet := float64(g.h) - g.cellH*3.3
	ySpd := float64(g.h) - g.cellH*4.6
	g.trackX, g.trackY, g.trackW = x0, yDens, trackW
	g.trackX2, g.trackY2 = x0, yDet
	g.trackY3 = ySpd
	yTop := ySpd
	if app.BgFace() {
		yTop = float64(g.h) - g.cellH*5.9
	}
	g.trackY4 = yTop
	yShow := ySpd // die oberste Zeile zählt erst, wenn die Leiste schon da ist: Dort liegen sonst Dateien
	if g.hudOn {
		yShow = yTop
	}

	// gemeinsamer Hintergrundkasten (bis kurz vor den rechten Fensterrand)
	boxX := x0 - 84
	boxR := float64(g.w) - 12

	// Standardmäßig ausgeblendet: nur zeigen, wenn die Maus über der Leiste ist
	// (oder während man an einem Regler zieht).
	mx, my := ebiten.CursorPosition()
	// Zone endet oberhalb der F-Tasten-Menüzeile unten – dort bleibt es unsichtbar.
	hovering := float64(mx) >= boxX-24 && float64(mx) <= boxR+8 &&
		float64(my) >= yShow-g.cellH*1.1 && float64(my) <= yDens+g.cellH*0.7
	if app.HudBlocked(int(float64(mx)/g.cellW), int((float64(my)-g.top)/g.cellH)) { // Menü, Fenster oder Warteschlange davor
		hovering = false
	}
	g.hudOn = hovering || g.dragging()
	if !g.hudOn {
		return
	}
	vector.DrawFilledRect(screen, float32(boxX), float32(yTop-g.cellH*0.55),
		float32(boxR-boxX), float32(yDens-yTop+g.cellH*1.1), hudBG, false)

	// Gesicht-Regler: wie weit vorn es zwischen den Tentakeln steht
	if app.BgFace() {
		g.txt(screen, "Gesicht", x0-80, yTop-g.cellH*0.45, hudTxt)
		vector.StrokeLine(screen, float32(x0), float32(yTop), float32(x0+trackW), float32(yTop), 3, hudTrk, true)
		fkx := x0 + g.faceFrac*trackW
		vector.StrokeLine(screen, float32(x0), float32(yTop), float32(fkx), float32(yTop), 3, hudFill, true)
		vector.DrawFilledCircle(screen, float32(fkx), float32(yTop), 7, hudKnob, true)
		where := "zwischen den Tentakeln"
		if g.faceFrac < 0.02 {
			where = "hinter allen Tentakeln"
		} else if g.faceFrac > 0.98 {
			where = "vor allen Tentakeln"
		}
		g.txt(screen, fmt.Sprintf("%3.0f%%  %s", g.faceFrac*100, where), x0+trackW+16, yTop-g.cellH*0.45, hudTxt)
	}

	// Tempo-Regler (Animationsgeschwindigkeit)
	g.txt(screen, "Tempo", x0-76, ySpd-g.cellH*0.45, hudTxt)
	vector.StrokeLine(screen, float32(x0), float32(ySpd), float32(x0+trackW), float32(ySpd), 3, hudTrk, true)
	skx := x0 + g.spdFrac*trackW
	vector.StrokeLine(screen, float32(x0), float32(ySpd), float32(skx), float32(ySpd), 3, hudFill, true)
	vector.DrawFilledCircle(screen, float32(skx), float32(ySpd), 7, hudKnob, true)
	g.txt(screen, fmt.Sprintf("%.1fx", 0.2*math.Pow(15, g.spdFrac)), x0+trackW+16, ySpd-g.cellH*0.45, hudTxt)

	// Detail-Regler (Härchen)
	g.txt(screen, "Detail", x0-76, yDet-g.cellH*0.45, hudTxt)
	vector.StrokeLine(screen, float32(x0), float32(yDet), float32(x0+trackW), float32(yDet), 3, hudTrk, true)
	dkx := x0 + g.detFrac*trackW
	vector.StrokeLine(screen, float32(x0), float32(yDet), float32(dkx), float32(yDet), 3, hudFill, true)
	vector.DrawFilledCircle(screen, float32(dkx), float32(yDet), 7, hudKnob, true)
	// In der Stufe „wenig Details" arbeitet der Regler auf ein Drittel des vollen
	// Bereichs (ganz rechts = 33 %); angezeigt wird der wirksame Wert.
	det := fmt.Sprintf("%3.0f%%  fein", g.detFrac*100)
	if app.BgQuality() == app.BgLow {
		det = fmt.Sprintf("%3.0f%%  fein (1/3)", g.detFrac*100/3)
	}
	g.txt(screen, det, x0+trackW+16, yDet-g.cellH*0.45, hudTxt)

	// Dichte-Regler (folgt direkt dem Regler, kein automatisches Nachregeln)
	g.txt(screen, "Dichte", x0-76, yDens-g.cellH*0.45, hudTxt)
	vector.StrokeLine(screen, float32(x0), float32(yDens), float32(x0+trackW), float32(yDens), 3, hudTrk, true)
	rx := x0 + g.densFrac*trackW
	vector.StrokeLine(screen, float32(x0), float32(yDens), float32(rx), float32(yDens), 3, hudFill, true)
	vector.DrawFilledCircle(screen, float32(rx), float32(yDens), 7, hudKnob, true)
	worms := "3D aus"
	if g.nest != nil {
		worms = fmt.Sprintf("%d Würmer", g.nest.vis())
	}
	info := fmt.Sprintf("%3.0f%%  %s  %2.0f FPS", g.densFrac*100, worms, ebiten.ActualFPS())
	g.txt(screen, info, x0+trackW+16, yDens-g.cellH*0.45, hudTxt)
}

func (g *game) onSlider(mx, my int) bool {
	return float64(mx) >= g.trackX-12 && float64(mx) <= g.trackX+g.trackW+12 &&
		float64(my) >= g.trackY-13 && float64(my) <= g.trackY+13
}
func (g *game) onSlider2(mx, my int) bool {
	return float64(mx) >= g.trackX2-12 && float64(mx) <= g.trackX2+g.trackW+12 &&
		float64(my) >= g.trackY2-13 && float64(my) <= g.trackY2+13
}
func (g *game) onSlider3(mx, my int) bool {
	return float64(mx) >= g.trackX2-12 && float64(mx) <= g.trackX2+g.trackW+12 &&
		float64(my) >= g.trackY3-13 && float64(my) <= g.trackY3+13
}
func (g *game) onSlider4(mx, my int) bool {
	return app.BgFace() && float64(mx) >= g.trackX2-12 && float64(mx) <= g.trackX2+g.trackW+12 &&
		float64(my) >= g.trackY4-13 && float64(my) <= g.trackY4+13
}

func (g *game) dragging() bool { return g.densDrag || g.detDrag || g.spdDrag || g.faceDrag }
