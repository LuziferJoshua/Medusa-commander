package app

import (
	"bytes"
	"image"
	"math"
	"strconv"
	"strings"
)

// STEP: das Austauschformat der CAD-Programme. Medusa zeichnet die Kanten des Modells.
// Die Lage einzelner Teile einer Baugruppe zueinander wertet es nicht aus.

type stepFile struct {
	m map[int]string // Nummer -> „NAME(…)“
}

func meshSTEP(b []byte, m *mesh) error {
	if !bytes.Contains(b[:min(len(b), 4096)], []byte("ISO-10303-21")) {
		return errDocBad
	}
	s := stepFile{map[int]string{}}
	want := [][]byte{[]byte("CARTESIAN_POINT"), []byte("DIRECTION"), []byte("VERTEX_POINT"), []byte("EDGE_CURVE"), []byte("CIRCLE"), []byte("ELLIPSE"),
		[]byte("AXIS2_PLACEMENT_3D"), []byte("B_SPLINE_CURVE"), []byte("SURFACE_CURVE"), []byte("SEAM_CURVE"), []byte("TRIMMED_CURVE"), []byte("INTERSECTION_CURVE")}
	var edges []int
	for len(b) > 0 {
		i := stepEnd(b)
		l := bytes.TrimSpace(b[:i])
		b = b[min(i+1, len(b)):]
		if len(l) == 0 || l[0] != '#' {
			continue
		}
		eq := bytes.IndexByte(l, '=')
		if eq < 0 {
			continue
		}
		id, err := strconv.Atoi(string(bytes.TrimSpace(l[1:eq])))
		if err != nil {
			continue
		}
		v := bytes.TrimSpace(l[eq+1:])
		for k, w := range want {
			if bytes.HasPrefix(v, w) || len(v) > 0 && v[0] == '(' && k == 7 && bytes.Contains(v, w) {
				s.m[id] = string(v)
				if k == 3 {
					edges = append(edges, id)
				}
				break
			}
		}
	}
	n := 0
	for _, id := range edges {
		a := stepArgs(s.m[id])
		if len(a) < 5 {
			continue
		}
		from, ok1 := s.vertex(a[1])
		to, ok2 := s.vertex(a[2])
		if !ok1 || !ok2 {
			continue
		}
		if a[4] == ".F." { // die Kurve läuft andersherum
			from, to = to, from
		}
		l := s.curve(stepRef(a[3]), from, to, 0)
		if n += len(l); n > 4e6 {
			return errDocSlow
		}
		m.lines = append(m.lines, l)
	}
	if n == 0 {
		return errDocBad
	}
	return nil
}

// stepEnd: Position des Strichpunkts, der nicht in einem Text steht.
func stepEnd(b []byte) int {
	text := false
	for i, c := range b {
		if c == '\'' {
			text = !text
		} else if c == ';' && !text {
			return i
		}
	}
	return len(b)
}

// stepArgs zerlegt „NAME(a,(b,c),d)“ in a, (b,c) und d.
func stepArgs(s string) (out []string) {
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return nil
	}
	depth, from, text := 0, i+1, false
	for j := i; j < len(s); j++ {
		switch c := s[j]; {
		case c == '\'':
			text = !text
		case text:
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return append(out, strings.TrimSpace(s[from:j]))
			}
		case c == ',' && depth == 1:
			out = append(out, strings.TrimSpace(s[from:j]))
			from = j + 1
		}
	}
	return out
}

func stepRef(s string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(s, "#"))
	return n
}

func stepNums(s string) (out []float64) {
	for _, w := range stepArgs(s) {
		out = append(out, craftNum(w))
	}
	return out
}

func (s stepFile) point(id int) (p [3]float64, ok bool) {
	a := stepArgs(s.m[id])
	if len(a) < 2 {
		return p, false
	}
	return p, copy(p[:], stepNums(a[1])) == 3
}

func (s stepFile) vertex(ref string) (p [3]float64, ok bool) {
	a := stepArgs(s.m[stepRef(ref)])
	if len(a) < 2 {
		return p, false
	}
	return s.point(stepRef(a[1]))
}

