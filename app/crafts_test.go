package app

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Zum Ansehen: MEDUSA_CRAFT = Ordner mit Dateien, MEDUSA_CRAFTOUT = dahin kommen die Bilder.
func TestCraftLook(t *testing.T) {
	dir, out := os.Getenv("MEDUSA_CRAFT"), os.Getenv("MEDUSA_CRAFTOUT")
	if dir == "" {
		t.Skip("nur auf Wunsch")
	}
	l, _ := os.ReadDir(dir)
	for _, e := range l {
		t0 := time.Now()
		img, _, err := docRender(filepath.Join(dir, e.Name()), 480, false)
		t.Log(e.Name(), time.Since(t0).Round(time.Millisecond), err)
		if err != nil {
			continue
		}
		f, _ := os.Create(filepath.Join(out, strings.ReplaceAll(e.Name(), ".", "_")+".png"))
		png.Encode(f, img)
		f.Close()
	}
}

// craftSamples: von jeder Art eine kleine Datei. Ein Quader 40×20×10 oder ein Rechteck 40×20.
func craftSamples() map[string]string {
	v := [][3]int{{0, 0, 0}, {40, 0, 0}, {40, 20, 0}, {0, 20, 0}, {0, 0, 10}, {40, 0, 10}, {40, 20, 10}, {0, 20, 10}}
	q := [][4]int{{0, 3, 2, 1}, {4, 5, 6, 7}, {0, 1, 5, 4}, {1, 2, 6, 5}, {2, 3, 7, 6}, {3, 0, 4, 7}}
	var tri [][3]int
	for _, f := range q {
		tri = append(tri, [3]int{f[0], f[1], f[2]}, [3]int{f[0], f[2], f[3]})
	}
	var txt, obj, off, ply, xv, xt strings.Builder
	bin := bytes.NewBuffer(make([]byte, 80))
	binary.Write(bin, le, uint32(len(tri)))
	fmt.Fprintf(&off, "OFF\n%d %d 0\n", len(v), len(q))
	fmt.Fprintf(&ply, "ply\nformat ascii 1.0\nelement vertex %d\nproperty float x\nproperty float y\nproperty float z\nelement face %d\nproperty list uchar int vertex_indices\nend_header\n", len(v), len(q))
	for _, p := range v {
		fmt.Fprintf(&obj, "v %d %d %d\n", p[0], p[1]-10, p[2])
		fmt.Fprintf(&off, "%d %d %d\n", p[0], p[1], p[2])
		fmt.Fprintf(&ply, "%d %d %d\n", p[0], p[1], p[2])
		fmt.Fprintf(&xv, `<vertex x="%d" y="%d" z="%d"/>`, p[0], p[1], p[2])
	}
	for _, f := range q {
		fmt.Fprintf(&obj, "f %d/1 %d/2 %d/3 %d\n", f[0]+1, f[1]+1, f[2]+1, f[3]+1)
		fmt.Fprintf(&off, "4 %d %d %d %d\n", f[0], f[1], f[2], f[3])
		fmt.Fprintf(&ply, "4 %d %d %d %d\n", f[0], f[1], f[2], f[3])
	}
	txt.WriteString("solid quader\n")
	for _, t := range tri {
		binary.Write(bin, le, [3]float32{})
		txt.WriteString("facet normal 0 0 0\nouter loop\n")
		for _, i := range t {
			binary.Write(bin, le, [3]float32{float32(v[i][0]), float32(v[i][1]), float32(v[i][2])})
			fmt.Fprintf(&txt, "vertex %d %d %d\n", v[i][0], v[i][1], v[i][2])
		}
		txt.WriteString("endloop\nendfacet\n")
		bin.Write([]byte{0, 0})
		fmt.Fprintf(&xt, `<triangle v1="%d" v2="%d" v3="%d"/>`, t[0], t[1], t[2])
	}
	var mf bytes.Buffer
	z := zip.NewWriter(&mf)
	w, _ := z.Create("3D/3dmodel.model")
	fmt.Fprintf(w, `<?xml version="1.0"?><model><resources><object id="1" type="model"><mesh><vertices>%s</vertices><triangles>%s</triangles></mesh></object><object id="2"><components><component objectid="1" transform="1 0 0 0 1 0 0 0 1 5 5 5"/></components></object></resources><build><item objectid="2"/></build></model>`, &xv, &xt)
	z.Close()
	step := "ISO-10303-21;\nDATA;\n"
	for i, p := range v {
		step += fmt.Sprintf("#%d=CARTESIAN_POINT('a;b',(%d.,%d.,%d.));\n#%d=VERTEX_POINT('',#%d);\n", 10+i, p[0], p[1], p[2], 30+i, 10+i)
	}
	for i, e := range [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}, {4, 5}, {5, 6}, {6, 7}, {7, 4}, {0, 4}, {1, 5}, {2, 6}, {3, 7}} {
		step += fmt.Sprintf("#%d=EDGE_CURVE('',#%d,#%d,#99,.T.);\n", 50+i, 30+e[0], 30+e[1])
	}
	pair := func(l ...any) string {
		s := ""
		for _, x := range l {
			s += fmt.Sprintln(x)
		}
		return s
	}
	return map[string]string{
		"a.stl": bin.String(), "b.stl": txt.String(), "a.obj": obj.String(), "a.off": off.String(), "a.ply": ply.String(), "a.3mf": mf.String(), "a.step": step + "ENDSEC;\n",
		"a.plt": "IN;SP1;PU0,0;PD40,0,40,20,0,20,0,0;SP0;",
		"a.dxf": pair(0, "SECTION", 2, "BLOCKS", 0, "BLOCK", 2, "B", 10, 1, 20, 1, 0, "LINE", 10, 1, 20, 1, 11, 41, 21, 1, 0, "ENDBLK", 0, "ENDSEC", 0, "SECTION", 2, "ENTITIES",
			0, "LWPOLYLINE", 70, 1, 10, 0, 20, 0, 10, 40, 20, 0, 10, 40, 20, 20, 10, 0, 20, 20, 0, "INSERT", 2, "B", 10, 0, 20, 10, 0, "ENDSEC", 0, "EOF"),
		"a.gcode": "G90\nM82\nG1 Z0.2\nG0 X0 Y0\nG1 X40 Y0 E1\nG1 X40 Y20 E2\nG1 X0 Y20 E3\nG1 X0 Y0 E4\nG0 X500 Y500\n",
		"a.nc":    "%\nG21 G90 (ein (Kommentar)\nG0 X-900 Y0\nG0 X0 Y0\nG1 Z-1 F50\nG1 X40\nY20\nX0\nY0\nG0 X900\nM30\n",
		"a.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"><defs><rect width="900" height="900"/></defs><g transform="scale(2)"><path d="m0 0h20v10H0z" fill="#ff0000"/></g></svg>`,
	}
}

func TestCrafts(t *testing.T) {
	dir := t.TempDir()
	for name, data := range craftSamples() {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(data), 0o644)
		img, _, err := docRender(p, 480, false)
		if err != nil {
			t.Error(name, err)
			continue
		}
		w, h := img.Rect.Dx(), img.Rect.Dy()
		if max(w, h) != 480 || w <= h {
			t.Errorf("%s: %d×%d", name, w, h)
		}
		// So viel vom Bild ist bemalt: Flächen mehr, Linien weniger, aber nie nichts.
		n, bg := 0, img.RGBAAt(1, 1)
		for i := range w * h {
			if img.RGBAAt(i%w, i/w) != bg {
				n++
			}
		}
		if part := float64(n) / float64(w*h); part < 0.01 || part > 0.95 || hasMesh(p) && name != "a.step" && part < 0.3 {
			t.Errorf("%s: %.3f bemalt", name, part)
		}
		if name == "a.svg" && img.RGBAAt(w/2, h/2) != (color.RGBA{255, 0, 0, 255}) {
			t.Error("Farbe", img.RGBAAt(w/2, h/2))
		}
		if m, err := meshLoad(p); hasMesh(p) && (err != nil || math.Abs(m.r-math.Hypot(20, 10)) > 0.01 || m.z != 5) {
			t.Error(name, "Maße zum Drehen", err, m)
		}
	}
}

// Kaputte Dateien dürfen nichts abstürzen lassen und nicht hängen.
func TestCraftsBroken(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	data := craftSamples()
	if dir := os.Getenv("MEDUSA_CRAFT"); dir != "" { // auch mit echten
		l, _ := os.ReadDir(dir)
		for _, e := range l {
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			data[e.Name()] = string(b)
		}
	}
	end := time.Now().Add(6 * time.Second)
	n := 0
	for time.Now().Before(end) {
		for name, s := range data {
			b := []byte(s)
			switch r.Intn(3) {
			case 0:
				b = b[:r.Intn(len(b))]
			case 1:
				for range 1 + r.Intn(8) {
					b[r.Intn(len(b))] = byte(r.Intn(256))
				}
			case 2: // Zahlen aufblasen
				for range 1 + r.Intn(5) {
					if i := r.Intn(len(b)); b[i] >= '0' && b[i] <= '9' {
						b = slices.Insert(b, i, []byte("99999999999")[:1+r.Intn(10)]...)
					}
				}
			}
			t0 := time.Now()
			func() {
				defer func() { recover() }() // fängt sonst docRender ab
				craftDraw(bytes.NewReader(b), strings.ToLower(filepath.Ext(name)), 160)
			}()
			if d := time.Since(t0); d > 4*time.Second {
				os.WriteFile(filepath.Join(os.TempDir(), "langsam-"+name), b, 0o644)
				t.Error(name, "dauert", d)
			}
			n++
		}
	}
	t.Log(n, "Versuche")
}

func TestSpin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.stl")
	os.WriteFile(path, []byte(craftSamples()["a.stl"]), 0o644)
	was, bg := Focused.Load(), atomic.LoadInt32(&bgQuality)
	defer func() { Focused.Store(was); atomic.StoreInt32(&bgQuality, bg); clearPreview() }()
	Focused.Store(true)
	atomic.StoreInt32(&bgQuality, BgStill)
	setPreview(path, 1, 1, 40, 20)
	spinStart(path, 480, 300)
	time.Sleep(100 * time.Millisecond)
	if SpinFrame(path, 0, nil) != 0 {
		t.Error("dreht bei Standbild")
	}
	atomic.StoreInt32(&bgQuality, 0)
	spinStart(path, 480, 300)
	seq := func() int { return SpinFrame(path, 0, nil) }
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 300 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error(what)
	}
	wait("dreht nicht", func() bool { return seq() > 3 })
	SpinFrame(path, 0, func(i *image.RGBA) {
		if i.Rect.Dx() != spinPx || i.Rect.Dy() != 625 {
			t.Error(i.Rect)
		}
	})
	atomic.StoreInt32(&bgQuality, BgStill) // hält an, das Bild bleibt stehen
	time.Sleep(150 * time.Millisecond)
	at := seq()
	if time.Sleep(200 * time.Millisecond); at == 0 || seq() != at {
		t.Error("läuft bei Standbild weiter", at, seq())
	}
	atomic.StoreInt32(&bgQuality, 0)
	wait("läuft nicht weiter", func() bool { return seq() > at })
	clearPreview()
	wait("Voransicht ist zu", func() bool { return seq() == 0 })
}
