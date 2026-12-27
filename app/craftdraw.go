package app

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

// Zeichnungen und Werkzeugwege: DXF, HPGL, G-Code und Stickdateien.

type affine [6]float64 // x' = a*x + c*y + e, y' = b*x + d*y + f

var affineOne = affine{1, 0, 0, 1, 0, 0}

func (m affine) of(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

// then: erst n, dann m.
func (m affine) then(n affine) affine {
	e, f := m.of(n[4], n[5])
	return affine{m[0]*n[0] + m[2]*n[1], m[1]*n[0] + m[3]*n[1], m[0]*n[2] + m[2]*n[3], m[1]*n[2] + m[3]*n[3], e, f}
}

func (p craftPath) lines(m affine, col color.RGBA) (out []craftLine) {
	for _, l := range p {
		c := craftLine{pts: make([][2]float32, len(l)), col: col}
		for i, q := range l {
			x, y := m.of(q[0], q[1])
			c.pts[i] = [2]float32{float32(x), float32(y)}
		}
		out = append(out, c)
	}
	return out
}

// nurbs zerlegt eine Kurve in kurze Stücke. Fehlen brauchbare Knoten, bleibt das Stützgerüst.
func nurbs(deg int, knots []float64, ctrl [][3]float64, weight []float64) [][3]float64 {
	n := len(ctrl)
	if deg < 1 || deg > 15 || n <= deg || len(knots) != n+deg+1 || n > 20000 {
		return ctrl
	}
	var out [][3]float64
	d := make([][4]float64, deg+1)
	for s := deg; s < n; s++ {
		if knots[s+1] <= knots[s] {
			continue
		}
		steps := clamp(400/n, 3, 16)
		if deg == 1 {
			steps = 1
		}
		for i := 0; i <= steps; i++ {
			if i == 0 && len(out) > 0 {
				continue
			}
			t := knots[s] + (knots[s+1]-knots[s])*float64(i)/float64(steps)
			for j := range d {
				k := s - deg + j
				w := 1.0
				if k < len(weight) && weight[k] > 0 {
					w = weight[k]
				}
				d[j] = [4]float64{ctrl[k][0] * w, ctrl[k][1] * w, ctrl[k][2] * w, w}
			}
			for r := 1; r <= deg; r++ {
				for j := deg; j >= r; j-- {
					lo, hi := knots[j+s-deg], knots[j+1+s-r]
					a := 0.0
					if hi > lo {
						a = (t - lo) / (hi - lo)
					}
					for c := range 4 {
						d[j][c] = (1-a)*d[j-1][c] + a*d[j][c]
					}
				}
			}
			if w := d[deg][3]; w != 0 {
				out = append(out, [3]float64{d[deg][0] / w, d[deg][1] / w, d[deg][2] / w})
			}
		}
	}
	return out
}

// ---- DXF ----

type dxfPair struct {
	code int
	val  string
}

var dxfColor = map[int]color.RGBA{1: {205, 45, 40, 255}, 2: {190, 150, 0, 255}, 3: {30, 145, 60, 255}, 4: {0, 140, 160, 255}, 5: {40, 70, 200, 255},
	6: {170, 50, 170, 255}, 8: {120, 120, 120, 255}, 9: {150, 150, 150, 255}}

type dxfFile struct {
	blocks map[string][]dxfPair
	layers map[string]int
	out    []craftLine
	pts    int
}

func picDXF(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(b, []byte("AutoCAD Binary DXF")) {
		return nil, errDocBad
	}
	var all []dxfPair
	line := func() (string, bool) {
		if len(b) == 0 {
			return "", false
		}
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			i = len(b) - 1
		}
		l := strings.TrimSpace(string(b[:i+1]))
		b = b[i+1:]
		return l, true
	}
	for {
		c, ok1 := line()
		v, ok2 := line()
		if !ok1 || !ok2 {
			break
		}
		n, err := strconv.Atoi(c)
		if err != nil {
			return nil, errDocBad
		}
		all = append(all, dxfPair{n, v})
	}
	d := &dxfFile{blocks: map[string][]dxfPair{}, layers: map[string]int{}}
	var ents []dxfPair
	section, block, from := "", "", 0
	for i, p := range all {
		if p.code != 0 {
			if p.code == 2 && i > 0 && all[i-1] == (dxfPair{0, "SECTION"}) {
				section, from = p.val, i+1
			}
			continue
		}
		switch {
		case p.val == "ENDSEC":
			if section == "ENTITIES" {
				ents = all[from:i]
			}
			section = ""
		case p.val == "BLOCK":
			from, block = i, dxfGet(dxfEntity(all[i:]), 2)
		case p.val == "ENDBLK" && section == "BLOCKS":
			d.blocks[block] = all[from:i]
		case p.val == "LAYER":
			e := dxfEntity(all[i:])
			d.layers[dxfGet(e, 2)], _ = strconv.Atoi(dxfGet(e, 62))
		}
	}
	if section == "ENTITIES" { // abgeschnitten
		ents = all[from:]
	}
	d.draw(ents, affineOne, 0)
	return drawLines(d.out, s.px, craftPaper, 2.8)
}