func cross(a, b [3]float64) [3]float64 {
	return [3]float64{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func dot3(a, b [3]float64) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

func unit3(a [3]float64) [3]float64 {
	l := math.Sqrt(dot3(a, a))
	if l == 0 {
		return a
	}
	return [3]float64{a[0] / l, a[1] / l, a[2] / l}
}

func v32(p [3]float64) vec3 { return vec3{float32(p[0]), float32(p[1]), float32(p[2])} }

func (s stepFile) curve(id int, from, to [3]float64, depth int) []vec3 {
	straight := []vec3{v32(from), v32(to)}
	e := s.m[id]
	a := stepArgs(e)
	name, _, _ := strings.Cut(e, "(")
	name = strings.TrimSpace(name)
	switch {
	case depth > 4 || e == "":
		return straight
	case name == "SURFACE_CURVE" || name == "SEAM_CURVE" || name == "TRIMMED_CURVE" || name == "INTERSECTION_CURVE":
		if len(a) > 1 {
			return s.curve(stepRef(a[1]), from, to, depth+1)
		}
	case (name == "CIRCLE" || name == "ELLIPSE") && len(a) > 2:
		ax := stepArgs(s.m[stepRef(a[1])])
		if len(ax) < 2 {
			return straight
		}
		c, ok := s.point(stepRef(ax[1]))
		if !ok {
			return straight
		}
		z, x := [3]float64{0, 0, 1}, [3]float64{1, 0, 0}
		if len(ax) > 2 {
			if d, ok := s.point(stepRef(ax[2])); ok {
				z = unit3(d)
			}
		}
		if math.Abs(z[0]) > 0.9 {
			x = [3]float64{0, 1, 0}
		}
		if len(ax) > 3 {
			if d, ok := s.point(stepRef(ax[3])); ok {
				x = d
			}
		}
		y := unit3(cross(z, x))
		x = cross(y, z)
		r1 := craftNum(a[2])
		r2 := r1
		if name == "ELLIPSE" && len(a) > 3 {
			r2 = craftNum(a[3])
		}
		if r1 <= 0 || r2 <= 0 {
			return straight
		}
		angle := func(p [3]float64) float64 {
			d := [3]float64{p[0] - c[0], p[1] - c[1], p[2] - c[2]}
			return math.Atan2(dot3(d, y)/r2, dot3(d, x)/r1)
		}
		a0, a1 := angle(from), angle(to)
		if a1 <= a0+1e-7 {
			a1 += 2 * math.Pi
		}
		n := max(int((a1-a0)/(math.Pi/24)), 2)
		var out []vec3
		for i := 0; i <= n; i++ {
			sn, cs := math.Sincos(a0 + (a1-a0)*float64(i)/float64(n))
			out = append(out, v32([3]float64{c[0] + x[0]*cs*r1 + y[0]*sn*r2, c[1] + x[1]*cs*r1 + y[1]*sn*r2, c[2] + x[2]*cs*r1 + y[2]*sn*r2}))
		}
		return out
	case strings.Contains(e, "B_SPLINE_CURVE"):
		// einfach: B_SPLINE_CURVE_WITH_KNOTS('',Grad,(Punkte),…,(Anzahl),(Knoten),…)
		// gewichtet: ( … B_SPLINE_CURVE(Grad,(Punkte),…) B_SPLINE_CURVE_WITH_KNOTS((Anzahl),(Knoten),…) … RATIONAL_B_SPLINE_CURVE((Gewichte)) … )
		var deg int
		var pts, mult, knot, weight string
		part := func(n string) []string {
			if i := strings.Index(strings.ReplaceAll(e, " ", ""), n+"("); i >= 0 {
				return stepArgs(strings.ReplaceAll(e, " ", "")[i:])
			}
			return nil
		}
		if e[0] == '(' {
			b, k, w := part("B_SPLINE_CURVE"), part("B_SPLINE_CURVE_WITH_KNOTS"), part("RATIONAL_B_SPLINE_CURVE")
			if len(b) > 1 {
				deg, pts = stepRef(b[0]), b[1]
			}
			if len(k) > 1 {
				mult, knot = k[0], k[1]
			}
			if len(w) > 0 {
				weight = w[0]
			}
		} else if len(a) > 2 {
			deg, pts = stepRef(a[1]), a[2]
			if len(a) > 7 {
				mult, knot = a[6], a[7]
			}
		}
		var ctrl [][3]float64
		for _, r := range stepArgs(pts) {
			p, ok := s.point(stepRef(r))
			if !ok {
				return straight
			}
			ctrl = append(ctrl, p)
		}
		if len(ctrl) < 2 {
			return straight
		}
		var knots []float64
		ks := stepNums(knot)
		for i, n := range stepNums(mult) {
			for j := 0; i < len(ks) && j < int(n) && j < 64; j++ {
				knots = append(knots, ks[i])
			}
		}
		var out []vec3
		for _, p := range nurbs(deg, knots, ctrl, stepNums(weight)) {
			out = append(out, v32(p))
		}
		return out
	}
	return straight
}

func picSTEP(s *craftSrc) (image.Image, error) { return meshOf(meshSTEP)(s) }
