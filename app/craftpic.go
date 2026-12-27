package app

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/image/font/sfnt"
)

// Miniaturen für 3D-Druck, CAD, Plotter, Laser und Grafik. Steckt in der Datei schon ein
// Vorschaubild, nimmt Medusa das, sonst zeichnet es den Inhalt selbst.

const (
	craftMost  = 160 << 20 // größere müssten ganz in den Speicher und dauern zu lange
	craftAhead = 30 << 20  // größere nur, wenn sie zu sehen sind, nicht auf Vorrat
)

var (
	craftDark  = color.RGBA{26, 31, 32, 255}
	craftPaper = color.RGBA{250, 250, 247, 255}
	craftInk   = color.RGBA{25, 45, 60, 255}
)

type craftSrc struct {
	r    io.ReaderAt
	size int64
	px   int
	ext  string
}

var craftPics = func() map[string]func(*craftSrc) (image.Image, error) {
	m := map[string]func(*craftSrc) (image.Image, error){}
	for exts, f := range map[string]func(*craftSrc) (image.Image, error){
		".stl":                                   meshOf(meshSTL),
		".obj":                                   meshOf(meshOBJ),
		".ply":                                   meshOf(meshPLY),
		".off":                                   meshOf(meshOFF),
		".amf":                                   meshOf(meshAMF),
		".3mf":                                   pic3MF,
		".step .stp":                             picSTEP,
		".dxf":                                   picDXF,
		".dwg .dwt":                              picDWG,
		".plt .hpgl .hpg .hgl .hpgl2":            picHPGL,
		".gcode .gco .nc .cnc .ngc .tap .mpf":    picGcode,
		".bgcode":                                picBgcode,
		".dst .pes .pec":                         picStitch,
		".svg .svgz":                             picSVG,
		".psd .psb":                              picPSD,
		".blend":                                 picBlend,
		".lbrn .lbrn2 .xcs":                      picBase64,
		".ttf .otf .ttc .otc":                    picFont,
		".fcstd .f3d .sl1 .cdr .cdt":             picZip,
		".kra .ora .sketch .procreate .xd .idml": picZip,
		".skp .afdesign .afphoto .afpub .af":     picInside,
		".sldprt .sldasm .slddrw":                picSolid,
	} {
		for _, x := range strings.Fields(exts) {
			m[x] = f
		}
	}
	return m
}()

// craftDraw malt eine solche Datei, längere Kante höchstens px Bildpunkte.
func craftDraw(f io.Reader, x string, px int) (*image.RGBA, error) {
	s := &craftSrc{px: px, ext: x}
	if r, ok := f.(io.ReadSeeker); ok {
		if n, err := r.Seek(0, io.SeekEnd); err == nil {
			s.r, s.size = seekAt{r}, n
		}
	}
	if s.r == nil {
		b, err := docBytes(f, craftMost)
		if err != nil {
			return nil, err
		}
		s.r, s.size = bytes.NewReader(b), int64(len(b))
	}
	img, err := craftPics[x](s)
	if err != nil {
		return nil, err
	}
	if img == nil || img.Bounds().Empty() {
		return nil, errDocBad
	}
	if c, ok := img.(*image.RGBA); ok && c.Rect.Min == (image.Point{}) {
		return shrink(c, px), nil
	}
	return shrink(onPaper(img, craftPaper), px), nil
}

// seekAt: gelesen wird immer nur von einer Stelle aus.
type seekAt struct{ io.ReadSeeker }

func (s seekAt) ReadAt(b []byte, off int64) (int, error) {
	if _, err := s.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(s.ReadSeeker, b)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}

// part liest höchstens n Bytes ab off, am Ende der Datei weniger.
func (s *craftSrc) part(off, n int64) []byte {
	if off < 0 || off >= s.size {
		return nil
	}
	b := make([]byte, min(n, s.size-off))
	k, _ := s.r.ReadAt(b, off)
	return b[:k]
}

