package main

import (
	"runtime"
	"runtime/debug"
	_ "unsafe" // für go:linkname

	"github.com/hajimehoshi/ebiten/v2"
)

// Ebitengine legt für die Kantenglättung Zwischenbilder an, die doppelt so breit und
// hoch sind wie das Fenster, und behält sie für immer: bei 4K über 130 MB auf der
// Grafikkarte. Von außen kommt man nur so heran. Losgelassen sind sie weiter benutzbar,
// beim nächsten Zeichnen entstehen sie neu.
//
//go:linkname aaBuffer1 github.com/hajimehoshi/ebiten/v2.offscreenImage1
var aaBuffer1 *ebiten.Image

//go:linkname aaBuffer2 github.com/hajimehoshi/ebiten/v2.offscreenImage2
var aaBuffer2 *ebiten.Image

//go:linkname aaBuffer3 github.com/hajimehoshi/ebiten/v2.stencilBufferImage
var aaBuffer3 *ebiten.Image

// freeForAI gibt her, was nur die Animation braucht. Die Würmer selbst bleiben, wo sie
// sind, und laufen danach weiter.
func (g *game) freeForAI() {
	for _, i := range []*ebiten.Image{aaBuffer1, aaBuffer2, aaBuffer3} {
		if i != nil {
			i.Deallocate()
		}
	}
	if g.nest != nil {
		g.nest.vbuf, g.nest.ibuf = nil, nil
	}
	go func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()
}