func dxfEntity(p []dxfPair) []dxfPair {
	for i := 1; i < len(p); i++ {
		if p[i].code == 0 {
			return p[:i]
		}
	}
	return p
}

func dxfGet(e []dxfPair, code int) string {
	for _, p := range e {
		if p.code == code {
			return p.val
		}
	}
	return ""
}

func (d *dxfFile) draw(ents []dxfPair, m affine, depth int) {
	var poly craftPath // POLYLINE sammelt die folgenden VERTEX
	var polyB []float64
	polyClosed, inPoly := false, false
	for len(ents) > 0 {
		e := dxfEntity(ents)
		ents = ents[len(e):]
		if e[0].code != 0 || dxfGet(e, 67) == "1" {
			continue
		}
		num := func(code int, std float64) float64 {
			if v := dxfGet(e, code); v != "" {
				return craftNum(v)
			}
			return std
		}
		col, ok := dxfColor[int(num(62, 256))]
		if !ok {
			if col, ok = dxfColor[d.layers[dxfGet(e, 8)]]; !ok || num(62, 256) < 256 {
				col = craftInk
			}
		}
		tf := m
		if num(230, 1) < 0 { // von hinten gezeichnet
			tf = m.then(affine{-1, 0, 0, 1, 0, 0})
		}
		var p craftPath
		switch e[0].val {
		case "LINE":
			tf = m
			p.move(num(10, 0), num(20, 0))
			p.line(num(11, 0), num(21, 0))
		case "CIRCLE":
			p.arc(num(10, 0), num(20, 0), num(40, 0), 0, 2*math.Pi)
		case "ARC":
			a0, a1 := num(50, 0), num(51, 360)
			for a1 <= a0 {
				a1 += 360
			}
			p.arc(num(10, 0), num(20, 0), num(40, 0), a0*math.Pi/180, (a1-a0)*math.Pi/180)
		case "ELLIPSE":
			cx, cy, ax, ay, k := num(10, 0), num(20, 0), num(11, 0), num(21, 0), num(40, 1)
			t0, t1 := num(41, 0), num(42, 2*math.Pi)
			if t1 <= t0 {
				t1 += 2 * math.Pi
			}
			for i := 0; i <= 64; i++ {
				s, c := math.Sincos(t0 + (t1-t0)*float64(i)/64)
				p.line(cx+ax*c-ay*k*s, cy+ay*c+ax*k*s)
			}
		case "LWPOLYLINE":
			var bulge []float64
			for _, q := range e {
				switch q.code {
				case 10:
					p.line(craftNum(q.val), 0)
					bulge = append(bulge, 0)
				case 20:
					if len(p) > 0 {
						p[0][len(p[0])-1][1] = craftNum(q.val)
					}
				case 42:
					if len(bulge) > 0 {
						bulge[len(bulge)-1] = craftNum(q.val)
					}
				}
			}
			if len(p) > 0 {
				p = bulged(p[0], bulge, int(num(70, 0))&1 != 0)
			}
		case "POLYLINE":
			poly, polyB, inPoly, polyClosed = nil, nil, true, int(num(70, 0))&1 != 0
		case "VERTEX":
			if inPoly && int(num(70, 0))&128 == 0 {
				poly.line(num(10, 0), num(20, 0))
				polyB = append(polyB, num(42, 0))
			}
		case "SEQEND":
			if inPoly && len(poly) > 0 {
				p = bulged(poly[0], polyB, polyClosed)
			}
			inPoly = false
		case "SPLINE":
			var knots, w []float64
			var ctrl, fit [][3]float64
			for _, q := range e {
				v := craftNum(q.val)
				switch q.code {
				case 40:
					knots = append(knots, v)
				case 41:
					w = append(w, v)
				case 10:
					ctrl = append(ctrl, [3]float64{v})
				case 11:
					fit = append(fit, [3]float64{v})
				case 20:
					if len(ctrl) > 0 {
						ctrl[len(ctrl)-1][1] = v
					}
				case 21:
					if len(fit) > 0 {
						fit[len(fit)-1][1] = v
					}
				}
			}
			if len(ctrl) == 0 {
				ctrl = fit
			}
			for _, q := range nurbs(int(num(71, 3)), knots, ctrl, w) {
				p.line(q[0], q[1])
			}
		case "3DFACE", "SOLID", "TRACE":
			tf = m
			order := []int{10, 11, 13, 12, 10}
			if e[0].val == "3DFACE" {
				order = []int{10, 11, 12, 13, 10}
			}
			for _, c := range order {
				if dxfGet(e, c) != "" {
					p.line(num(c, 0), num(c+10, 0))
				}
			}
		case "INSERT", "DIMENSION":
			b := d.blocks[dxfGet(e, 2)]
			if len(b) == 0 || depth > 8 {
				continue
			}
			t := m
			if e[0].val == "INSERT" {
				head := dxfEntity(b)
				s, c := math.Sincos(num(50, 0) * math.Pi / 180)
				sx, sy := num(41, 1), num(42, 1)
				t = tf.then(affine{c * sx, s * sx, -s * sy, c * sy, num(10, 0), num(20, 0)}).
					then(affine{1, 0, 0, 1, -craftNum(dxfGet(head, 10)), -craftNum(dxfGet(head, 20))})
			}
			d.draw(b[len(dxfEntity(b)):], t, depth+1)
		}
		for _, l := range p {
			if d.pts += len(l); d.pts > 5e6 {
				panic(errDocSlow)
			}
		}
		d.out = append(d.out, p.lines(tf, col)...)
	}
}