func (s *craftSrc) all() ([]byte, error) {
	if s.size > craftMost {
		return nil, errDocSlow
	}
	return s.part(0, s.size), nil
}

func onPaper(img image.Image, bg color.RGBA) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, image.NewUniform(bg), image.Point{}, draw.Src)
	draw.Draw(out, out.Rect, img, b.Min, draw.Over)
	return out
}

func dark(img image.Image) (image.Image, error) {
	if img == nil {
		return nil, errDocBad
	}
	return onPaper(img, craftDark), nil
}

func area(img image.Image) int {
	if img == nil {
		return 0
	}
	return img.Bounds().Dx() * img.Bounds().Dy()
}

// ---- Bilder, die schon in der Datei stecken ----

// picZip: das größte Vorschaubild aus einer gepackten Datei.
func picZip(s *craftSrc) (image.Image, error) {
	z, err := openZip(s.r, s.size)
	if err != nil {
		if s.ext == ".cdr" || s.ext == ".cdt" { // vor X4 nicht gepackt
			return picInside(s)
		}
		return nil, err
	}
	img := z.preview()
	if img == nil {
		return nil, errDocBad
	}
	if s.ext == ".fcstd" || s.ext == ".f3d" || s.ext == ".sl1" {
		return dark(img)
	}
	return img, nil
}

func (z docZip) preview() (best image.Image) {
	var names []string
	for n := range z.m {
		l := strings.ToLower(n)
		if isImage(l) && (strings.Contains(l, "thumb") || strings.Contains(l, "preview") || strings.HasPrefix(l, "metadata/plate_") || l == "mergedimage.png") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		l := strings.ToLower(n)
		if strings.Contains(l, "_small") || strings.Contains(l, "no_light") || strings.HasPrefix(l, "metadata/pick") {
			continue
		}
		if img := z.picture(n); area(img) > area(best) {
			best = img
		}
	}
	return best
}

// picInside sucht PNG- und JPEG-Bilder am Anfang und am Ende der Datei.
func picInside(s *craftSrc) (image.Image, error) {
	const most = 12 << 20
	parts := [][]byte{s.part(0, most)}
	if s.size > most {
		parts = append(parts, s.part(max(s.size-most, most), most))
	}
	var best image.Image
	for _, b := range parts {
		for _, magic := range []string{"\x89PNG\r\n\x1a\n", "\xff\xd8\xff"} {
			for at, n := 0, 0; n < 40; n++ {
				i := bytes.Index(b[at:], []byte(magic))
				if i < 0 {
					break
				}
				at += i
				if img := decodeSafe(b[at:]); area(img) > area(best) {
					best = img
				}
				at += len(magic)
			}
		}
	}
	if area(best) < 48*48 {
		return nil, errDocBad
	}
	return best, nil
}

// picSolid: SolidWorks bis 2014 legt sein Vorschaubild als eigenen Teil ab.
func picSolid(s *craftSrc) (image.Image, error) {
	if string(s.part(0, 8)) == oleMagic {
		b, err := s.all()
		if err != nil {
			return nil, err
		}
		if o, err := openOle(b); err == nil {
			if img := decodeSafe(o.stream("PreviewPNG")); img != nil {
				return img, nil
			}
		}
	}
	return picInside(s)
}

var craft64 = regexp.MustCompile(`(?:Thumbnail Source=|data:image/(?:png|jpeg);base64,)"?([A-Za-z0-9+/=\s]{200,})`)

// picBase64: LightBurn und xTool schreiben ihr Vorschaubild als Text in die Datei.
func picBase64(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	var best image.Image
	for _, m := range craft64.FindAllSubmatch(b, 8) {
		if img := base64Pic(m[1]); area(img) > area(best) {
			best = img
		}
	}
	if best == nil {
		return nil, errDocBad
	}
	return best, nil
}

