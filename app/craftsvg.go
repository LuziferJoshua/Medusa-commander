package app

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"image"
	"image/color"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// SVG: Vektorgrafik für Laser, Schneideplotter und Druck. Formen, Farben und Drehungen;
// Schrift, Filter und eingebettete Fotos bleiben weg, Verläufe werden zu einer Farbe.

type svgStyle struct {
	fill, stroke         color.RGBA
	noFill, noStroke     bool
	width, alpha, fa, sa float64
	even, hidden         bool
	cur                  color.RGBA // currentColor
}

type svgShape struct {
	p  craftPath // schon in Bildkoordinaten
	st svgStyle
	k  float64 // Vergrößerung, für die Strichbreite
	// offen lassen: gefüllt wird trotzdem geschlossen
}

var svgCSS = regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`)

func picSVG(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, errDocBad
		}
		if b, err = docBytes(io.Reader(z), docMaxPart); err != nil {
			return nil, err
		}
	}
	if len(b) > docMaxPart {
		return nil, errDocSlow
	}
	// erst Klassen und Verläufe, sie dürfen auch hinter den Formen stehen
	class := map[string]string{}
	grad := map[string]color.RGBA{}
	href := map[string]string{}
	id, css := "", false
	walkXML(b, func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "style":
			css = true
		case "linearGradient", "radialGradient":
			id = attr(e, "id")
			if h := attr(e, "href"); h != "" {
				href[id] = strings.TrimPrefix(h, "#")
			}
		case "stop":
			c := attr(e, "stop-color")
			for k, v := range svgProps(attr(e, "style")) {
				if k == "stop-color" {
					c = v
				}
			}
			if col, ok := svgColor(c, color.RGBA{}); ok {
				if old, had := grad[id]; had {
					col = color.RGBA{uint8((int(old.R) + int(col.R)) / 2), uint8((int(old.G) + int(col.G)) / 2), uint8((int(old.B) + int(col.B)) / 2), 255}
				}
				grad[id] = col
			}
		}
		return true
	}, func(t string) {
		if css {
			for _, m := range svgCSS.FindAllStringSubmatch(t, -1) {
				for _, n := range strings.Split(m[1], ",") {
					class[strings.TrimSpace(n)] += ";" + m[2]
				}
			}
		}
	}, func(n string) { css = css && n != "style" })
	for g, h := range href {
		if _, ok := grad[g]; !ok {
			if c, ok := grad[h]; ok {
				grad[g] = c
			}
		}
	}

	type level struct {
		m  affine
		st svgStyle
	}
	black := color.RGBA{0, 0, 0, 255}
	stack := []level{{affineOne, svgStyle{fill: black, cur: black, noStroke: true, width: 1, alpha: 1, fa: 1, sa: 1}}}
	var shapes []svgShape
	var box [4]float64
	hasBox, skip, points, isSVG := false, 0, 0, false
	paint := func(v string, cur color.RGBA) (color.RGBA, bool, bool) { // Farbe, keine, gültig
		v = strings.TrimSpace(v)
		if v == "none" || v == "transparent" {
			return black, true, true
		}
		if strings.HasPrefix(v, "url(") {
			c, ok := grad[strings.Trim(v[4:max(strings.IndexByte(v, ')'), 4)], `#"' `)]
			if !ok {
				c = color.RGBA{150, 150, 150, 255}
			}
			return c, false, true
		}
		c, ok := svgColor(v, cur)
		return c, false, ok
	}
	walkXML(b, func(e xml.StartElement) bool {
		l := stack[len(stack)-1]
		n := e.Name.Local
		if skip > 0 || n == "defs" || n == "clipPath" || n == "mask" || n == "symbol" || n == "pattern" || n == "marker" || n == "metadata" || n == "namedview" {
			skip++
			return true
		}
		set := func(k, v string) {
			f := svgLen(v)
			switch k {
			case "color":
				if c, ok := svgColor(v, l.st.cur); ok {
					l.st.cur = c
				}
			case "fill":
				if c, none, ok := paint(v, l.st.cur); ok {
					l.st.fill, l.st.noFill = c, none
				}
			case "stroke":
				if c, none, ok := paint(v, l.st.cur); ok {
					l.st.stroke, l.st.noStroke = c, none
				}
			case "stroke-width":
				l.st.width = f
			case "opacity":
				l.st.alpha *= min(max(f, 0), 1)
			case "fill-opacity":
				l.st.fa = min(max(f, 0), 1)
			case "stroke-opacity":
				l.st.sa = min(max(f, 0), 1)
			case "fill-rule":
				l.st.even = strings.TrimSpace(v) == "evenodd"
			case "display":
				l.st.hidden = l.st.hidden || strings.TrimSpace(v) == "none"
			case "visibility":
				l.st.hidden = l.st.hidden || strings.TrimSpace(v) == "hidden"
			}
		}
		for _, a := range e.Attr {
			set(a.Name.Local, a.Value)
		}
		css := class[n]
		for _, c := range strings.Fields(attr(e, "class")) {
			css += ";" + class["."+c]
		}
		if i := attr(e, "id"); i != "" {
			css += ";" + class["#"+i]
		}
		for k, v := range svgProps(css) {
			set(k, v)
		}
		for k, v := range svgProps(attr(e, "style")) {
			set(k, v)
		}
		l.m = l.m.then(svgTransform(attr(e, "transform")))
		num := func(k string) float64 { return svgLen(attr(e, k)) }
		var p craftPath
		switch n {
		case "svg":
			isSVG = true
			if v := svgNums(attr(e, "viewBox")); len(v) == 4 && len(stack) == 1 && v[2] > 0 && v[3] > 0 {
				box, hasBox = [4]float64{v[0], v[1], v[2], v[3]}, true
			} else if w, h := num("width"), num("height"); len(stack) == 1 && w > 0 && h > 0 && !strings.Contains(attr(e, "width")+attr(e, "height"), "%") {
				box, hasBox = [4]float64{0, 0, w, h}, true
			}
		case "path":
			p = svgPath(attr(e, "d"))
		case "rect":
			x, y, w, h := num("x"), num("y"), num("width"), num("height")
			r := num("rx")
			if attr(e, "rx") == "" {
				r = num("ry")
			}
			if r = min(r, w/2, h/2); w > 0 && h > 0 {
				if r > 0 {
					p.move(x+r, y)
					p.arc(x+w-r, y+r, r, -math.Pi/2, math.Pi/2)
					p.arc(x+w-r, y+h-r, r, 0, math.Pi/2)
					p.arc(x+r, y+h-r, r, math.Pi/2, math.Pi/2)
					p.arc(x+r, y+r, r, math.Pi, math.Pi/2)
				} else {
					p = craftPath{{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}, {x, y}}}
				}
			}
		case "circle", "ellipse":
			rx, ry := num("rx"), num("ry")
			if n == "circle" {
				rx = num("r")
				ry = rx
			}
			if rx > 0 && ry > 0 {
				p.arc(0, 0, 1, 0, 2*math.Pi)
				for i, q := range p[0] {
					p[0][i] = [2]float64{num("cx") + q[0]*rx, num("cy") + q[1]*ry}
				}
			}
		case "line":
			p = craftPath{{{num("x1"), num("y1")}, {num("x2"), num("y2")}}}
			l.st.noFill = true
		case "polyline", "polygon":
			v := svgNums(attr(e, "points"))
			for i := 0; i+1 < len(v); i += 2 {
				p.line(v[i], v[i+1])
			}
			if n == "polygon" && len(p) > 0 {
				p.line(v[0], v[1])
			}
		}
		if len(p) > 0 && !l.st.hidden && !(l.st.noFill && l.st.noStroke) {
			for i := range p {
				points += len(p[i])
				for j, q := range p[i] {
					p[i][j][0], p[i][j][1] = l.m.of(q[0], q[1])
				}
			}
			if points > 5e6 {
				panic(errDocSlow)
			}
			shapes = append(shapes, svgShape{p: p, st: l.st, k: math.Sqrt(math.Abs(l.m[0]*l.m[3] - l.m[1]*l.m[2]))})
		}
		stack = append(stack, l)
		return true
	}, nil, func(string) {
		if skip > 0 {
			skip--
		} else if len(stack) > 1 {
			stack = stack[:len(stack)-1]
		}
	})
	if !isSVG || len(shapes) == 0 {
		return nil, errDocBad
	}
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range shapes {
		a, b, c, d := s.p.bounds()
		x0, y0, x1, y1 = min(x0, a), min(y0, b), max(x1, c), max(y1, d)
	}
	// Das Blatt gilt, wenn die Zeichnung einigermaßen darauf passt, sonst zählt die Zeichnung.
	if w, h := x1-x0, y1-y0; hasBox && x1 > box[0] && y1 > box[1] && x0 < box[0]+box[2] && y0 < box[1]+box[3] && max(w/box[2], h/box[3]) > 0.15 {
		x0, y0, x1, y1 = box[0], box[1], box[0]+box[2], box[1]+box[3]
	}
	w, h := x1-x0, y1-y0
	if !(max(w, h) > 0) || math.IsInf(max(w, h), 0) {
		return nil, errDocBad
	}
	px := max(s.px, 960)
	cw, ch, k := craftFit(w, h, px)
	c := newCraftCanvas(cw, ch, craftPaper)
	ox, oy := (float64(cw)-w*k)/2-x0*k, (float64(ch)-h*k)/2-y0*k
	for _, s := range shapes {
		for i := range s.p {
			for j, q := range s.p[i] {
				s.p[i][j] = [2]float64{ox + q[0]*k, oy + q[1]*k}
			}
		}
		if !s.st.noFill {
			c.fill(s.p, s.st.fill, s.st.alpha*s.st.fa, s.st.even)
		}
		if !s.st.noStroke {
			b := max(s.st.width*s.k*k, float64(px)/1000) // Schnittlinien sind oft hauchdünn
			for _, l := range s.p {
				for i := 1; i < len(l); i++ {
					c.stroke(l[i-1][0], l[i-1][1], l[i][0], l[i][1], b, s.st.stroke)
				}
			}
		}
	}
	return c.img, nil
}