// bulged: Linienzug, dessen Stücke auch Bögen sein können (Wölbung = Tangens des Viertelwinkels).
func bulged(pts [][2]float64, bulge []float64, closed bool) (p craftPath) {
	n := len(pts)
	if n == 0 {
		return nil
	}
	p.move(pts[0][0], pts[0][1])
	for i := range n {
		j := i + 1
		if j == n {
			if !closed {
				break
			}
			j = 0
		}
		a, b := pts[i], pts[j]
		if k := bulge[i]; k != 0 {
			dx, dy := b[0]-a[0], b[1]-a[1]
			h := (1 - k*k) / (4 * k)
			cx, cy := (a[0]+b[0])/2-dy*h, (a[1]+b[1])/2+dx*h
			p.arc(cx, cy, math.Hypot(a[0]-cx, a[1]-cy), math.Atan2(a[1]-cy, a[0]-cx), 4*math.Atan(k))
		}
		p.line(b[0], b[1])
	}
	return p
}

// ---- Plotter ----

var penColor = []color.RGBA{craftInk, craftInk, {205, 45, 40, 255}, {30, 145, 60, 255}, {40, 70, 200, 255}, {170, 50, 170, 255}, {0, 140, 160, 255}, {190, 150, 0, 255}, {120, 120, 120, 255}}