func base64Pic(b []byte) image.Image {
	t := strings.TrimRight(strings.Join(strings.Fields(string(b)), ""), "=")
	raw, err := base64.RawStdEncoding.DecodeString(t)
	if err != nil {
		return nil
	}
	return decodeSafe(raw)
}

// picPSD: Photoshop legt ein kleines JPEG dazu. Affinity und GIMP lassen es oft weg.
func picPSD(s *craftSrc) (image.Image, error) {
	h := s.part(0, 30)
	if len(h) < 30 || string(h[:4]) != "8BPS" {
		return nil, errDocBad
	}
	be := binary.BigEndian
	at := 30 + int64(be.Uint32(h[26:]))
	n := s.part(at, 4)
	if len(n) < 4 {
		return nil, errDocBad
	}
	b := s.part(at+4, min(int64(be.Uint32(n)), 16<<20))
	for len(b) > 12 && string(b[:4]) == "8BIM" {
		id := be.Uint16(b[4:])
		name := (int(b[6]) + 2) &^ 1
		if 6+name+4 > len(b) {
			break
		}
		b = b[6+name:]
		size := int(be.Uint32(b))
		if size < 0 || 4+size > len(b) {
			break
		}
		if id == 1036 && size > 28 {
			if img := decodeSafe(b[4+28 : 4+size]); img != nil {
				return img, nil
			}
		}
		b = b[min(4+(size+1)&^1, len(b)):]
	}
	return nil, errDocBad
}

// picBlend: Blender legt das Bild als Block TEST an den Anfang.
func picBlend(s *craftSrc) (image.Image, error) {
	b := s.part(0, 4<<20)
	if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
		if z, err := gzip.NewReader(bytes.NewReader(b)); err == nil {
			b, _ = io.ReadAll(io.LimitReader(z, 8<<20))
		}
	}
	if len(b) < 12 || string(b[:7]) != "BLENDER" || b[8] != 'v' {
		return nil, errDocBad
	}
	head := 24
	if b[7] == '_' {
		head = 20
	}
	for at := 12; at+head+8 <= len(b); {
		size := int(le.Uint32(b[at+4:]))
		if string(b[at:at+4]) == "TEST" {
			d := b[at+head:]
			w, h := int(le.Uint32(d)), int(le.Uint32(d[4:]))
			if d = d[8:]; w <= 0 || h <= 0 || w > 4096 || h > 4096 || w*h*4 > len(d) {
				break
			}
			img := image.NewNRGBA(image.Rect(0, 0, w, h))
			for y := range h { // unten fängt es an
				copy(img.Pix[y*img.Stride:], d[(h-1-y)*w*4:][:w*4])
			}
			return dark(img)
		}
		if size < 0 || string(b[at:at+4]) == "ENDB" {
			break
		}
		at += head + size
	}
	return nil, errDocBad
}

// picDWG: AutoCAD legt eine kleine Vorschau dazu, je nach Fassung als BMP oder PNG.
func picDWG(s *craftSrc) (image.Image, error) {
	h := s.part(0, 0x11)
	if len(h) < 0x11 || string(h[:2]) != "AC" {
		return nil, errDocBad
	}
	d := s.part(int64(le.Uint32(h[0x0D:])), 21+9*8)
	if len(d) < 21 || d[0] != 0x1F || d[1] != 0x25 {
		return nil, errDocBad
	}
	n := int(d[20])
	var best image.Image
	for i := 0; i < n && 21+9*i+9 <= len(d); i++ {
		e := d[21+9*i:]
		b := s.part(int64(le.Uint32(e[1:])), min(int64(le.Uint32(e[5:])), 16<<20))
		var img image.Image
		switch e[0] {
		case 2:
			img = decodeSafe(bmpHead(b))
		case 6:
			img = decodeSafe(b)
		}
		if area(img) > area(best) {
			best = img
		}
	}
	if best == nil {
		return nil, errDocBad
	}
	return best, nil
}

