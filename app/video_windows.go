//go:build windows

package app

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Video-Wiedergabe über Windows Media Foundation (IMFSourceReader): Datei
// öffnen, die Bildspur wählen, Ausgabe auf RGB32 stellen
// (Windows wandelt selbst um), auf 10 % springen und Bild für Bild lesen.

var (
	mfplat      = syscall.NewLazyDLL("mfplat.dll")
	mfreadwrite = syscall.NewLazyDLL("mfreadwrite.dll")
	ole32v      = syscall.NewLazyDLL("ole32.dll")

	pMFStartup                   = mfplat.NewProc("MFStartup")
	pMFCreateAttributes          = mfplat.NewProc("MFCreateAttributes")
	pMFCreateMediaType           = mfplat.NewProc("MFCreateMediaType")
	pMFCreateSourceReaderFromURL = mfreadwrite.NewProc("MFCreateSourceReaderFromURL")
	pCoInitializeEx              = ole32v.NewProc("CoInitializeEx")
	pCoUninitialize              = ole32v.NewProc("CoUninitialize")
	pPropVariantClear            = ole32v.NewProc("PropVariantClear")
)

type mfGUID struct {
	d1     uint32
	d2, d3 uint16
	d4     [8]byte
}

var (
	guidNull                         = mfGUID{}
	mfSourceReaderEnableVideoProcess = mfGUID{0xfb394f3d, 0xccf1, 0x42ee, [8]byte{0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d}}
	mfMTMajorType                    = mfGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	mfMTSubtype                      = mfGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	mfMTFrameSize                    = mfGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	mfMTDefaultStride                = mfGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	mfPDDuration                     = mfGUID{0x6c990d33, 0xbb8e, 0x477a, [8]byte{0x85, 0x98, 0x0d, 0x5d, 0x96, 0xfc, 0xd8, 0x8a}}
	mfMediaTypeVideo                 = mfGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFormatRGB32               = mfGUID{0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}} // D3DFMT_X8R8G8B8
	iidIMF2DBuffer                   = mfGUID{0x7dc9d5f9, 0x9ed9, 0x44ec, [8]byte{0x9b, 0xbf, 0x06, 0x00, 0xbb, 0x58, 0x9f, 0xbb}}
)

const (
	mfVersion          = 0x00020070
	mfStartupLite      = 1
	mfAllStreams       = 0xfffffffe
	mfFirstVideoStream = 0xfffffffc
	mfMediaSource      = 0xffffffff
	mfReaderError      = 0x1
	mfReaderEOS        = 0x2
	mfReaderTypeChange = 0x20
	vtI8               = 20
)

// propVariant: 24 Byte auf 64-Bit (vt + 3 reservierte Wörter + 16 Byte Wert).
type propVariant struct {
	vt         uint16
	r1, r2, r3 uint16
	val        int64
	_          int64
}

// com ruft Methode i der COM-Schnittstelle obj auf.
func com(obj unsafe.Pointer, i int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(i)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		com(obj, 2)
	}
}

func failed(hr uintptr) bool { return int32(hr) < 0 }

// ptr: Adresse für einen Windows-Aufruf. Die (nie ausgeführte) Zuweisung an keepPtr
// zwingt die Variable auf den Heap; auf dem Stapel könnte sie noch umziehen.
func ptr[T any](p *T) uintptr {
	if keepNow {
		keepPtr = p
	}
	return uintptr(unsafe.Pointer(p))
}

var (
	mfOnce  sync.Once
	mfReady bool
	keepNow bool
	keepPtr any
)

func mfInit() bool {
	mfOnce.Do(func() {
		if mfplat.Load() != nil || mfreadwrite.Load() != nil {
			return // z. B. Windows „N“ ohne Media Feature Pack
		}
		hr, _, _ := pMFStartup.Call(mfVersion, mfStartupLite)
		mfReady = !failed(hr)
	})
	return mfReady
}

// playVideo: zuerst der Windows-Decoder (Media Foundation). Kann der die Datei
// nicht öffnen oder dekodieren, bevor ein Bild kam, übernimmt ein installierter
// VLC-Player.
func playVideo(path string, at float64, stop <-chan struct{}, clk *videoClock, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) error {
	frames := 0
	count := func(img *image.RGBA, w, h int, dur time.Duration) { frames++; onFrame(img, w, h, dur) }
	if vlcFirstExt[strings.ToLower(filepath.Ext(path))] { // DVD/MPEG-2 & Co.: zuerst VLC
		handled, verr := vlcPlay(path, at, stop, clk, count)
		if handled || frames > 0 {
			return verr
		}
		if stopped(stop) {
			return nil
		}
		dbg("VLC: %v – versuche Windows-Decoder", verr)
		if err := mfPlay(path, at, stop, clk, count); err == nil || frames > 0 {
			return err
		} else {
			dbg("Windows-Decoder: %v", err)
		}
		if handled, err := vlcProcPlay(path, at, stop, clk, count); handled {
			return err
		}
		return noPicture()
	}
	err := mfPlay(path, at, stop, clk, count)
	if err == nil || frames > 0 {
		return err
	}
	if stopped(stop) { // nicht noch VLC starten
		return nil
	}
	dbg("Windows-Decoder: %v – versuche VLC", err)
	handled, verr := vlcPlay(path, at, stop, clk, onFrame)
	if handled {
		return verr
	}
	dbg("VLC: %v", verr)
	if stopped(stop) {
		return nil
	}
	if handled, err := vlcProcPlay(path, at, stop, clk, count); handled { // z. B. 32-Bit-VLC
		return err
	}
	return noPicture()
}

