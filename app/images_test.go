package app

import (
	"os"
	"runtime"
	"testing"
	"time"
)

func TestCanPreview(t *testing.T) {
	for p, want := range map[string]bool{
		`C:\Bilder\a.jpg`: true, `F:\888\v.MP4`: true, `C:\a.txt`: true, `C:\a.xyz`: false, `C:\Musik\a.MP3`: true, `C:\a.opus`: true,
		mtpJoin(mtpPrefix+"A17", "a.jpg"): true, mtpJoin(mtpPrefix+"A17", "a.txt"): false,
		adbJoin(adbPrefix+"ABC/sdcard", "a.jpg"): true, adbJoin(adbPrefix+"ABC/sdcard", "a.txt"): false,
	} {
		if canPreview(p) != want {
			t.Error(p, !want)
		}
	}
}

func TestPreviewRate(t *testing.T) {
	a := &app{cfg: config{AdbTest: map[string]adbTest{"FIX": {Big: 100e6, Small: 9e6}, "LAHM": {Big: 38e6}},
		MtpTest: map[string]phoneTest{"FIX": {Rate: 120e6}, "A17": {Files: 5, Rate: 35e6}, "ALT": {Files: 5}}}}
	for p, want := range map[string]bool{
		`F:\Bilder\a.jpg`: true, t.TempDir() + "/film.mp4": true, // Laufwerke immer, auch ungetestet
		`F:\Bilder\a.txt`:              true,
		adbPrefix + "FIX/sdcard/a.jpg": true, adbPrefix + "LAHM/sdcard/a.jpg": false, adbPrefix + "NEU/sdcard/a.jpg": false,
		mtpPrefix + `FIX\a.jpg`: true, mtpPrefix + `A17\a.jpg`: false, mtpPrefix + `ALT\a.jpg`: false, mtpPrefix + `NEU\a.jpg`: false,
	} {
		if g := a.previewOK(p); g != want {
			t.Error(p, g)
		}
	}
	mtpCopying.Store(true)
	defer mtpCopying.Store(false)
	if a.previewOK(mtpPrefix+`FIX\a.jpg`) || !a.previewOK(`F:\Bilder\a.jpg`) {
		t.Error("während der Kopie")
	}
	if g := phoneFastest([]phoneLevel{{1, 10, 10, time.Second, false, 20e6, 0}, {5, 10, 10, time.Second, false, 60e6, 0}, {10, 10, 4, time.Second, true, 900e6, 0}}); g != 60e6 {
		t.Error(g)
	}
}

// Das Holen über MTP hält die Sperre für Handy-Abfragen selbst: Es darf nicht auf
// sich warten und muss sie danach wieder freigeben.
func TestPullMtp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht ein nachgemachtes PowerShell")
	}
	d := t.TempDir()
	os.WriteFile(d+"/powershell", []byte("#!/bin/sh\nexit 0\n"), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	a := &app{}
	done := make(chan error, 1)
	go func() {
		done <- a.pullPreview(mtpPrefix+`A17\Interner Speicher\a.jpg`, d+"/a.jpg", func() bool { return false })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("hängt")
	}
	mtpMu.Lock()
	mtpMu.Unlock() //nolint:staticcheck
	mtpCopying.Store(true)
	defer mtpCopying.Store(false)
	if a.pullPreview(mtpPrefix+`A17\Interner Speicher\a.jpg`, d+"/a.jpg", func() bool { return false }) != errCancelled {
		t.Error("läuft neben einer Kopie")
	}
}
