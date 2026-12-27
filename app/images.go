package app

import (
	"fmt"
	"github.com/mattn/go-runewidth"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"medusa2/tcl"
)

var imageExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
	".bmp": true, ".webp": true,
}

func isImage(name string) bool { return imageExt[strings.ToLower(filepath.Ext(name))] }

// thumb ist eine kleine Rasterfassung eines Bildes: je Zelle ein oberer und ein
// unterer Bildpunkt (Halbblock ▀), dazu die echten Bildmaße.
type thumb struct {
	cols, rows int
	top, bot   [][]tcl.Color
	w, h       int
	err        bool
}

type thumbKey struct {
	path       string
	mod        int64
	size       int64
	cols, rows int
}

var (
	thumbMu    sync.Mutex
	thumbCache = map[thumbKey]*thumb{}
)

// loadThumb lädt (gepuffert) ein Bild und verkleinert es auf höchstens cols×rows
// Zellen unter Wahrung des Seitenverhältnisses. Bildpunkte gelten als quadratisch
// (Halbblock), eine Zelle ist also 1 breit und 2 Subpixel hoch.
func loadThumb(path string, cols, rows int) *thumb {
	mod, size, err := statAny(path)
	if err != nil {
		return &thumb{err: true}
	}
	key := thumbKey{path, mod.UnixNano(), size, cols, rows}
	thumbMu.Lock()
	if t, ok := thumbCache[key]; ok {
		thumbMu.Unlock()
		return t
	}
	thumbMu.Unlock()
	t := decodeThumb(path, cols, rows)
	thumbMu.Lock()
	if len(thumbCache) > 48 {
		thumbCache = map[thumbKey]*thumb{}
	}
	thumbCache[key] = t
	thumbMu.Unlock()
	return t
}

func decodeThumb(path string, cols, rows int) (res *thumb) {
	res = &thumb{err: true}
	defer func() { recover() }() // defekte Bilder dürfen nicht abstürzen
	f, err := openAny(path)
	if err != nil {
		return
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return
	}
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw <= 0 || ih <= 0 {
		return
	}
	// In Subpixel rechnen: Breite = cols, Höhe = rows*2 (quadratische Punkte).
	maxW, maxH := cols, rows*2
	tw, th := maxW, maxW*ih/iw
	if th > maxH {
		th, tw = maxH, maxH*iw/ih
	}
	tw, th = max(tw, 1), max(th, 2)
	th &^= 1 // gerade Zahl Subpixelzeilen
	t := &thumb{cols: tw, rows: th / 2, w: iw, h: ih}
	t.top = make([][]tcl.Color, t.rows)
	t.bot = make([][]tcl.Color, t.rows)
	at := func(sx, sy int) tcl.Color {
		px := b.Min.X + sx*iw/tw
		py := b.Min.Y + sy*ih/th
		r, g, bl, _ := img.At(px, py).RGBA()
		return tcl.NewRGBColor(int32(r>>8), int32(g>>8), int32(bl>>8))
	}
	for r := range t.rows {
		t.top[r] = make([]tcl.Color, tw)
		t.bot[r] = make([]tcl.Color, tw)
		for c := range tw {
			t.top[r][c] = at(c, 2*r)
			t.bot[r][c] = at(c, 2*r+1)
		}
	}
	return t
}

// draw zeichnet die Miniatur bei (x,y).
func (t *thumb) draw(a *app, x, y int) {
	for r := range t.rows {
		for c := range t.cols {
			a.s.SetContent(x+c, y+r, '▀', nil,
				tcl.StyleDefault.Foreground(t.top[r][c]).Background(t.bot[r][c]))
		}
	}
}

// Gemeinsamer Vorschau-Zustand: die GPU-Ebene (Paket main) liest ihn und
// zeichnet das Bild gestochen scharf in den angegebenen Zellbereich.
var (
	previewMu                              sync.Mutex
	previewOn                              bool
	previewPath                            string
	previewX, previewY, previewW, previewH int
)

