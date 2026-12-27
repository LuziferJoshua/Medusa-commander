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
	"time"

	"medusa2/tcl"
)

// Video-Voransicht: Fährt man mit der Maus über ein Video, läuft es in der
// Voransicht ab 10 % der Laufzeit los (nicht ab Sekunde 0 – dort ist es oft
// schwarz oder ein Logo) und beginnt am Ende wieder bei 10 %. Ton: siehe sound.go.
// Auf Windows dekodiert Media Foundation, also genau die Formate, die Windows
// selbst abspielen kann.

var videoExt = map[string]bool{
	".mp4": true, ".m4v": true, ".mov": true, ".avi": true, ".wmv": true,
	".mkv": true, ".webm": true, ".3gp": true, ".mts": true, ".m2ts": true,
	".mpg": true, ".mpeg": true, ".ts": true, ".asf": true, ".flv": true,
	// DVD/MPEG-2 und ältere Formate (Windows braucht dafür meist eine
	// Erweiterung aus dem Store – sonst übernimmt VLC)
	".vob": true, ".m2v": true, ".mpv": true, ".mod": true, ".tod": true, ".vro": true,
	".m2t": true, ".evo": true, ".divx": true, ".xvid": true, ".ogv": true, ".ogm": true,
	".rm": true, ".rmvb": true, ".dv": true, ".f4v": true, ".3g2": true,
}

func isVideo(name string) bool { return videoExt[strings.ToLower(filepath.Ext(name))] }

// vlcFirstExt: Formate, für die Windows meist keinen Decoder hat (DVD/MPEG-2 und
// ältere) – dort zuerst VLC, dann erst der Windows-Decoder.
var vlcFirstExt = map[string]bool{
	".vob": true, ".m2v": true, ".mpv": true, ".mod": true, ".tod": true, ".vro": true, ".evo": true,
	".divx": true, ".xvid": true, ".ogv": true, ".ogm": true, ".rm": true, ".rmvb": true, ".flv": true, ".f4v": true,
}

// errNoDecoder: weder Windows noch VLC können das Video abspielen.
var errNoDecoder = errors.New("Kein Videodecoder verfügbar – VLC installieren")
var errNoPicture = errors.New("Kein Bild, das Video ist wahrscheinlich beschädigt (Enter = trotzdem öffnen)")

var errVideoEmpty = errors.New("Die Datei ist leer (0 Byte), vermutlich ein abgebrochener Download")

func noPicture() error {
	if vlcExe() != "" {
		return errNoPicture
	}
	return errNoDecoder
}

// isVideoPath: Video nach Endung – dazu die Filmdateien einer VCD/SVCD.
func isVideoPath(path string) bool { return isVideo(path) || isVCDTrack(path) }

// IsVideo: für die GPU-Ebene.
func IsVideo(path string) bool { return isVideoPath(path) }

const (
	videoAt   = 0.10 // Startpunkt der Voransicht: 10 % der Laufzeit
	videoMaxW = 1280 // breitere Videos werden für die Voransicht verkleinert
)

// videoNote: erst dann kommt „wird geladen“, meist ist das Bild vorher da.
const videoNote = 500 * time.Millisecond

// videoBad: Videos ohne Bild. Beim nächsten Mal kommt die Meldung sofort. Strg+R und eine
// geänderte Datei heben das auf, sonst gilt es eine Viertelstunde.
type badVideo struct {
	at  time.Time
	err error
}

var videoBad struct {
	sync.Mutex
	m map[string]badVideo
}

func videoBadKey(path string) string {
	mod, size, err := statAny(path)
	if err != nil {
		return ""
	}
	return fmt.Sprint(path, "|", mod.UnixNano(), "|", size)
}