func picHPGL(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	var out []craftLine
	var p craftPath
	col := craftInk
	x, y := 0.0, 0.0
	down, abs := false, true
	flush := func() {
		out = append(out, p.lines(affineOne, col)...)
		p = nil
	}
	goTo := func(nx, ny float64, draw bool) {
		if draw {
			if len(p) == 0 {
				p.move(x, y)
			}
			p.line(nx, ny)
		} else {
			flush()
		}
		x, y = nx, ny
	}
	letter := func(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }
	known := false
	for i := 0; i < len(b); {
		if b[i] == 0x1b { // Drucker-Befehl davor, endet mit einem Großbuchstaben
			for i++; i < len(b) && (b[i] < '@' || b[i] > 'Z'); i++ {
			}
			i++
			continue
		}
		if i+1 >= len(b) || !letter(b[i]) || !letter(b[i+1]) {
			i++
			continue
		}
		cmd := strings.ToUpper(string(b[i : i+2]))
		i += 2
		from := i
		switch cmd {
		case "LB": // Beschriftung
			for i < len(b) && b[i] != 3 {
				i++
			}
			continue
		case "PE":
			for i < len(b) && b[i] != ';' {
				i++
			}
			plotPacked(b[from:i], func(nx, ny float64, abs, draw bool) {
				if !abs {
					nx, ny = nx+x, ny+y
				}
				goTo(nx, ny, draw)
			}, func(pen int) {
				flush()
				col = penColor[clamp(pen, 0, len(penColor)-1)]
			})
			known = true
			continue
		}
		for i < len(b) && b[i] != ';' && !letter(b[i]) && b[i] != 0x1b {
			i++
		}
		var v []float64
		for _, w := range strings.FieldsFunc(string(b[from:i]), func(r rune) bool { return r == ',' || r <= ' ' }) {
			v = append(v, craftNum(w))
		}
		switch cmd {
		case "IN", "PU", "PD", "PA", "PR", "SP":
			known = true
		}
		switch cmd {
		case "PU":
			down = false
		case "PD":
			down = true
		case "PA":
			abs = true
		case "PR":
			abs = false
		case "SP":
			flush()
			if len(v) > 0 {
				col = penColor[clamp(int(v[0]), 0, len(penColor)-1)]
			}
		case "CI":
			if len(v) > 0 {
				flush()
				p.arc(x, y, v[0], 0, 2*math.Pi)
				flush()
			}
		case "AA", "AR":
			if len(v) > 2 {
				cx, cy := v[0], v[1]
				if cmd == "AR" {
					cx, cy = cx+x, cy+y
				}
				var q craftPath
				q.arc(cx, cy, math.Hypot(x-cx, y-cy), math.Atan2(y-cy, x-cx), v[2]*math.Pi/180)
				for _, t := range q[0] {
					goTo(t[0], t[1], down)
				}
			}
		case "EA", "ER", "RA", "RR":
			if len(v) > 1 {
				x1, y1 := v[0], v[1]
				if cmd[1] == 'R' {
					x1, y1 = x1+x, y1+y
				}
				flush()
				p = craftPath{{{x, y}, {x1, y}, {x1, y1}, {x, y1}, {x, y}}}
				flush()
			}
		}
		if cmd == "PU" || cmd == "PD" || cmd == "PA" || cmd == "PR" {
			for j := 0; j+1 < len(v); j += 2 {
				if abs {
					goTo(v[j], v[j+1], down)
				} else {
					goTo(x+v[j], y+v[j+1], down)
				}
			}
		}
	}
	flush()
	if !known {
		return nil, errDocBad
	}
	return drawLines(out, s.px, craftPaper, 2.8)
}