// previewCrop: der gezeigte Ausschnitt einer Dokumentseite, in Bruchteilen (previewMu).
var previewCrop = [4]float64{0, 0, 1, 1}

func setCrop(c [4]float64) {
	previewMu.Lock()
	news := previewCrop != c
	previewCrop = c
	previewMu.Unlock()
	if news {
		tileVer.Add(1) // auch im Standbild neu zeichnen
	}
}

// PreviewCrop: linke obere und rechte untere Ecke des Ausschnitts, 0 bis 1.
func PreviewCrop() [4]float64 {
	previewMu.Lock()
	defer previewMu.Unlock()
	return previewCrop
}

func setPreview(path string, x, y, w, h int) {
	previewMu.Lock()
	previewOn, previewPath, previewX, previewY, previewW, previewH = true, path, x, y, w, h
	previewMu.Unlock()
}
func clearPreview() {
	previewMu.Lock()
	previewOn = false
	previewMu.Unlock()
}

// PreviewState liefert der GPU-Ebene den aktuellen Vorschau-Wunsch (Zellen).
func PreviewState() (on bool, path string, x, y, w, h int) {
	previewMu.Lock()
	defer previewMu.Unlock()
	return previewOn, previewPath, previewX, previewY, previewW, previewH
}

// drawPreview zeigt die gerahmte Voransicht eines Bildes oder Videos in der
// Spalte side (der Spalte, in der die Datei NICHT steht), linksbündig; beim
// Vergrößern mit dem Scrollrad wächst sie nach rechts. Rahmen und Beschriftung sind
// Zeichen; das Bild bzw. Video selbst zeichnet die GPU-Ebene scharf darüber.
func (a *app) drawPreview(side int, path string) {
	z := a.cfg.PreviewZoom
	if z <= 0 {
		z = 1
	}
	cols := clamp(int(float64(min(a.w/3, 44))*z), 10, a.w-4)
	rows := clamp(int(float64(min(a.h/2, 22))*z), 6, a.h-3)
	var iw, ih, tc, tr int // Originalmaße und Größe in Zellen
	cap := ""
	a.sndBtn = [3]int{}
	if isAudio(path) {
		a.drawAudio(side, path)
		return
	}
	btn := ""
	if isVideoPath(path) {
		p := videoPlay(path)
		w, h, dur, ready, err := p.info()
		switch {
		case err != nil:
			// kleine Meldung statt schwarzem Rahmen; verschwindet mit der Maus
			a.previewNote(side, err.Error())
			return
		case !ready:
			if time.Since(p.since) < videoNote { // meist ist das Bild gleich da, sonst weiß man gleich warum nicht
				clearPreview()
				a.prevBox = [4]int{}
				return
			}
			a.previewNote(side, filepath.Base(path)+"  –  Video wird geladen …")
			return
		default:
			cap = fmt.Sprintf("%s  %d×%d  %s", filepath.Base(path), w, h, fmtDur(dur))
			if dur == 0 {
				cap = fmt.Sprintf("%s  %d×%d", filepath.Base(path), w, h)
			}
		}
		switch {
		case p.clk.silent():
			cap += "  ohne Ton"
		case a.cfg.NoVideoSound:
			btn = " ♪ Ton: aus "
		default:
			btn = " ♪ Ton: an "
		}
		iw, ih = w, h
		tc, tr = fitCells(w, h, cols-2, rows-3)
	} else if isDoc(path) {
		d := docPicture(path)
		if !d.done || d.img == nil {
			msg := filepath.Base(path) + "  –  wird geladen …"
			if d.done {
				msg = errDocBad.Error()
				if d.err == errDocLocked || d.err == errDocSlow {
					msg = d.err.Error()
				}
			}
			a.previewNote(side, msg)
			return
		}
		var zoom int
		tc, tr, zoom = a.docView(path, d.img.Rect.Dx(), d.img.Rect.Dy())
		if hasMesh(path) {
			spinStart(path, d.img.Rect.Dx(), d.img.Rect.Dy())
		}
		cap = fmt.Sprintf("%s%s  %d %%  (Scrollrad: Größe)", filepath.Base(path), pageNo(d.pages), zoom)
	} else {
		t := loadThumb(path, cols-2, rows-3) // nur für Seitenverhältnis & Maße
		if t.err || t.cols == 0 {
			clearPreview()
			return
		}
		iw, ih, tc, tr = t.w, t.h, t.cols, t.rows
		cap = fmt.Sprintf("%s  %d×%d  (Scrollrad: Größe)", filepath.Base(path), iw, ih)
	}
	w, h := max(tc, runewidth.StringWidth(btn))+4, tr+4
	// linksbündig an der linken Kante der Spalte; wächst nach rechts und bleibt
	// auch beim Überragen so weit links wie möglich – nur am rechten
	// Bildschirmrand rückt sie so weit nach links wie nötig
	x0, _ := a.panelX(side)
	x := clamp(x0, 0, max(a.w-w, 0))
	y := clamp(bodyY+(a.rows()-h)/2, 1, max(a.h-h-1, 1))
	a.boxAt("", x, y, w, h, colBlack)
	a.prevBox = [4]int{x, y, w, h}
	setPreview(path, x+2+(w-4-tc)/2, y+1, tc, tr) // Innenbereich an die GPU übergeben
	bw := runewidth.StringWidth(btn)
	a.solid(x+2, y+h-2, fit(cap, max(w-4-bw, 0)), colTitle, colBlack)
	if btn != "" {
		bg := colCursor
		if a.cfg.NoVideoSound {
			bg = colMark
		}
		a.solid(x+w-2-bw, y+h-2, btn, colBlack, bg)
		a.sndBtn = [3]int{x + w - 2 - bw, y + h - 2, bw}
	}
}

