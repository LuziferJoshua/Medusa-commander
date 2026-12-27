package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdferr "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"golang.org/x/image/draw"
)

// PDF-Seiten malt PDFium (steckt auch in Chrome). Es läuft abgeschottet in einem kleinen
// Rechner im Rechner (WebAssembly): Ein bösartiges PDF kommt weder an Dateien noch an
// Windows. Der Interpreter ist langsamer als übersetzter Code, braucht dafür keinen
// ausführbaren Speicher, den Virenwächter misstrauisch beäugen.
var pdfEngine struct {
	sync.Mutex
	pool  pdfium.Pool
	idle  *time.Timer
	until context.CancelFunc
}

const (
	pdfIdle = 45 * time.Second // danach gibt Medusa den Speicher (etwa 200 MB) wieder her
	pdfMax  = 20 * time.Second // länger darf eine Seite nicht dauern
)

var (
	pdfWait atomic.Int32           // so viele warten gerade auf eine Seite
	pdfKick atomic.Pointer[func()] // bricht ab, was nur auf Vorrat gemalt wird
)

const pdfPolite = 500 * time.Millisecond // so lange darf der Vorrat dann noch brauchen

var (
	errDocLater  = errors.New("Später")
	errDocLocked = errors.New("Mit Kennwort geschützt")
	errDocSlow   = errors.New("Zu aufwendig für die Voransicht")
	errDocBad    = errors.New("Keine Voransicht möglich")
)

func pdfStop() { // gesperrt
	if pdfEngine.pool != nil {
		pdfEngine.until()
		pdfEngine.pool.Close()
		pdfEngine.pool = nil
		go debug.FreeOSMemory()
	}
}

// pdfRender malt die erste Seite, längere Kante px. pages: Zahl der Seiten.
func pdfRender(r io.ReadSeeker, size int64, px int, bg bool) (img *image.RGBA, pages int, err error) {
	e := &pdfEngine
	if !bg {
		pdfWait.Add(1)
		kick := time.AfterFunc(pdfPolite, func() {
			if f := pdfKick.Load(); f != nil {
				(*f)()
			}
		})
		e.Lock()
		kick.Stop()
		pdfWait.Add(-1)
	} else if e.Lock(); pdfWait.Load() > 0 {
		e.Unlock()
		return nil, 0, errDocLater
	}
	defer e.Unlock()
	if e.idle != nil {
		e.idle.Stop()
	}
	if e.pool == nil {
		ctx, stop := context.WithCancel(context.Background())
		pool, err := webassembly.Init(webassembly.Config{MaxIdle: 1, MaxTotal: 1, Context: ctx, Stdout: io.Discard, Stderr: io.Discard,
			RuntimeConfig: wazero.NewRuntimeConfigInterpreter().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).WithCloseOnContextDone(true)})
		if err != nil {
			stop()
			return nil, 0, err
		}
		e.pool, e.until = pool, stop
	}
	e.idle = time.AfterFunc(pdfIdle, func() {
		e.Lock()
		defer e.Unlock()
		pdfStop()
	})
	late := time.AfterFunc(pdfMax, e.until)
	var kicked atomic.Bool
	if bg {
		until := e.until
		f := func() { kicked.Store(true); until() }
		pdfKick.Store(&f)
	}
	defer func() {
		if x := recover(); x != nil {
			img, err = nil, errDocBad
		}
		pdfKick.Store(nil)
		if !late.Stop() {
			img, err = nil, errDocSlow
		}
		if kicked.Load() {
			img, err = nil, errDocLater
		}
		if err != nil && err != errDocLocked { // danach frisch anfangen
			pdfStop()
		}
	}()
	in, err := e.pool.GetInstance(pdfMax)
	if err != nil {
		return nil, 0, err
	}
	defer in.Close()
	d, err := in.OpenDocument(&requests.OpenDocument{FileReader: r, FileReaderSize: size})
	if err != nil {
		if errors.Is(err, pdferr.ErrPassword) || errors.Is(err, pdferr.ErrSecurity) {
			return nil, 0, errDocLocked
		}
		return nil, 0, errDocBad
	}
	defer in.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: d.Document})
	if n, err := in.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: d.Document}); err == nil {
		pages = n.PageCount
	}
	page := requests.Page{ByIndex: &requests.PageByIndex{Document: d.Document}}
	if img := pdfScan(in, page, px); img != nil {
		return img, pages, nil
	}
	o, err := in.RenderPageInPixels(&requests.RenderPageInPixels{Page: page, Width: px, Height: px})
	if err != nil {
		return nil, pages, errDocBad
	}
	defer o.Cleanup()
	img = image.NewRGBA(image.Rect(0, 0, o.Result.Image.Bounds().Dx(), o.Result.Image.Bounds().Dy()))
	draw.Draw(img, img.Bounds(), o.Result.Image, o.Result.Image.Bounds().Min, draw.Src)
	return img, pages, nil
}

// pdfScan: Eine gescannte Seite ist meist ein einziges JPEG. Das entpackt Medusa selbst,
// im Interpreter dauerte es viele Sekunden. nil = die Seite ist etwas anderes.
func pdfScan(in pdfium.Pdfium, page requests.Page, px int) *image.RGBA {
	n, err := in.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: page})
	if err != nil || n.Count > 4000 {
		return nil
	}
	size, err := in.GetPageSize(&requests.GetPageSize{Page: page})
	if err != nil {
		return nil
	}
	if r, err := in.FPDFPage_GetRotation(&requests.FPDFPage_GetRotation{Page: page}); err != nil || r.PageRotation != 0 {
		return nil
	}
	for i := range n.Count {
		o, err := in.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: page, Index: i})
		if err != nil {
			return nil
		}
		if t, err := in.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: o.PageObject}); err != nil || t.Type != 3 { // 3 = Bild
			continue
		}
		b, err := in.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: o.PageObject})
		if err != nil || float64(b.Right-b.Left) < size.Width*0.85 || float64(b.Top-b.Bottom) < size.Height*0.85 {
			continue
		}
		m, err := in.FPDFPageObj_GetMatrix(&requests.FPDFPageObj_GetMatrix{PageObject: o.PageObject})
		if err != nil || m.Matrix.A <= 0 || m.Matrix.D <= 0 || m.Matrix.B != 0 || m.Matrix.C != 0 { // gedreht oder gespiegelt
			return nil
		}
		c, err := in.FPDFImageObj_GetImageFilterCount(&requests.FPDFImageObj_GetImageFilterCount{ImageObject: o.PageObject})
		if err != nil || c.Count != 1 {
			return nil
		}
		f, err := in.FPDFImageObj_GetImageFilter(&requests.FPDFImageObj_GetImageFilter{ImageObject: o.PageObject})
		if err != nil || !strings.HasPrefix(f.ImageFilter, "DCT") {
			return nil
		}
		raw, err := in.FPDFImageObj_GetImageDataRaw(&requests.FPDFImageObj_GetImageDataRaw{ImageObject: o.PageObject})
		if err != nil {
			return nil
		}
		src, err := jpeg.Decode(bytes.NewReader(raw.Data))
		if err != nil {
			return nil
		}
		if _, cmyk := src.(*image.CMYK); cmyk { // hat oft umgekehrte Farben
			return nil
		}
		w, h := px, int(float64(px)*size.Height/size.Width)
		if size.Height > size.Width {
			w, h = int(float64(px)*size.Width/size.Height), px
		}
		dst := image.NewRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
		draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		return dst
	}
	return nil
}