// bmpHead setzt einem nackten Windows-Bild den Dateikopf davor.
func bmpHead(b []byte) []byte {
	if len(b) < 40 {
		return nil
	}
	colors := int(le.Uint32(b[32:]))
	if bits := le.Uint16(b[14:]); colors == 0 && bits <= 8 {
		colors = 1 << bits
	}
	h := make([]byte, 14, 14+len(b))
	copy(h, "BM")
	le.PutUint32(h[2:], uint32(14+len(b)))
	le.PutUint32(h[10:], uint32(14+int(le.Uint32(b))+4*colors))
	return append(h, b...)
}

// ---- Schriften ----

func picFont(s *craftSrc) (image.Image, error) {
	b, err := s.all()
	if err != nil {
		return nil, err
	}
	c, err := sfnt.ParseCollection(b)
	if err != nil {
		return nil, errDocBad
	}
	f, err := c.Font(0)
	if err != nil {
		return nil, errDocBad
	}
	lines := []string{"AaBbCc", "ÄÖÜ äöü ß", "Hamburg", "0123456789"}
	var buf sfnt.Buffer
	if g, err := f.GlyphIndex(&buf, 'a'); err != nil || g == 0 { // Symbolschrift: die ersten Zeichen zeigen
		lines = nil
		var row []rune
		for r := rune(0x21); r < 0xFFFF && len(lines) < 4; r++ {
			if g, _ := f.GlyphIndex(&buf, r); g != 0 {
				if row = append(row, r); len(row) == 5 {
					lines, row = append(lines, string(row)), nil
				}
			}
		}
		if len(row) > 0 {
			lines = append(lines, string(row))
		}
	}
	px := max(s.px, 600)
	c2 := newCraftCanvas(px, px*3/4, craftPaper)
	left, top, high := float64(px)*0.06, float64(px)*0.17, float64(px)*0.175
	drawn := false
	for i, l := range lines {
		size := high * 0.8
		if w := fontLine(f, &buf, nil, l, 0, 0, size); w > float64(px)*0.88 {
			size *= float64(px) * 0.88 / w
		}
		if fontLine(f, &buf, c2, l, left, top+high*float64(i), size) > 0 {
			drawn = true
		}
	}
	if !drawn {
		return nil, errDocBad
	}
	return c2.img, nil
}

// fontLine malt eine Zeile und liefert ihre Breite, ohne c wird nur gemessen.
func fontLine(f *sfnt.Font, buf *sfnt.Buffer, c *craftCanvas, s string, x, y, size float64) float64 {
	from, em := x, int(f.UnitsPerEm())
	ppem := fixedOf(em)
	k := size / float64(em)
	for _, r := range s {
		g, err := f.GlyphIndex(buf, r)
		if err != nil || g == 0 && r != ' ' {
			continue
		}
		if c != nil {
			if segs, err := f.LoadGlyph(buf, g, ppem, nil); err == nil {
				var p craftPath
				at := func(i int, sg sfnt.Segment) (float64, float64) {
					return x + float64(sg.Args[i].X)/64*k, y + float64(sg.Args[i].Y)/64*k
				}
				for _, sg := range segs {
					x1, y1 := at(0, sg)
					switch sg.Op {
					case sfnt.SegmentOpMoveTo:
						p.move(x1, y1)
					case sfnt.SegmentOpLineTo:
						p.line(x1, y1)
					case sfnt.SegmentOpQuadTo:
						x2, y2 := at(1, sg)
						p.quad(x1, y1, x2, y2, 8)
					case sfnt.SegmentOpCubeTo:
						x2, y2 := at(1, sg)
						x3, y3 := at(2, sg)
						p.cube(x1, y1, x2, y2, x3, y3, 10)
					}
				}
				c.fill(p, craftInk, 1, false)
			}
		}
		if adv, err := f.GlyphAdvance(buf, g, ppem, 0); err == nil {
			x += float64(adv) / 64 * k
		}
	}
	return x - from
}

func craftNum(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e12 {
		return 0
	}
	return f
}