// previewNote zeigt statt der Voransicht eine kleine Meldung (z. B. „kein
// Videodecoder“) an derselben Stelle. Sie gehört zur Maus-Voransicht und ist
// weg, sobald die Maus die Datei verlässt.
func (a *app) previewNote(side int, msg string) {
	clearPreview() // kein Bild über die GPU
	w := min(runewidth.StringWidth(msg)+6, a.w-2)
	h := 3
	x0, _ := a.panelX(side)
	x := clamp(x0, 0, max(a.w-w, 0))
	y := clamp(bodyY+(a.rows()-h)/2, 1, max(a.h-h-1, 1))
	a.boxAt("", x, y, w, h, colBlack)
	a.prevBox = [4]int{x, y, w, h}
	a.solid(x+3, y+1, fit(msg, w-6), colMark, colBlack)
}

// fitCells: Größe in Zellen für ein Bild iw×ih in höchstens cols×rows Zellen
// (eine Zelle = zwei quadratische Bildpunkte übereinander).
func fitCells(iw, ih, cols, rows int) (int, int) {
	maxW, maxH := cols, rows*2
	tw, th := maxW, maxW*ih/max(iw, 1)
	if th > maxH {
		th, tw = maxH, maxH*iw/max(ih, 1)
	}
	return max(tw, 1), max(th/2, 1)
}

// entryAt bildet eine Bildschirmposition auf einen Dateieintrag ab.
func (a *app) entryAt(mx, my int) (*panel, *entry) {
	if my < bodyY || my >= bodyY+a.rows() {
		return nil, nil
	}
	i := a.paneAt(mx)
	p := a.p[i]
	if p.info || p.tree {
		return nil, nil
	}
	k := a.indexAt(i, mx, my)
	if k < 0 {
		return nil, nil
	}
	return p, &p.entries[k]
}

var previewReady = 600 * time.Millisecond

// kbPreviewDelay: so lange muss der Cursor beim Blättern stehen, bis die
// Voransicht lädt.
const kbPreviewDelay = 300 * time.Millisecond

// canPreview: Voransicht für Bilder, Videos, Audiodateien und Dokumente (die nicht am Handy).
func canPreview(path string) bool {
	return !idevIsPath(path) && (isImage(path) || isVideoPath(path) || isAudio(path) && !inDisc(path) || isDoc(path) && !isPhonePath(path))
}

