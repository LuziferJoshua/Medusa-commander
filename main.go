package main

import (
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"time"

	"medusa2/app"
	"medusa2/tcl"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

//go:embed assets/mono.ttf
var monoTTF []byte

//go:embed assets/medusa.png
var iconPNG []byte

type game struct {
	sigX                   float64 // ab hier steht die Signatur (0 = nicht zu sehen)
	grid                   *tcl.Grid
	face                   *text.GoTextFace
	src                    *text.GoTextFaceSource
	cellW                  float64
	cellH                  float64
	top                    float64 // Höhe der Kopfzeile (Logo + Programmname) über dem Raster
	brand                  *ebiten.Image
	vidImg                 *ebiten.Image // Textur der Video-Voransicht
	vidSeq                 int
	vidPath                string
	asc                    float64
	nest                   *nest
	face3D                 *ebiten.Image // Medusa-Gesicht hinter den Tentakeln
	faceOn                 bool
	aiFree                 bool // eine KI rechnet, der Grafikspeicher ist hergegeben
	last                   time.Time
	w, h                   int
	cells                  []tcl.Cell
	lastMX                 int
	lastMY                 int
	lastBtn                tcl.ButtonMask
	done                   bool
	chars                  []rune
	keys                   []ebiten.Key
	densFrac               float64 // vom Regler gewünschte Dichte 0..1
	densCap                float64 // von der Echtzeit-Leistung erlaubte Höchstdichte
	densDrag               bool
	tileTex                map[string]*tileTex // Bilder der großen Symbole
	hudOn                  bool                // Regler-Leiste ist gerade zu sehen (nur dann bedienbar)
	detFrac                float64             // Detail-Regler (Härchen) 0..1
	detDrag                bool
	spdFrac                float64 // Tempo-Regler 0..1
	spdDrag                bool
	faceFrac               float64 // Gesicht-Regler: 0 = hinter allen Tentakeln, 1 = davor
	faceDrag               bool
	faceWork               float64 // 0..1: Medusa arbeitet, das Gesicht tritt vor und die Augen leuchten
	eyeT                   float64 // Takt des Leuchtens in Sekunden
	eyeGlow                *ebiten.Image
	trackX, trackY, trackW float64
	trackX2, trackY2       float64
	trackY3, trackY4       float64
	forceDens              float64
	forceDet               float64
	bgImg                  *ebiten.Image // Standbild: die Aufnahme der Würmer in voller Qualität
	liveUntil              time.Time     // Standbild: bis dahin live laufen und neu aufnehmen (nach Reglerzug)
	shown                  drawSig       // was im letzten Bild zu sehen war (Standbild: nur bei Änderung zeichnen)
	lastCells              []tcl.Cell
	prevCache              map[string]*ebiten.Image
	spinTex                *ebiten.Image // 3D-Modell, das sich dreht
	spinSeq                int
	docTex                 tileTex
	title                  string
	startHid               bool
	hidDone                bool
	closeHooked            bool
	narrowed               map[narrowKey]*ebiten.Image // gestauchte Texte
	grip                   bool                        // Mauszeiger ist gerade ↔
	frames                 int
}

func (g *game) Update() error {
	if app.Done() {
		return ebiten.Termination
	}
	g.frames++
	app.Focused.Store(ebiten.IsFocused())
	if !g.closeHooked { // sobald das Fenster existiert: WM_CLOSE abfangen (X -> Tray)
		g.closeHooked = winInstallClose(g.title)
	}
	if winCloseToTray() && ebiten.IsWindowBeingClosed() { // X, bevor das Abfangen oben aktiv war
		winHide(g.title)
	}
	if winIsHidden() { // ins Tray versteckt: nichts animieren/zeichnen (GPU ruht)
		g.hidDone = true
		g.last = time.Now()
		return nil
	}
	if g.hidDone { // wieder geöffnet: auf jeden Fall neu zeichnen
		g.hidDone, g.startHid = false, false
		g.shown = drawSig{}
		ebiten.SetWindowVisible(true)
	}
	now := time.Now()
	dt := now.Sub(g.last).Seconds()
	g.last = now
	if dt > 0.1 {
		dt = 0.1
	}
	bgq := app.BgQuality()
	if fps := ebiten.ActualFPS(); bgq != app.BgStill && ebiten.IsFocused() && !ebiten.IsWindowMinimized() && g.frames > 300 {
		app.BgFrames(max(fps, 0.1))
	} else { // verdeckt oder im Hintergrund bremst Windows selbst
		app.BgFrames(0)
	}
	if g.dragging() {
		g.liveUntil = now.Add(1200 * time.Millisecond) // Standbild: kurz live laufen lassen, dann neu aufnehmen
	}
	work := 0.0
	if app.Active() > 0 && bgq != app.BgStill {
		work = 1
	}
	g.faceWork += (work - g.faceWork) * math.Min(1, dt*1.2)
	if bgq == app.BgStill { // ins Standbild kommt es ruhig
		g.faceWork = 0
	}
	g.eyeT += dt
	if g.nest != nil {
		g.nest.whip = g.faceWork
	}
	if g.nest != nil {
		target := 0.35
		if app.Active() > 0 {
			target = 2.2 // sie kriechen schneller, dazu peitschen die Schwänze (whip)
		} else if g.dragging() {
			target = 1.6 // leicht nervös, während man an einem Regler zieht
		}
		g.nest.agitation += (target - g.nest.agitation) * math.Min(1, dt*2.5)
		if g.forceDet >= 0 {
			g.detFrac = g.forceDet
		}
		g.nest.SetDetail(g.detFrac)
		g.nest.SetSpeed(g.spdFrac)
		// Dichte folgt direkt dem Regler. KEIN automatisches Nachregeln (das
		// pendelte bei hoher Anzahl). Zu langsam? ebiten überspringt Frames
		// (Frame-Skipping), die Animation bleibt dabei zeitrichtig.
		applied := g.densFrac
		if g.forceDens > 0 {
			applied = g.forceDens
		}
		g.nest.SetDensity(applied)
		// Standbild: die Würmer bewegen sich nicht mehr – außer kurz nach einer
		// Reglerbewegung, dann wird ein neues Standbild aufgenommen.
		frozen := bgq == app.BgStill && !g.live()
		if !frozen {
			g.nest.step(dt)
		}
	}
	g.input()
	return nil
}

func (g *game) Draw(screen *ebiten.Image) {
	if winIsHidden() { // versteckt: nichts zeichnen (keine GPU-Last)
		return
	}
	sw, sh := screen.Bounds().Dx(), screen.Bounds().Dy()
	cols := int(float64(sw) / g.cellW)
	rows := int((float64(sh) - g.top) / g.cellH) // oben die Kopfzeile mit Logo
	if cols < 20 {
		cols = 20
	}
	if rows < 10 {
		rows = 10
	}
	if g.w != sw || g.h != sh {
		g.w, g.h = sw, sh
		g.grid.Resize(cols, rows)
		g.nest = nil  // die Würmer werden bei Bedarf in der neuen Größe angelegt
		g.dropStill() // im Standbild: gespeichertes Bild neu laden
	}
	gw, gh, cx, cy := g.grid.Snapshot2(&g.cells)
	q := app.BgQuality()
	if g.unchanged(gw, gh, cx, cy, sw, sh, q) && q == app.BgStill && g.bgImg != nil && !g.live() {
		// Standbild und nichts hat sich geändert: gar nicht zeichnen. ebiten zeigt
		// dann das letzte Bild weiter an und hört nach wenigen Bildern auf, neu
		// auszugeben – die Grafikkarte hat praktisch nichts mehr zu tun.
		return
	}
	g.drawBackground(screen, q, sw, sh)

	g.drawTiles(screen, gw, gh)

	// Hintergründe. Normal halbtransparent (die Würmer scheinen durch), aber
	// Blockzeichen (Bildvorschau, ▀ usw.) deckend, damit das Bild stimmt.
	quad := func(v *[]ebiten.Vertex, i *[]uint16, x0, y0, x1, y1 float32, r, gg, b, a float32) {
		base := uint16(len(*v))
		c := func(px, py float32) ebiten.Vertex {
			return ebiten.Vertex{DstX: px, DstY: py, SrcX: 1, SrcY: 1,
				ColorR: r * a, ColorG: gg * a, ColorB: b * a, ColorA: a}
		}
		*v = append(*v, c(x0, y0), c(x1, y0), c(x0, y1), c(x1, y1))
		*i = append(*i, base, base+1, base+2, base+1, base+2, base+3)
	}
	var bgv, fgv []ebiten.Vertex
	var bgi, fgi []uint16
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			c := g.cells[y*gw+x]
			bx0 := float32(float64(x) * g.cellW)
			by0 := float32(g.top + float64(y)*g.cellH)
			bx1 := float32(float64(x+1) * g.cellW)
			by1 := float32(g.top + float64(y+1)*g.cellH)
			fx0, fy0, fx1, fy1, shade, isBlk := blockRegion(c.Ru)
			if isBlk {
				// Deckender Hintergrund (unterer Bildpunkt), dann Blockfläche (oberer).
				br, bg, bb := int32(0), int32(0), int32(0)
				if c.St.Bg.Valid() {
					br, bg, bb = c.St.Bg.RGB()
				}
				quad(&bgv, &bgi, bx0, by0, bx1, by1, float32(br)/255, float32(bg)/255, float32(bb)/255, 1)
				fr, fgc, fb := c.St.Fg.RGB()
				quad(&fgv, &fgi,
					bx0+float32(fx0)*(bx1-bx0), by0+float32(fy0)*(by1-by0),
					bx0+float32(fx1)*(bx1-bx0), by0+float32(fy1)*(by1-by0),
					float32(fr)/255, float32(fgc)/255, float32(fb)/255, float32(shade))
				continue
			}
			if !c.St.Bg.Valid() {
				continue
			}
			r, gg, b := c.St.Bg.RGB()
			lum := (0.3*float64(r) + 0.6*float64(gg) + 0.1*float64(b)) / 255
			a := float32(0.42 + 0.95*lum)
			if a > 1 {
				a = 1
			}
			quad(&bgv, &bgi, bx0, by0, bx1, by1, float32(r)/255, float32(gg)/255, float32(b)/255, a)
		}
	}
	if len(bgi) > 0 {
		screen.DrawTriangles(bgv, bgi, whiteImg, &ebiten.DrawTrianglesOptions{})
	}
	if len(fgi) > 0 {
		screen.DrawTriangles(fgv, fgi, whiteImg, &ebiten.DrawTrianglesOptions{})
	}
	// Glyphen (Blockzeichen werden schon als Flächen gezeichnet -> überspringen)
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			c := g.cells[y*gw+x]
			if c.Span != "" {
				x = g.drawSpan(screen, x, y, gw) - 1
				continue
			}
			if c.Ru == 0 || c.Ru == ' ' || c.Ru == app.TileRune {
				continue
			}
			if _, _, _, _, _, isBlk := blockRegion(c.Ru); isBlk {
				continue
			}
			r, gg, b := c.St.Fg.RGB()
			op := &text.DrawOptions{}
			op.GeoM.Translate(float64(x)*g.cellW, g.top+float64(y)*g.cellH)
			op.ColorScale.SetR(float32(r) / 255)
			op.ColorScale.SetG(float32(gg) / 255)
			op.ColorScale.SetB(float32(b) / 255)
			text.Draw(screen, string(c.Ru), g.face, op)
		}
	}
	// Cursor
	if cx >= 0 && cy >= 0 {
		vector.StrokeRect(screen, float32(float64(cx)*g.cellW), float32(g.top+float64(cy)*g.cellH),
			float32(g.cellW), float32(g.cellH), 1.5, color.RGBA{140, 230, 160, 255}, false)
	}
	g.drawPreview(screen)
	g.drawHeader(screen)
	g.drawHUD(screen)
}

