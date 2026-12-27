package app

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	vlcExeOnce sync.Once
	vlcExePath string
)

// vlcExe: Pfad zu VLC, egal ob 64 oder 32 Bit ("" = nicht installiert). Wird
// beim Programmstart einmal gesucht.
func vlcExe() string {
	vlcExeOnce.Do(func() {
		vlcExePath = vlcSearch()
		dbg("VLC-Programm: %q", vlcExePath)
	})
	return vlcExePath
}

// vlcIn sucht name direkt in dirs, in den üblichen Unterordnern von progs und
// zuletzt bis drei Ebenen tief in progs.
func vlcIn(dirs, progs []string, name string) string {
	for _, p := range progs {
		dirs = append(dirs, filepath.Join(p, "VideoLAN", "VLC"))
	}
	for _, d := range dirs {
		if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() {
			return filepath.Join(d, name)
		}
	}
	var find func(dir string, depth int) string
	find = func(dir string, depth int) string {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if !e.IsDir() && strings.EqualFold(e.Name(), name) {
				return filepath.Join(dir, e.Name())
			}
		}
		if depth > 0 {
			for _, e := range ents {
				if e.IsDir() {
					if f := find(filepath.Join(dir, e.Name()), depth-1); f != "" {
						return f
					}
				}
			}
		}
		return ""
	}
	for _, p := range progs {
		if f := find(p, 3); f != "" {
			return f
		}
	}
	return ""
}

const vlcFPS = 15

// vlcProcPlay: Voransicht über das VLC-Programm selbst – geht auch mit dem
// 32-Bit-VLC, dessen Bibliothek Medusa nicht laden kann. VLC schreibt eine
// Minute ab at als einfache Bildfolge (ohne Ton) in eine Zwischendatei, Medusa
// zeigt sie an. handled=false: VLC fehlt oder liefert kein Bild.
func vlcProcPlay(path string, at float64, stop <-chan struct{}, clk *videoClock, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) (handled bool, err error) {
	exe := vlcExe()
	if exe == "" {
		return false, nil
	}
	src := path
	dir, err := os.MkdirTemp("", "medusa-vlc")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	args := []string{"-I", "dummy", "--quiet", "--no-video-title-show", "--play-and-exit", "--no-spu", "--run-time=60",
		"--sout-avcodec-strict=-1"} // sonst lehnt neueres VLC das Bildformat ab
	if at > 0 {
		if mpegStream(path) { // lässt sich an jeder Stelle anfangen: Stück ab 10 %
			if src, err = cutMiddle(path, filepath.Join(dir, "stueck.mpg"), at, 48<<20); err != nil {
				return false, err
			}
		} else {
			args = append(args, "--start-time=20") // Laufzeit ist hier nicht bekannt
		}
	}
	out := filepath.Join(dir, "bild.mjpg")
	args = append(args, "--sout", "#transcode{vcodec=MJPG,vb=6000,fps=15,acodec=none}:standard{access=file,mux=mpjpeg,dst='"+out+"'}", src, "vlc://quit")
	cmd := exec.Command(exe, args...)
	hideCmd(cmd)
	if err := cmd.Start(); err != nil {
		dbg("VLC-Programm startet nicht: %v", err)
		return false, err
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()
	defer func() { cmd.Process.Kill(); <-ended }()

	clk.setNone() // die Bildfolge hat keinen Ton
	start, shown := time.Now(), 0
	for {
		n, err := mjpegPlay(out, stop, ended, start, func(img *image.RGBA, w, h int) {
			if shown++; shown == 1 {
				dbg("VLC-Programm: erstes Bild nach %v, %d×%d", time.Since(start).Round(time.Millisecond), w, h)
			}
			onFrame(img, w, h, 0)
		})
		if errors.Is(err, errStopped) {
			return true, nil
		}
		if n == 0 {
			dbg("VLC-Programm liefert kein Bild")
			return false, errors.New("VLC liefert kein Bild")
		}
	} // am Ende von vorn
}

var errStopped = errors.New("beendet")

// mjpegPlay zeigt die Bilder einer (evtl. noch wachsenden) Bildfolge im Takt.
func mjpegPlay(file string, stop, ended <-chan struct{}, start time.Time, show func(img *image.RGBA, w, h int)) (frames int, err error) {
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var buf []byte
	var pics [2]*image.RGBA
	chunk := make([]byte, 256<<10)
	next := time.Now()
	done := false
	for {
		select {
		case <-stop:
			return frames, errStopped
		default:
		}
		// ein vollständiges Bild im Puffer?
		if a := bytes.Index(buf, []byte{0xff, 0xd8, 0xff}); a >= 0 {
			if e := bytes.Index(buf[a:], []byte{0xff, 0xd9}); e >= 0 {
				pic := buf[a : a+e+2]
				img, derr := jpeg.Decode(bytes.NewReader(pic))
				buf = buf[a+e+2:]
				if derr != nil {
					continue
				}
				b := img.Bounds()
				n := frames & 1
				if pics[n] == nil || pics[n].Rect.Dx() != b.Dx() || pics[n].Rect.Dy() != b.Dy() {
					pics[n] = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
				}
				draw.Draw(pics[n], pics[n].Rect, img, b.Min, draw.Src)
				if w := time.Until(next); w > 0 {
					select {
					case <-stop:
						return frames, errStopped
					case <-time.After(w):
					}
				} else {
					next = time.Now()
				}
				next = next.Add(time.Second / vlcFPS)
				show(pics[n], b.Dx(), b.Dy())
				frames++
				continue
			}
		}
		if f == nil {
			f, _ = os.Open(file)
		}
		got := 0
		if f != nil {
			var rerr error
			if got, rerr = f.Read(chunk); rerr != nil && rerr != io.EOF {
				return frames, rerr
			}
			buf = append(buf, chunk[:got]...)
		}
		if got > 0 {
			continue
		}
		if done || frames == 0 && time.Since(start) > 12*time.Second {
			return frames, io.EOF
		}
		select {
		case <-stop:
			return frames, errStopped
		case <-ended:
			done = true // VLC ist fertig: noch einmal lesen, dann Schluss
		case <-time.After(40 * time.Millisecond):
		}
	}
}

// mpegStream: MPEG-Programmströme lassen sich an jeder Stelle anfangen.
func mpegStream(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".vob", ".mpg", ".mpeg", ".dat", ".m2v", ".mpv", ".vro", ".evo", ".mod", ".tod", ".ts", ".mts", ".m2ts", ".m2t":
		return true
	}
	return false
}

func cutMiddle(path, out string, at float64, n int64) (string, error) {
	f, err := os.Open(lp(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	o, err := os.Create(out)
	if err != nil {
		return "", err
	}
	defer o.Close()
	_, err = io.Copy(o, io.NewSectionReader(f, int64(float64(st.Size())*at), n))
	return out, err
}
