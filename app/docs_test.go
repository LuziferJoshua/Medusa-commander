package app

import (
	"archive/zip"
	"bytes"
	"image"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"medusa2/tcl"
)

func pageText(p *docPage) string {
	var b strings.Builder
	var add func([]docBlock)
	add = func(l []docBlock) {
		for _, k := range l {
			for _, r := range k.runs {
				if r.b {
					b.WriteString("*")
				}
				b.WriteString(r.s)
			}
			for _, r := range k.table {
				b.WriteString("[" + strings.Join(r, "|") + "]")
			}
			b.WriteString("\n")
		}
	}
	add(p.blocks)
	for _, x := range p.boxes {
		add(x.blocks)
	}
	return b.String()
}

// Echte Dateien aus LibreOffice und Pandoc in testdata/docs.
func TestDocs(t *testing.T) {
	brief := []string{"Große Überschrift", "Kapitel 7", "Testabsatz", "Umlauten: äöüß ÄÖÜ", "1.234,56 €", "[A|B][1|2]"}
	sheet := []string{"[Name|Ort|Betrag]", "[Person 1|Köln|12,5]"}
	want := map[string][]string{
		"brief.docx": brief, "brief.doc": brief, "brief.odt": brief, "brief.rtf": brief, "brief.html": brief, "brief.pdf": nil,
		"tabelle.xlsx": sheet, "tabelle.xls": sheet, "tabelle.ods": {"[Name|Ort|Betrag]", "[Person 1|Köln|12.5]"}, "tabelle.csv": {"[Name|Ort|Betrag]", "[Person 1|Köln|12.5]"},
		"folie.pptx": {"Große Präsentation", "Test"}, "folie.ppt": {"Große Präsentation", "Test"}, "folie.odp": {"Große Präsentation", "Test"},
		"buch.epub": {"Kapitel eins", "*fettem", "äöüß"}, "notiz.txt": {"Einkaufsliste für Größe", "Brötchen"}, "post.eml": {"Schöne Grüße", "Hallo Zoë, 5 €"},
	}
	files, _ := filepath.Glob("testdata/docs/*")
	if len(files) != len(want) {
		t.Fatal(len(files), len(want))
	}
	for _, f := range files {
		name := filepath.Base(f)
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !isDoc(f) || !canPreview(f) {
			t.Error(name, "ohne Voransicht")
		}
		if read := docReaders[filepath.Ext(f)]; read != nil {
			if name == "post.eml" {
				read = readEml
			}
			p, err := read(b)
			if err != nil {
				t.Error(name, err)
				continue
			}
			for _, w := range want[name] {
				if s := pageText(p); !strings.Contains(strings.ReplaceAll(s, "*", ""), strings.ReplaceAll(w, "*", "")) {
					t.Errorf("%s: %q fehlt in\n%s", name, w, s)
				}
			}
		}
		img, pages, err := docRender(f, 600, false)
		if err != nil || max(img.Rect.Dx(), img.Rect.Dy()) != 600 || name == "brief.pdf" && pages != 1 {
			t.Error(name, pages, err)
			continue
		}
		dark := 0
		for i := 0; i < len(img.Pix); i += 4 {
			if img.Pix[i] < 128 {
				dark++
			}
		}
		if dark < 50 || dark > len(img.Pix)/8 {
			t.Error(name, "leer oder schwarz", dark)
		}
	}
}

// Defekte Dateien: kein Absturz, kein Hängen.
func TestDocsBroken(t *testing.T) {
	files, _ := filepath.Glob("testdata/docs/*")
	d := t.TempDir()
	r := rand.New(rand.NewPCG(1, 2))
	start := time.Now()
	for _, f := range files {
		b, _ := os.ReadFile(f)
		runs := 60
		if strings.HasSuffix(f, ".pdf") {
			runs = 6
		}
		for i := range runs {
			c := bytes.Clone(b)
			if i%3 == 0 {
				c = c[:r.IntN(len(c))]
			}
			for range 1 + i%20 {
				if len(c) > 0 {
					c[r.IntN(len(c))] = byte(r.Uint32())
				}
			}
			p := filepath.Join(d, "x"+filepath.Ext(f))
			os.WriteFile(p, c, 0o644)
			s := time.Now()
			docRender(p, 200, false)
			if x := time.Since(s); x > pdfMax+5*time.Second {
				t.Error(f, i, x)
			}
			// Auch der Inhalt gepackter Dateien darf Unsinn sein.
			if z, err := zip.NewReader(bytes.NewReader(b), int64(len(b))); err == nil && i < 30 {
				var o bytes.Buffer
				w := zip.NewWriter(&o)
				for _, e := range z.File {
					g, _ := e.Open()
					var part bytes.Buffer
					part.ReadFrom(g)
					q := part.Bytes()
					for range i % 6 {
						if len(q) > 0 {
							q[r.IntN(len(q))] = byte(r.Uint32())
						}
					}
					h, _ := w.Create(e.Name)
					h.Write(q)
				}
				w.Close()
				os.WriteFile(p, o.Bytes(), 0o644)
				docRender(p, 200, false)
			}
		}
	}
	t.Log(time.Since(start))
	for _, x := range []string{".pdf", ".docx", ".doc", ".xls", ".rtf", ".txt", ".csv", ".eml", ".epub"} {
		p := filepath.Join(d, "leer"+x)
		os.WriteFile(p, nil, 0o644)
		if img, _, err := docRender(p, 200, false); err == nil || img != nil {
			t.Error("leer", x)
		}
	}
}

