package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"medusa2/app"
	"medusa2/tcl"

	"github.com/hajimehoshi/ebiten/v2"
)

var bgColor = color.RGBA{3, 6, 5, 255}

// drawBackground malt den 3D-Hintergrund in der eingestellten Stufe:
//
//	volle Animation – Würmer in voller Qualität, bewegt
//	wenig Details   – dieselben Würmer, Texturen auf ein Drittel, bewegt
//	Standbild       – das 3D ist beendet. Gezeigt wird nur ein Bild, das in voller
//	                  Qualität aufgenommen und gespeichert wurde. Zieht man an einem
//	                  Regler, läuft das 3D kurz an und es wird neu aufgenommen.
func (g *game) drawBackground(screen *ebiten.Image, q, sw, sh int) {
	screen.Fill(bgColor)
	face := app.BgFace()
	draw := func(dst *ebiten.Image) {
		if face {
			g.nest.draw(dst, whiteImg, min(1, g.faceFrac+0.12*g.faceWork), func() { g.drawFace(dst) })
		} else {
			g.nest.draw(dst, whiteImg, 0, nil)
		}
	}
	if face != g.faceOn { // umgeschaltet: Das Standbild dazu ist ein anderes
		g.faceOn = face
		g.dropStill()
	}
	if q != app.BgStill {
		g.dropStill()
		g.aiFree = false
		g.ensureNest(sw, sh)
		g.nest.low = q == app.BgLow
		draw(screen)
		return
	}
	// Läuft das 3D nicht (Programmstart, Fenstergröße geändert), das gespeicherte
	// Bild nehmen. Kommt man aus der Animation, wird stattdessen frisch aufgenommen.
	if g.bgImg == nil && g.nest == nil && !g.live() {
		g.loadStill()
	}
	if g.bgImg == nil || g.live() {
		g.ensureNest(sw, sh)
		g.nest.low = false // die Aufnahme immer in der hohen Stufe
		if g.bgImg == nil || g.bgImg.Bounds().Dx() != sw || g.bgImg.Bounds().Dy() != sh {
			g.dropStill()
			g.bgImg = ebiten.NewImage(sw, sh)
		}
		g.bgImg.Fill(bgColor)
		draw(g.bgImg)
	}
	// Standbild nur wegen Volllast: Die Würmer bleiben stehen und laufen später dort
	// weiter. Nichts speichern, der PC hat gerade genug zu tun.
	if !g.live() && g.nest != nil && !app.BgReduced() {
		g.saveStill()
		g.nest = nil // 3D beenden: keine Würmer mehr im Speicher, nichts wird gerechnet
		go func() {  // den frei gewordenen Speicher sofort an Windows zurückgeben
			runtime.GC()
			debug.FreeOSMemory()
		}()
	}
	if ai := app.BgNotice() != "" && !g.live(); ai != g.aiFree {
		if g.aiFree = ai; ai {
			g.freeForAI()
		}
	}
	op := &ebiten.DrawImageOptions{}
	if b := g.bgImg.Bounds(); b.Dx() != sw || b.Dy() != sh { // gespeichertes Bild anderer Größe
		op.GeoM.Scale(float64(sw)/float64(b.Dx()), float64(sh)/float64(b.Dy()))
		op.Filter = ebiten.FilterLinear
	}
	screen.DrawImage(g.bgImg, op)
}

// live: im Standbild läuft das 3D kurz nach einem Reglerzug für eine neue Aufnahme.
func (g *game) live() bool { return time.Now().Before(g.liveUntil) }

// ensureNest legt die Würmer an, falls sie gerade nicht laufen.
func (g *game) ensureNest(sw, sh int) {
	if g.nest != nil {
		return
	}
	g.nest = newNest(float64(sw), float64(sh), 1)
	g.nest.SetDetail(g.detFrac)
	g.nest.SetSpeed(g.spdFrac)
	g.nest.SetDensity(g.densFrac)
}

// dropStill gibt die Aufnahme frei (Stufe gewechselt oder Fenstergröße geändert).
func (g *game) dropStill() {
	if g.bgImg != nil {
		g.bgImg.Deallocate()
		g.bgImg = nil
	}
}

// saveStill speichert die Aufnahme als PNG (das Kodieren läuft nebenher).
func (g *game) saveStill() {
	b := g.bgImg.Bounds()
	img := image.NewRGBA(b)
	g.bgImg.ReadPixels(img.Pix)
	name := app.StillImagePath(g.faceOn)
	go func() {
		var buf bytes.Buffer
		if png.Encode(&buf, img) == nil {
			tmp := name + ".tmp"
			if os.WriteFile(tmp, buf.Bytes(), 0o644) == nil {
				os.Rename(tmp, name)
			}
		}
	}()
}

// loadStill lädt die zuletzt gespeicherte Aufnahme, falls vorhanden.
func (g *game) loadStill() {
	data, err := os.ReadFile(app.StillImagePath(g.faceOn))
	if err != nil {
		return
	}
	if img, err := png.Decode(bytes.NewReader(data)); err == nil {
		g.bgImg = ebiten.NewImageFromImage(img)
	}
}

// drawSig fasst alles zusammen, was außer den Rasterzellen das Bild bestimmt.
type drawSig struct {
	sw, sh, gw, gh, cx, cy, mx, my, q int
	tiles                             int64
	drag, live, face                  bool
	prevOn                            bool
	prevPath, notice                  string
	px, py, pw, ph                    int
	run                               float64 // Lauftext: so weit ist er gerückt
	vseq                              int     // laufende Video-Voransicht: neues Bild = neu zeichnen
}

// unchanged meldet, ob das Bild genauso aussehen würde wie das zuletzt gezeigte.
// Wird jedes Bild aufgerufen, damit der Vergleich immer aktuell ist.
func (g *game) unchanged(gw, gh, cx, cy, sw, sh, q int) bool {
	mx, my := ebiten.CursorPosition()
	on, path, px, py, pw, ph := app.PreviewState()
	s := drawSig{sw: sw, sh: sh, gw: gw, gh: gh, cx: cx, cy: cy, mx: mx, my: my, q: q,
		drag: g.dragging(), live: g.live() || g.nest != nil, face: app.BgFace(),
		prevOn: on, prevPath: path, notice: app.BgNotice(), px: px, py: py, pw: pw, ph: ph}
	if on && app.IsVideo(path) {
		s.vseq = app.VideoFrame(path, 0, nil)
	}
	if on && app.IsDoc(path) {
		s.vseq = app.SpinFrame(path, 0, nil)
	}
	_, s.tiles = app.Tiles()
	if slices.ContainsFunc(g.cells, func(c tcl.Cell) bool { return c.Run }) {
		s.run = app.RunOffset()
	}
	same := s == g.shown && slices.Equal(g.cells, g.lastCells)
	g.shown = s
	g.lastCells = append(g.lastCells[:0], g.cells...)
	return same
}