// plotPacked entpackt den Befehl PE: Zahlen im 64er- oder 32er-System, das unterste Bit ist das Vorzeichen.
func plotPacked(b []byte, to func(x, y float64, abs, draw bool), pen func(int)) {
	base, frac := 64, 0
	i := 0
	num := func() (int, bool) {
		n, mul := 0, 1
		for i < len(b) {
			c := int(b[i] & 0xFF)
			i++
			last, d := false, 0
			switch {
			case base == 64 && c >= 191 && c <= 254:
				last, d = true, c-191
			case base == 64 && c >= 63 && c <= 126:
				d = c - 63
			case base == 32 && c&0x7F >= 95 && c&0x7F <= 126:
				last, d = true, c&0x7F-95
			case base == 32 && c&0x7F >= 63:
				d = c&0x7F - 63
			default:
				continue
			}
			n += d * mul
			if mul *= base; last {
				if n&1 != 0 {
					return -(n >> 1), true
				}
				return n >> 1, true
			}
			if mul > 1<<40 {
				return 0, false
			}
		}
		return 0, false
	}
	up, abs := false, false
	for i < len(b) {
		switch c := b[i]; {
		case c == '<':
			up = true
			i++
		case c == '=':
			abs = true
			i++
		case c == '7':
			base = 32
			i++
		case c == ':':
			i++
			if n, ok := num(); ok {
				pen(n)
			}
		case c == '>':
			i++
			frac, _ = num()
		case c <= ' ':
			i++
		default:
			x, ok1 := num()
			y, ok2 := num()
			if !ok1 || !ok2 {
				return
			}
			k := math.Pow(2, float64(-clamp(frac, -26, 26)))
			to(float64(x)*k, float64(y)*k, abs, !up)
			up, abs = false, false
		}
	}
}

// ---- G-Code ----

// gcodePic: das größte Vorschaubild, das der Slicer in die Datei geschrieben hat.
func gcodePic(b []byte) (best image.Image) {
	for {
		i := bytes.Index(b, []byte("thumbnail"))
		if i < 0 {
			return best
		}
		b = b[i+len("thumbnail"):]
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 || nl > 80 || !bytes.Contains(b[:nl], []byte("begin")) {
			continue
		}
		end := bytes.Index(b, []byte("thumbnail"))
		if end < 0 {
			return best
		}
		var raw []byte
		for _, l := range bytes.Split(b[nl+1:end], []byte("\n")) {
			raw = append(raw, bytes.TrimLeft(bytes.TrimSpace(l), "; ")...)
		}
		b = b[end+len("thumbnail"):]
		if img := base64Pic(raw); area(img) > area(best) {
			best = img
		}
	}
}

func picGcode(s *craftSrc) (image.Image, error) {
	pic := gcodePic(s.part(0, 4<<20))
	if area(pic) >= 100*100 {
		return dark(pic)
	}
	if s.size <= 80<<20 {
		if img, err := gcodePath(s.part(0, s.size), s.px); err == nil {
			return img, nil
		}
	}
	if pic != nil {
		return dark(pic)
	}
	if s.size > 80<<20 {
		return nil, errDocSlow
	}
	return nil, errDocBad
}

type gMove struct {
	from, to vec3
	arc      bool
	i, j     float32
	cw       bool
	extrude  bool
}