func svgProps(s string) map[string]string {
	m := map[string]string{}
	for _, p := range strings.Split(s, ";") {
		if k, v, ok := strings.Cut(p, ":"); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "!important"))
		}
	}
	return m
}

var svgUnit = map[string]float64{"mm": 96 / 25.4, "cm": 96 / 2.54, "in": 96, "pt": 96.0 / 72, "pc": 16, "%": 0.01}

func svgLen(s string) float64 {
	s = strings.TrimSpace(s)
	for u, k := range svgUnit {
		if strings.HasSuffix(s, u) {
			return craftNum(strings.TrimSuffix(s, u)) * k
		}
	}
	return craftNum(strings.TrimSuffix(s, "px"))
}

// svgNums liest Zahlen auch ohne Trenner: „1.5.5-3e2“ sind 1.5, .5 und -300.
func svgNums(s string) (out []float64) {
	for i := 0; i < len(s); {
		if f, n := svgNum(s[i:]); n > 0 {
			out = append(out, f)
			i += n
		} else {
			i++
		}
	}
	return out
}

func svgNum(s string) (float64, int) {
	i, digits, dot := 0, 0, false
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		i++
	}
	for ; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			digits++
		} else if s[i] == '.' && !dot {
			dot = true
		} else {
			break
		}
	}
	if digits == 0 {
		return 0, 0
	}
	if i < len(s) && s[i]|0x20 == 'e' {
		j := i + 1
		if j < len(s) && (s[j] == '-' || s[j] == '+') {
			j++
		}
		if j < len(s) && s[j] >= '0' && s[j] <= '9' {
			for i = j; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			}
		}
	}
	return craftNum(s[:i]), i
}

