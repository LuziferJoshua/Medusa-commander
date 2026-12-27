//go:build windows

package app

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Video-Voransicht über einen installierten VLC-Player (libvlc.dll). VLC spielt
// praktisch jedes Format ab. Die Bilder schreibt VLC über Rückruf-Funktionen
// direkt in unseren Speicher (kein eigenes Fenster), den Ton gibt VLC selbst aus. Beim
// Umschalten fängt VLC an derselben Stelle neu an: Stummschalten in VLC würde das ganze
// Programm stumm schalten.

var (
	vlcOnce sync.Once
	vlcErr  error
	vlcInst uintptr
	vlcV4   bool // VLC 4 hat bei einigen Funktionen andere Parameter
	vlcDir  string
	vlcFn   = map[string]uintptr{}

	vlcCB struct{ setup, cleanup, lock, unlock, display uintptr }

	vlcMu     sync.Mutex
	vlcStates = map[uintptr]*vlcState{}
	vlcNextID uintptr
)

// vlcState: Zustand einer laufenden VLC-Voransicht (über die ID im
// Rückruf-Parameter „opaque“ gefunden).
type vlcState struct {
	buf     []byte // hier hinein schreibt VLC (BGRX)
	sw, sh  int
	ow, oh  int // Originalgröße
	bufs    [2]*image.RGBA
	n       int
	frames  atomic.Int64
	durMs   atomic.Int64
	onFrame func(img *image.RGBA, w, h int, dur time.Duration)
}

// vlcFind sucht eine 64-Bit-Installation von VLC.
func vlcFind() string {
	var cands []string
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		if k, err := registry.OpenKey(root, `SOFTWARE\VideoLAN\VLC`, registry.QUERY_VALUE|registry.WOW64_64KEY); err == nil {
			if d, _, err := k.GetStringValue("InstallDir"); err == nil && d != "" {
				cands = append(cands, d)
			}
			if exe, _, err := k.GetStringValue(""); err == nil && exe != "" {
				cands = append(cands, filepath.Dir(exe))
			}
			k.Close()
		}
	}
	for _, env := range []string{"ProgramW6432", "ProgramFiles"} {
		if pf := os.Getenv(env); pf != "" {
			cands = append(cands, filepath.Join(pf, "VideoLAN", "VLC"))
		}
	}
	for _, d := range cands {
		if _, err := os.Stat(filepath.Join(d, "libvlc.dll")); err == nil {
			return d
		}
	}
	return ""
}

func vlcLoad() error {
	vlcOnce.Do(func() {
		vlcDir = vlcFind()
		if vlcDir == "" {
			vlcErr = errors.New("kein VLC (64-Bit) installiert")
			return
		}
		// LOAD_WITH_ALTERED_SEARCH_PATH: libvlccore.dll aus dem VLC-Ordner finden
		h, err := windows.LoadLibraryEx(filepath.Join(vlcDir, "libvlc.dll"), 0, 0x00000008)
		if err != nil {
			vlcErr = fmt.Errorf("VLC lässt sich nicht laden (%v) – evtl. 32-Bit-VLC", err)
			return
		}
		for _, n := range []string{"libvlc_new", "libvlc_get_version", "libvlc_media_new_path", "libvlc_media_add_option",
			"libvlc_media_player_new_from_media", "libvlc_media_release", "libvlc_video_set_callbacks",
			"libvlc_video_set_format_callbacks", "libvlc_media_player_play", "libvlc_media_player_get_length", "libvlc_media_player_get_time",
			"libvlc_media_player_set_time", "libvlc_media_player_get_state", "libvlc_media_player_release"} {
			p, err := windows.GetProcAddress(h, n)
			if err != nil {
				vlcErr = fmt.Errorf("VLC-Funktion %s fehlt", n)
				return
			}
			vlcFn[n] = p
		}
		if p, err := windows.GetProcAddress(h, "libvlc_media_player_stop"); err == nil {
			vlcFn["stop"] = p
		} else if p, err := windows.GetProcAddress(h, "libvlc_media_player_stop_async"); err == nil {
			vlcFn["stop"] = p
		}
		ver := cstr(vlcCall("libvlc_get_version"))
		vlcV4 = strings.HasPrefix(ver, "4.")
		dbg("VLC gefunden: %s (Version %s)", vlcDir, ver)

		args := []string{"--quiet", "--intf=dummy", "--no-osd", "--no-video-title-show", "--no-snapshot-preview",
			"--no-stats", "--no-sub-autodetect-file", "--no-spu", "--no-media-library"}
		argv := make([]uintptr, len(args))
		keep := make([]*byte, len(args))
		for i, a := range args {
			keep[i], _ = syscall.BytePtrFromString(a)
			argv[i] = uintptr(unsafe.Pointer(keep[i]))
		}
		vlcInst = vlcCall("libvlc_new", uintptr(len(args)), uintptr(unsafe.Pointer(&argv[0])))
		if vlcInst == 0 {
			vlcErr = errors.New("VLC startet nicht (libvlc_new)")
			return
		}
		vlcCB.setup = syscall.NewCallback(vlcSetup)
		vlcCB.cleanup = syscall.NewCallback(vlcCleanup)
		vlcCB.lock = syscall.NewCallback(vlcLock)
		vlcCB.unlock = syscall.NewCallback(vlcUnlock)
		vlcCB.display = syscall.NewCallback(vlcDisplay)
	})
	return vlcErr
}

