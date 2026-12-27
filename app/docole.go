package app

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

// Die alten Office-Formate (.doc, .xls, .ppt): eine Datei mit mehreren Strömen darin.

const oleMagic = "\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"

var le = binary.LittleEndian

type oleFile struct {
	b        []byte
	sec      int
	fat      []uint32
	mini     []byte
	miniFat  []uint32
	dir      []byte
	miniMost uint32
}

func (o *oleFile) sector(n uint32) []byte {
	at := (int(n) + 1) * o.sec
	if n > 1<<24 || at >= len(o.b) {
		return nil
	}
	return o.b[at:min(at+o.sec, len(o.b))]
}

func (o *oleFile) chain(n uint32) (out []byte) {
	for i := 0; n < 0xFFFFFFFA && int(n) < len(o.fat) && i <= len(o.fat); i++ {
		s := o.sector(n)
		if s == nil {
			break
		}
		out = append(out, s...)
		n = o.fat[n]
	}
	return out
}

func words32(b []byte) (out []uint32) {
	for ; len(b) >= 4; b = b[4:] {
		out = append(out, le.Uint32(b))
	}
	return out
}

func openOle(b []byte) (*oleFile, error) {
	if len(b) < 1024 || string(b[:8]) != oleMagic || b[0x1E] < 7 || b[0x1E] > 16 {
		return nil, errDocBad
	}
	o := &oleFile{b: b, sec: 1 << b[0x1E], miniMost: le.Uint32(b[0x38:])}
	list := words32(b[0x4C:0x200])
	for n, i := le.Uint32(b[0x44:]), 0; n < 0xFFFFFFFA && i < 4000; i++ { // weitere Teile der Liste
		s := o.sector(n)
		if len(s) < o.sec {
			break
		}
		list = append(list, words32(s[:o.sec-4])...)
		n = le.Uint32(s[o.sec-4:])
	}
	for _, n := range list {
		if n < 0xFFFFFFFA {
			o.fat = append(o.fat, words32(o.sector(n))...)
		}
	}
	o.dir = o.chain(le.Uint32(b[0x30:]))
	if len(o.dir) < 128 {
		return nil, errDocBad
	}
	o.mini = o.chain(le.Uint32(o.dir[0x74:]))
	o.miniFat = words32(o.chain(le.Uint32(b[0x3C:])))
	return o, nil
}

