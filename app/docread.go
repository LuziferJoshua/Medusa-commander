package app

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"html"
	"image"
	"io"
	"math"
	gopath "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// Welche Dokumente eine Voransicht haben und wer sie liest.
var docReaders = func() map[string]func([]byte) (*docPage, error) {
	m := map[string]func([]byte) (*docPage, error){}
	for exts, f := range map[string]func([]byte) (*docPage, error){
		".docx .docm .dotx .dotm":       readDocx,
		".xlsx .xlsm .xltx":             readXlsx,
		".pptx .pptm .ppsx .potx":       readPptx,
		".odt .ott .odm":                readOdf,
		".ods .ots":                     readOdf,
		".odp .otp":                     readOdf,
		".doc .dot .xls .xlt .ppt .pps": readOle,
		".rtf":                          readRtf,
		".csv .tsv":                     readCsv,
		".html .htm .mht .xhtml":        readHtml,
		".epub":                         readEpub,
		".txt .md .log .nfo .ini .cfg .conf .srt .sub .vcf .ics .json .xml .js .ts .css .php .py .go .c .cpp .h .cs .java .rs .sh .bat .cmd .ps1 .vbs .lua .sql .yml .yaml .toml .tex .reg .inf .diz .m3u .m3u8 .eml": readText,
	} {
		for _, x := range strings.Fields(exts) {
			m[x] = f
		}
	}
	return m
}()

func isDoc(name string) bool {
	x := strings.ToLower(filepath.Ext(name))
	return x == ".pdf" || x == ".ai" || docReaders[x] != nil || craftPics[x] != nil
}

const (
	docMaxFile = 80 << 20 // größere Dokumente müssten ganz in den Speicher
	docMaxPart = 24 << 20 // so viel höchstens aus einem Teil der gepackten Datei
	docMaxText = 64 << 10 // mehr Text passt auf keine Seite
)

// docRender malt die erste Seite eines Dokuments, längere Kante px Bildpunkte.
// bg: nur auf Vorrat, wer wartet, hat Vorrang (errDocLater).
func docRender(path string, px int, bg bool) (img *image.RGBA, pages int, err error) {
	defer func() {
		if e := recover(); e != nil { // defekte Dateien dürfen nicht abstürzen
			img, err = nil, errDocBad
			if e == errDocSlow {
				err = errDocSlow
			}
		}
	}()
	f, err := openAny(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	x := strings.ToLower(filepath.Ext(path))
	if craftPics[x] != nil {
		img, err = craftDraw(f, x, px)
		return img, 0, err
	}
	if x == ".pdf" || x == ".ai" { // Illustrator legt ein PDF hinein
		if s, ok := f.(io.ReadSeeker); ok {
			if n, err := s.Seek(0, io.SeekEnd); err == nil {
				if _, err = s.Seek(0, io.SeekStart); err == nil {
					return pdfRender(s, n, px, bg)
				}
			}
		}
		b, err := docBytes(f, docMaxFile)
		if err != nil {
			return nil, 0, err
		}
		return pdfRender(bytes.NewReader(b), int64(len(b)), px, bg)
	}
	read := docReaders[x]
	if read == nil {
		return nil, 0, errDocBad
	}
	var b []byte
	switch x {
	case ".docx", ".docm", ".dotx", ".dotm", ".xlsx", ".xlsm", ".xltx", ".pptx", ".pptm", ".ppsx", ".potx", ".odt", ".ott", ".odm", ".ods", ".ots", ".odp", ".otp",
		".doc", ".dot", ".xls", ".xlt", ".ppt", ".pps", ".epub":
		b, err = docBytes(f, docMaxFile)
	case ".rtf", ".html", ".htm", ".mht", ".xhtml", ".eml": // Bilder und Vorspann kosten Platz
		b, err = io.ReadAll(io.LimitReader(f, 4<<20))
	default:
		b, err = io.ReadAll(io.LimitReader(f, docMaxText))
	}
	if err != nil {
		return nil, 0, err
	}
	var p *docPage
	switch {
	case bytes.HasPrefix(b, []byte("{\\rtf")): // Word speichert RTF gern als .doc
		p, err = readRtf(b)
	case x == ".eml":
		p, err = readEml(b)
	case bytes.HasPrefix(b, []byte(oleMagic)):
		p, err = readOle(b)
	case bytes.HasPrefix(b, []byte("PK\x03\x04")) && docIsOle[x]: // neues Format mit alter Endung
		p, err = map[byte]func([]byte) (*docPage, error){'d': readDocx, 'x': readXlsx, 'p': readPptx}[x[1]](b)
	default:
		p, err = read(b)
	}
	if err != nil {
		return nil, 0, err
	}
	if p == nil || p.empty() {
		return nil, 0, errDocBad
	}
	return p.render(px), 0, nil
}

var docIsOle = map[string]bool{".doc": true, ".dot": true, ".xls": true, ".xlt": true, ".ppt": true, ".pps": true}

func docBytes(r io.Reader, most int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, most+1))
	if err == nil && int64(len(b)) > most {
		err = errDocSlow
	}
	return b, err
}

// ---- gepackte Formate ----

type docZip struct{ m map[string]*zip.File }

func openDocZip(b []byte) (docZip, error) { return openZip(bytes.NewReader(b), int64(len(b))) }

