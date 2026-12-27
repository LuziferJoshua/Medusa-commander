package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// raw: So reicht Windows den Namen unverändert ans Dateisystem weiter.
func raw(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	case len(p) == 2 && p[1] == ':':
		return `\\?\` + p + `\`
	case len(p) > 2 && p[1] == ':':
		return `\\?\` + strings.ReplaceAll(p, "/", `\`)
	}
	if a, err := filepath.Abs(p); err == nil {
		return `\\?\` + a
	}
	return p
}

// plainOK: Auch auf dem normalen Weg, wie ihn der Explorer geht, ist sie da.
func plainOK(p string) bool {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	_, err = windows.GetFileAttributes(u)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func move(a, b string) error {
	x, err := windows.UTF16PtrFromString(a)
	if err != nil {
		return err
	}
	y, err := windows.UTF16PtrFromString(b)
	if err != nil {
		return err
	}
	return windows.MoveFile(x, y) // ersetzt nie etwas
}

func plainErr(err error) error {
	var n syscall.Errno
	if errors.As(err, &n) {
		return n
	}
	return err
}

func pick() string {
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	sh, ole := windows.NewLazySystemDLL("shell32.dll"), windows.NewLazySystemDLL("ole32.dll")
	title, _ := windows.UTF16PtrFromString("Welcher Ordner soll repariert werden? Unterordner werden mit durchsucht.")
	name := make([]uint16, 1024)
	bi := struct {
		owner, root    uintptr
		display, title *uint16
		flags          uint32
		fn, param      uintptr
		image          int32
	}{display: &name[0], title: title, flags: 0x1 | 0x40 | 0x200} // nur Ordner, neues Fenster, ohne „Neuer Ordner“
	id, _, _ := sh.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&bi)))
	if id == 0 {
		return ""
	}
	defer ole.NewProc("CoTaskMemFree").Call(id)
	buf := make([]uint16, 32768)
	if r, _, _ := sh.NewProc("SHGetPathFromIDListEx").Call(id, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0); r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func erase(p string) error {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	at, err := windows.GetFileAttributes(u)
	if err == nil && at&windows.FILE_ATTRIBUTE_DIRECTORY != 0 { // Verknüpfung auf einen Ordner: nur sie selbst
		return windows.RemoveDirectory(u)
	}
	if err == nil && at&windows.FILE_ATTRIBUTE_READONLY != 0 {
		windows.SetFileAttributes(u, windows.FILE_ATTRIBUTE_NORMAL)
	}
	return windows.DeleteFile(u)
}

func eraseDir(p string) error {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	if at, err := windows.GetFileAttributes(u); err == nil && at&windows.FILE_ATTRIBUTE_READONLY != 0 {
		windows.SetFileAttributes(u, windows.FILE_ATTRIBUTE_NORMAL)
	}
	return windows.RemoveDirectory(u)
}

// blank legt eine leere Datei an oder leert die vorhandene.
func blank(p string) error {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(u, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}
