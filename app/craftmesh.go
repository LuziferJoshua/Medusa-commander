package app

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
	"math"
	gopath "path"
	"strconv"
	"strings"
)

// 3D-Modelle: Dreiecke einlesen und schräg von vorn oben beleuchtet malen.

type vec3 [3]float32

type mesh struct {
	tri   [][3]vec3
	lines [][]vec3 // nur Kanten, zum Beispiel aus STEP
}

const meshMost = 4_000_000 // Dreiecke

func (m *mesh) add(a, b, c vec3) {
	if len(m.tri) >= meshMost {
		panic(errDocSlow)
	}
	m.tri = append(m.tri, [3]vec3{a, b, c})
}

func (m *mesh) face(v []vec3, idx []int) {
	for i := 2; i < len(idx); i++ {
		a, b, c := idx[0], idx[i-1], idx[i]
		if min(a, b, c) >= 0 && max(a, b, c) < len(v) {
			m.add(v[a], v[b], v[c])
		}
	}
}

func meshOf(read func([]byte, *mesh) error) func(*craftSrc) (image.Image, error) {
	return func(s *craftSrc) (image.Image, error) {
		b, err := s.all()
		if err != nil {
			return nil, err
		}
		m := &mesh{}
		if err := read(b, m); err != nil {
			return nil, err
		}
		return m.draw(s.px)
	}
}

// viewIso: schräg von vorn oben. Je kleiner depth, desto näher.
func viewIso(x, y, z float64) (sx, sy, depth float64) {
	const ca, sa, ce, se = 0.8387, 0.5446, 0.8660, 0.5 // 33° gedreht, 30° von oben
	rx, ry := x*ca+y*sa, -x*sa+y*ca
	return rx, z*ce + ry*se, ry*ce - z*se
}