func gcodePath(b []byte, px int) (image.Image, error) {
	var moves []gMove
	var pos, zero vec3
	e, unit := float32(0), float32(1)
	absolute, absE, printer := true, true, false
	mode, power, hasPower := 0, float32(0), false
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		to := pos
		var has [3]bool
		var newE, ci, cj, cr float32
		hasE, hasR, set := false, false, false
	words:
		for i := 0; i < len(line); {
			c := line[i]
			i++
			switch {
			case c == ';' || c == '%':
				break words
			case c == '(':
				for i < len(line) && line[i] != ')' {
					i++
				}
				continue
			case c|0x20 < 'a' || c|0x20 > 'z':
				continue
			}
			for i < len(line) && line[i] == ' ' {
				i++
			}
			from := i
			for i < len(line) && (line[i] >= '0' && line[i] <= '9' || line[i] == '.' || line[i] == '-' || line[i] == '+') {
				i++
			}
			if i == from {
				if c|0x20 == 'e' || c|0x20 == 'm' || c|0x20 == 'g' {
					break words // Text, kein Befehl
				}
				continue
			}
			v := gNum(line[from:i])
			switch c &^ 0x20 {
			case 'G':
				switch v {
				case 0, 1, 2, 3:
					mode = int(v)
				case 20:
					unit = 25.4
				case 21:
					unit = 1
				case 90:
					absolute, absE = true, true
				case 91:
					absolute, absE = false, false
				case 92:
					set = true
				case 28, 4, 10, 29, 53:
					break words
				}
			case 'M':
				switch v {
				case 82:
					absE = true
				case 83:
					absE = false
				case 3, 4:
				case 5:
					if hasPower {
						power = 0
					}
				default:
					break words
				}
			case 'X', 'Y', 'Z':
				k := c&^0x20 - 'X'
				has[k] = true
				if v *= unit; absolute || set {
					to[k] = v
					if !set {
						to[k] += zero[k]
					}
				} else {
					to[k] += v
				}
			case 'E':
				newE, hasE = v, true
			case 'I':
				ci = v * unit
			case 'J':
				cj = v * unit
			case 'R':
				cr, hasR = v*unit, true
			case 'S':
				power, hasPower = v, true
			}
		}
		if set { // G92: neuer Nullpunkt, der Kopf bleibt stehen
			for k := range 3 {
				if has[k] {
					zero[k] = pos[k] - to[k]
				}
			}
			if hasE {
				e = newE
			}
			continue
		}
		push := hasE && (absE && newE > e || !absE && newE > 0)
		if hasE {
			e = newE
		}
		if !has[0] && !has[1] && !has[2] && !(mode >= 2 && (ci != 0 || cj != 0)) {
			continue
		}
		moved := to[0] != pos[0] || to[1] != pos[1] || mode >= 2
		if moved && (mode >= 1 && !(hasPower && power == 0) || push) {
			printer = printer || push
			m := gMove{from: pos, to: to, extrude: push, arc: mode >= 2, cw: mode == 2, i: ci, j: cj}
			if m.arc && hasR {
				m.i, m.j = arcCenter(pos, to, cr, m.cw)
			}
			if len(moves) > 6e6 {
				return nil, errDocSlow
			}
			moves = append(moves, m)
		}
		pos = to
	}
	lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
	for _, m := range moves {
		if m.extrude || !printer {
			lo, hi = min(lo, m.to[2]), max(hi, m.to[2])
		}
	}
	var out []craftLine
	var last vec3
	for _, m := range moves {
		if printer && !m.extrude {
			continue
		}
		pts := []vec3{m.from, m.to}
		if m.arc {
			pts = m.points()
		}
		var col color.RGBA
		h := float32(0)
		if hi > lo {
			h = (m.to[2] - lo) / (hi - lo)
		}
		if printer { // unten dunkel, oben hell, die Richtung gibt etwas Tiefe
			dx, dy := float64(m.to[0]-m.from[0]), float64(m.to[1]-m.from[1])
			lit := (0.45 + 0.4*float64(h)) * (0.8 + 0.2*math.Abs(dx)/max(math.Hypot(dx, dy), 1e-9))
			col = color.RGBA{uint8(255 * lit), uint8(185 * lit), uint8(70 * lit), 255}
		} else if col = craftInk; hi > lo { // Fräsen: je tiefer, desto kräftiger
			col = color.RGBA{uint8(25 + 130*h), uint8(45 + 110*h), uint8(60 + 100*h), 255}
		}
		join := len(out) > 0 && last == m.from && out[len(out)-1].col == col
		last = m.to
		for i, p := range pts {
			if i == 0 && join {
				continue
			}
			q := [2]float32{p[0], p[1]}
			if printer {
				x, y, _ := viewIso(float64(p[0]), float64(p[1]), float64(p[2]))
				q = [2]float32{float32(x), float32(y)}
			}
			if i == 0 {
				out = append(out, craftLine{col: col})
			}
			l := &out[len(out)-1]
			l.pts = append(l.pts, q)
		}
	}
	if printer {
		return drawLines(out, px, craftDark, 2.8)
	}
	return drawLines(out, px, craftPaper, 2.8)
}