// previewRate: Am Handy (MTP und USB-Debugging) gibt es die Voransicht nur, wenn das
// schnellste Tempo im Test mindestens so hoch war (Bytes/s): Fürs Bild muss die ganze
// Datei herüber (siehe phonepreview.go). Laufwerke zeigen sie immer.
const previewRate = 100e6

// previewOK: Gibt es für diese Datei gerade eine Voransicht?
func (a *app) previewOK(path string) bool {
	if !canPreview(path) || isAudio(path) && a.cfg.NoAudioPrev {
		return false
	}
	rate := 0.0
	switch {
	case adbIsPath(path):
		rate = a.cfg.AdbTest[adbSerial(path)].best()
	case mtpIsPath(path):
		rate = a.cfg.MtpTest[mtpDeviceName(path)].Rate
	default:
		return true
	}
	return rate >= previewRate && !a.copying()
}

func (a *app) hidePreview() {
	a.shown, a.sndBtn = "", [3]int{}
	clearPreview()
	videoStop()
	phonePv.leave()
}

// drawImageHover blendet die Vorschau ein, wenn der Zeiger auf einer Bilddatei ruht.
func (a *app) drawImageHover() {
	if a.pinPath != "" && !a.hidden { // fixiert: bleibt, egal wo die Maus ist
		if isVideoPath(a.pinPath) {
			videoPlay(a.pinPath)
		} else {
			videoStop()
		}
		a.shown = a.pinPath
		a.drawPreview(a.pinSide, a.pinPath)
		return
	}
	p, e := a.entryAt(a.mouseX, a.mouseY)
	wait := time.Since(a.mouseAt) < previewReady || a.still
	if a.kbMode { // mit den Pfeiltasten geblättert: die Datei unter dem Cursor
		p, e = a.p[a.act], a.p[a.act].current()
		wait = time.Since(a.keyAt) < kbPreviewDelay
	}
	if wait && !a.still && !a.hidden && a.shown != "" && e != nil && a.shownOf == p.full(*e) { // Maus bewegt sich nur auf derselben Datei
		wait = false
	}
	if a.hidden || wait || e == nil || e.dir || e.up || !a.previewOK(p.full(*e)) || a.inPrevBox(a.mouseX, a.mouseY) && stays(a.shown) && !a.kbMode {
		if !a.hidden && a.keepPreview() {
			a.drawPreview(a.shownSide, a.shown)
			a.tipShown = true
			return
		}
		a.hidePreview()
		return
	}
	side := 0 // Voransicht in der anderen Spalte
	if p == a.p[0] {
		side = 1
	}
	path := p.full(*e)
	if isPhonePath(path) {
		local, note := phonePv.file(path, e.size, a.pullPreview)
		if local == "" {
			videoStop()
			a.previewNote(side, note)
			a.tipShown = true
			return
		}
		path = local
	} else {
		phonePv.leave()
	}
	if !isVideoPath(path) && !isAudio(path) {
		videoStop()
	}
	if of := p.full(*e); a.shown == "" || a.shownOf != of {
		a.shownOf, a.rested = of, [2]int{a.mouseX, a.mouseY}
	}
	a.shown, a.shownSide = path, side
	a.drawPreview(side, path)
	a.leaveAt, a.leaving, a.boxDist, a.leftFrom = time.Time{}, true, a.toBox(), [2]int{a.mouseX, a.mouseY}
	// Nach dem Vergrößern: liegt die Voransicht jetzt über der Maus, fixieren.
	if a.pinArm {
		a.pinArm = false
		if bx, by, bw, bh := a.prevBox[0], a.prevBox[1], a.prevBox[2], a.prevBox[3]; a.mouseX >= bx && a.mouseX < bx+bw && a.mouseY >= by && a.mouseY < by+bh {
			a.pinPath, a.pinSide = path, side
		}
	}
	a.tipShown = true
}

func runewidthTruncate(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	return string(r[:w-1]) + "~"
}
