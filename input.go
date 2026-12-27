package main

import (
	"unicode"

	"medusa2/app"
	"medusa2/tcl"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
)

func mods() tcl.ModMask {
	var m tcl.ModMask
	if ebiten.IsKeyPressed(ebiten.KeyControlLeft) || ebiten.IsKeyPressed(ebiten.KeyControlRight) {
		m |= tcl.ModCtrl
	}
	if ebiten.IsKeyPressed(ebiten.KeyShiftLeft) || ebiten.IsKeyPressed(ebiten.KeyShiftRight) {
		m |= tcl.ModShift
	}
	if ebiten.IsKeyPressed(ebiten.KeyAltLeft) || ebiten.IsKeyPressed(ebiten.KeyAltRight) {
		m |= tcl.ModAlt
	}
	return m
}

var special = map[ebiten.Key]tcl.Key{
	ebiten.KeyEnter: tcl.KeyEnter, ebiten.KeyNumpadEnter: tcl.KeyEnter,
	ebiten.KeyEscape: tcl.KeyEscape, ebiten.KeyTab: tcl.KeyTab,
	ebiten.KeyBackspace: tcl.KeyBackspace, ebiten.KeyDelete: tcl.KeyDelete,
	ebiten.KeyInsert: tcl.KeyInsert, ebiten.KeyHome: tcl.KeyHome, ebiten.KeyEnd: tcl.KeyEnd,
	ebiten.KeyPageUp: tcl.KeyPgUp, ebiten.KeyPageDown: tcl.KeyPgDn,
	ebiten.KeyArrowUp: tcl.KeyUp, ebiten.KeyArrowDown: tcl.KeyDown,
	ebiten.KeyArrowLeft: tcl.KeyLeft, ebiten.KeyArrowRight: tcl.KeyRight,
	ebiten.KeyF1: tcl.KeyF1, ebiten.KeyF2: tcl.KeyF2, ebiten.KeyF3: tcl.KeyF3,
	ebiten.KeyF4: tcl.KeyF4, ebiten.KeyF5: tcl.KeyF5, ebiten.KeyF6: tcl.KeyF6,
	ebiten.KeyF7: tcl.KeyF7, ebiten.KeyF8: tcl.KeyF8, ebiten.KeyF9: tcl.KeyF9,
	ebiten.KeyF10: tcl.KeyF10, ebiten.KeyF11: tcl.KeyF11, ebiten.KeyF12: tcl.KeyF12,
}

func (g *game) input() {
	m := mods()
	ctrl := m&tcl.ModCtrl != 0
	alt := m&tcl.ModAlt != 0

	// getippte Zeichen (nur ohne Strg/Alt, sonst Doppel-Ereignisse)
	if !ctrl && !alt {
		g.chars = ebiten.AppendInputChars(g.chars[:0])
		for _, r := range g.chars {
			if r >= ' ' {
				g.grid.Push(tcl.NewEventKey(tcl.KeyRune, r, 0))
			}
		}
	}

	// Sondertasten + Strg/Alt-Kombis
	g.keys = inpututil.AppendJustPressedKeys(g.keys[:0])
	for _, k := range g.keys {
		if sk, ok := special[k]; ok {
			g.grid.Push(tcl.NewEventKey(sk, 0, m))
			continue
		}
		if k >= ebiten.KeyA && k <= ebiten.KeyZ {
			letter := rune('A' + (k - ebiten.KeyA))
			switch {
			case ctrl:
				g.grid.Push(tcl.NewEventKey(tcl.Key(1+(letter-'A')), 0, tcl.ModCtrl))
			case alt:
				g.grid.Push(tcl.NewEventKey(tcl.KeyRune, unicode.ToLower(letter), tcl.ModAlt))
			}
		}
	}

	// Maus
	mx, my := ebiten.CursorPosition()
	cx, cy := int(float64(mx)/g.cellW), int((float64(my)-g.top)/g.cellH)
	if grip := app.Grip() && !g.hudOn; grip != g.grip {
		g.grip = grip
		ebiten.SetCursorShape(map[bool]ebiten.CursorShapeType{false: ebiten.CursorShapeDefault, true: ebiten.CursorShapeEWResize}[grip])
	}
	inHeader := float64(my) < g.top // Kopfzeile: gehört nicht zum Raster
	left := ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft)
	if inHeader && g.sigX > 0 && float64(mx) >= g.sigX && inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		app.MedusaSound() // Osterei
	}
	clampF := func(v float64) float64 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return v
	}
	// Regler zuerst (verschlucken die Mausereignisse fürs Raster)
	if left && g.hudOn && (g.faceDrag || !g.dragging() && g.onSlider4(mx, my)) {
		g.faceDrag = true
		g.faceFrac = clampF((float64(mx) - g.trackX2) / g.trackW)
		g.lastMX, g.lastMY, g.lastBtn = cx, cy, tcl.Button1
		return
	}
	if left && g.hudOn && (g.spdDrag || (!g.densDrag && !g.detDrag && g.onSlider3(mx, my))) {
		g.spdDrag = true
		g.spdFrac = clampF((float64(mx) - g.trackX2) / g.trackW)
		g.lastMX, g.lastMY, g.lastBtn = cx, cy, tcl.Button1
		return
	}
	if left && g.hudOn && (g.detDrag || (!g.densDrag && !g.spdDrag && g.onSlider2(mx, my))) {
		g.detDrag = true
		g.detFrac = clampF((float64(mx) - g.trackX2) / g.trackW)
		g.lastMX, g.lastMY, g.lastBtn = cx, cy, tcl.Button1
		return
	}
	if left && g.hudOn && (g.densDrag || g.onSlider(mx, my)) {
		g.densDrag = true
		g.densFrac = clampF((float64(mx) - g.trackX) / g.trackW)
		g.lastMX, g.lastMY, g.lastBtn = cx, cy, tcl.Button1
		return
	}
	if !left {
		if g.faceDrag {
			g.faceDrag = false
			go app.SaveFaceDepth(g.faceFrac)
		}
		g.densDrag = false
		g.detDrag = false
		g.spdDrag = false
	}
	var btn tcl.ButtonMask
	if left && !inHeader {
		btn |= tcl.Button1
	}
	if ebiten.IsMouseButtonPressed(ebiten.MouseButtonRight) && !inHeader {
		btn |= tcl.Button2
	}
	if ebiten.IsMouseButtonPressed(ebiten.MouseButtonMiddle) && !inHeader {
		btn |= tcl.Button3
	}
	if inHeader {
		cy = 0
	}
	if cx != g.lastMX || cy != g.lastMY || btn != g.lastBtn {
		g.grid.Push(tcl.NewEventMouse(cx, cy, btn, m))
		g.lastMX, g.lastMY, g.lastBtn = cx, cy, btn
	}
	if _, wy := ebiten.Wheel(); wy != 0 {
		wb := tcl.WheelUp
		if wy < 0 {
			wb = tcl.WheelDown
		}
		g.grid.Push(tcl.NewEventMouse(cx, cy, wb, m))
	}
}
