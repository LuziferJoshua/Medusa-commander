package app

import (
	"image"
	"image/color"
	"math"
	"slices"

	"golang.org/x/image/math/fixed"
)

// Die Zeichenfläche für die Miniaturen: geglättete Linien und gefüllte Flächen.

type craftCanvas struct {
	img  *image.RGBA
	w, h int
}

func fixedOf(n int) fixed.Int26_6 { return fixed.I(n) }

func newCraftCanvas(w, h int, bg color.RGBA) *craftCanvas {
	c := &craftCanvas{image.NewRGBA(image.Rect(0, 0, w, h)), w, h}
	for i := 0; i < len(c.img.Pix); i += 4 {
		c.img.Pix[i], c.img.Pix[i+1], c.img.Pix[i+2], c.img.Pix[i+3] = bg.R, bg.G, bg.B, 255
	}
	return c
}

func (c *craftCanvas) blend(x, y int, col color.RGBA, a float64) {
	if x < 0 || y < 0 || x >= c.w || y >= c.h || a <= 0 {
		return
	}
	p := c.img.Pix[y*c.img.Stride+x*4:]
	k := int(min(a, 1) * 256)
	p[0] = uint8((int(p[0])*(256-k) + int(col.R)*k) >> 8)
	p[1] = uint8((int(p[1])*(256-k) + int(col.G)*k) >> 8)
	p[2] = uint8((int(p[2])*(256-k) + int(col.B)*k) >> 8)
}

// stroke zieht eine Linie der Breite b.
func (c *craftCanvas) stroke(x0, y0, x1, y1, b float64, col color.RGBA) {
	lim := float64(max(c.w, c.h)) * 4
	if !(math.Abs(x0) < lim && math.Abs(y0) < lim && math.Abs(x1) < lim && math.Abs(y1) < lim) {
		return
	}
	if b >= 3 { // dick: mit runden Enden, damit Kurven keine Kerben bekommen
		dx, dy := x1-x0, y1-y0
		l2, r := dx*dx+dy*dy, b/2
		for y := max(int(min(y0, y1)-r-1), 0); y <= min(int(max(y0, y1)+r+1), c.h-1); y++ {
			for x := max(int(min(x0, x1)-r-1), 0); x <= min(int(max(x0, x1)+r+1), c.w-1); x++ {
				px, py := float64(x)+0.5-x0, float64(y)+0.5-y0
				t := 0.0
				if l2 > 0 {
					t = min(max((px*dx+py*dy)/l2, 0), 1)
				}
				c.blend(x, y, col, r+0.5-math.Hypot(px-t*dx, py-t*dy))
			}
		}
		return
	}
	steep := math.Abs(y1-y0) > math.Abs(x1-x0)
	if steep {
		x0, y0, x1, y1 = y0, x0, y1, x1
	}
	if x0 > x1 {
		x0, y0, x1, y1 = x1, y1, x0, y0
	}
	dx, dy := x1-x0, y1-y0
	slope := 0.0
	if dx > 0 {
		slope = dy / dx
	}
	alpha := 1.0
	if b < 1 {
		b, alpha = 1, max(b, 0.15)
	}
	half := b / 2 * math.Sqrt(1+slope*slope)
	for x := int(math.Floor(x0)); x <= int(math.Floor(x1)); x++ {
		part := min(float64(x+1), x1) - max(float64(x), x0) // Enden nur anteilig
		if dx < 1 {
			part = max(part, 0.35)
		}
		mid := min(max(float64(x)+0.5, x0), x1)
		y := y0 + slope*(mid-x0)
		for yy := int(math.Floor(y - half)); yy <= int(math.Floor(y+half)); yy++ {
			cov := min(float64(yy+1), y+half) - max(float64(yy), y-half)
			if steep {
				c.blend(yy, x, col, cov*part*alpha)
			} else {
				c.blend(x, yy, col, cov*part*alpha)
			}
		}
	}
}

// craftPath: Umrisse aus geraden Stücken, Kurven werden gleich zerlegt.
type craftPath [][][2]float64

func (p *craftPath) move(x, y float64) { *p = append(*p, [][2]float64{{x, y}}) }

func (p *craftPath) line(x, y float64) {
	if len(*p) == 0 {
		p.move(x, y)
		return
	}
	l := &(*p)[len(*p)-1]
	*l = append(*l, [2]float64{x, y})
}

func (p craftPath) last() (x, y float64) {
	if len(p) == 0 {
		return 0, 0
	}
	l := p[len(p)-1]
	return l[len(l)-1][0], l[len(l)-1][1]
}

func (p *craftPath) quad(x1, y1, x2, y2 float64, n int) {
	x0, y0 := p.last()
	p.cube(x0+(x1-x0)*2/3, y0+(y1-y0)*2/3, x2+(x1-x2)*2/3, y2+(y1-y2)*2/3, x2, y2, n)
}

func (p *craftPath) cube(x1, y1, x2, y2, x3, y3 float64, n int) {
	x0, y0 := p.last()
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		u := 1 - t
		a, b, c, d := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
		p.line(a*x0+b*x1+c*x2+d*x3, a*y0+b*y1+c*y2+d*y3)
	}
}