func (m *mesh) draw(px int) (image.Image, error) {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	ok := func(v vec3) bool {
		for _, f := range v {
			if !(f > -1e9 && f < 1e9) {
				return false
			}
		}
		return true
	}
	for i := range m.tri {
		t := &m.tri[i]
		if !ok(t[0]) || !ok(t[1]) || !ok(t[2]) {
			*t = [3]vec3{}
			continue
		}
		for j, v := range t {
			x, y, d := viewIso(float64(v[0]), float64(v[1]), float64(v[2]))
			t[j] = vec3{float32(x), float32(y), float32(d)}
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	for _, l := range m.lines {
		for j, v := range l {
			if !ok(v) {
				v = vec3{}
			}
			x, y, d := viewIso(float64(v[0]), float64(v[1]), float64(v[2]))
			l[j] = vec3{float32(x), float32(y), float32(d)}
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	if !(max(x1-x0, y1-y0) > 0) || math.IsInf(x1-x0, 0) {
		return nil, errDocBad
	}
	px = max(px, 960)
	cw, ch, k := craftFit(x1-x0, y1-y0, px)
	c := newCraftCanvas(cw, ch, craftDark)
	ox, oy := (float64(cw)-(x1-x0)*k)/2-x0*k, (float64(ch)+(y1-y0)*k)/2+y0*k
	zbuf := make([]float32, cw*ch)
	for i := range zbuf {
		zbuf[i] = math.MaxFloat32
	}
	for i := range m.tri {
		t := &m.tri[i]
		ux, uy, uz := float64(t[1][0]-t[0][0]), float64(t[1][1]-t[0][1]), float64(t[1][2]-t[0][2])
		vx, vy, vz := float64(t[2][0]-t[0][0]), float64(t[2][1]-t[0][1]), float64(t[2][2]-t[0][2])
		nx, ny, nz := uy*vz-uz*vy, uz*vx-ux*vz, ux*vy-uy*vx
		l := math.Sqrt(nx*nx + ny*ny + nz*nz)
		if l == 0 || nz == 0 {
			continue
		}
		if nz > 0 { // zum Betrachter hin, egal wie herum das Dreieck liegt
			nx, ny, nz = -nx, -ny, -nz
		}
		// Licht von links oben vorn, dazu etwas von rechts
		lit := 0.22 + 0.66*max((-0.45*nx+0.70*ny-0.55*nz)/l, 0) + 0.14*max((0.8*nx-0.6*nz)/l, 0)
		r, g, b := uint8(min(125*lit+40*lit*lit, 255)), uint8(min(205*lit+45*lit*lit, 255)), uint8(min(180*lit+45*lit*lit, 255))
		var sx, sy [3]float64
		for j := range 3 {
			sx[j], sy[j] = ox+float64(t[j][0])*k, oy-float64(t[j][1])*k
		}
		det := (sx[1]-sx[0])*(sy[2]-sy[0]) - (sx[2]-sx[0])*(sy[1]-sy[0])
		if math.Abs(det) < 1e-9 {
			continue
		}
		for y := max(int(min(sy[0], sy[1], sy[2])), 0); y <= min(int(max(sy[0], sy[1], sy[2])), ch-1); y++ {
			for x := max(int(min(sx[0], sx[1], sx[2])), 0); x <= min(int(max(sx[0], sx[1], sx[2])), cw-1); x++ {
				dx, dy := float64(x)+0.5-sx[0], float64(y)+0.5-sy[0]
				u := (dx*(sy[2]-sy[0]) - (sx[2]-sx[0])*dy) / det
				v := ((sx[1]-sx[0])*dy - dx*(sy[1]-sy[0])) / det
				if u < -1e-9 || v < -1e-9 || u+v > 1+1e-9 {
					continue
				}
				d := float32(float64(t[0][2]) + u*uz + v*vz)
				at := y*cw + x
				if d >= zbuf[at] {
					continue
				}
				zbuf[at] = d
				p := c.img.Pix[y*c.img.Stride+x*4:]
				p[0], p[1], p[2] = r, g, b
			}
		}
	}
	for _, l := range m.lines {
		for i := 1; i < len(l); i++ {
			p, q := l[i-1], l[i]
			c.stroke(ox+float64(p[0])*k, oy-float64(p[1])*k, ox+float64(q[0])*k, oy-float64(q[1])*k, float64(px)/500, color.RGBA{140, 225, 200, 255})
		}
	}
	return c.img, nil
}

func meshSTL(b []byte, m *mesh) error {
	if len(b) >= 84 {
		n := int(le.Uint32(b[80:]))
		if n > 0 && 84+50*n == len(b) || !bytes.HasPrefix(bytes.TrimSpace(b[:80]), []byte("solid")) {
			b = b[84:]
			for i := 0; i < n && len(b) >= 50; i, b = i+1, b[50:] {
				var t [3]vec3
				for j := range 9 {
					t[j/3][j%3] = math.Float32frombits(le.Uint32(b[12+4*j:]))
				}
				m.add(t[0], t[1], t[2])
			}
			return nil
		}
	}
	var t [3]vec3
	k := 0
	eachLine(b, func(f [][]byte) bool {
		if len(f) >= 4 && bytes.EqualFold(f[0], []byte("vertex")) {
			t[k] = vec3Of(f[1:])
			if k++; k == 3 {
				m.add(t[0], t[1], t[2])
				k = 0
			}
		}
		return true
	})
	return nil
}

// eachLine zerlegt Zeile für Zeile in Wörter. Die Wörter gelten nur bis zur nächsten Zeile.
func eachLine(b []byte, f func([][]byte) bool) {
	var words [][]byte
	for len(b) > 0 {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		words = words[:0]
		for i := 0; i < len(line); {
			for i < len(line) && line[i] <= ' ' {
				i++
			}
			from := i
			for i < len(line) && line[i] > ' ' {
				i++
			}
			if i > from {
				words = append(words, line[from:i])
			}
		}
		if len(words) > 0 && !f(words) {
			return
		}
	}
}

func f32(b []byte) float32 {
	f, _ := strconv.ParseFloat(string(b), 32)
	return float32(f)
}

func vec3Of(f [][]byte) (v vec3) {
	for i := range min(len(f), 3) {
		v[i] = f32(f[i])
	}
	return v
}

func meshOBJ(b []byte, m *mesh) error {
	var v []vec3
	var idx []int
	eachLine(b, func(f [][]byte) bool {
		switch string(f[0]) {
		case "v":
			p := vec3Of(f[1:])
			v = append(v, vec3{p[0], -p[2], p[1]}) // hier zeigt y nach oben
		case "f":
			idx = idx[:0]
			for _, w := range f[1:] {
				if i := bytes.IndexByte(w, '/'); i >= 0 {
					w = w[:i]
				}
				n, _ := strconv.Atoi(string(w))
				if n < 0 {
					n += len(v) + 1
				}
				idx = append(idx, n-1)
			}
			m.face(v, idx)
		}
		return true
	})
	return nil
}

func meshOFF(b []byte, m *mesh) error {
	var v []vec3
	nv := -1
	var idx []int
	eachLine(b, func(f [][]byte) bool {
		if f[0][0] == '#' {
			return true
		}
		if nv < 0 {
			if bytes.HasSuffix(f[0], []byte("OFF")) {
				f = f[1:]
			}
			if len(f) >= 2 {
				nv, _ = strconv.Atoi(string(f[0]))
			}
			return true
		}
		if len(v) < nv {
			v = append(v, vec3Of(f))
			return true
		}
		n, _ := strconv.Atoi(string(f[0]))
		idx = idx[:0]
		for _, w := range f[1:min(max(n, 0)+1, len(f))] {
			i, _ := strconv.Atoi(string(w))
			idx = append(idx, i)
		}
		m.face(v, idx)
		return true
	})
	return nil
}

var plySize = map[string]int{"char": 1, "uchar": 1, "int8": 1, "uint8": 1, "short": 2, "ushort": 2, "int16": 2, "uint16": 2,
	"int": 4, "uint": 4, "int32": 4, "uint32": 4, "float": 4, "float32": 4, "double": 8, "float64": 8}

func meshPLY(b []byte, m *mesh) error {
	type prop struct{ name, typ, count string }
	type element struct {
		name  string
		n     int
		props []prop
	}
	at := bytes.Index(b, []byte("end_header"))
	if !bytes.HasPrefix(b, []byte("ply")) || at < 0 {
		return errDocBad
	}
	var es []element
	format := ""
	for _, l := range strings.Split(string(b[:at]), "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) >= 2 && f[0] == "format":
			format = f[1]
		case len(f) >= 3 && f[0] == "element":
			n, _ := strconv.Atoi(f[2])
			es = append(es, element{name: f[1], n: n})
		case len(f) >= 3 && f[0] == "property" && len(es) > 0:
			p := prop{name: f[len(f)-1], typ: f[1]}
			if f[1] == "list" && len(f) >= 5 {
				p.count, p.typ = f[2], f[3]
			}
			if plySize[p.typ] == 0 || p.count != "" && plySize[p.count] == 0 {
				return errDocBad
			}
			e := &es[len(es)-1]
			e.props = append(e.props, p)
		}
	}
	b = b[at:]
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	var order binary.ByteOrder = binary.LittleEndian
	if strings.Contains(format, "big") {
		order = binary.BigEndian
	}
	text := format == "ascii"
	next := func(typ string) (float64, bool) {
		if text {
			b = bytes.TrimLeft(b, " \t\r\n")
			i := bytes.IndexAny(b[:min(len(b), 64)], " \t\r\n")
			if i < 0 {
				i = min(len(b), 64)
			}
			if i == 0 {
				return 0, false
			}
			f, _ := strconv.ParseFloat(string(b[:i]), 64)
			b = b[i:]
			return f, true
		}
		n := plySize[typ]
		if len(b) < n {
			return 0, false
		}
		var f float64
		switch typ {
		case "char", "int8":
			f = float64(int8(b[0]))
		case "uchar", "uint8":
			f = float64(b[0])
		case "short", "int16":
			f = float64(int16(order.Uint16(b)))
		case "ushort", "uint16":
			f = float64(order.Uint16(b))
		case "int", "int32":
			f = float64(int32(order.Uint32(b)))
		case "uint", "uint32":
			f = float64(order.Uint32(b))
		case "float", "float32":
			f = float64(math.Float32frombits(order.Uint32(b)))
		default:
			f = math.Float64frombits(order.Uint64(b))
		}
		b = b[n:]
		return f, true
	}
	var v []vec3
	var idx []int
	for _, e := range es {
		for range e.n {
			var p vec3
			for _, q := range e.props {
				if q.count == "" {
					f, ok := next(q.typ)
					if !ok {
						return nil
					}
					if i := strings.Index("xyz", q.name); i >= 0 && len(q.name) == 1 {
						p[i] = float32(f)
					}
					continue
				}
				n, ok := next(q.count)
				idx = idx[:0]
				for i := 0; ok && i < int(n); i++ {
					var f float64
					if f, ok = next(q.typ); ok {
						idx = append(idx, int(f))
					}
				}
				if !ok {
					return nil
				}
				if e.name == "face" && strings.HasPrefix(q.name, "vert") {
					m.face(v, idx)
				}
			}
			if e.name == "vertex" {
				v = append(v, p)
			}
		}
	}
	return nil
}

// ---- 3MF und AMF ----

// eachTag geht schnell durch XML: Bei Modellen sind das leicht hundert Megabyte. text ist,
// was direkt nach dem Element steht.
func eachTag(b []byte, f func(name string, attrs, text []byte)) {
	for {
		i := bytes.IndexByte(b, '<')
		if i < 0 {
			return
		}
		b = b[i+1:]
		j := bytes.IndexByte(b, '>')
		if j < 0 {
			return
		}
		tag := b[:j]
		b = b[j+1:]
		if len(tag) == 0 || tag[0] == '?' || tag[0] == '!' {
			continue
		}
		n := bytes.IndexAny(tag, " \t\r\n")
		if n < 0 {
			n = len(tag)
		}
		name := bytes.TrimSuffix(tag[:n], []byte("/"))
		if name[0] == '/' {
			f(string(name), nil, nil)
			continue
		}
		if c := bytes.IndexByte(name, ':'); c >= 0 {
			name = name[c+1:]
		}
		t := b
		if e := bytes.IndexByte(b, '<'); e >= 0 {
			t = b[:e]
		}
		f(string(name), tag[n:], t)
	}
}

func tagAttr(a []byte, name string) []byte {
	for from := 0; ; {
		i := bytes.Index(a[from:], []byte(name))
		if i < 0 {
			return nil
		}
		i += from
		from = i + len(name)
		if i > 0 && a[i-1] > ' ' && a[i-1] != ':' || from+1 >= len(a) || a[from] != '=' {
			continue
		}
		q := a[from+1]
		if e := bytes.IndexByte(a[from+2:], q); e >= 0 {
			return a[from+2:][:e]
		}
		return nil
	}
}

func tagInt(a []byte, name string) int {
	n, err := strconv.Atoi(string(tagAttr(a, name)))
	if err != nil {
		return -1
	}
	return n
}

type matrix3 [12]float32

func matrixOf(b []byte) matrix3 {
	m := matrix3{1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}
	if f := bytes.Fields(b); len(f) == 12 {
		for i := range f {
			m[i] = f32(f[i])
		}
	}
	return m
}

func (m matrix3) of(v vec3) vec3 {
	return vec3{v[0]*m[0] + v[1]*m[3] + v[2]*m[6] + m[9], v[0]*m[1] + v[1]*m[4] + v[2]*m[7] + m[10], v[0]*m[2] + v[1]*m[5] + v[2]*m[8] + m[11]}
}

type part3MF struct {
	path, id string
	m        matrix3
}

type object3MF struct {
	v     []vec3
	tri   [][3]int32
	parts []part3MF
}

func pic3MF(s *craftSrc) (image.Image, error) {
	z, err := openZip(s.r, s.size)
	if err != nil {
		return nil, err
	}
	if img := z.preview(); area(img) >= 100*100 {
		return dark(img)
	}
	objs := map[string]*object3MF{}
	var build []part3MF
	total := 0
	for n, f := range z.m {
		if !strings.EqualFold(gopath.Ext(n), ".model") {
			continue
		}
		b, err := zipPart(f)
		if err != nil {
			return nil, err
		}
		if total += len(b); total > 2*craftMost {
			return nil, errDocSlow
		}
		var o *object3MF
		part := func(a []byte) part3MF {
			p := strings.TrimPrefix(string(tagAttr(a, "path")), "/")
			if p == "" {
				p = n
			}
			return part3MF{p, string(tagAttr(a, "objectid")), matrixOf(tagAttr(a, "transform"))}
		}
		eachTag(b, func(name string, a, _ []byte) {
			switch name {
			case "object":
				o = &object3MF{}
				if t := string(tagAttr(a, "type")); t == "" || t == "model" { // keine Stützen
					objs[n+"|"+string(tagAttr(a, "id"))] = o
				}
			case "vertex":
				if o != nil {
					o.v = append(o.v, vec3{f32(tagAttr(a, "x")), f32(tagAttr(a, "y")), f32(tagAttr(a, "z"))})
				}
			case "triangle":
				if o != nil {
					o.tri = append(o.tri, [3]int32{int32(tagInt(a, "v1")), int32(tagInt(a, "v2")), int32(tagInt(a, "v3"))})
				}
			case "component":
				if o != nil {
					o.parts = append(o.parts, part(a))
				}
			case "item":
				build = append(build, part(a))
			}
		})
	}
	m := &mesh{}
	var put func(p part3MF, up []matrix3)
	put = func(p part3MF, up []matrix3) {
		o := objs[p.path+"|"+p.id]
		if o == nil || len(up) > 8 {
			return
		}
		up = append(up[:len(up):len(up)], p.m)
		at := func(i int32) (vec3, bool) {
			if i < 0 || int(i) >= len(o.v) {
				return vec3{}, false
			}
			v := o.v[i]
			for k := len(up) - 1; k >= 0; k-- {
				v = up[k].of(v)
			}
			return v, true
		}
		for _, t := range o.tri {
			a, ok1 := at(t[0])
			b, ok2 := at(t[1])
			c, ok3 := at(t[2])
			if ok1 && ok2 && ok3 {
				m.add(a, b, c)
			}
		}
		for _, q := range o.parts {
			put(q, up)
		}
	}
	for _, p := range build {
		put(p, nil)
	}
	return m.draw(s.px)
}

func openZip(r io.ReaderAt, size int64) (docZip, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return docZip{}, errDocBad
	}
	m := map[string]*zip.File{}
	for _, f := range z.File {
		m[strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")] = f
	}
	return docZip{m}, nil
}

func zipPart(f *zip.File) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, errDocBad
	}
	defer r.Close()
	return docBytes(r, craftMost)
}

func meshAMF(b []byte, m *mesh) error {
	if z, err := openDocZip(b); err == nil {
		for _, f := range z.m {
			if b, err = zipPart(f); err != nil {
				return err
			}
			break
		}
	}
	var v []vec3
	var t []int
	eachTag(b, func(name string, _, text []byte) {
		switch name {
		case "object":
			v = nil
		case "coordinates":
			v = append(v, vec3{})
		case "x", "y", "z":
			if len(v) > 0 {
				v[len(v)-1][name[0]-'x'] = f32(bytes.TrimSpace(text))
			}
		case "v1", "v2", "v3":
			n, _ := strconv.Atoi(string(bytes.TrimSpace(text)))
			if t = append(t, n); name == "v3" {
				m.face(v, t)
				t = t[:0]
			}
		}
	})
	return nil
}