var svgFunc = regexp.MustCompile(`([a-zA-Z]+)\s*\(([^)]*)\)`)

func svgTransform(s string) affine {
	m := affineOne
	for _, f := range svgFunc.FindAllStringSubmatch(s, -1) {
		v := svgNums(f[2])
		for len(v) < 6 {
			v = append(v, math.NaN())
		}
		or := func(i int, std float64) float64 {
			if math.IsNaN(v[i]) {
				return std
			}
			return v[i]
		}
		switch f[1] {
		case "matrix":
			m = m.then(affine{or(0, 1), or(1, 0), or(2, 0), or(3, 1), or(4, 0), or(5, 0)})
		case "translate":
			m = m.then(affine{1, 0, 0, 1, or(0, 0), or(1, 0)})
		case "scale":
			m = m.then(affine{or(0, 1), 0, 0, or(1, or(0, 1)), 0, 0})
		case "rotate":
			s, c := math.Sincos(or(0, 0) * math.Pi / 180)
			x, y := or(1, 0), or(2, 0)
			m = m.then(affine{1, 0, 0, 1, x, y}).then(affine{c, s, -s, c, 0, 0}).then(affine{1, 0, 0, 1, -x, -y})
		case "skewX":
			m = m.then(affine{1, 0, math.Tan(or(0, 0) * math.Pi / 180), 1, 0, 0})
		case "skewY":
			m = m.then(affine{1, math.Tan(or(0, 0) * math.Pi / 180), 0, 1, 0, 0})
		}
	}
	return m
}