// arc: Bogen um cx, cy von a0 über sweep (Bogenmaß).
func (p *craftPath) arc(cx, cy, r, a0, sweep float64) {
	n := max(int(math.Abs(sweep)/(math.Pi/24)), 2)
	for i := 0; i <= n; i++ {
		s, c := math.Sincos(a0 + sweep*float64(i)/float64(n))
		p.line(cx+c*r, cy+s*r)
	}
}

func (p craftPath) bounds() (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, l := range p {
		for _, q := range l {
			x0, y0, x1, y1 = min(x0, q[0]), min(y0, q[1]), max(x1, q[0]), max(y1, q[1])
		}
	}
	return
}

// fill füllt die Umrisse. even: Regel „gerade/ungerade“, sonst nach Drehsinn.
func (c *craftCanvas) fill(p craftPath, col color.RGBA, alpha float64, even bool) {
	const sub = 4
	type edge struct {
		x0, y0, x1, y1 float64
		dir            int
	}
	var es []edge
	for _, l := range p {
		for i := range l {
			a, b := l[i], l[(i+1)%len(l)]
			switch {
			case a[1] < b[1]:
				es = append(es, edge{a[0], a[1], b[0], b[1], 1})
			case a[1] > b[1]:
				es = append(es, edge{b[0], b[1], a[0], a[1], -1})
			}
		}
	}
	if len(es) == 0 {
		return
	}
	slices.SortFunc(es, func(a, b edge) int {
		if a.y0 < b.y0 {
			return -1
		} else if a.y0 > b.y0 {
			return 1
		}
		return 0
	})
	_, top, _, bottom := p.bounds()
	type hit struct {
		x   float64
		dir int
	}
	var on []edge
	var hits []hit
	cov := make([]float64, c.w)
	next := 0
	for y := max(int(top), 0); y < c.h && float64(y) <= bottom; y++ {
		lo, hi := c.w, -1
		for s := range sub {
			at := float64(y) + (float64(s)+0.5)/sub
			for next < len(es) && es[next].y0 <= at {
				on = append(on, es[next])
				next++
			}
			on = slices.DeleteFunc(on, func(e edge) bool { return e.y1 <= at })
			hits = hits[:0]
			for _, e := range on {
				hits = append(hits, hit{e.x0 + (e.x1-e.x0)*(at-e.y0)/(e.y1-e.y0), e.dir})
			}
			slices.SortFunc(hits, func(a, b hit) int {
				if a.x < b.x {
					return -1
				} else if a.x > b.x {
					return 1
				}
				return 0
			})
			wind := 0
			for i := 0; i+1 < len(hits); i++ {
				if even {
					wind ^= 1
				} else {
					wind += hits[i].dir
				}
				if wind == 0 {
					continue
				}
				a, b := max(hits[i].x, 0), min(hits[i+1].x, float64(c.w))
				if b <= a {
					continue
				}
				x0, x1 := int(a), min(int(b), c.w-1)
				lo, hi = min(lo, x0), max(hi, x1)
				if x0 == x1 {
					cov[x0] += (b - a) / sub
					continue
				}
				cov[x0] += (float64(x0+1) - a) / sub
				for x := x0 + 1; x < x1; x++ {
					cov[x] += 1.0 / sub
				}
				cov[x1] += (b - float64(x1)) / sub
			}
		}
		for x := lo; x <= hi; x++ {
			c.blend(x, y, col, cov[x]*alpha)
			cov[x] = 0
		}
	}
}

// craftLine: ein Linienzug einer Zeichnung, y zeigt nach oben.
type craftLine struct {
	pts [][2]float32
	col color.RGBA
}

// drawLines passt die Zeichnung ein und zieht sie mit etwa thick Tausendsteln der Bildbreite.
func drawLines(lines []craftLine, px int, bg color.RGBA, thick float64) (image.Image, error) {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, l := range lines {
		if len(l.pts) < 2 {
			continue
		}
		for _, p := range l.pts {
			x, y := float64(p[0]), float64(p[1])
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	w, h := x1-x0, y1-y0
	if !(max(w, h) > 0) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return nil, errDocBad
	}
	px = max(px, 960) // kleiner wird es beim Verkleinern glatt
	cw, ch, k := craftFit(w, h, px)
	c := newCraftCanvas(cw, ch, bg)
	ox, oy := (float64(cw)-w*k)/2-x0*k, (float64(ch)+h*k)/2+y0*k
	b := float64(px) * thick / 1000
	for _, l := range lines {
		for i := 1; i < len(l.pts); i++ {
			p, q := l.pts[i-1], l.pts[i]
			c.stroke(ox+float64(p[0])*k, oy-float64(p[1])*k, ox+float64(q[0])*k, oy-float64(q[1])*k, b, l.col)
		}
	}
	return c.img, nil
}

// craftFit: Bildgröße und Maßstab für etwas mit den Maßen w×h, ringsum bleibt ein Rand.
// Sehr schmale Zeichnungen bekommen mehr Fläche, sonst sieht man nur einen Strich.
func craftFit(w, h float64, px int) (cw, ch int, k float64) {
	k = float64(px) * 0.92 / max(w, h)
	pad := float64(px) * 0.08
	cw = clamp(int(max(w*k+pad, float64(px)*0.4)), 1, px)
	ch = clamp(int(max(h*k+pad, float64(px)*0.4)), 1, px)
	return
}