func videoKnownBad(path string) error {
	if _, size, err := statAny(path); err == nil && size == 0 {
		return errVideoEmpty
	}
	b := &videoBad
	b.Lock()
	any := len(b.m) > 0
	b.Unlock()
	if !any {
		return nil
	}
	k := videoBadKey(path)
	b.Lock()
	defer b.Unlock()
	if v, ok := b.m[k]; ok && time.Since(v.at) < 15*time.Minute {
		return v.err
	}
	return nil
}

func videoRemember(path string, err error) {
	k := videoBadKey(path)
	b := &videoBad
	b.Lock()
	defer b.Unlock()
	if b.m == nil || len(b.m) > 5000 {
		b.m = map[string]badVideo{}
	}
	if k != "" {
		b.m[k] = badVideo{time.Now(), err}
	}
}

func videoForget() {
	videoBad.Lock()
	defer videoBad.Unlock()
	clear(videoBad.m)
}

// player spielt genau ein Video für die Voransicht ab.
type player struct {
	path  string
	stop  chan struct{}
	since time.Time

	mu    sync.Mutex
	frame *image.RGBA // zuletzt dekodiertes Bild
	seq   int         // zählt hoch bei jedem neuen Bild
	w, h  int         // Originalgröße des Videos
	dur   time.Duration
	err   error

	clk         videoClock    // Takt für den Ton
	pos         time.Duration // nur Audiodateien: Stelle, schon zu hören, zu Ende
	live, ended bool
}

var (
	playMu sync.Mutex
	cur    *player
)

// videoPlay startet (falls nicht schon laufend) die Voransicht für path.
func videoPlay(path string) *player {
	playMu.Lock()
	defer playMu.Unlock()
	if cur != nil && cur.path == path {
		return cur
	}
	if cur != nil {
		close(cur.stop)
	}
	p := &player{path: path, stop: make(chan struct{}), since: time.Now()}
	cur = p
	if p.err = videoKnownBad(path); p.err != nil {
		return p
	}
	time.AfterFunc(videoNote+20*time.Millisecond, func() {
		if _, _, _, ready, err := p.info(); !ready && err == nil && !stopped(p.stop) {
			wake()
		}
	})
	go p.run()
	return p
}

// videoStop beendet die laufende Voransicht (Maus hat das Video verlassen).
func videoStop() {
	playMu.Lock()
	if cur != nil {
		close(cur.stop)
		cur = nil
	}
	playMu.Unlock()
}

// playSlot: Es läuft immer nur eine Voransicht. Wer schnell über viele Videos fährt, startet
// sonst das nächste, während das vorige seinen Decoder noch freigibt, und davon hat
// Windows nur wenige.
var playSlot = make(chan struct{}, 1)

const (
	playWait  = 3 * time.Second // hängt das vorige, geht es trotzdem los
	playAgain = 500 * time.Millisecond
	playQuick = 3 * time.Second // so schnell gescheitert: ein zweiter Versuch lohnt sich
)

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// playTwice versucht es ein zweites Mal, wenn es sofort und ohne Bild gescheitert ist.
func playTwice(stop <-chan struct{}, play func() error, shown func() bool) error {
	start := time.Now()
	err := play()
	if err == nil || shown() || time.Since(start) > playQuick || stopped(stop) {
		return err
	}
	dbg("Voransicht: %v, zweiter Versuch", err)
	select {
	case <-stop:
		return nil
	case <-time.After(playAgain):
	}
	return play()
}