var svgNames = map[string]uint32{"black": 0, "white": 0xffffff, "red": 0xff0000, "green": 0x008000, "blue": 0x0000ff, "yellow": 0xffff00,
	"cyan": 0x00ffff, "aqua": 0x00ffff, "magenta": 0xff00ff, "fuchsia": 0xff00ff, "gray": 0x808080, "grey": 0x808080, "silver": 0xc0c0c0,
	"maroon": 0x800000, "olive": 0x808000, "lime": 0x00ff00, "teal": 0x008080, "navy": 0x000080, "purple": 0x800080, "orange": 0xffa500,
	"brown": 0xa52a2a, "pink": 0xffc0cb, "gold": 0xffd700, "darkgray": 0xa9a9a9, "darkgrey": 0xa9a9a9, "lightgray": 0xd3d3d3, "lightgrey": 0xd3d3d3,
	"darkred": 0x8b0000, "darkgreen": 0x006400, "darkblue": 0x00008b, "tomato": 0xff6347, "crimson": 0xdc143c, "coral": 0xff7f50, "tan": 0xd2b48c,
	"beige": 0xf5f5dc, "ivory": 0xfffff0, "khaki": 0xf0e68c, "indigo": 0x4b0082, "violet": 0xee82ee, "turquoise": 0x40e0d0, "skyblue": 0x87ceeb,
	"steelblue": 0x4682b4, "dimgray": 0x696969, "dimgrey": 0x696969, "whitesmoke": 0xf5f5f5, "chocolate": 0xd2691e, "salmon": 0xfa8072}

func svgColor(s string, cur color.RGBA) (color.RGBA, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	rgb := func(n uint32) (color.RGBA, bool) {
		return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 255}, true
	}
	switch {
	case s == "currentcolor":
		return cur, true
	case strings.HasPrefix(s, "#"):
		h := s[1:]
		if len(h) == 3 || len(h) == 4 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		if len(h) >= 6 {
			if n, err := strconv.ParseUint(h[:6], 16, 32); err == nil {
				return rgb(uint32(n))
			}
		}
	case strings.HasPrefix(s, "rgb"):
		if v := svgNums(s); len(v) >= 3 {
			k := 1.0
			if strings.Contains(s, "%") {
				k = 2.55
			}
			c := func(f float64) uint32 { return uint32(min(max(f*k, 0), 255)) }
			return rgb(c(v[0])<<16 | c(v[1])<<8 | c(v[2]))
		}
	default:
		if n, ok := svgNames[s]; ok {
			return rgb(n)
		}
	}
	return color.RGBA{}, false
}