func gNum(b []byte) float32 { // viel schneller als strconv, das zählt bei Millionen Zeilen
	n, div, neg, dot := 0.0, 1.0, false, false
	for _, c := range b {
		switch {
		case c == '-':
			neg = true
		case c == '.':
			dot = true
		case c >= '0' && c <= '9':
			n = n*10 + float64(c-'0')
			if dot {
				div *= 10
			}
		}
	}
	if n /= div; neg {
		n = -n
	}
	return float32(n)
}

func arcCenter(a, b vec3, r float32, cw bool) (i, j float32) {
	dx, dy := float64(b[0]-a[0]), float64(b[1]-a[1])
	d := math.Hypot(dx, dy)
	if d == 0 {
		return 0, 0
	}
	h := math.Sqrt(max(float64(r)*float64(r)-d*d/4, 0)) / d
	if cw != (r < 0) {
		h = -h
	}
	return float32(dx/2 - dy*h), float32(dy/2 + dx*h)
}

func (m gMove) points() []vec3 {
	cx, cy := float64(m.from[0]+m.i), float64(m.from[1]+m.j)
	r := math.Hypot(float64(m.i), float64(m.j))
	a0 := math.Atan2(float64(m.from[1])-cy, float64(m.from[0])-cx)
	a1 := math.Atan2(float64(m.to[1])-cy, float64(m.to[0])-cx)
	if r == 0 {
		return []vec3{m.from, m.to}
	}
	if m.cw && a1 >= a0-1e-6 {
		a1 -= 2 * math.Pi
	} else if !m.cw && a1 <= a0+1e-6 {
		a1 += 2 * math.Pi
	}
	n := max(int(math.Abs(a1-a0)/0.2), 1)
	out := []vec3{m.from}
	for i := 1; i < n; i++ {
		t := float64(i) / float64(n)
		s, c := math.Sincos(a0 + (a1-a0)*t)
		out = append(out, vec3{float32(cx + c*r), float32(cy + s*r), m.from[2] + (m.to[2]-m.from[2])*float32(t)})
	}
	return append(out, m.to)
}

// picBgcode: das gepackte Format von Prusa, das Vorschaubild steht vorn.
func picBgcode(s *craftSrc) (image.Image, error) {
	h := s.part(0, 10)
	if len(h) < 10 || string(h[:4]) != "GCDE" {
		return nil, errDocBad
	}
	sum := int64(0)
	if le.Uint16(h[8:]) == 1 {
		sum = 4
	}
	var best image.Image
	for at, n := int64(10), 0; n < 40; n++ {
		b := s.part(at, 18)
		if len(b) < 18 {
			break
		}
		typ, packed, size := le.Uint16(b), le.Uint16(b[2:]), int64(le.Uint32(b[4:]))
		head := int64(8)
		if packed != 0 {
			size, head = int64(le.Uint32(b[8:])), 12
		}
		params := int64(2)
		if typ == 5 {
			params = 6
		}
		if typ == 1 { // ab hier kommt der eigentliche Druck
			break
		}
		if typ == 5 && size < 16<<20 {
			d := s.part(at+head+params, size)
			if packed == 1 {
				if z, err := zlib.NewReader(bytes.NewReader(d)); err == nil {
					d, _ = docBytes(z, 16<<20)
				}
			}
			if img := decodeSafe(d); area(img) > area(best) {
				best = img
			}
		}
		at += head + params + size + sum
	}
	return dark(best)
}