func (z docZip) read(name string) []byte {
	f := z.m[strings.TrimPrefix(name, "/")]
	if f == nil {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	b, _ := io.ReadAll(io.LimitReader(r, docMaxPart))
	return b
}

func (z docZip) picture(name string) image.Image { return decodeSafe(z.read(name)) }

// decodeSafe entpackt ein Bild, aber keins mit Riesenmaßen.
func decodeSafe(b []byte) image.Image {
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width <= 0 || c.Height <= 0 || c.Width*c.Height > 60e6 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	return img
}

// rels: Nummer -> Ziel, zum Beispiel rId4 -> word/media/bild.png.
func (z docZip) rels(part string) map[string]string {
	dir, name := gopath.Split(part)
	m := map[string]string{}
	walkXML(z.read(dir+"_rels/"+name+".rels"), func(e xml.StartElement) bool {
		if e.Name.Local == "Relationship" {
			t := attr(e, "Target")
			if !strings.HasPrefix(t, "/") {
				t = gopath.Join(dir, t)
			}
			m[attr(e, "Id")] = strings.TrimPrefix(t, "/")
			m["type:"+gopath.Base(attr(e, "Type"))] = strings.TrimPrefix(t, "/")
		}
		return true
	}, nil, nil)
	return m
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func attrF(e xml.StartElement, name string) float64 {
	f, _ := strconv.ParseFloat(attr(e, name), 64)
	return f
}

// walkXML geht durch, bis start false liefert. Fehler beenden nur.
func walkXML(b []byte, start func(xml.StartElement) bool, text func(string), end func(string)) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		t, err := d.Token()
		if err != nil {
			return
		}
		switch t := t.(type) {
		case xml.StartElement:
			if start != nil && !start(t) {
				return
			}
		case xml.CharData:
			if text != nil {
				text(string(t))
			}
		case xml.EndElement:
			if end != nil {
				end(t.Name.Local)
			}
		}
	}
}

// ---- Word ----

type docStyle struct {
	size   float64
	b, i   bool
	align  int
	parent string
}

func isOn(e xml.StartElement) bool {
	v := attr(e, "val")
	return v != "0" && v != "false" && v != "none"
}

var wordAlign = map[string]int{"center": 1, "right": 2, "end": 2}

func readDocx(b []byte) (*docPage, error) {
	z, err := openDocZip(b)
	if err != nil {
		return nil, err
	}
	base := docStyle{size: 10}
	styles := map[string]docStyle{}
	id, std := "", ""
	cur := base
	walkXML(z.read("word/styles.xml"), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "docDefaults":
			id = "*"
			cur = base
		case "style":
			id, cur = attr(e, "styleId"), docStyle{}
			if attr(e, "type") == "paragraph" && attr(e, "default") == "1" {
				std = id
			}
		case "basedOn":
			cur.parent = attr(e, "val")
		case "sz":
			cur.size = attrF(e, "val") / 2
		case "b":
			cur.b = isOn(e)
		case "i":
			cur.i = isOn(e)
		case "jc":
			cur.align = wordAlign[attr(e, "val")]
		}
		return true
	}, nil, func(n string) {
		switch n {
		case "docDefaults":
			base = cur
		case "style":
			styles[id] = cur
		}
	})
	style := func(id string) docStyle {
		if _, ok := styles[id]; !ok {
			id = std
		}
		s := styles[id]
		for up, n := s.parent, 0; up != "" && n < 12; up, n = styles[up].parent, n+1 {
			o := styles[up]
			if s.size == 0 {
				s.size = o.size
			}
			s.b, s.i, s.align = s.b || o.b, s.i || o.i, max(s.align, o.align)
		}
		if s.size == 0 {
			s.size = base.size
		}
		return s
	}
	main := "word/document.xml"
	rel := z.rels(main)
	p := &docPage{}
	var (
		par          docBlock
		ps, rs       docStyle
		inText, inR  bool
		head         bool
		skip         int
		cell         strings.Builder
		row          []string
		rows         [][]string
		tables       int
		picW         float64
		pageW, pageH float64
	)
	flush := func() bool {
		if len(rows) > 0 {
			p.add(docBlock{table: rows})
			rows = nil
		}
		return len(p.blocks) < docMaxBlocks
	}
	depth := 0
	walkXML(z.read(main), func(e xml.StartElement) bool {
		n := e.Name.Local
		depth++
		if skip > 0 {
			return true
		}
		switch n {
		case "Fallback", "del", "instrText", "moveFrom", "footnotePr":
			skip = depth
		case "tbl":
			tables++
		case "tr":
			if tables == 1 {
				row = nil
			}
		case "tc":
			if tables == 1 {
				cell.Reset()
			}
		case "p":
			ps, head = style(""), false
			par = docBlock{gap: 4}
			if tables > 0 && cell.Len() > 0 {
				cell.WriteByte(' ')
			}
		case "pStyle":
			head = strings.Contains(strings.ToLower(attr(e, "val")), "eading") || strings.Contains(strings.ToLower(attr(e, "val")), "berschrift")
			ps = style(attr(e, "val"))
		case "numId":
			if v := attr(e, "val"); v != "0" && !head && !inR && len(par.runs) == 0 && tables == 0 {
				par.runs, par.indent = append(par.runs, docRun{s: "• ", size: ps.size}), 14
			}
		case "jc":
			if !inR && tables == 0 {
				ps.align = wordAlign[attr(e, "val")]
			}
		case "r":
			inR, rs = true, ps
		case "sz":
			if inR {
				rs.size = attrF(e, "val") / 2
			}
		case "b":
			if inR {
				rs.b = isOn(e)
			}
		case "i":
			if inR {
				rs.i = isOn(e)
			}
		case "t":
			inText = true
		case "tab":
			if inR {
				par.runs = append(par.runs, docRun{s: "\t", size: rs.size})
			}
		case "br", "cr":
			if attr(e, "type") == "page" {
				if len(p.blocks) > 0 && tables == 0 {
					return false
				}
			} else if inR {
				par.runs = append(par.runs, docRun{s: "\n", size: rs.size})
			}
		case "extent":
			picW = ptOf(attrF(e, "cx"))
		case "blip":
			if img := z.picture(rel[attr(e, "embed")]); img != nil && tables == 0 {
				p.add(docBlock{img: img, imgW: picW})
			}
		case "pgSz":
			pageW, pageH = attrF(e, "w")/20, attrF(e, "h")/20
		}
		return true
	}, func(s string) {
		if !inText || skip > 0 {
			return
		}
		if tables > 0 {
			cell.WriteString(s)
		} else {
			par.runs = append(par.runs, docRun{s, rs.b, rs.i, rs.size})
		}
	}, func(n string) {
		if skip > 0 {
			if depth == skip {
				skip = 0
			}
			depth--
			return
		}
		depth--
		switch n {
		case "t":
			inText = false
		case "r":
			inR = false
		case "p":
			if tables == 0 && len(p.blocks) < docMaxBlocks {
				par.align = ps.align
				p.add(par)
			}
		case "tc":
			if tables == 1 && len(row) < docMaxCols {
				row = append(row, cell.String())
			}
		case "tr":
			if tables == 1 && len(rows) < docMaxRows {
				rows = append(rows, row)
			}
		case "tbl":
			if tables--; tables == 0 {
				flush()
			}
		}
	})
	flush()
	if pageW > 100 && pageH > 100 {
		p.w, p.h = pageW, pageH
	}
	return p, nil
}

