package app

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Die Fehlermeldung eines anderen Prozesses finden, lesen und schließen.
func TestCopyDialog(t *testing.T) {
	if os.Getenv("MEDUSA_DLGTEST") != "" {
		text, _ := windows.UTF16PtrFromString("Die Datei kann nicht kopiert werden.")
		title, _ := windows.UTF16PtrFromString("Fehler beim Kopieren der Datei oder des Ordners")
		windows.MessageBox(0, text, title, windows.MB_OK|windows.MB_ICONERROR)
		return
	}
	c := exec.Command(os.Args[0], "-test.run", "TestCopyDialog$")
	c.Env = append(os.Environ(), "MEDUSA_DLGTEST=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	defer c.Process.Kill()
	for range 40 {
		time.Sleep(250 * time.Millisecond)
		if h, s := copyDialog(c.Process.Pid); h != 0 {
			if !strings.Contains(s, "Fehler beim Kopieren") || !strings.Contains(s, "kann nicht kopiert werden") {
				t.Error("Text:", s)
			}
			closeDialog(h)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("Meldung nicht geschlossen")
			}
			return
		}
	}
	t.Skip("kein Fenster möglich (ohne Bildschirm)")
}

// Ein Fortschrittsfenster eines anderen Prozesses wird versteckt und nicht
// geschlossen; wird daraus eine Fehlermeldung, findet Medusa sie trotzdem.
func TestHideProgress(t *testing.T) {
	u := windows.NewLazySystemDLL("user32.dll")
	mk, setText, get, peek, disp := u.NewProc("CreateWindowExW"), u.NewProc("SetWindowTextW"), u.NewProc("IsWindow"), u.NewProc("PeekMessageW"), u.NewProc("DispatchMessageW")
	str := func(s string) uintptr { p, _ := windows.UTF16PtrFromString(s); return uintptr(unsafe.Pointer(p)) }
	if os.Getenv("MEDUSA_DLGTEST") != "" {
		runtime.LockOSThread()
		cc := struct{ size, what uint32 }{8, 0x20}
		windows.NewLazySystemDLL("comctl32.dll").NewProc("InitCommonControlsEx").Call(uintptr(unsafe.Pointer(&cc)))
		h, _, _ := mk.Call(0, str("#32770"), str("Kopieren..."), 0x10C80000, 50, 50, 300, 120, 0, 0, 0, 0)
		mk.Call(0, str("msctls_progress32"), 0, 0x50000000, 10, 10, 200, 20, h, 0, 0, 0)
		mk.Call(0, str("Button"), str("Abbrechen"), 0x50000000, 10, 50, 80, 24, h, 0, 0, 0)
		var m [64]byte
		for i := 0; i < 1200; i++ {
			for {
				if r, _, _ := peek.Call(uintptr(unsafe.Pointer(&m[0])), 0, 0, 0, 1); r == 0 {
					break
				}
				disp.Call(uintptr(unsafe.Pointer(&m[0])))
			}
			if i == 300 {
				setText.Call(h, str("Fehler beim Kopieren"))
			}
			time.Sleep(10 * time.Millisecond)
		}
		return
	}
	c := exec.Command(os.Args[0], "-test.run", "TestHideProgress$")
	c.Env = append(os.Environ(), "MEDUSA_DLGTEST=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	hid := false
	for range 80 {
		time.Sleep(100 * time.Millisecond)
		h, s := copyDialog(c.Process.Pid)
		dlgMu.Lock()
		for w := range dlgHidden {
			if r, _, _ := get.Call(uintptr(w)); r == 0 {
				t.Error("Fenster ist weg statt versteckt")
			} else if hid = true; windows.IsWindowVisible(w) {
				t.Error("noch sichtbar")
			}
		}
		dlgMu.Unlock()
		if h != 0 {
			if !hid || !strings.Contains(s, "Fehler beim Kopieren") {
				t.Errorf("versteckt %v, Meldung %q", hid, s)
			}
			return
		}
	}
	if !hid {
		t.Skip("kein Fenster möglich (ohne Bildschirm)")
	}
	t.Error("Fehlermeldung im versteckten Fenster nicht bemerkt")
}