func TestCellNumber(t *testing.T) {
	for _, c := range []struct {
		v    float64
		id   int
		code string
		want string
	}{{45000, 14, "", "15.03.2023"}, {45000.5, 22, "", "15.03.2023 12:00"}, {0.25, 20, "", "06:00"}, {12.5, 0, "", "12,5"}, {1234.5, 4, "", "1234,50"}, {0.19, 9, "", "19 %"},
		{45000, 164, "dd/mm/yyyy", "15.03.2023"}, {9.9, 165, `#,##0.00\ "€"`, "9,90"}, {3, 166, "0", "3"}, {7, 167, "[Red]General", "7"}} {
		if g := cellNumber(c.v, c.id, c.code); g != c.want {
			t.Error(c, g)
		}
	}
	if c, r := cellAt("BC12"); c != 54 || r != 11 {
		t.Error(c, r)
	}
}

func TestTileLabel(t *testing.T) {
	for _, c := range []struct {
		name     string
		n, lines int
		want     string
	}{{"kurz.pdf", 10, 1, "kurz.pdf"}, {"Rechnung 2026.pdf", 12, 1, "Rechnun~.pdf"}, {"Rechnung 2026.pdf", 9, 2, "Rechnung /2026.pdf"}, {"ohneendungsehrlang", 6, 1, "ohnee~"}, {"a.langeendung", 6, 1, "a.lan~"}} {
		if g := strings.Join(TileLabel(c.name, c.n, c.lines), "/"); g != c.want {
			t.Error(c, g)
		}
	}
}

// Strg+Scrollrad und Regler zoomen die Symbole, was unter der Maus lag, bleibt da.
func TestTileZoom(t *testing.T) {
	a := &app{s: tcl.New(200, 60), w: 200, h: 60}
	p := &panel{path: "/x", thumbs: true}
	for range 400 {
		p.entries = append(p.entries, entry{name: "datei.xyz"})
	}
	a.p = [2]*panel{p, {}}
	seen := map[int]int{}
	for dir := 1; dir >= -1; dir -= 2 {
		for range 12 {
			_, w := a.panelX(0)
			k := a.indexAt(0, 30, 20)
			old := a.tileStep()
			a.wheelIdle(0, 30, 20, dir, true)
			a.drawThumbs(0)
			cols, rows, tw, th := a.tileGrid(w)
			seen[a.tileStep()] = cols * rows
			if k >= 0 && a.tileStep() != old && (p.cur != k || k < p.top || k >= p.top+cols*rows) {
				t.Error(a.tileStep(), k, p.cur, p.top)
			}
			if tw < 11 || th < 4 {
				t.Error(tw, th)
			}
		}
	}
	if len(seen) != len(tileSizes) || seen[0] < 4*seen[4] || seen[8] > seen[4]/4 || !a.still {
		t.Error(seen)
	}
	top := p.cur
	a.setTileStep(2)
	a.drawThumbs(0)
	z := a.zoomX[0]
	a.dragStart(z+3+6, a.h-5)
	if a.tileStep() != 6 || a.drag.kind != dragZoom {
		t.Error("Regler", a.tileStep(), a.drag)
	}
	a.dragMove(z + 100)
	if a.dragEnd(); a.tileStep() != 8 {
		t.Error("ganz rechts", a.tileStep())
	}
	a.wheelIdle(0, z+4, a.h-5, 1, false)
	if a.tileStep() != 7 {
		t.Error("Rad auf dem Regler", a.tileStep())
	}
	a.drawThumbs(0)
	top = p.cur
	a.wheelIdle(0, 30, 20, 1, false) // blättern
	if p.cur != top+p.wheel() {
		t.Error(top, p.cur)
	}
	for _, l := range a.tiles {
		if l.Pic < 2 || l.Pic+l.NameH != l.H {
			t.Error(l)
		}
	}
}