func svgPath(d string) (p craftPath) {
	const args = "M2L2H1V1C6S4Q4T2A7Z0"
	var x, y, sx, sy, cx, cy float64
	cmd, last := byte(0), byte(0)
	i := 0
	num := func(flag bool) (float64, bool) {
		for i < len(d) && (d[i] <= ' ' || d[i] == ',') {
			i++
		}
		if flag && i < len(d) && (d[i] == '0' || d[i] == '1') { // Schalter stehen oft ohne Trenner da
			i++
			return float64(d[i-1] - '0'), true
		}
		f, n := svgNum(d[i:])
		i += n
		return f, n > 0
	}
	for {
		for i < len(d) && (d[i] <= ' ' || d[i] == ',') {
			i++
		}
		if i >= len(d) {
			return p
		}
		if c := d[i]; c|0x20 >= 'a' && c|0x20 <= 'z' {
			cmd = c
			i++
		} else if cmd == 0 || cmd|0x20 == 'z' {
			return p
		}
		up := cmd &^ 0x20
		at := strings.IndexByte(args, up)
		if at < 0 {
			return p
		}
		var v [7]float64
		for j := range int(args[at+1] - '0') {
			f, ok := num(up == 'A' && (j == 3 || j == 4))
			if !ok {
				return p
			}
			v[j] = f
		}
		if cmd != up { // klein geschrieben: vom letzten Punkt aus
			switch up {
			case 'H':
				v[0] += x
			case 'V':
				v[0] += y
			case 'A':
				v[5], v[6] = v[5]+x, v[6]+y
			default:
				for j := 0; j < 6; j += 2 {
					v[j], v[j+1] = v[j]+x, v[j+1]+y
				}
			}
		}
		if len(p) == 0 && up != 'M' || last == 'Z' && up != 'M' && up != 'Z' {
			p.move(x, y)
		}
		switch up {
		case 'M':
			x, y = v[0], v[1]
			sx, sy = x, y
			p.move(x, y)
			cmd = 'L' | cmd&0x20 // weitere Paare sind Linien
		case 'L':
			x, y = v[0], v[1]
			p.line(x, y)
		case 'H':
			x = v[0]
			p.line(x, y)
		case 'V':
			y = v[0]
			p.line(x, y)
		case 'C':
			p.cube(v[0], v[1], v[2], v[3], v[4], v[5], 16)
			cx, cy, x, y = v[2], v[3], v[4], v[5]
		case 'S':
			ax, ay := x, y
			if last == 'C' || last == 'S' {
				ax, ay = 2*x-cx, 2*y-cy
			}
			p.cube(ax, ay, v[0], v[1], v[2], v[3], 16)
			cx, cy, x, y = v[0], v[1], v[2], v[3]
		case 'Q':
			p.quad(v[0], v[1], v[2], v[3], 12)
			cx, cy, x, y = v[0], v[1], v[2], v[3]
		case 'T':
			if last == 'Q' || last == 'T' {
				cx, cy = 2*x-cx, 2*y-cy
			} else {
				cx, cy = x, y
			}
			p.quad(cx, cy, v[0], v[1], 12)
			x, y = v[0], v[1]
		case 'A':
			svgArc(&p, x, y, v)
			x, y = v[5], v[6]
		case 'Z':
			x, y = sx, sy
			p.line(x, y)
		}
		last = up
	}
}

// svgArc: Ellipsenbogen, umgerechnet von Endpunkten auf Mittelpunkt und Winkel.
func svgArc(p *craftPath, x0, y0 float64, v [7]float64) {
	rx, ry, x1, y1 := math.Abs(v[0]), math.Abs(v[1]), v[5], v[6]
	if rx == 0 || ry == 0 || x0 == x1 && y0 == y1 {
		p.line(x1, y1)
		return
	}
	s, c := math.Sincos(v[2] * math.Pi / 180)
	dx, dy := (x0-x1)/2, (y0-y1)/2
	ax, ay := c*dx+s*dy, -s*dx+c*dy
	if l := ax*ax/(rx*rx) + ay*ay/(ry*ry); l > 1 {
		rx, ry = rx*math.Sqrt(l), ry*math.Sqrt(l)
	}
	q := math.Sqrt(max((rx*rx*ry*ry-rx*rx*ay*ay-ry*ry*ax*ax)/(rx*rx*ay*ay+ry*ry*ax*ax), 0))
	if v[3] == v[4] {
		q = -q
	}
	mx, my := q*rx*ay/ry, -q*ry*ax/rx
	cx, cy := c*mx-s*my+(x0+x1)/2, s*mx+c*my+(y0+y1)/2
	a0 := math.Atan2((ay-my)/ry, (ax-mx)/rx)
	a1 := math.Atan2((-ay-my)/ry, (-ax-mx)/rx)
	if v[4] != 0 && a1 < a0 {
		a1 += 2 * math.Pi
	} else if v[4] == 0 && a1 > a0 {
		a1 -= 2 * math.Pi
	}
	n := max(int(math.Abs(a1-a0)/(math.Pi/24)), 2)
	for i := 1; i <= n; i++ {
		sn, cs := math.Sincos(a0 + (a1-a0)*float64(i)/float64(n))
		p.line(cx+c*rx*cs-s*ry*sn, cy+s*rx*cs+c*ry*sn)
	}
}