func (p *player) run() {
	select {
	case playSlot <- struct{}{}:
		defer func() { <-playSlot }()
	case <-p.stop:
		return
	case <-time.After(playWait):
	}
	if stopped(p.stop) { // schon weitergefahren
		return
	}
	dbg("Voransicht: %s", p.path)
	first := true
	src, at := p.path, videoAt
	if !inDisc(p.path) && lacksRead(p.path) {
		p.mu.Lock()
		p.err = errors.New("Keine Leserechte (Enter = freischalten und öffnen)")
		p.mu.Unlock()
		wake()
		return
	}
	if inDisc(p.path) { // aus einem CD-/DVD-Image: erst herausholen (nur ein Stück, wenn möglich)
		f, chunk, err := discPreviewFile(p.path)
		if err != nil {
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			wake()
			return
		}
		src = f
		if chunk {
			at = 0 // das Stück beginnt schon bei 10 %
		}
	}
	if isAudio(p.path) {
		if err := p.runAudio(); err != nil {
			dbg("Audio-Voransicht fehlgeschlagen: %v", err)
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			wake()
		}
		return
	}
	show := func(img *image.RGBA, w, h int, dur time.Duration) {
		p.mu.Lock()
		p.frame, p.w, p.h, p.dur = img, w, h, dur
		p.seq++
		p.mu.Unlock()
		if first { // Maße sind jetzt bekannt: Rahmen und Beschriftung anpassen
			first = false
			wake()
		}
	}
	err := playTwice(p.stop, func() error { return playVideo(src, at, p.stop, &p.clk, show) }, func() bool { return !first })
	if err != nil {
		dbg("Voransicht fehlgeschlagen: %v", err)
		if first && err == errNoPicture {
			if why := videoWhy(p.path); why != "" {
				if strings.HasPrefix(why, "Unv") || strings.HasPrefix(why, "Beschädigt: M") {
					why += ". Rechtsklick: Video reparieren"
				}
				err = errors.New(why)
			}
			videoRemember(p.path, err)
		}
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		wake()
	}
}

// previewDirty: die Voransicht hat im Hintergrund ihren Zustand geändert
// (Maße bekannt, Fehler) – dann den Bildschirm komplett neu aufbauen, damit
// keine Reste des vorherigen Rahmens stehen bleiben.
var previewDirty atomic.Bool

func wake() {
	previewDirty.Store(true)
	if a := instance; a != nil && a.s != nil {
		a.s.PostEvent(tcl.NewEventInterrupt(nil))
	}
}

// info liefert den Stand für den Rahmen der Voransicht.
func (p *player) info() (w, h int, dur time.Duration, ready bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h, p.dur, p.frame != nil, p.err
}

// VideoFrame liefert die Nummer des aktuellen Bilds der Voransicht für path
// (0 = noch keins). Ist sie neu (≠ last), wird use mit dem Bild aufgerufen –
// unter Verschluss, damit der Decoder währenddessen nicht hineinschreibt.
func VideoFrame(path string, last int, use func(img *image.RGBA)) int {
	playMu.Lock()
	p := cur
	playMu.Unlock()
	if p == nil || p.path != path {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frame != nil && p.seq != last && use != nil {
		use(p.frame)
	}
	return p.seq
}

// dbg schreibt ins Video-Protokoll (%APPDATA%\MedusaCommander\video-log.txt) –
// hilft, wenn eine Voransicht auf einem PC nicht klappt.
var (
	logMu   sync.Mutex
	logFile *os.File
)

func dbg(format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile == nil {
		f, err := os.Create(filepath.Join(appDir(), "video-log.txt")) // je Programmstart neu
		if err != nil {
			return
		}
		logFile = f
	}
	if st, err := logFile.Stat(); err == nil && st.Size() > 1<<20 {
		return // höchstens 1 MB
	}
	fmt.Fprintf(logFile, time.Now().Format("15:04:05.000 ")+format+"\n", args...)
}

// fmtDur: 1:23:45 bzw. 12:34
func fmtDur(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	if s >= 3600 {
		return itoa(s/3600) + ":" + pad2(s/60%60) + ":" + pad2(s%60)
	}
	return itoa(s/60) + ":" + pad2(s%60)
}
func pad2(n int) string { return string([]byte{byte('0' + n/10), byte('0' + n%10)}) }
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// scaledSize: Größe der Voransichtsbilder (höchstens videoMaxW breit, gerade Zahlen).
func scaledSize(w, h int) (int, int, int) {
	step := 1
	for w/step > videoMaxW {
		step++
	}
	return w / step, h / step, step
}