func mfPlay(path string, at float64, stop <-chan struct{}, clk *videoClock, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) (err error) {
	// COM verlangt: alles auf demselben Betriebssystem-Thread
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Video: %v", r)
		}
	}()
	if !mfInit() {
		return errors.New("Windows Media Foundation nicht verfügbar")
	}
	if hr, _, _ := pCoInitializeEx.Call(0, 0); !failed(hr) { // COINIT_MULTITHREADED
		defer pCoUninitialize.Call() // nur ausgleichen, wenn es wirklich geklappt hat
	}

	var attr unsafe.Pointer
	if hr, _, _ := pMFCreateAttributes.Call(ptr(&attr), 1); failed(hr) {
		return fmt.Errorf("MFCreateAttributes %#x", hr)
	}
	com(attr, 21, ptr(&mfSourceReaderEnableVideoProcess), 1) // SetUINT32: Farbumwandlung erlauben
	url, _ := syscall.UTF16PtrFromString(path)               // ohne \\?\-Präfix: das hielte MF für einen Netzwerkpfad (0x80070035)
	var reader unsafe.Pointer
	hr, _, _ := pMFCreateSourceReaderFromURL.Call(uintptr(unsafe.Pointer(url)), uintptr(attr), ptr(&reader))
	release(attr)
	if failed(hr) {
		return fmt.Errorf("Video lässt sich nicht öffnen (%#x)", hr)
	}
	defer release(reader)
	dbg("Windows-Decoder: Datei geöffnet")

	// Hier nur die Bildspur, den Ton holt sich mfSound mit einem eigenen Leser.
	com(reader, 4, mfAllStreams, 0)       // SetStreamSelection(alle, aus)
	com(reader, 4, mfFirstVideoStream, 1) // SetStreamSelection(Bild, an)

	var mt unsafe.Pointer
	if hr, _, _ := pMFCreateMediaType.Call(ptr(&mt)); failed(hr) {
		return fmt.Errorf("MFCreateMediaType %#x", hr)
	}
	com(mt, 24, ptr(&mfMTMajorType), ptr(&mfMediaTypeVideo)) // SetGUID
	com(mt, 24, ptr(&mfMTSubtype), ptr(&mfVideoFormatRGB32)) // SetGUID
	hr = com(reader, 7, mfFirstVideoStream, 0, uintptr(mt))  // SetCurrentMediaType
	release(mt)
	if failed(hr) {
		return fmt.Errorf("kein passender Video-Decoder (%#x)", hr)
	}

	w, h, stride, err := frameFormat(reader)
	if err != nil {
		return err
	}
	dbg("Windows-Decoder: %d×%d, Zeilenabstand %d", w, h, stride)
	var dur time.Duration
	var pv propVariant
	if !failed(com(reader, 12, mfMediaSource, ptr(&mfPDDuration), ptr(&pv))) { // GetPresentationAttribute
		dur = time.Duration(pv.val) * 100 // 100-ns-Einheiten
		pPropVariantClear.Call(ptr(&pv))
	}
	seek := func() {
		if dur > 0 {
			pos := propVariant{vt: vtI8, val: int64(float64(dur/100) * at)}
			com(reader, 8, ptr(&guidNull), ptr(&pos)) // SetCurrentPosition
		}
	}
	seek()

	quit := make(chan struct{})
	defer close(quit)
	defer clk.stop()
	go func() {
		if err := mfSound(path, clk, quit, nil); err != nil {
			dbg("Video ohne Ton: %v", err)
			clk.setNone()
		}
	}()

	sw, sh, step := scaledSize(w, h)
	bufs := [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, sw, sh)), image.NewRGBA(image.Rect(0, 0, sw, sh))}
	nbuf := 0
	opened, got := time.Now(), false // kommt nach 8 s kein Bild: aufgeben (dann übernimmt VLC)
	var t0 time.Time                 // Uhrzeit des ersten Bilds nach dem Sprung
	var ts0 int64                    // dessen Zeitstempel
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		var idx, flags uint32
		var ts int64
		var sample unsafe.Pointer
		hr := com(reader, 9, mfFirstVideoStream, 0, ptr(&idx), ptr(&flags), ptr(&ts), ptr(&sample)) // ReadSample
		if failed(hr) || flags&mfReaderError != 0 {
			release(sample)
			return fmt.Errorf("Video lässt sich nicht dekodieren (%#x)", hr)
		}
		if flags&mfReaderTypeChange != 0 { // Bildgröße hat sich geändert
			if w, h, stride, err = frameFormat(reader); err != nil {
				release(sample)
				return err
			}
			sw, sh, step = scaledSize(w, h)
			bufs = [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, sw, sh)), image.NewRGBA(image.Rect(0, 0, sw, sh))}
		}
		if flags&mfReaderEOS != 0 { // Ende: wieder ab 10 %
			release(sample)
			clk.stop()
			seek()
			t0 = time.Time{}
			continue
		}
		if sample == nil {
			if !got && time.Since(opened) > 8*time.Second {
				return errors.New("Windows-Decoder liefert kein Bild")
			}
			continue
		}
		img := bufs[nbuf]
		err := copySample(sample, img, w, h, stride, step)
		release(sample)
		if err != nil {
			return err
		}
		// im Takt des Videos weitergeben
		if t0.IsZero() {
			t0, ts0 = time.Now(), ts
			clk.set(t0, time.Duration(ts)*100)
		} else if wait := time.Until(t0.Add(time.Duration(ts-ts0) * 100)); wait > 0 {
			select {
			case <-stop:
				return nil
			case <-time.After(min(wait, time.Second)):
			}
		}
		onFrame(img, w, h, dur)
		got = true
		nbuf ^= 1
	}
}