func utf16At(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = le.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func (o *oleFile) stream(name string) []byte {
	for d := o.dir; len(d) >= 128; d = d[128:] {
		n := int(le.Uint16(d[64:]))
		if n < 2 || n > 64 || !strings.EqualFold(utf16At(d[:n-2]), name) || d[66] != 2 {
			continue
		}
		first, size := le.Uint32(d[0x74:]), le.Uint32(d[0x78:])
		if size >= o.miniMost {
			s := o.chain(first)
			return s[:min(len(s), int(size))]
		}
		var out []byte
		for i := 0; first < 0xFFFFFFFA && int(first) < len(o.miniFat) && i <= len(o.miniFat); i++ {
			at := int(first) * 64
			if at+64 > len(o.mini) {
				break
			}
			out = append(out, o.mini[at:at+64]...)
			first = o.miniFat[first]
		}
		return out[:min(len(out), int(size))]
	}
	return nil
}

func readOle(b []byte) (*docPage, error) {
	o, err := openOle(b)
	if err != nil {
		return nil, err
	}
	if o.stream("EncryptedPackage") != nil {
		return nil, errDocLocked
	}
	if w := o.stream("WordDocument"); w != nil {
		return readDoc(o, w)
	}
	for _, n := range []string{"Workbook", "Book"} {
		if w := o.stream(n); w != nil {
			return readXls(w)
		}
	}
	if w := o.stream("PowerPoint Document"); w != nil {
		return readPpt(w)
	}
	return nil, errDocBad
}

func readDoc(o *oleFile, w []byte) (*docPage, error) {
	if len(w) < 0x1AA {
		return nil, errDocBad
	}
	flags := le.Uint16(w[0x0A:])
	if flags&0x100 != 0 {
		return nil, errDocLocked
	}
	tab := o.stream("0Table")
	if flags&0x200 != 0 {
		tab = o.stream("1Table")
	}
	fc, n := int(le.Uint32(w[0x1A2:])), int(le.Uint32(w[0x1A6:]))
	if n <= 0 || fc < 0 || fc+n > len(tab) {
		return nil, errDocBad
	}
	clx := tab[fc : fc+n]
	for len(clx) > 3 && clx[0] == 1 {
		clx = clx[min(3+int(le.Uint16(clx[1:])), len(clx)):]
	}
	if len(clx) < 5 || clx[0] != 2 {
		return nil, errDocBad
	}
	plc := clx[5:min(5+int(le.Uint32(clx[1:])), len(clx))]
	cnt := (len(plc) - 4) / 12
	left := int(le.Uint32(w[0x4C:])) // Zeichen im Haupttext
	var s strings.Builder
	for i := 0; i < cnt && left > 0 && s.Len() < docMaxText; i++ {
		chars := min(int(le.Uint32(plc[4*i+4:]))-int(le.Uint32(plc[4*i:])), left)
		at := int(le.Uint32(plc[4*(cnt+1)+8*i+2:]))
		left -= max(chars, 0)
		if at&(1<<30) != 0 {
			if at = (at &^ (3 << 30)) / 2; chars > 0 && at+chars <= len(w) {
				t, _ := charmap.Windows1252.NewDecoder().Bytes(w[at : at+chars])
				s.Write(t)
			}
		} else if chars > 0 && at+2*chars <= len(w) {
			s.WriteString(utf16At(w[at : at+2*chars]))
		}
	}
	p := &docPage{}
	var par strings.Builder
	var row []string
	var rows [][]string
	field := []bool{}
	hidden := func() bool {
		for _, f := range field {
			if f {
				return true
			}
		}
		return false
	}
	endTable := func() {
		if len(rows) > 0 {
			p.add(docBlock{table: rows})
			rows = nil
		}
	}
	for _, c := range s.String() {
		switch {
		case c == 0x13:
			field = append(field, true)
		case c == 0x14 && len(field) > 0:
			field[len(field)-1] = false
		case c == 0x15 && len(field) > 0:
			field = field[:len(field)-1]
		case hidden():
		case c == 7: // Zelle, eine leere danach beendet die Zeile
			if par.Len() == 0 && len(row) > 0 && (len(rows) == 0 || len(row) >= len(rows[0])) {
				if len(rows) < docMaxRows {
					rows = append(rows, row)
				}
				row = nil
			} else if len(row) < docMaxCols {
				row = append(row, strings.TrimSpace(par.String()))
			}
			par.Reset()
		case c == '\r' && len(row) > 0:
			par.WriteByte(' ')
		case c == '\r' || c == 0x0C:
			endTable()
			if !p.add(docBlock{runs: []docRun{{s: par.String()}}, gap: 4}) || c == 0x0C {
				return p, nil
			}
			par.Reset()
		case c == 0x0B:
			par.WriteByte('\n')
		case c == '\t' || c >= ' ':
			par.WriteRune(c)
		}
	}
	endTable()
	if par.Len() > 0 {
		p.add(docBlock{runs: []docRun{{s: par.String()}}})
	}
	return p, nil
}

// xlsText liest Zeichenketten, die über mehrere Datensätze laufen können.
type xlsText struct {
	parts [][]byte
	at    int
}

func (x *xlsText) next(n int) []byte {
	for len(x.parts) > 0 && x.at >= len(x.parts[0]) {
		x.parts, x.at = x.parts[1:], 0
	}
	if len(x.parts) == 0 {
		return nil
	}
	b := x.parts[0][x.at:]
	b = b[:min(len(b), n)]
	x.at += len(b)
	return b
}

func (x *xlsText) take(n int) []byte { // über die Grenzen hinweg
	var out []byte
	for len(out) < n {
		b := x.next(n - len(out))
		if b == nil {
			break
		}
		out = append(out, b...)
	}
	return append(out, make([]byte, max(n-len(out), 0))...)
}

func (x *xlsText) str() (string, bool) {
	h := x.next(3)
	if len(h) < 3 {
		return "", false
	}
	n, flags := int(le.Uint16(h)), h[2]
	runs, ext := 0, 0
	if flags&8 != 0 {
		runs = int(le.Uint16(x.take(2)))
	}
	if flags&4 != 0 {
		ext = int(le.Uint32(x.take(4)))
	}
	var s strings.Builder
	for n > 0 && len(x.parts) > 0 {
		if x.at >= len(x.parts[0]) { // im nächsten Datensatz steht die Breite neu davor
			if x.parts, x.at = x.parts[1:], 0; len(x.parts) == 0 {
				break
			}
			if f := x.next(1); len(f) == 1 {
				flags = flags&^1 | f[0]&1
			}
		}
		if flags&1 != 0 {
			b := x.next(2 * n)
			if len(b) < 2 {
				break
			}
			s.WriteString(utf16At(b))
			n -= len(b) / 2
		} else {
			b := x.next(n)
			if len(b) == 0 {
				break
			}
			for _, c := range b {
				s.WriteRune(rune(c))
			}
			n -= len(b)
		}
	}
	for skip := min(runs*4+ext, docMaxPart); skip > 0; {
		b := x.next(skip)
		if b == nil {
			break
		}
		skip -= len(b)
	}
	return s.String(), true
}

func readXls(w []byte) (*docPage, error) {
	type rec struct {
		id int
		d  []byte
	}
	next := func(at int) (rec, int) {
		if at < 0 || at+4 > len(w) {
			return rec{}, -1
		}
		n := int(le.Uint16(w[at+2:]))
		return rec{int(le.Uint16(w[at:])), w[at+4 : min(at+4+n, len(w))]}, at + 4 + n
	}
	var shared []string
	var xfs []int
	codes := map[int]string{}
	sheet := -1
	old := false
	for r, at := next(0); at > 0; r, at = next(at) {
		switch {
		case r.id == 0x809 && len(r.d) >= 2:
			old = le.Uint16(r.d) < 0x600
		case r.id == 0x2F:
			return nil, errDocLocked
		case r.id == 0x85 && len(r.d) >= 6 && sheet < 0 && r.d[4]&3 == 0 && r.d[5] == 0:
			sheet = int(le.Uint32(r.d))
		case r.id == 0xE0 && len(r.d) >= 4:
			xfs = append(xfs, int(le.Uint16(r.d[2:])))
		case r.id == 0x41E && len(r.d) > 5 && !old:
			x := &xlsText{parts: [][]byte{r.d[2:]}}
			codes[int(le.Uint16(r.d))], _ = x.str()
		case r.id == 0xFC && len(r.d) > 8:
			x := &xlsText{parts: [][]byte{r.d[8:]}}
			for c, to := next(at); to > 0 && c.id == 0x3C; c, to = next(to) {
				x.parts = append(x.parts, c.d)
			}
			for s, ok := x.str(); ok && len(shared) < 200000; s, ok = x.str() {
				shared = append(shared, s)
			}
		}
		if r.id == 0x0A {
			break
		}
	}
	var g docGrid
	num := func(d []byte, v float64) {
		id := 0
		if x := int(le.Uint16(d[4:])); x < len(xfs) {
			id = xfs[x]
		}
		g.set(int(le.Uint16(d)), int(le.Uint16(d[2:])), cellNumber(v, id, codes[id]))
	}
	rk := func(n uint32) float64 {
		v := float64(int32(n) >> 2)
		if n&2 == 0 {
			v = math.Float64frombits(uint64(n&^3) << 32)
		}
		if n&1 != 0 {
			v /= 100
		}
		return v
	}
	fr, fc, depth := -1, 0, 0
	for r, at := next(max(sheet, 0)); at > 0; r, at = next(at) {
		d := r.d
		switch {
		case r.id == 0x809:
			depth++
		case r.id == 0x0A:
			depth--
		case depth != 1 || len(d) < 6: // eingebettete Diagramme
		case r.id == 0xFD && len(d) >= 10:
			if i := int(le.Uint32(d[6:])); i < len(shared) {
				g.set(int(le.Uint16(d)), int(le.Uint16(d[2:])), shared[i])
			}
		case r.id == 0x204 && len(d) > 8:
			t := string(d[8:])
			if !old {
				x := &xlsText{parts: [][]byte{d[6:]}}
				t, _ = x.str()
			}
			g.set(int(le.Uint16(d)), int(le.Uint16(d[2:])), t)
		case r.id == 0x203 && len(d) >= 14:
			num(d, math.Float64frombits(le.Uint64(d[6:])))
		case r.id == 0x27E && len(d) >= 10:
			num(d, rk(le.Uint32(d[6:])))
		case r.id == 0xBD:
			for i := 0; 4+6*i+6 <= len(d)-2; i++ {
				c := append(append(append([]byte{}, d[:2]...), byte(int(le.Uint16(d[2:]))+i), byte((int(le.Uint16(d[2:]))+i)>>8)), d[4+6*i:6+6*i]...)
				num(c, rk(le.Uint32(d[6+6*i:])))
			}
		case r.id == 0x06 && len(d) >= 14:
			if d[12] == 0xFF && d[13] == 0xFF {
				if d[6] == 0 {
					fr, fc = int(le.Uint16(d)), int(le.Uint16(d[2:]))
				}
			} else {
				num(d, math.Float64frombits(le.Uint64(d[6:])))
			}
		}
		if r.id == 0x207 && fr >= 0 && len(d) > 2 {
			x := &xlsText{parts: [][]byte{d}}
			t, _ := x.str()
			g.set(fr, fc, t)
			fr = -1
		}
		if depth <= 0 && r.id == 0x0A {
			break
		}
	}
	return g.page()
}

// readPpt: die Texte der ersten Folie. Anordnung und Bilder fehlen.
func readPpt(w []byte) (*docPage, error) {
	var list, first []string
	slides, lists := 0, 0
	var walk func(b []byte, depth int, out *[]string)
	walk = func(b []byte, depth int, out *[]string) {
		for len(b) >= 8 && depth < 12 && len(*out) < 40 {
			ver, id, n := le.Uint16(b), le.Uint16(b[2:]), int(le.Uint32(b[4:]))
			d := b[8:min(8+max(n, 0), len(b))]
			b = b[8+len(d):]
			switch {
			case id == 1016 || id == 1008 || id == 1010: // Vorlagen und Notizen
			case id == 4080: // Texte aller Folien, der Reihe nach
				if lists++; ver>>4 == 0 {
					walk(d, depth+1, &list)
				}
			case id == 1011:
				if slides++; slides > 1 {
					return
				}
			case id == 1006:
				if first == nil {
					first = []string{}
					walk(d, depth+1, &first)
				}
			case id == 4000:
				*out = append(*out, utf16At(d))
			case id == 4008:
				t, _ := charmap.Windows1252.NewDecoder().Bytes(d)
				*out = append(*out, string(t))
			case ver&15 == 15:
				walk(d, depth+1, out)
			}
		}
	}
	var rest []string
	walk(w, 0, &rest)
	if len(list) == 0 {
		list = first
	}
	p := &docPage{w: 720, h: 540}
	for i, t := range list {
		size := 24.0
		if i == 0 {
			size = 36
		}
		for _, l := range strings.FieldsFunc(t, func(r rune) bool { return r == '\r' || r == '\v' }) {
			p.add(docBlock{runs: []docRun{{s: l, size: size}}, gap: 6})
		}
	}
	return p, nil
}

// ---- E-Mail ----

func readEml(b []byte) (*docPage, error) {
	m, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		return readText(b[:min(len(b), docMaxText)])
	}
	dec := mime.WordDecoder{CharsetReader: func(_ string, r io.Reader) (io.Reader, error) {
		return charmap.Windows1252.NewDecoder().Reader(r), nil
	}}
	p := &docPage{}
	for _, h := range [][2]string{{"Von", "From"}, {"An", "To"}, {"Betreff", "Subject"}, {"Datum", "Date"}} {
		v := m.Header.Get(h[1])
		if t, err := dec.DecodeHeader(v); err == nil {
			v = t
		}
		if v != "" {
			p.add(docTitle(h[0], v))
		}
	}
	p.add(docBlock{})
	var plain, rich string
	var part func(typ, enc string, r io.Reader, depth int)
	part = func(typ, enc string, r io.Reader, depth int) {
		kind, par, err := mime.ParseMediaType(typ)
		if err != nil {
			kind = "text/plain"
		}
		if strings.HasPrefix(kind, "multipart/") && depth < 6 {
			for mr := multipart.NewReader(r, par["boundary"]); ; {
				q, err := mr.NextRawPart()
				if err != nil {
					return
				}
				part(q.Header.Get("Content-Type"), q.Header.Get("Content-Transfer-Encoding"), q, depth+1)
			}
		}
		if kind != "text/plain" && kind != "text/html" {
			return
		}
		switch strings.ToLower(strings.TrimSpace(enc)) {
		case "base64":
			r = base64.NewDecoder(base64.StdEncoding, r)
		case "quoted-printable":
			r = quotedprintable.NewReader(r)
		}
		d, _ := io.ReadAll(io.LimitReader(r, 2<<20))
		if kind == "text/html" && rich == "" {
			rich = decode(d)
		} else if kind == "text/plain" && plain == "" {
			plain = decode(d)
		}
	}
	part(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body, 0)
	if plain != "" {
		p.blocks = append(p.blocks, textPage(plain, false).blocks...)
	} else {
		p.blocks = append(p.blocks, htmlPage(rich).blocks...)
	}
	return p, nil
}
