package app

import (
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32dlg    = windows.NewLazySystemDLL("user32.dll")
	pWindowText  = user32dlg.NewProc("GetWindowTextW")
	pPostMessage = user32dlg.NewProc("PostMessageW")
	pShowWindow  = user32dlg.NewProc("ShowWindow")
	dlgFound     []windows.HWND
	dlgHidden    = map[windows.HWND]bool{} // von Medusa versteckte Fortschrittsfenster
	dlgKids      []windows.HWND
	dlgEnum      = syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr { dlgFound = append(dlgFound, h); return 1 })
	dlgKidEnum   = syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr { dlgKids = append(dlgKids, h); return 1 })
)

func winText(h windows.HWND) string {
	var b [512]uint16
	n, _, _ := pWindowText.Call(uintptr(h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return windows.UTF16ToString(b[:min(int(n), len(b))])
}

func winClass(h windows.HWND) string {
	var b [128]uint16
	n, err := windows.GetClassName(h, &b[0], int32(len(b)))
	if err != nil {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}

// copyDialog sucht eine Fehlermeldung von Windows, die den Kopierprozess pid
// aufhält („Fehler beim Kopieren der Datei“), und liefert ihren Text.
// Fortschrittsfenster versteckt es nebenbei, damit sie nicht über anderen
// Programmen aufspringen; wird aus einem versteckten eine Fehlermeldung, zählt sie.
func copyDialog(pid int) (h uintptr, text string) {
	if pid == 0 {
		return 0, ""
	}
	dlgMu.Lock()
	defer dlgMu.Unlock()
	dlgFound = dlgFound[:0]
	windows.EnumWindows(dlgEnum, nil)
	for _, w := range dlgFound {
		var p uint32
		windows.GetWindowThreadProcessId(w, &p)
		if int(p) != pid || !windows.IsWindowVisible(w) && !dlgHidden[w] {
			continue
		}
		class, title := winClass(w), winText(w)
		var texts []string
		button, bar := false, false
		dlgKids = dlgKids[:0]
		windows.EnumChildWindows(w, dlgKidEnum, nil)
		for _, k := range dlgKids {
			switch c := strings.ToLower(winClass(k)); {
			case c == "button":
				button = true
			case strings.Contains(c, "progress"):
				bar = true
			case c == "static":
				if s := strings.Join(strings.Fields(winText(k)), " "); s != "" {
					texts = append(texts, s)
				}
			}
		}
		if isErrorBox(class, title, button, bar) {
			return uintptr(w), strings.Join(append([]string{title}, texts...), ": ")
		}
		if isProgressBox(class, title, button, bar) && windows.IsWindowVisible(w) {
			if !dlgHidden[w] {
				devLog("Windows-Fortschrittsfenster versteckt: %s", title)
			}
			dlgHidden[w] = true
			pShowWindow.Call(uintptr(w), 0) // SW_HIDE
		}
	}
	return 0, ""
}

// hideCopyWindows hält die Fortschrittsfenster des Kopierprozesses versteckt.
func hideCopyWindows(pid int, done <-chan struct{}) {
	for {
		select {
		case <-done:
			dlgMu.Lock()
			clear(dlgHidden)
			dlgMu.Unlock()
			return
		case <-time.After(50 * time.Millisecond):
			copyDialog(pid)
		}
	}
}

// closeDialog schließt die Meldung wie mit Esc bzw. OK.
func closeDialog(h uintptr) {
	pPostMessage.Call(h, 0x0111, 2, 0) // WM_COMMAND, Abbrechen
	pPostMessage.Call(h, 0x0010, 0, 0) // WM_CLOSE
}