// ---- Sticken ----

var threadColor = []color.RGBA{{30, 60, 130, 255}, {200, 45, 45, 255}, {30, 130, 70, 255}, {215, 150, 20, 255}, {130, 60, 150, 255}, {20, 140, 160, 255}, {120, 80, 50, 255}, {90, 90, 90, 255}}

func picStitch(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	var out []craftLine
	x, y, n := float32(0), float32(0), 0
	stitch := func(dx, dy float32, jump bool) {
		nx, ny := x+dx, y+dy
		if jump || len(out) == 0 {
			out = append(out, craftLine{col: threadColor[n%len(threadColor)], pts: [][2]float32{{nx, ny}}})
		} else {
			l := &out[len(out)-1]
			l.pts = append(l.pts, [2]float32{nx, ny})
		}
		x, y = nx, ny
	}
	change := func() {
		n++
		out = append(out, craftLine{col: threadColor[n%len(threadColor)], pts: [][2]float32{{x, y}}})
	}
	if s.ext == ".dst" {
		if len(b) < 515 || string(b[:3]) != "LA:" {
			return nil, errDocBad
		}
		for b = b[512:]; len(b) >= 3; b = b[3:] {
			b0, b1, b2 := int(b[0]), int(b[1]), int(b[2])
			if b2&0xF3 == 0xF3 {
				break
			}
			bit := func(v, n int) int { return v >> n & 1 }
			dx := bit(b0, 0) - bit(b0, 1) + 9*(bit(b0, 2)-bit(b0, 3)) + 3*(bit(b1, 0)-bit(b1, 1)) + 27*(bit(b1, 2)-bit(b1, 3)) + 81*(bit(b2, 2)-bit(b2, 3))
			dy := bit(b0, 7) - bit(b0, 6) + 9*(bit(b0, 5)-bit(b0, 4)) + 3*(bit(b1, 7)-bit(b1, 6)) + 27*(bit(b1, 5)-bit(b1, 4)) + 81*(bit(b2, 5)-bit(b2, 4))
			if b2&0xC3 == 0xC3 {
				x, y = x+float32(dx), y+float32(dy)
				change()
				continue
			}
			stitch(float32(dx), float32(dy), b2&0x83 == 0x83)
		}
		return drawLines(out, s.px, craftPaper, 2.8)
	}
	if string(b[:min(4, len(b))]) == "#PES" && len(b) > 12 {
		b = b[min(int(le.Uint32(b[8:])), len(b)):]
	} else {
		b = bytes.TrimPrefix(b, []byte("#PEC0001"))
	}
	if len(b) < 540 {
		return nil, errDocBad
	}
	b = b[532:]
	for len(b) >= 2 {
		if b[0] == 0xFF {
			break
		}
		if b[0] == 0xFE && b[1] == 0xB0 {
			change()
			b = b[min(3, len(b)):]
			continue
		}
		jump := false
		next := func() float32 {
			if len(b) == 0 {
				return 0
			}
			v := int(b[0])
			b = b[1:]
			if v&0x80 == 0 {
				if v >= 0x40 {
					v -= 0x80
				}
				return float32(v)
			}
			jump = jump || v&0x30 != 0
			v = v & 0x0F << 8
			if len(b) > 0 {
				v |= int(b[0])
				b = b[1:]
			}
			if v >= 0x800 {
				v -= 0x1000
			}
			return float32(v)
		}
		dx := next()
		dy := next()
		stitch(dx, -dy, jump)
	}
	return drawLines(out, s.px, craftPaper, 2.8)
}