// ---- Excel ----

var (
	fmtQuoted = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]|\\.`)
	fmtDate   = regexp.MustCompile(`[yYdDjJtT]`)
	fmtTime   = regexp.MustCompile(`[hHsS]`)
)

// cellNumber schreibt eine Zahl, wie sie in der Tabelle ungefähr aussieht. id und code:
// das Zahlenformat.
func cellNumber(v float64, id int, code string) string {
	code = fmtQuoted.ReplaceAllString(code, "")
	date := id >= 14 && id <= 17 || id == 22 || id >= 27 && id <= 36 || id >= 164 && fmtDate.MatchString(code) && !strings.Contains(code, "General") && !strings.Contains(code, "Standard")
	clock := id >= 18 && id <= 22 || id >= 45 && id <= 47 || id >= 164 && fmtTime.MatchString(code)
	if (date || clock) && v >= 0 && v < 2958466 {
		t := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).Add(time.Duration(math.Round(v*86400)) * time.Second)
		switch {
		case date && clock:
			return t.Format("02.01.2006 15:04")
		case date:
			return t.Format("02.01.2006")
		}
		return t.Format("15:04")
	}
	dec := -1
	switch {
	case id == 1 || id == 3:
		dec = 0
	case id == 2 || id == 4 || id == 7 || id == 8 || id == 39 || id == 40 || id == 44:
		dec = 2
	case id == 9:
		return strconv.FormatFloat(v*100, 'f', 0, 64) + " %"
	case id == 10:
		return strings.Replace(strconv.FormatFloat(v*100, 'f', 2, 64), ".", ",", 1) + " %"
	case id >= 164:
		first, _, _ := strings.Cut(code, ";")
		if strings.Contains(first, "%") {
			v *= 100
		}
		if _, after, ok := strings.Cut(first, "."); ok {
			dec = 0
			for _, c := range after {
				if c != '0' && c != '#' {
					break
				}
				dec++
			}
		} else if strings.ContainsAny(first, "0#") {
			dec = 0
		}
		if strings.Contains(first, "%") {
			return strings.Replace(strconv.FormatFloat(v, 'f', dec, 64), ".", ",", 1) + " %"
		}
	}
	if dec < 0 {
		if s := strconv.FormatFloat(v, 'f', -1, 64); len(s) <= 12 {
			return strings.Replace(s, ".", ",", 1)
		}
		return strings.Replace(strconv.FormatFloat(v, 'g', 9, 64), ".", ",", 1)
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', min(dec, 10), 64), ".", ",", 1)
}

// cellAt: "BC12" -> Spalte 54, Zeile 11 (von 0).
func cellAt(ref string) (col, row int) {
	for i, c := range ref {
		if c < 'A' || c > 'Z' {
			row, _ = strconv.Atoi(ref[i:])
			break
		}
		col = min(col*26+int(c-'A')+1, 1<<20)
	}
	return col - 1, row - 1
}

// docGrid sammelt Zellen; leere Zeilen am Anfang und am Ende zählen nicht.
type docGrid struct{ rows [][]string }

func (g *docGrid) set(row, col int, s string) {
	if row < 0 || col < 0 || row >= docMaxRows || col >= docMaxCols || s == "" {
		return
	}
	for len(g.rows) <= row {
		g.rows = append(g.rows, nil)
	}
	for len(g.rows[row]) <= col {
		g.rows[row] = append(g.rows[row], "")
	}
	g.rows[row][col] = s
}

func (g *docGrid) page() (*docPage, error) {
	if len(g.rows) == 0 {
		return nil, errDocBad
	}
	wide := 0
	for _, r := range g.rows {
		wide = max(wide, len(r))
	}
	for i := range g.rows {
		for len(g.rows[i]) < wide {
			g.rows[i] = append(g.rows[i], "")
		}
	}
	w := clamp(int(tableWidth(g.rows))+28, 260, 842) // Seite so breit wie die Tabelle, dann ist sie lesbar
	return &docPage{margin: 14, w: float64(w), h: min(float64(w)*1.35, 842), blocks: []docBlock{{table: g.rows}}}, nil
}

func readXlsx(b []byte) (*docPage, error) {
	z, err := openDocZip(b)
	if err != nil {
		return nil, err
	}
	var shared []string
	var s strings.Builder
	in, ruby := false, false
	walkXML(z.read("xl/sharedStrings.xml"), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "si":
			s.Reset()
		case "rPh":
			ruby = true
		case "t":
			in = !ruby
		}
		return true
	}, func(t string) {
		if in {
			s.WriteString(t)
		}
	}, func(n string) {
		switch n {
		case "t":
			in = false
		case "rPh":
			ruby = false
		case "si":
			shared = append(shared, s.String())
		}
	})
	codes, xfs := map[int]string{}, []int{}
	cells := false
	walkXML(z.read("xl/styles.xml"), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "numFmt":
			codes[int(attrF(e, "numFmtId"))] = attr(e, "formatCode")
		case "cellXfs":
			cells = true
		case "xf":
			if cells {
				xfs = append(xfs, int(attrF(e, "numFmtId")))
			}
		}
		return true
	}, nil, func(n string) {
		if n == "cellXfs" {
			cells = false
		}
	})
	sheet := ""
	rel := z.rels("xl/workbook.xml")
	walkXML(z.read("xl/workbook.xml"), func(e xml.StartElement) bool {
		if e.Name.Local == "sheet" && attr(e, "state") == "" {
			for _, a := range e.Attr {
				if a.Name.Local == "id" {
					sheet = rel[a.Value]
				}
			}
		}
		return sheet == ""
	}, nil, nil)
	if sheet == "" {
		sheet = "xl/worksheets/sheet1.xml"
	}
	var g docGrid
	var typ string
	row, col, st := -1, -1, 0
	in = false
	walkXML(z.read(sheet), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "row":
			if r := int(attrF(e, "r")); r > 0 {
				row = r - 1
			} else {
				row++
			}
			col = -1
			return row < docMaxRows
		case "c":
			typ, st = attr(e, "t"), int(attrF(e, "s"))
			if r := attr(e, "r"); r != "" {
				col, _ = cellAt(r)
			} else {
				col++
			}
			s.Reset()
		case "v", "t":
			in = true
		}
		return true
	}, func(t string) {
		if in {
			s.WriteString(t)
		}
	}, func(n string) {
		switch n {
		case "v", "t":
			in = false
		case "c":
			t := s.String()
			switch typ {
			case "s":
				if i, err := strconv.Atoi(strings.TrimSpace(t)); err == nil && i >= 0 && i < len(shared) {
					t = shared[i]
				}
			case "b":
				t = map[string]string{"1": "WAHR", "0": "FALSCH"}[t]
			case "", "n":
				if v, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
					id := 0
					if st >= 0 && st < len(xfs) {
						id = xfs[st]
					}
					t = cellNumber(v, id, codes[id])
				}
			}
			g.set(row, col, t)
		}
	})
	return g.page()
}

// ---- PowerPoint ----

type docSpot struct{ x, y, w, h float64 }

// slideShapes liest Textkästen und Bilder einer Folie. spots: Plätze aus der Vorlage.
func slideShapes(b []byte, spots map[string]docSpot, pic func(string) image.Image) (out []docBox, own map[string]docSpot) {
	own = map[string]docSpot{}
	var box docBox
	var keys []string
	var par docBlock
	var size, std float64
	var bold, italic, in, has, inShape bool
	walkXML(b, func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "sp", "pic", "graphicFrame":
			box, keys, has, std, inShape = docBox{}, nil, false, 18, true
		case "ph":
			t, i := attr(e, "type"), attr(e, "idx")
			switch t {
			case "title", "ctrTitle":
				std = 36
				keys = []string{"t:title", "t:ctrTitle"}
			case "dt", "ftr", "sldNum":
				keys = []string{"t:" + t}
			default:
				std = 24
				if t == "" {
					t = "body"
				}
				keys = []string{"i:" + i, "t:" + t}
			}
		case "off":
			if inShape && !has {
				box.x, box.y = ptOf(attrF(e, "x")), ptOf(attrF(e, "y"))
			}
		case "ext":
			if inShape && !has && attr(e, "cx") != "" {
				box.w, box.h, has = ptOf(attrF(e, "cx")), ptOf(attrF(e, "cy")), true
			}
		case "p":
			par, size, bold, italic = docBlock{gap: 4}, 0, false, false
		case "pPr":
			par.align = map[string]int{"ctr": 1, "r": 2}[attr(e, "algn")]
			par.indent = attrF(e, "lvl") * 18
		case "rPr", "endParaRPr":
			size, bold, italic = attrF(e, "sz")/100, attr(e, "b") == "1", attr(e, "i") == "1"
		case "br":
			par.runs = append(par.runs, docRun{s: "\n", size: max(size, std)})
		case "t":
			in = true
		case "blip":
			if pic != nil && inShape {
				box.img = pic(attr(e, "embed"))
			}
		}
		return len(out) < 80
	}, func(s string) {
		if in {
			if size == 0 {
				size = std
			}
			par.runs = append(par.runs, docRun{s, bold, italic, size})
		}
	}, func(n string) {
		switch n {
		case "t":
			in = false
		case "p":
			if len(par.runs) > 0 {
				box.blocks = append(box.blocks, par)
			}
		case "sp", "pic", "graphicFrame":
			inShape = false
			for _, k := range keys {
				if has {
					own[k] = docSpot{box.x, box.y, box.w, box.h}
				} else if s, ok := spots[k]; ok {
					box.x, box.y, box.w, box.h, has = s.x, s.y, s.w, s.h, true
				}
			}
			if box.img != nil || len(box.blocks) > 0 {
				if box.w <= 0 {
					box.x, box.y, box.w, box.h = 40, 40+float64(len(out))*110, 640, 100
				}
				out = append(out, box)
			}
		}
	})
	return out, own
}

func readPptx(b []byte) (*docPage, error) {
	z, err := openDocZip(b)
	if err != nil {
		return nil, err
	}
	p := &docPage{w: 720, h: 540}
	rel := z.rels("ppt/presentation.xml")
	slide := ""
	walkXML(z.read("ppt/presentation.xml"), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "sldId":
			for _, a := range e.Attr {
				if t := rel[a.Value]; slide == "" && a.Name.Local == "id" && t != "" {
					slide = t
				}
			}
		case "sldSz":
			p.w, p.h = ptOf(attrF(e, "cx")), ptOf(attrF(e, "cy"))
		}
		return true
	}, nil, nil)
	if slide == "" {
		slide = "ppt/slides/slide1.xml"
	}
	sr := z.rels(slide)
	layout := sr["type:slideLayout"]
	master := z.rels(layout)["type:slideMaster"]
	_, spots := slideShapes(z.read(master), nil, nil)
	_, more := slideShapes(z.read(layout), spots, nil)
	for k, v := range more {
		spots[k] = v
	}
	p.boxes, _ = slideShapes(z.read(slide), spots, func(id string) image.Image { return z.picture(sr[id]) })
	if len(p.boxes) == 0 {
		if img := z.picture("docProps/thumbnail.jpeg"); img != nil {
			p.boxes = []docBox{{w: p.w, h: p.h, img: img}}
		}
	}
	return p, nil
}

// ---- OpenOffice / LibreOffice ----

// ptLen: "2.5cm" in Punkt.
func ptLen(s string) float64 {
	for unit, k := range map[string]float64{"cm": 28.3465, "mm": 2.83465, "in": 72, "pt": 1, "px": 0.75} {
		if n, ok := strings.CutSuffix(s, unit); ok {
			f, _ := strconv.ParseFloat(n, 64)
			return f * k
		}
	}
	return 0
}

func readOdf(b []byte) (*docPage, error) {
	z, err := openDocZip(b)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(z.read("META-INF/manifest.xml"), []byte("encryption-data")) {
		return nil, errDocLocked
	}
	styles := map[string]docStyle{}
	p := &docPage{}
	layout, sizes := "", map[string][2]float64{}
	name, cur := "", docStyle{}
	style := func(e xml.StartElement) {
		switch e.Name.Local {
		case "style", "default-style":
			name, cur = attr(e, "name"), docStyle{parent: attr(e, "parent-style-name")}
			if e.Name.Local == "default-style" {
				if attr(e, "family") != "paragraph" {
					name = "-"
				} else {
					name = "*"
				}
			}
		case "text-properties":
			if f := ptLen(attr(e, "font-size")); f > 0 {
				cur.size = f
			}
			cur.b = attr(e, "font-weight") == "bold"
			cur.i = attr(e, "font-style") == "italic"
		case "paragraph-properties":
			cur.align = wordAlign[attr(e, "text-align")]
		}
	}
	styleEnd := func(n string) {
		if n == "style" || n == "default-style" {
			styles[name] = cur
		}
	}
	walkXML(z.read("styles.xml"), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "page-layout":
			layout = attr(e, "name")
		case "page-layout-properties":
			sizes[layout] = [2]float64{ptLen(attr(e, "page-width")), ptLen(attr(e, "page-height"))}
		case "master-page":
			if s := sizes[attr(e, "page-layout-name")]; p.w == 0 && s[0] > 50 && s[1] > 50 {
				p.w, p.h = s[0], s[1]
			}
		}
		style(e)
		return true
	}, nil, styleEnd)
	get := func(id string) docStyle {
		s := styles[id]
		for up, n := s.parent, 0; up != "" && n < 12; up, n = styles[up].parent, n+1 {
			o := styles[up]
			if s.size == 0 {
				s.size = o.size
			}
			s.b, s.i, s.align = s.b || o.b, s.i || o.i, max(s.align, o.align)
		}
		if s.size == 0 {
			s.size = styles["*"].size
		}
		return s
	}
	var (
		g               docGrid
		stack           []docStyle
		par             docBlock
		cell            strings.Builder
		inPar, sheet    bool
		slide           bool
		box             *docBox
		tables, list    int
		row, col, reps  int
		value, bodySeen bool
		picW            float64
		skip            int
		depth           int
	)
	put := func(s string) {
		if !inPar || skip > 0 {
			return
		}
		if tables > 0 {
			cell.WriteString(s)
			return
		}
		t := docStyle{}
		if len(stack) > 0 {
			t = stack[len(stack)-1]
		}
		if n := len(par.runs); n > 0 && par.runs[n-1].b == t.b && par.runs[n-1].i == t.i && par.runs[n-1].size == t.size {
			par.runs[n-1].s += s
		} else {
			par.runs = append(par.runs, docRun{s, t.b, t.i, t.size})
		}
	}
	walkXML(z.read("content.xml"), func(e xml.StartElement) bool {
		n := e.Name.Local
		depth++
		if skip > 0 {
			return true
		}
		if !bodySeen {
			style(e)
		}
		switch n {
		case "body":
			bodySeen = true
		case "spreadsheet":
			sheet = true
		case "annotation", "notes", "tracked-changes", "forms", "shapes":
			skip = depth
		case "page":
			if slide {
				return false // nur die erste Folie
			}
			slide = true
		case "frame", "custom-shape":
			picW = ptLen(attr(e, "width"))
			if slide {
				p.boxes = append(p.boxes, docBox{x: ptLen(attr(e, "x")), y: ptLen(attr(e, "y")), w: picW, h: ptLen(attr(e, "height"))})
				box = &p.boxes[len(p.boxes)-1]
			}
		case "image":
			if img := z.picture(attr(e, "href")); img != nil {
				if box != nil {
					box.img = img
				} else if tables == 0 {
					p.add(docBlock{img: img, imgW: picW})
				}
			}
		case "list":
			list++
		case "p", "h":
			inPar = true
			st := get(attr(e, "style-name"))
			if slide && st.size == 0 {
				st.size = 24
			}
			stack = append(stack[:0], st)
			par = docBlock{align: st.align, gap: 4}
			if list > 0 && tables == 0 {
				par.indent = 14 * float64(list)
				put("• ")
			}
			if tables > 0 && cell.Len() > 0 {
				cell.WriteByte(' ')
			}
		case "span":
			t := docStyle{}
			if len(stack) > 0 {
				t = stack[len(stack)-1]
			}
			s := styles[attr(e, "style-name")]
			if s.size > 0 {
				t.size = s.size
			}
			t.b, t.i = t.b || s.b, t.i || s.i
			stack = append(stack, t)
		case "tab":
			put("\t")
		case "line-break":
			put("\n")
		case "s":
			put(strings.Repeat(" ", clamp(int(attrF(e, "c")), 1, 40)))
		case "table":
			if tables++; tables == 1 {
				g, row = docGrid{}, 0
			}
		case "table-row":
			if tables == 1 {
				col = 0
			}
		case "table-cell", "covered-table-cell":
			if tables == 1 {
				cell.Reset()
				reps = max(int(attrF(e, "number-columns-repeated")), 1)
			}
		}
		return !(sheet && row >= docMaxRows) && len(p.blocks) < docMaxBlocks
	}, put, func(n string) {
		if skip > 0 {
			if depth == skip {
				skip = 0
			}
			depth--
			return
		}
		depth--
		if !bodySeen {
			styleEnd(n)
		}
		switch n {
		case "span":
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case "list":
			list--
		case "p", "h":
			inPar = false
			if tables > 0 || skip > 0 {
				break
			}
			if box != nil {
				box.blocks = append(box.blocks, par)
			} else if !slide {
				p.add(par)
			}
		case "frame", "custom-shape":
			box = nil
		case "table-cell", "covered-table-cell":
			if tables == 1 {
				for i := range min(reps, docMaxCols) {
					g.set(row, col+i, cell.String())
				}
				col += reps
			}
		case "table-row":
			if tables == 1 {
				row++
			}
		case "table":
			if tables--; tables == 0 && len(g.rows) > 0 && !(sheet && value) {
				value = true // von einer Mappe nur das erste Blatt mit Inhalt
				p.add(docBlock{table: g.rows})
			}
		}
	})
	if sheet {
		return g.pageOr(p)
	}
	return p, nil
}

func (g *docGrid) pageOr(p *docPage) (*docPage, error) {
	if len(p.blocks) > 0 {
		g.rows = p.blocks[0].table
	}
	return g.page()
}

// ---- Text, CSV, RTF, HTML ----

func readText(b []byte) (*docPage, error) {
	s := decode(b)
	if n := strings.Count(s[:min(len(s), 4096)], "\x00"); n > 8 { // kein Text
		return nil, errDocBad
	}
	return textPage(s, true), nil
}

func textPage(s string, mono bool) *docPage {
	p := &docPage{mono: mono, margin: 32}
	size, wide := 11.0, 0
	if mono {
		size = 9
	}
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		l = cutRunes(strings.TrimRight(l, "\r "), 2000)
		wide = max(wide, min(len(l), 100))
		if !p.add(docBlock{runs: []docRun{{s: l, size: size}}}) {
			break
		}
	}
	if mono {
		p.w = float64(clamp(int(float64(wide)*5.45)+66, 300, 595))
		p.h = p.w * 1.4
	}
	return p
}

func readCsv(b []byte) (*docPage, error) {
	s := decode(b)
	if first, rest, _ := strings.Cut(s, "\n"); strings.HasPrefix(first, "sep=") {
		s = rest
	}
	head, _, _ := strings.Cut(s, "\n")
	r := csv.NewReader(strings.NewReader(s))
	r.Comma, r.LazyQuotes, r.FieldsPerRecord = ',', true, -1
	most := 0
	for _, c := range ";,\t|" {
		if n := strings.Count(head, string(c)); n > most {
			most, r.Comma = n, c
		}
	}
	var g docGrid
	for row := range docMaxRows {
		l, err := r.Read()
		if err != nil {
			break
		}
		for col, t := range l {
			g.set(row, col, strings.TrimSpace(t))
		}
	}
	return g.page()
}

var codePages = map[int]*charmap.Charmap{437: charmap.CodePage437, 850: charmap.CodePage850, 852: charmap.CodePage852, 1250: charmap.Windows1250, 1251: charmap.Windows1251,
	1252: charmap.Windows1252, 1253: charmap.Windows1253, 1254: charmap.Windows1254, 1257: charmap.Windows1257, 10000: charmap.Macintosh}

func readRtf(b []byte) (*docPage, error) {
	type state struct {
		docStyle
		skip bool
		uc   int
	}
	p := &docPage{}
	cp := charmap.Windows1252
	st := state{docStyle: docStyle{size: 12}, uc: 1}
	var stack []state
	var par docBlock
	var row []string
	var rows [][]string
	var cell strings.Builder
	table, drop := false, 0
	put := func(s string) {
		switch {
		case st.skip:
		case drop > 0:
			drop--
		case table:
			cell.WriteString(s)
		default:
			if n := len(par.runs); n > 0 && par.runs[n-1].b == st.b && par.runs[n-1].i == st.i && par.runs[n-1].size == st.size {
				par.runs[n-1].s += s
			} else {
				par.runs = append(par.runs, docRun{s, st.b, st.i, st.size})
			}
		}
	}
	endTable := func() {
		if len(rows) > 0 {
			p.add(docBlock{table: rows})
			rows = nil
		}
	}
	endPar := func() {
		endTable()
		par.align, par.gap = st.align, 3
		p.add(par)
		par = docBlock{}
	}
loop:
	for i := 0; i < len(b) && len(p.blocks) < docMaxBlocks; i++ {
		switch c := b[i]; c {
		case '{':
			if len(stack) > 500 {
				break loop
			}
			stack = append(stack, st)
		case '}':
			if len(stack) == 0 {
				break loop
			}
			st, stack = stack[len(stack)-1], stack[:len(stack)-1]
		case '\r', '\n':
		case '\\':
			i++
			if i >= len(b) {
				break loop
			}
			if c := b[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
				switch c {
				case '\'':
					if i+2 < len(b) {
						n, err := strconv.ParseUint(string(b[i+1:i+3]), 16, 8)
						if i += 2; err == nil {
							put(string(cp.DecodeByte(byte(n))))
						}
					}
				case '*':
					st.skip = true
				case '~':
					put(" ")
				case '\\', '{', '}':
					put(string(rune(c)))
				}
				continue
			}
			from := i
			for i < len(b) && (b[i] >= 'a' && b[i] <= 'z' || b[i] >= 'A' && b[i] <= 'Z') {
				i++
			}
			word := string(b[from:i])
			from = i
			if i < len(b) && b[i] == '-' {
				i++
			}
			for i < len(b) && b[i] >= '0' && b[i] <= '9' {
				i++
			}
			num, err := strconv.Atoi(string(b[from:i]))
			has := err == nil
			if i >= len(b) || b[i] != ' ' {
				i--
			}
			switch word {
			case "fonttbl", "colortbl", "stylesheet", "info", "pict", "object", "header", "footer", "headerl", "headerr", "headerf", "footerl", "footerr", "footerf", "footnote", "fldinst", "xmlnstbl", "themedata", "listtable", "listoverridetable", "rsidtbl", "generator", "datastore", "latentstyles":
				st.skip = true
			case "bin":
				i += max(num, 0)
			case "ansicpg":
				if m := codePages[num]; m != nil {
					cp = m
				}
			case "uc":
				st.uc = num
			case "u":
				if num < 0 {
					num += 65536
				}
				drop = 0
				put(string(rune(num)))
				if !st.skip {
					drop = st.uc
				}
				continue
			case "b":
				st.b = !has || num != 0
			case "i":
				st.i = !has || num != 0
			case "fs":
				st.size = float64(num) / 2
			case "plain":
				st.b, st.i, st.size = false, false, 12
			case "pard":
				st.align = 0
				table = false
			case "intbl":
				table = true
			case "qc":
				st.align = 1
			case "qr":
				st.align = 2
			case "ql", "qj":
				st.align = 0
			case "tab":
				put("\t")
			case "line":
				put("\n")
			case "emdash":
				put("—")
			case "endash":
				put("–")
			case "bullet":
				put("•")
			case "lquote":
				put("‘")
			case "rquote":
				put("’")
			case "ldblquote":
				put("“")
			case "rdblquote":
				put("”")
			case "par", "sect":
				if st.skip {
					break
				}
				if table {
					cell.WriteByte(' ')
				} else {
					endPar()
				}
			case "cell":
				if !st.skip && len(row) < docMaxCols {
					row = append(row, strings.TrimSpace(cell.String()))
				}
				cell.Reset()
			case "row":
				if !st.skip && len(rows) < docMaxRows && len(row) > 0 {
					rows = append(rows, row)
				}
				row = nil
			case "page":
				if len(p.blocks) > 0 && !st.skip {
					break loop
				}
			}
			drop = 0
		default:
			if c >= 0x80 {
				put(string(cp.DecodeByte(c)))
			} else {
				put(string(rune(c)))
			}
		}
	}
	endTable()
	if len(par.runs) > 0 {
		endPar()
	}
	return p, nil
}

var (
	htmlDrop  = regexp.MustCompile(`(?is)<!--.*?-->|<(script|style|head|noscript|svg)\b.*?</(script|style|head|noscript|svg)\s*>`)
	htmlTag   = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9]*)([^>]*)>|<[!?][^>]*>`)
	htmlSpace = regexp.MustCompile(`[ \t\r\n]+`)
)

