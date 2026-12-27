//go:build windows

package app

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Ton über Media Foundation (Decoder) und waveOut (Ausgabe).

var (
	winmm           = syscall.NewLazyDLL("winmm.dll")
	pWaveOpen       = winmm.NewProc("waveOutOpen")
	pWavePrepare    = winmm.NewProc("waveOutPrepareHeader")
	pWaveUnprepare  = winmm.NewProc("waveOutUnprepareHeader")
	pWaveWrite      = winmm.NewProc("waveOutWrite")
	pWaveReset      = winmm.NewProc("waveOutReset")
	pWaveClose      = winmm.NewProc("waveOutClose")
	mfMediaTypeAud  = mfGUID{0x73647561, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfAudioPCM      = mfGUID{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfAudioFloat    = mfGUID{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfAudioChannels = mfGUID{0x37e48bf5, 0x645e, 0x4c5b, [8]byte{0x89, 0xde, 0xad, 0xa9, 0xe2, 0x9b, 0x69, 0x6a}}
	mfAudioRate     = mfGUID{0x5faeeae7, 0x0290, 0x4c31, [8]byte{0x9e, 0x8a, 0xc5, 0x34, 0xf6, 0x8d, 0x9d, 0xba}}
	mfAudioBits     = mfGUID{0xf2deb57f, 0x40fa, 0x4764, [8]byte{0xaa, 0x33, 0xed, 0x4f, 0x2d, 0x1f, 0xf6, 0x69}}
)

const (
	mfFirstAudioStream = 0xfffffffd
	soundAhead         = 300 * time.Millisecond // so viel Ton liegt höchstens bereit
)

type waveHdr struct {
	data          uintptr
	length, rec   uint32
	user          uintptr
	flags, loops  uint32
	next, reserve uintptr
}

type waveFmt struct {
	tag, channels    uint16
	rate, bytesPerS  uint32
	align, bits, ext uint16
	_                uint16
}

// waveOut gibt 16 Bit Stereo aus. Kopf und Daten liegen in Slices auf dem Heap, bis
// Windows sie als fertig meldet.
type waveOut struct {
	h       uintptr
	rate    int
	hdr     []waveHdr
	buf     [][]byte
	head, n int
}

func newWaveOut(rate int) (*waveOut, error) {
	w := &waveOut{rate: rate, hdr: make([]waveHdr, 64), buf: make([][]byte, 64)}
	f := &waveFmt{tag: 1, channels: 2, rate: uint32(rate), bytesPerS: uint32(rate * 4), align: 4, bits: 16}
	if r, _, _ := pWaveOpen.Call(ptr(&w.h), 0xffffffff, ptr(f), 0, 0, 0); r != 0 {
		return nil, fmt.Errorf("keine Tonausgabe (%d)", r)
	}
	return w, nil
}

// reap gibt fertig gespielte Stücke frei und sagt, wie viel noch wartet.
func (w *waveOut) reap() time.Duration {
	for w.n > 0 {
		i := (w.head - w.n + len(w.hdr)) % len(w.hdr)
		if atomic.LoadUint32(&w.hdr[i].flags)&1 == 0 {
			break
		}
		pWaveUnprepare.Call(w.h, uintptr(unsafe.Pointer(&w.hdr[i])), unsafe.Sizeof(waveHdr{}))
		w.n--
	}
	sum := 0
	for k := range w.n {
		sum += len(w.buf[(w.head-1-k+len(w.hdr))%len(w.hdr)])
	}
	return time.Duration(sum/4) * time.Second / time.Duration(w.rate)
}

func (w *waveOut) write(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	i := w.head
	w.buf[i] = pcm
	w.hdr[i] = waveHdr{data: uintptr(unsafe.Pointer(&pcm[0])), length: uint32(len(pcm))}
	h, size := uintptr(unsafe.Pointer(&w.hdr[i])), unsafe.Sizeof(waveHdr{})
	if r, _, _ := pWavePrepare.Call(w.h, h, size); r != 0 {
		return
	}
	if r, _, _ := pWaveWrite.Call(w.h, h, size); r != 0 {
		pWaveUnprepare.Call(w.h, h, size)
		return
	}
	w.head = (i + 1) % len(w.hdr)
	w.n++
}

func (w *waveOut) reset() {
	pWaveReset.Call(w.h)
	w.reap()
}

func (w *waveOut) close() {
	w.reset()
	pWaveClose.Call(w.h)
}

type pcmFormat struct {
	ch, rate, bits int
	float          bool
}

// stereo16 wandelt beliebiges PCM in 16 Bit Stereo. Bei mehr als zwei Kanälen kommen
// Mitte und hintere leiser auf beide Seiten.
func (f pcmFormat) stereo16(b []byte) []byte {
	size := f.bits / 8
	frame := size * f.ch
	if frame == 0 {
		return nil
	}
	get := func(p []byte) float64 {
		switch {
		case f.float && size == 4:
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(p)))
		case size == 1:
			return (float64(p[0]) - 128) / 128
		case size == 2:
			return float64(int16(binary.LittleEndian.Uint16(p))) / 32768
		case size == 3:
			return float64(int32(uint32(p[0])<<8|uint32(p[1])<<16|uint32(p[2])<<24)) / (1 << 31)
		case size == 4:
			return float64(int32(binary.LittleEndian.Uint32(p))) / (1 << 31)
		}
		return 0
	}
	out := make([]byte, len(b)/frame*4)
	for i := range len(b) / frame {
		p := b[i*frame:]
		l := get(p)
		r := l
		if f.ch > 1 {
			r = get(p[size:])
		}
		if f.ch > 2 {
			for c := 2; c < f.ch; c++ {
				v := get(p[c*size:])
				switch {
				case f.ch >= 6 && c == 3: // Tiefbass weglassen
				case c == 2 || c == 3 && f.ch == 5:
					l, r = l+0.7*v, r+0.7*v
				case c%2 == 0:
					l += 0.7 * v
				default:
					r += 0.7 * v
				}
			}
			l, r = l*0.6, r*0.6
		}
		for k, v := range [2]float64{l, r} {
			binary.LittleEndian.PutUint16(out[i*4+k*2:], uint16(int16(min(max(v, -1), 1)*32767)))
		}
	}
	return out
}

// mfSound spielt die Tonspur einer Datei. Mit clk läuft sie im Takt des Videos mit,
// ohne einmal von vorn bis hinten.
func mfSound(path string, clk *videoClock, stop <-chan struct{}, report func(pos, dur time.Duration)) (err error) {
	stopped := func(d time.Duration) bool {
		select {
		case <-stop:
			return true
		case <-time.After(d):
			return false
		}
	}
	for clk != nil && soundOff.Load() { // ohne Ton gar nicht erst öffnen
		if stopped(50 * time.Millisecond) {
			return nil
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Ton: %v", r)
		}
	}()
	if !mfInit() {
		return errors.New("Windows Media Foundation nicht verfügbar")
	}
	if hr, _, _ := pCoInitializeEx.Call(0, 0); !failed(hr) {
		defer pCoUninitialize.Call()
	}
	url, _ := syscall.UTF16PtrFromString(path)
	var reader unsafe.Pointer
	if hr, _, _ := pMFCreateSourceReaderFromURL.Call(uintptr(unsafe.Pointer(url)), 0, ptr(&reader)); failed(hr) {
		return fmt.Errorf("Datei lässt sich nicht öffnen (%#x)", hr)
	}
	defer release(reader)
	com(reader, 4, mfAllStreams, 0)
	if hr := com(reader, 4, mfFirstAudioStream, 1); failed(hr) {
		return fmt.Errorf("keine Tonspur (%#x)", hr)
	}
	f, err := audioFormat(reader)
	if err != nil {
		return err
	}
	var dur time.Duration
	var pv propVariant
	if !failed(com(reader, 12, mfMediaSource, ptr(&mfPDDuration), ptr(&pv))) {
		dur = time.Duration(pv.val) * 100
		pPropVariantClear.Call(ptr(&pv))
	}
	w, err := newWaveOut(f.rate)
	if err != nil {
		return err
	}
	defer w.close()
	dbg("Ton: %+v, Laufzeit %v", f, dur)

	playing, eof, gen := clk == nil, false, 0
	pos, first := time.Duration(0), true // bis hierhin ist der Ton übergeben
	for {
		if stopped(0) {
			return nil
		}
		if clk != nil {
			now, g, ok := clk.now()
			if !ok || soundOff.Load() {
				if playing {
					w.reset()
					playing = false
				}
				if stopped(20 * time.Millisecond) {
					return nil
				}
				continue
			}
			if !playing || g != gen { // Bild ist gesprungen oder Ton wieder an: dorthin
				w.reset()
				to := propVariant{vt: vtI8, val: int64(now / 100)}
				com(reader, 8, ptr(&guidNull), ptr(&to))
				playing, eof, gen, first = true, false, g, true
			}
		}
		left := w.reap()
		if report != nil && !first {
			report(max(pos-left, 0), dur)
		}
		if eof && clk == nil && left == 0 {
			return nil
		}
		if eof || left > soundAhead || w.n >= len(w.hdr)-1 {
			if stopped(20 * time.Millisecond) {
				return nil
			}
			continue
		}
		var idx, flags uint32
		var ts int64
		var sample unsafe.Pointer
		hr := com(reader, 9, mfFirstAudioStream, 0, ptr(&idx), ptr(&flags), ptr(&ts), ptr(&sample))
		if failed(hr) || flags&mfReaderError != 0 {
			release(sample)
			return fmt.Errorf("Ton lässt sich nicht dekodieren (%#x)", hr)
		}
		if flags&mfReaderTypeChange != 0 {
			old := f.rate
			if f, err = readAudioFormat(reader); err == nil && f.rate != old {
				var nw *waveOut
				if nw, err = newWaveOut(f.rate); err == nil {
					w.close()
					*w = *nw
				}
			}
			if err != nil {
				release(sample)
				return err
			}
		}
		eof = flags&mfReaderEOS != 0
		if sample == nil {
			continue
		}
		pcm := f.stereo16(sampleBytes(sample))
		release(sample)
		at := time.Duration(ts) * 100
		pos = at + time.Duration(len(pcm)/4)*time.Second/time.Duration(f.rate)
		if clk != nil && left == 0 { // Anfang oder Lücke: am Bild ausrichten
			now, g, ok := clk.now()
			if !ok || g != gen || pos < now {
				continue // schon vorbei
			}
			if skip := int((now-at).Seconds()*float64(f.rate)) * 4; skip > 0 && skip < len(pcm) {
				pcm = pcm[skip:]
			} else if at > now && stopped(min(at-now, time.Second)) {
				return nil
			}
		}
		if first {
			first = false
			dbg("Ton: läuft ab %v", at.Round(time.Millisecond))
		}
		w.write(pcm)
	}
}

// audioFormat stellt die Ausgabe auf unkomprimierten Ton.
func audioFormat(reader unsafe.Pointer) (pcmFormat, error) {
	var hr uintptr
	for _, sub := range []*mfGUID{&mfAudioPCM, &mfAudioFloat} {
		var mt unsafe.Pointer
		if hr, _, _ = pMFCreateMediaType.Call(ptr(&mt)); failed(hr) {
			break
		}
		com(mt, 24, ptr(&mfMTMajorType), ptr(&mfMediaTypeAud))
		com(mt, 24, ptr(&mfMTSubtype), ptr(sub))
		hr = com(reader, 7, mfFirstAudioStream, 0, uintptr(mt))
		release(mt)
		if !failed(hr) {
			return readAudioFormat(reader)
		}
	}
	return pcmFormat{}, fmt.Errorf("kein passender Ton-Decoder (%#x)", hr)
}

func readAudioFormat(reader unsafe.Pointer) (f pcmFormat, err error) {
	var cur unsafe.Pointer
	if hr := com(reader, 6, mfFirstAudioStream, ptr(&cur)); failed(hr) {
		return f, fmt.Errorf("Tonformat unbekannt (%#x)", hr)
	}
	defer release(cur)
	var ch, rate, bits uint32
	var sub mfGUID
	com(cur, 7, ptr(&mfAudioChannels), ptr(&ch)) // GetUINT32
	com(cur, 7, ptr(&mfAudioRate), ptr(&rate))
	com(cur, 7, ptr(&mfAudioBits), ptr(&bits))
	com(cur, 10, ptr(&mfMTSubtype), ptr(&sub)) // GetGUID
	f = pcmFormat{int(ch), int(rate), int(bits), sub == mfAudioFloat}
	if ch < 1 || ch > 16 || rate < 4000 || rate > 400000 || bits < 8 || bits > 32 || bits%8 != 0 {
		return f, fmt.Errorf("Tonformat unbekannt (%+v)", f)
	}
	return f, nil
}

func sampleBytes(sample unsafe.Pointer) []byte {
	var buf, p unsafe.Pointer
	var maxLen, n uint32
	if hr := com(sample, 41, ptr(&buf)); failed(hr) { // ConvertToContiguousBuffer
		return nil
	}
	defer release(buf)
	if hr := com(buf, 3, ptr(&p), ptr(&maxLen), ptr(&n)); failed(hr) || n == 0 { // Lock
		return nil
	}
	defer com(buf, 4) // Unlock
	return append([]byte(nil), unsafe.Slice((*byte)(p), n)...)
}

// playAudio: erst der Windows-Decoder, dann VLC (zum Beispiel für Sprachnachrichten
// von WhatsApp, wenn Windows .opus nicht kennt).
func playAudio(path string, stop <-chan struct{}, report func(pos, dur time.Duration)) error {
	started := false
	err := mfSound(path, nil, stop, func(pos, dur time.Duration) { started = true; report(pos, dur) })
	if err == nil || started {
		return err
	}
	dbg("Ton über Windows: %v – versuche VLC", err)
	handled, verr := vlcSound(path, stop, report)
	if handled {
		return verr
	}
	dbg("Ton über VLC: %v", verr)
	exe := vlcExe()
	if exe == "" {
		return errors.New("Kein Decoder für diese Audiodatei – VLC installieren")
	}
	cmd := exec.Command(exe, "-I", "dummy", "--quiet", "--no-video", "--play-and-exit", path, "vlc://quit")
	hideCmd(cmd)
	if err := cmd.Start(); err != nil {
		return errors.New("VLC lässt sich nicht starten")
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()
	defer func() { cmd.Process.Kill(); <-ended }()
	for t0 := time.Now(); ; {
		select {
		case <-stop:
			return nil
		case <-ended:
			return nil
		case <-time.After(200 * time.Millisecond):
			report(time.Since(t0), 0)
		}
	}
}

func vlcSound(path string, stop <-chan struct{}, report func(pos, dur time.Duration)) (handled bool, err error) {
	if err := vlcLoad(); err != nil {
		return false, err
	}
	mp, err := vlcOpen(path, ":no-video")
	if err != nil {
		return false, err
	}
	defer vlcClose(mp)
	vlcCall("libvlc_media_player_play", mp)
	started := false
	for t0 := time.Now(); ; {
		select {
		case <-stop:
			return true, nil
		case <-time.After(100 * time.Millisecond):
		}
		switch state := vlcCall("libvlc_media_player_get_state", mp); {
		case state == 7:
			return started, errors.New("VLC: Fehler beim Abspielen")
		case state == 6:
			return true, nil
		case state == 3: // läuft
			started = true
			report(time.Duration(max(int64(vlcCall("libvlc_media_player_get_time", mp)), 0))*time.Millisecond,
				time.Duration(max(int64(vlcCall("libvlc_media_player_get_length", mp)), 0))*time.Millisecond)
		case !started && time.Since(t0) > 8*time.Second:
			return false, errors.New("VLC spielt die Datei nicht")
		}
	}
}

// playPCM spielt 16 Bit Stereo und kehrt zurück, wenn es zu Ende ist.
func playPCM(rate int, pcm []byte) error {
	w, err := newWaveOut(rate)
	if err != nil {
		return err
	}
	defer w.close()
	w.write(pcm)
	if w.n == 0 {
		return errors.New("Ausgabe abgelehnt")
	}
	for t0 := time.Now(); w.reap() > 0 && time.Since(t0) < time.Minute; {
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}