func TestTileCache(t *testing.T) {
	tileForget()
	defer func() { setTiles(nil); tileForget() }()
	docs, _ := filepath.Abs("testdata/docs")
	p := &panel{path: docs}
	l, _ := os.ReadDir(docs)
	for _, e := range l {
		p.entries = append(p.entries, entry{name: e.Name()})
	}
	first := p.full(p.entries[0])
	setTiles([]Tile{{Path: first}})
	a := &app{}
	wait := func(edge int) (img *image.RGBA) {
		for range 3000 {
			tileCache.Lock()
			n := 0
			for _, x := range tileCache.m {
				if x.done && x.edge == edge && x.img != nil {
					n++
				}
			}
			tileCache.Unlock()
			if img, ok := TilePicture(first, edge, tileStamp(&p.entries[0])); ok && n == len(l) {
				return img
			}
			a.tileStock(p, false)
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("Vorrat unvollständig", edge)
		return nil
	}
	small := wait(160)
	if m := max(small.Rect.Dx(), small.Rect.Dy()); m != 160 {
		t.Error(m)
	}
	if img, ok := TilePicture(first, 400, tileStamp(&p.entries[0])); ok || img != small { // bis das größere da ist, bleibt das alte
		t.Error("beim Zoomen leer")
	}
	big := wait(480)
	sum := 0
	for _, x := range tileCache.m {
		sum += len(x.img.Pix)
	}
	if big.Rect.Dy() != 480 || sum != tileCache.bytes {
		t.Error(big.Rect, sum, tileCache.bytes)
	}
}

// Passt nach einem Wechsel der Ansicht mehr hinein, bleiben keine Spalten leer.
func TestListFills(t *testing.T) {
	a := &app{s: tcl.New(200, 40), w: 200, h: 40}
	p := &panel{path: "/x", brief: true}
	for range 100 {
		p.entries = append(p.entries, entry{name: "datei.xyz"})
	}
	a.p = [2]*panel{p, {path: "/x"}}
	for _, thumbs := range []bool{false, true} {
		p.thumbs, p.cur, p.top = thumbs, 99, 90
		a.drawPanel(0)
		page := a.rows() * p.cols(100)
		if thumbs {
			page = p.gcols * p.grows
		}
		if p.top < 0 || p.top > max(100-page+max(p.gcols, 1)-1, 0) {
			t.Error(thumbs, p.top)
		}
	}
	p.thumbs = false
	a.drawPanel(0)
	if !a.dragStart(a.zoomX[0]+3, a.h-5) || p.brief {
		t.Error("Knopf zurück zu allen Spalten")
	}
}

// Dokumente: hineinzoomen zeigt einen Ausschnitt, der der Maus folgt, kleiner bleibt ganz.
func TestDocZoom(t *testing.T) {
	a := &app{w: 200, h: 60}
	a.shown = "/x/brief.pdf"
	c0, r0, pc := a.docView(a.shown, 1000, 1414)
	if pc != 100 || PreviewCrop() != [4]float64{0, 0, 1, 1} {
		t.Error(c0, r0, pc, PreviewCrop())
	}
	for range 20 {
		a.zoomPreview(1)
	}
	a.prevBox = [4]int{10, 5, 100, 50}
	a.mouseX, a.mouseY = 109, 54
	c1, r1, pc := a.docView(a.shown, 1000, 1414)
	c := PreviewCrop()
	if pc != 400 || c1 <= c0 || r1 <= r0 || c[3] != 1 || c[1] < 0.5 {
		t.Error(c1, r1, pc, c)
	}
	if want := float64(c1) / float64(2*r1) / (1000.0 / 1414); (c[2]-c[0])/(c[3]-c[1])/want < 0.9 || (c[2]-c[0])/(c[3]-c[1])/want > 1.1 {
		t.Error("verzerrt", c, want)
	}
	if _, _, pc = a.docView("/x/anderes.pdf", 1000, 1414); pc != 100 {
		t.Error("nächstes Dokument", pc)
	}
}

// Wer wartet, kommt vor dem Vorrat dran.
func TestPDFFirst(t *testing.T) {
	pdfWait.Add(1)
	_, _, err := docRender("testdata/docs/"+pdfSample(t), 200, true)
	pdfWait.Add(-1)
	if err != errDocLater {
		t.Error(err)
	}
	if img, _, err := docRender("testdata/docs/"+pdfSample(t), 200, false); err != nil || img == nil {
		t.Error(err)
	}
}

// Mitten im Vorrat: Wer wartet, bekommt seine Seite, danach geht der Vorrat weiter.
func TestPDFInterrupt(t *testing.T) {
	f := "testdata/docs/" + pdfSample(t)
	done := make(chan bool)
	later, fine := 0, 0
	go func() {
		defer close(done)
		for range 12 {
			switch img, _, err := docRender(f, 2600, true); {
			case err == errDocLater:
				later++
			case err == nil && img != nil:
				fine++
			default:
				t.Error("Vorrat", err)
			}
		}
	}()
	for range 6 {
		time.Sleep(60 * time.Millisecond)
		at := time.Now()
		if img, _, err := docRender(f, 300, false); err != nil || img == nil {
			t.Error("wartet", err)
		}
		t.Log("gewartet", time.Since(at).Round(time.Millisecond))
	}
	<-done
	t.Log("später", later, "fertig", fine)
	if img, _, err := docRender(f, 2600, true); err != nil || img == nil { // niemand wartet mehr
		t.Error("Vorrat kommt nicht mehr dran", err)
	}
}

func pdfSample(t *testing.T) string {
	l, _ := filepath.Glob("testdata/docs/*.pdf")
	if len(l) == 0 {
		t.Skip("kein PDF")
	}
	return filepath.Base(l[0])
}