func readHtml(b []byte) (*docPage, error) { return htmlPage(decode(b)), nil }

func htmlPage(s string) *docPage {
	p := &docPage{}
	s = htmlDrop.ReplaceAllString(s, " ")
	var par docBlock
	bold, ital, head, pre, list := 0, 0, 0.0, false, 0
	var row []string
	var rows [][]string
	var cell strings.Builder
	table := 0
	text := func(t string) {
		t = html.UnescapeString(t)
		if !pre {
			t = htmlSpace.ReplaceAllString(t, " ")
		}
		if table > 0 {
			cell.WriteString(t)
			return
		}
		if len(par.runs) == 0 && !pre {
			t = strings.TrimLeft(t, " ")
		}
		if t != "" {
			par.runs = append(par.runs, docRun{t, bold > 0 || head > 0, ital > 0, max(head, 11)})
		}
	}
	end := func() {
		if len(par.runs) > 0 {
			par.gap = 6
			p.add(par)
		}
		par = docBlock{indent: 14 * float64(list)}
	}
	at := 0
	for _, m := range htmlTag.FindAllStringSubmatchIndex(s, 60000) {
		if len(p.blocks) >= docMaxBlocks {
			break
		}
		text(s[at:m[0]])
		at = m[1]
		if m[4] < 0 {
			continue
		}
		open := m[2] == m[3]
		d := -1
		if open {
			d = 1
		}
		switch n := strings.ToLower(s[m[4]:m[5]]); n {
		case "b", "strong", "th":
			bold = max(bold+d, 0)
		case "i", "em":
			ital = max(ital+d, 0)
		case "h1", "h2", "h3", "h4", "h5", "h6":
			end()
			if head = 0; open {
				head = map[string]float64{"h1": 22, "h2": 17, "h3": 14}[n]
				head = max(head, 12)
			}
		case "ul", "ol":
			list = max(list+d, 0)
			end()
		case "li":
			if end(); open {
				par.runs = append(par.runs, docRun{s: "• ", size: 11})
			}
		case "pre":
			end()
			pre = open
		case "br":
			if table == 0 {
				par.runs = append(par.runs, docRun{s: "\n", size: 11})
			}
		case "table":
			if table = max(table+d, 0); table == 0 && len(rows) > 0 {
				p.add(docBlock{table: rows})
				rows = nil
			} else if open {
				t := par
				if par = (docBlock{}); len(t.runs) > 0 {
					p.add(t)
				}
			}
		case "tr":
			if table == 1 && !open && len(row) > 0 && len(rows) < docMaxRows {
				rows = append(rows, row)
			}
			row = nil
			cell.Reset()
		case "p", "div", "section", "article", "header", "footer", "blockquote", "title", "hr", "address", "dt", "dd":
			if table == 0 {
				end()
			}
		}
		if n := strings.ToLower(s[m[4]:m[5]]); (n == "td" || n == "th") && table == 1 {
			if !open && len(row) < docMaxCols {
				row = append(row, strings.TrimSpace(cell.String()))
			}
			cell.Reset()
		}
	}
	text(s[at:])
	end()
	return p
}