// blockRegion liefert für Blockzeichen die Teilfläche der Zelle (als Bruchteile)
// und die Deckkraft der Vordergrundfarbe. So werden sie als exakte, deckende
// Flächen gezeichnet statt als Schrift-Glyph – nötig für eine korrekte
// Bildvorschau (Halbblock ▀ = oben Vorder-, unten Hintergrundfarbe).
func blockRegion(r rune) (x0, y0, x1, y1, shade float64, ok bool) {
	switch r {
	case '█':
		return 0, 0, 1, 1, 1, true
	case '▀':
		return 0, 0, 1, 0.5, 1, true
	case '▄':
		return 0, 0.5, 1, 1, 1, true
	case '▌':
		return 0, 0, 0.5, 1, 1, true
	case '▐':
		return 0.5, 0, 1, 1, 1, true
	case '▁':
		return 0, 0.875, 1, 1, 1, true
	case '▂':
		return 0, 0.75, 1, 1, 1, true
	case '▃':
		return 0, 0.625, 1, 1, 1, true
	case '▅':
		return 0, 0.375, 1, 1, 1, true
	case '▆':
		return 0, 0.25, 1, 1, 1, true
	case '▇':
		return 0, 0.125, 1, 1, 1, true
	case '░':
		return 0, 0, 1, 1, 0.25, true
	case '▒':
		return 0, 0, 1, 1, 0.5, true
	case '▓':
		return 0, 0, 1, 1, 0.75, true
	}
	return 0, 0, 0, 0, 0, false
}