// frameFormat liest Bildgröße und Zeilenabstand der aktuellen Ausgabe.
func frameFormat(reader unsafe.Pointer) (w, h, stride int, err error) {
	var cur unsafe.Pointer
	if hr := com(reader, 6, mfFirstVideoStream, ptr(&cur)); failed(hr) { // GetCurrentMediaType
		return 0, 0, 0, fmt.Errorf("GetCurrentMediaType %#x", hr)
	}
	defer release(cur)
	var size uint64
	com(cur, 8, ptr(&mfMTFrameSize), ptr(&size)) // GetUINT64
	w, h = int(size>>32), int(uint32(size))
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return 0, 0, 0, errors.New("unbekannte Bildgröße")
	}
	var s uint32
	stride = w * 4
	if !failed(com(cur, 7, ptr(&mfMTDefaultStride), ptr(&s))) && int32(s) != 0 { // GetUINT32
		stride = int(int32(s))
	}
	return w, h, stride, nil
}

// copySample wandelt ein RGB32-Bild (BGRX) nach RGBA, dabei ggf. verkleinert
// (jeder step-te Bildpunkt).
func copySample(sample unsafe.Pointer, img *image.RGBA, w, h, stride, step int) error {
	var buf unsafe.Pointer
	if hr := com(sample, 41, ptr(&buf)); failed(hr) { // ConvertToContiguousBuffer
		return fmt.Errorf("ConvertToContiguousBuffer %#x", hr)
	}
	defer release(buf)
	sw, sh := img.Rect.Dx(), img.Rect.Dy()
	conv := func(scan0 unsafe.Pointer, pitch int) {
		for y := 0; y < sh; y++ {
			row := unsafe.Slice((*byte)(unsafe.Add(scan0, y*step*pitch)), w*4)
			d := img.Pix[y*img.Stride : y*img.Stride+sw*4]
			for x := 0; x < sw; x++ {
				s := x * step * 4
				d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = row[s+2], row[s+1], row[s], 255
			}
		}
	}
	// Bevorzugt IMF2DBuffer: liefert Zeile 0 und den (ggf. negativen) Zeilenabstand.
	var b2 unsafe.Pointer
	if !failed(com(buf, 0, ptr(&iidIMF2DBuffer), ptr(&b2))) && b2 != nil {
		defer release(b2)
		var scan0 unsafe.Pointer
		var pitch int32
		if !failed(com(b2, 3, ptr(&scan0), ptr(&pitch))) { // Lock2D
			if absInt(int(pitch)) >= w*4 {
				conv(scan0, int(pitch))
			}
			com(b2, 4) // Unlock2D
			return nil
		}
	}
	var p unsafe.Pointer
	var maxLen, curLen uint32
	if hr := com(buf, 3, ptr(&p), ptr(&maxLen), ptr(&curLen)); failed(hr) { // Lock
		return fmt.Errorf("Lock %#x", hr)
	}
	defer com(buf, 4) // Unlock
	if int(curLen) < absInt(stride)*h {
		return errors.New("Videobild unvollständig")
	}
	if stride < 0 { // von unten nach oben gespeichert
		conv(unsafe.Add(p, (h-1)*(-stride)), stride)
	} else {
		conv(p, stride)
	}
	return nil
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