func readEpub(b []byte) (*docPage, error) {
	z, err := openDocZip(b)
	if err != nil {
		return nil, err
	}
	opf := ""
	walkXML(z.read("META-INF/container.xml"), func(e xml.StartElement) bool {
		if e.Name.Local == "rootfile" {
			opf = attr(e, "full-path")
		}
		return opf == ""
	}, nil, nil)
	files := map[string]string{}
	cover, coverID := "", ""
	var spine []string
	walkXML(z.read(opf), func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "meta":
			if attr(e, "name") == "cover" {
				coverID = attr(e, "content")
			}
		case "item":
			href := gopath.Join(gopath.Dir(opf), html.UnescapeString(strings.ReplaceAll(attr(e, "href"), "%20", " ")))
			files[attr(e, "id")] = href
			if strings.Contains(attr(e, "properties"), "cover-image") {
				cover = href
			}
		case "itemref":
			spine = append(spine, attr(e, "idref"))
		}
		return true
	}, nil, nil)
	if cover == "" {
		cover = files[coverID]
	}
	if img := z.picture(cover); img != nil {
		w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
		return &docPage{w: w, h: h, boxes: []docBox{{w: w, h: h, img: img}}}, nil
	}
	p := &docPage{}
	for _, id := range spine[:min(len(spine), 12)] {
		if files[id] == "" {
			continue
		}
		o := htmlPage(string(z.read(files[id])))
		if p.blocks = append(p.blocks, o.blocks...); len(p.blocks) > 30 {
			break
		}
	}
	return p, nil
}

func docTitle(name, val string) docBlock {
	return docBlock{runs: []docRun{{name + ": ", true, false, 11}, {val, false, false, 11}}}
}

func pageNo(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("  Seite 1 von %d", n)
}