func (g *game) Layout(w, h int) (int, int) { return w, h }

var whiteImg = ebiten.NewImage(3, 3)

func main() {
	if maybeRunSetupCLI() { // Setup/Uninstaller: nur Registry-Aufgabe, kein Fenster
		return
	}
	const title = "Medusa Commander 2.0 — powered by Lucifer Joshua — I Am!"
	winElevate(title) // immer als Administrator (USB-Neustart, Leserechte, Defender)
	whiteImg.Fill(color.White)
	src, err := text.NewGoTextFaceSource(bytesReader(monoTTF))
	if err != nil {
		panic(err)
	}
	size := 19.0
	face := &text.GoTextFace{Source: src, Size: size}
	m := face.Metrics()
	cw, _ := text.Measure("M", face, 0)
	g := &game{
		grid:  tcl.New(120, 40),
		src:   src,
		face:  face,
		cellW: cw,
		cellH: m.HAscent + m.HDescent + m.HLineGap,
		top:   math.Round((m.HAscent + m.HDescent + m.HLineGap) * 1.7),
		asc:   m.HAscent,
		last:  time.Now(),
	}
	g.cells = make([]tcl.Cell, 120*40)
	// Startwerte der Regler: Dichte 100 %, Detail 4 %, Tempo ≈ 0,3x
	g.densFrac, g.detFrac, g.spdFrac, g.faceFrac = 1.0, 0.04, 0.15, app.FaceDepth()
	g.title = title
	winSingleInstance(title) // nur eine Instanz: zweite zeigt die vorhandene und endet
	app.CrashLog()
	if v := os.Getenv("MEDUSA_DENSITY"); v != "" {
		var pct float64
		fmt.Sscanf(v, "%f", &pct)
		g.forceDens = pct / 100
	}
	g.forceDet = -1
	if v := os.Getenv("MEDUSA_DETAIL"); v != "" {
		var pct float64
		fmt.Sscanf(v, "%f", &pct)
		g.forceDet = pct / 100
	}
	g.startHid = winStartHidden()
	if g.startHid { // per Autostart (/tray): Das Fenster gar nicht erst zeigen, nur das Symbol
		winMarkHidden()
		ebiten.SetWindowVisible(false)
	}
	go app.Run(g.grid)
	ebiten.SetWindowSize(1200, 740)
	ebiten.SetWindowTitle(title)
	if ic, err := png.Decode(bytesReader(iconPNG)); err == nil {
		ebiten.SetWindowIcon([]image.Image{ic}) // Medusa-Kopf in Titelleiste/Taskleiste
	}
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	// WICHTIG: auch ohne Fokus weiterlaufen – sonst zeigt ein gerade erst (aus dem
	// Tray/per Verknüpfung) eingeblendetes, noch nicht fokussiertes Fenster Schwarz,
	// weil ebiten nicht rendert. Die GPU-Ruhe im Tray steuert winIsHidden() selbst.
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowClosingHandled(winCloseToTray()) // auch beim Start nie ganz beenden, nur verstecken
	// Draw malt jedes Bild selbst komplett (Fill). So darf es im Standbild ein
	// Bild auch auslassen, ohne dass der Schirm schwarz wird.
	ebiten.SetScreenClearedEveryFrame(false)
	app.CrashStep("Tray und Fenster")
	winInit(title) // Tray-Symbol, Autostart, Explorer-Integration
	if err := ebiten.RunGame(g); err != nil {
		panic(err)
	}
	app.CrashDone()
}
