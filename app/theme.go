package app

import "medusa2/tcl"

type rgb [3]float64

func (c rgb) mix(o rgb, t float64) rgb {
	for i := range c {
		c[i] += (o[i] - c[i]) * t
	}
	return c
}
func (c rgb) add(o rgb) rgb       { return rgb{c[0] + o[0], c[1] + o[1], c[2] + o[2]} }
func (c rgb) scale(f float64) rgb { return rgb{c[0] * f, c[1] * f, c[2] * f} }
func (c rgb) color() tcl.Color {
	return tcl.NewRGBColor(int32(c[0]), int32(c[1]), int32(c[2]))
}
func lum(c rgb) float64 { return 0.299*c[0] + 0.587*c[1] + 0.114*c[2] }

// textOn wählt Schwarz oder Weiß, je nachdem, was auf der Hintergrundfarbe
// besser lesbar ist.
func textOn(c tcl.Color) tcl.Color {
	r, g, b := c.RGB()
	if 0.299*float64(r)+0.587*float64(g)+0.114*float64(b) > 140 {
		return colBlack
	}
	return hex(0xF6F6F0)
}

func healthColor(h int) (tcl.Color, bool) {
	switch h {
	case healthGood:
		return colGood, true
	case healthWarn:
		return colWarnBx, true
	case healthCrit:
		return colCrit, true
	}
	return colTitle, false
}

func hex(v int32) tcl.Color { return tcl.NewHexColor(v) }

func rgbOf(c tcl.Color) rgb {
	r, g, b := c.RGB()
	return rgb{float64(r), float64(g), float64(b)}
}

// blend mischt zwei Farben; t=0 ergibt a, t=1 ergibt b.
func blend(a, b tcl.Color, t float64) tcl.Color {
	return rgbOf(a).mix(rgbOf(b), t).color()
}

var (
	colText   = hex(0xB4C4B8)
	colDir    = hex(0xF0F6EE)
	colMark   = hex(0xE8C547)
	colFrame  = hex(0x4F9478)
	colTitle  = hex(0x8FE0B8)
	colDim    = hex(0x71877B)
	colCursor = hex(0x2E8B67)
	colBlack  = hex(0x050807)
	colDlg    = hex(0x15101D)
	colDlgFr  = hex(0x9A7BC8)
	colDlgTx  = hex(0xD8D0E4)
	colRed    = hex(0x5A1420)
	colWarn   = hex(0xFF7A6B)
	colField  = hex(0x2C2140)
	colHidden = hex(0x8A7CB0) // versteckte Dateien
	colSystem = hex(0xC2927A) // Systemdateien
	colGood   = hex(0x2FA03A) // Laufwerk gesund
	colWarnBx = hex(0xCF8A1A) // Laufwerk Warnung
	colCrit   = hex(0xB22222) // Laufwerk kritisch
)
