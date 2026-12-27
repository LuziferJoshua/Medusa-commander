//go:build !windows

package app

import (
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Außerhalb von Windows (nur zum Entwickeln/Testen): Wiedergabe über ffmpeg,
// ohne Ton, ab at·Laufzeit, in Echtzeit (-re), am Ende von vorn.
func playVideo(path string, at float64, stop <-chan struct{}, clk *videoClock, onFrame func(img *image.RGBA, w, h int, dur time.Duration)) error {
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries",
		"stream=width,height:format=duration", "-of", "default=nw=1", path).Output()
	if err != nil {
		return errors.New("ffprobe fehlt oder Video unlesbar")
	}
	var w, h int
	var sec float64
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch k {
		case "width":
			w, _ = strconv.Atoi(v)
		case "height":
			h, _ = strconv.Atoi(v)
		case "duration":
			sec, _ = strconv.ParseFloat(v, 64)
		}
	}
	if w <= 0 || h <= 0 {
		return errors.New("unbekannte Bildgröße")
	}
	dur := time.Duration(sec * float64(time.Second))
	sw, sh, _ := scaledSize(w, h)
	for {
		cmd := exec.Command("ffmpeg", "-v", "error", "-re", "-ss", strconv.FormatFloat(sec*at, 'f', 3, 64),
			"-i", path, "-an", "-vf", fmt.Sprintf("scale=%d:%d", sw, sh), "-f", "rawvideo", "-pix_fmt", "rgba", "-")
		r, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			return err
		}
		bufs := [2]*image.RGBA{image.NewRGBA(image.Rect(0, 0, sw, sh)), image.NewRGBA(image.Rect(0, 0, sw, sh))}
		n := 0
		for {
			select {
			case <-stop:
				cmd.Process.Kill()
				cmd.Wait()
				return nil
			default:
			}
			if _, err := io.ReadFull(r, bufs[n].Pix); err != nil {
				break
			}
			onFrame(bufs[n], w, h, dur)
			n ^= 1
		}
		cmd.Wait() // Ende: wieder ab 10 %
	}
}

// playAudio: nur die Uhr, ohne Ton (Entwicklung).
func playAudio(path string, stop <-chan struct{}, report func(pos, dur time.Duration)) error {
	out, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	sec, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return errors.New("Kein Decoder für diese Audiodatei – VLC installieren")
	}
	dur := time.Duration(sec * float64(time.Second))
	for t0 := time.Now(); time.Since(t0) < dur; {
		report(time.Since(t0), dur)
		select {
		case <-stop:
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// playPCM: ohne Ton (Entwicklung), nur zum Nachsehen in eine Datei.
func playPCM(rate int, pcm []byte) error {
	if p := os.Getenv("MEDUSA_FAKESOUND"); p != "" {
		return os.WriteFile(p, pcm, 0o644)
	}
	return nil
}