func vlcCall(name string, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(vlcFn[name], args...)
	return r
}

// deref: Zeiger aus einem uintptr (Rückruf-Parameter), ohne vet-Warnung.
func deref[T any](p uintptr) *T { return (*T)(*(*unsafe.Pointer)(unsafe.Pointer(&p))) }

func cstr(p uintptr) string {
	if p == 0 {
		return ""
	}
	var b []byte
	for i := 0; i < 256; i++ {
		c := *deref[byte](p + uintptr(i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

func vlcLookup(id uintptr) *vlcState {
	vlcMu.Lock()
	defer vlcMu.Unlock()
	return vlcStates[id]
}

// unsigned setup(void **opaque, char *chroma, unsigned *width, unsigned *height, unsigned *pitches, unsigned *lines)
func vlcSetup(opaque, chroma, width, height, pitches, lines uintptr) uintptr {
	st := vlcLookup(*deref[uintptr](opaque))
	if st == nil {
		return 0
	}
	st.ow, st.oh = int(*deref[uint32](width)), int(*deref[uint32](height))
	sw, sh, _ := scaledSize(st.ow, st.oh)
	sw, sh = max(sw&^1, 2), max(sh&^1, 2)
	st.sw, st.sh = sw, sh
	copy(unsafe.Slice(deref[byte](chroma), 4), "RV32")
	*deref[uint32](width), *deref[uint32](height) = uint32(sw), uint32(sh)
	*deref[uint32](pitches), *deref[uint32](lines) = uint32(sw*4), uint32(sh)
	st.buf = make([]byte, sw*4*sh+64)
	st.bufs = [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, sw, sh)), image.NewRGBA(image.Rect(0, 0, sw, sh))}
	dbg("VLC: Video %d×%d, Voransicht %d×%d", st.ow, st.oh, sw, sh)
	return 1
}

func vlcCleanup(opaque uintptr) uintptr { return 0 }

// void *lock(void *opaque, void **planes)
func vlcLock(opaque, planes uintptr) uintptr {
	if st := vlcLookup(opaque); st != nil && len(st.buf) > 0 {
		*deref[uintptr](planes) = uintptr(unsafe.Pointer(&st.buf[0]))
	}
	return 0
}

func vlcUnlock(opaque, picture, planes uintptr) uintptr { return 0 }

// void display(void *opaque, void *picture): ein fertiges Bild liegt im Puffer
func vlcDisplay(opaque, picture uintptr) uintptr {
	st := vlcLookup(opaque)
	if st == nil || st.bufs[0] == nil {
		return 0
	}
	img := st.bufs[st.n]
	src, dst := st.buf, img.Pix
	for i := 0; i+3 < len(dst) && i+3 < len(src); i += 4 { // BGRX -> RGBA
		dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
	}
	st.n ^= 1
	if st.frames.Add(1) == 1 {
		dbg("VLC: erstes Bild da")
	}
	st.onFrame(img, st.ow, st.oh, time.Duration(st.durMs.Load())*time.Millisecond)
	return 0
}

// vlcOpen legt einen Spieler für path an, VLC muss geladen sein.
func vlcOpen(path string, opts ...string) (mp uintptr, err error) {
	cpath, _ := syscall.BytePtrFromString(path)
	var media uintptr
	if vlcV4 {
		media = vlcCall("libvlc_media_new_path", uintptr(unsafe.Pointer(cpath)))
	} else {
		media = vlcCall("libvlc_media_new_path", vlcInst, uintptr(unsafe.Pointer(cpath)))
	}
	if media == 0 {
		return 0, errors.New("VLC kann die Datei nicht öffnen")
	}
	for _, o := range opts {
		co, _ := syscall.BytePtrFromString(o)
		vlcCall("libvlc_media_add_option", media, uintptr(unsafe.Pointer(co)))
	}
	if vlcV4 {
		mp = vlcCall("libvlc_media_player_new_from_media", vlcInst, media)
	} else {
		mp = vlcCall("libvlc_media_player_new_from_media", media)
	}
	vlcCall("libvlc_media_release", media)
	if mp == 0 {
		return 0, errors.New("VLC-Player lässt sich nicht anlegen")
	}
	return mp, nil
}

func vlcClose(mp uintptr) {
	if p := vlcFn["stop"]; p != 0 {
		syscall.SyscallN(p, mp)
	}
	vlcCall("libvlc_media_player_release", mp)
}

// vlcPlay spielt path über VLC ab. handled=false: VLC nicht nutzbar, dann
// übernimmt der Windows-Decoder.
func vlcPlay(path string, at float64, stop <-chan struct{}, clk *videoClock, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) (handled bool, err error) {
	if err := vlcLoad(); err != nil {
		dbg("VLC: %v", err)
		return false, err
	}
	for from := int64(-1); ; {
		next, handled, err := vlcRun(path, at, from, stop, onFrame)
		if next < 0 {
			return handled, err
		}
		from = next // Ton umgeschaltet: hier weiter
	}
}

// vlcRun spielt ab from (ms), bei from < 0 ab at der Laufzeit. next >= 0: Der Ton wurde
// umgeschaltet, dort geht es weiter.
func vlcRun(path string, at float64, from int64, stop <-chan struct{}, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) (next int64, handled bool, err error) {
	mute := soundOff.Load()
	opts := []string{":no-spu"}
	if mute {
		opts = append(opts, ":no-audio")
	}
	mp, err := vlcOpen(path, opts...)
	if err != nil {
		return -1, false, err
	}
	st := &vlcState{onFrame: onFrame}
	vlcMu.Lock()
	vlcNextID++
	id := vlcNextID
	vlcStates[id] = st
	vlcMu.Unlock()
	defer func() {
		vlcClose(mp)
		vlcMu.Lock()
		delete(vlcStates, id)
		vlcMu.Unlock()
	}()
	vlcCall("libvlc_video_set_callbacks", mp, vlcCB.lock, vlcCB.unlock, vlcCB.display, id)
	vlcCall("libvlc_video_set_format_callbacks", mp, vlcCB.setup, vlcCB.cleanup)
	vlcCall("libvlc_media_player_play", mp)

	start, seeked := time.Now(), false
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return -1, true, nil
		case <-tick.C:
		}
		state := vlcCall("libvlc_media_player_get_state", mp)
		if state == 7 { // Fehler
			return -1, st.frames.Load() > 0, errors.New("VLC: Fehler beim Abspielen")
		}
		if !seeked {
			if l := int64(vlcCall("libvlc_media_player_get_length", mp)); l > 0 {
				st.durMs.Store(l)
				to := int64(float64(l) * at)
				if from >= 0 {
					to, from = from, -1
				}
				vlcCall("libvlc_media_player_set_time", mp, uintptr(to), 1)
				seeked = true
				dbg("VLC: Laufzeit %d ms, springe auf %d ms", l, to)
			}
		}
		if state == 6 { // zu Ende: wieder ab 10 %
			if p := vlcFn["stop"]; p != 0 {
				syscall.SyscallN(p, mp)
			}
			vlcCall("libvlc_media_player_play", mp)
			seeked = false
		}
		if st.frames.Load() == 0 && time.Since(start) > 8*time.Second {
			return -1, false, errors.New("VLC liefert kein Bild")
		}
		if st.frames.Load() > 0 && soundOff.Load() != mute {
			return max(int64(vlcCall("libvlc_media_player_get_time", mp)), 0), true, nil
		}
	}
}
