package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user = windows.NewLazySystemDLL("user32.dll")
	gdi  = windows.NewLazySystemDLL("gdi32.dll")
	cdlg = windows.NewLazySystemDLL("comdlg32.dll")

	path                            string
	win, edFile, edPw, edPw2, state uintptr
	edFirst, edLast, edCity, edLock uintptr
	black, field, mono              uintptr
	dpi                             uintptr = 96
	stateCol                        uintptr = 0xC0C0C0
)

const (
	idPick, idShow, idView, idSave, idLock, idGo = 101, 102, 103, 104, 105, 1 // 1 = IDOK: Enter löst die Schaltfläche aus

	wmDestroy, wmCommand, wmEdit, wmStatic, wmSetFont = 0x2, 0x111, 0x133, 0x138, 0x30
)

// keep hält alles fest, wovon Windows nur die Adresse kennt.
var keep []*uint16

func u16(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s)
	keep = append(keep, p)
	return uintptr(unsafe.Pointer(p))
}

func setText(h uintptr, s string) {
	p, _ := syscall.UTF16PtrFromString(s)
	user.NewProc("SetWindowTextW").Call(h, uintptr(unsafe.Pointer(p)))
}

func text(h uintptr) string {
	b := make([]uint16, 512)
	user.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return windows.UTF16ToString(b)
}

func say(col uintptr, s string) {
	stateCol = col
	setText(state, s)
	user.NewProc("InvalidateRect").Call(state, 0, 1)
	user.NewProc("UpdateWindow").Call(state)
}

func setPath(p string) {
	path = p
	setText(edFile, filepath.Base(p))
	say(0xC0C0C0, "")
}

type openName struct {
	size              uint32
	owner, inst       uintptr
	filter            *uint16
	custom            *uint16
	maxCustom, index  uint32
	file              *uint16
	maxFile           uint32
	title             *uint16
	maxTitle          uint32
	dir, caption      *uint16
	flags             uint32
	offFile, offExt   uint16
	defExt            *uint16
	data, hook, templ uintptr
	res               uintptr
	res2, flagsEx     uint32
}

var msg [8]uint64 // MSG

// choose zeigt den Dateidialog zum Öffnen oder Speichern, "" = abgebrochen.
func choose(save bool, title, name string, filters ...string) string {
	b := make([]uint16, 4096)
	copy(b, windows.StringToUTF16(name))
	var filter []uint16
	for _, s := range filters {
		filter = append(filter, windows.StringToUTF16(s)...)
	}
	filter = append(filter, 0)
	caption, _ := syscall.UTF16PtrFromString(title)
	o := openName{owner: win, filter: &filter[0], file: &b[0], maxFile: uint32(len(b)), index: 1, caption: caption,
		flags: 0x1000 | 0x800 | 0x4 | 0x8} // Datei und Pfad müssen da sein, kein Schreibschutz-Feld, Ordner nicht wechseln
	o.size = uint32(unsafe.Sizeof(o))
	call := "GetOpenFileNameW"
	if save {
		call, o.flags = "GetSaveFileNameW", 0x800|0x4|0x8|0x2 // vor dem Überschreiben fragen
		o.defExt = windows.StringToUTF16Ptr(strings.TrimPrefix(filters[1], "*."))
	}
	if ok, _, _ := cdlg.NewProc(call).Call(uintptr(unsafe.Pointer(&o))); ok == 0 {
		return ""
	}
	p := windows.UTF16ToString(b)
	if save { // der gewählte Dateityp bestimmt die Endung
		if i := int(o.index)*2 - 1; i > 0 && i < len(filters) {
			p = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(p, ".xlsx"), ".pdf"), ".txt") + filters[i][1:]
		}
	}
	return p
}

func pick() {
	if p := choose(false, "Setup-Datei auswählen", "", "Medusa-Setup (zip, exe)", "*.zip;*.exe", "Alle Dateien", "*.*"); p != "" {
		setPath(p)
		user.NewProc("SetFocus").Call(edFirst)
	}
}

func listPath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), listName)
	}
	return listName
}

// view zeigt die Liste in einem eigenen Fenster zum Blättern und Kopieren.
func view() {
	b, err := os.ReadFile(listPath())
	if err != nil {
		say(0xC0C0C0, "Es ist noch kein Empfänger eingetragen.")
		return
	}
	const style = 0xCF0000 | 0x10000000 | 0x300000 | 0x4 | 0x800 // Fenster, Rollbalken, mehrzeilig, nur lesen
	h, _, _ := user.NewProc("CreateWindowExW").Call(0, u16("EDIT"), u16("Wer hat welches Passwort"), style,
		px(60), px(80), px(1080), px(480), win, 0, 0, 0)
	user.NewProc("SendMessageW").Call(h, 0xC5, 0, 0) // auch lange Listen
	user.NewProc("SendMessageW").Call(h, wmSetFont, mono, 1)
	setText(h, strings.TrimPrefix(string(b), "\ufeff"))
	user.NewProc("SetFocus").Call(h)
}

func on(id uintptr) bool {
	v, _, _ := user.NewProc("SendDlgItemMessageW").Call(win, id, 0xF0, 0, 0)
	return v == 1
}

func save() {
	if _, err := os.Stat(listPath()); err != nil {
		say(0xC0C0C0, "Es ist noch kein Empfänger eingetragen.")
		return
	}
	lock, pw := on(idLock), strings.TrimSpace(text(edLock))
	if lock && len([]rune(pw)) < 4 { // vor dem Dateidialog, nicht danach
		say(0x6060FF, errShort.Error())
		user.NewProc("SetFocus").Call(edLock)
		return
	}
	to := choose(true, "Passwörter exportieren", "Medusa-Passwoerter", "Excel (*.xlsx)", "*.xlsx", "PDF (*.pdf)", "*.pdf", "Text (*.txt)", "*.txt")
	if to == "" {
		return
	}
	if err := export(listPath(), to, lock, pw); err != nil {
		say(0x6060FF, err.Error())
		return
	}
	if lock {
		say(0x80E060, "Exportiert, mit Passwort:\n"+filepath.Base(to))
		return
	}
	say(0x80E060, "Exportiert:  "+filepath.Base(to))
}

func apply() {
	say(0xC0C0C0, "Einen Moment ...")
	out, err := change(path, listPath(), person{text(edFirst), text(edLast), text(edCity)}, text(edPw), text(edPw2))
	if err != nil {
		say(0x6060FF, err.Error())
		return
	}
	say(0x80E060, "Fertig!  "+filepath.Base(out)+"\nliegt neben dem Original. Passwort ist notiert.")
}

func proc(h, msg, w, l uintptr) uintptr {
	switch msg {
	case wmCommand:
		if w>>16 == 0 {
			switch w & 0xffff {
			case idPick:
				pick()
			case idShow:
				c := uintptr('●')
				if on(idShow) {
					c = 0
				}
				for _, e := range []uintptr{edPw, edPw2} {
					user.NewProc("SendMessageW").Call(e, 0xCC, c, 0)
					user.NewProc("InvalidateRect").Call(e, 0, 1)
				}
			case idView:
				view()
			case idSave:
				save()
			case idGo:
				apply()
			}
		}
	case wmEdit, wmStatic:
		col, back, br := uintptr(0xE0E0E0), uintptr(0x141210), black
		id, _, _ := user.NewProc("GetDlgCtrlID").Call(l)
		switch {
		case l == state:
			col = stateCol
		case id == 100:
			col = 0x48C8F0
		case l == edFile || msg == wmEdit:
			back, br = 0x302A26, field
		}
		gdi.NewProc("SetTextColor").Call(w, col)
		gdi.NewProc("SetBkColor").Call(w, back)
		return br
	case wmDestroy:
		user.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	r, _, _ := user.NewProc("DefWindowProcW").Call(h, msg, w, l)
	return r
}

type wndClass struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	inst, icon, cursor, back, menu, nm uintptr
	small                              uintptr
}

func px(n int) uintptr { return uintptr(n) * dpi / 96 }

func main() {
	runtime.LockOSThread()
	user.NewProc("SetProcessDPIAware").Call()
	if dc, _, _ := user.NewProc("GetDC").Call(0); dc != 0 {
		dpi, _, _ = gdi.NewProc("GetDeviceCaps").Call(dc, 88)
		user.NewProc("ReleaseDC").Call(0, dc)
	}
	black, _, _ = gdi.NewProc("CreateSolidBrush").Call(0x141210)
	field, _, _ = gdi.NewProc("CreateSolidBrush").Call(0x302A26)
	font := func(n, weight int, name string) uintptr {
		f, _, _ := gdi.NewProc("CreateFontW").Call(-px(n), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, u16(name))
		return f
	}
	small, big := font(16, 400, "Segoe UI"), font(26, 700, "Segoe UI")
	mono = font(15, 400, "Consolas")
	inst, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	cls := wndClass{proc: syscall.NewCallback(proc), inst: inst, back: black, nm: u16("MedusaVorsetup")}
	cls.size = uint32(unsafe.Sizeof(cls))
	cls.cursor, _, _ = user.NewProc("LoadCursorW").Call(0, 32512)
	cls.icon, _, _ = user.NewProc("LoadIconW").Call(inst, 1)
	user.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))

	const style = 0xCA0000 // Titelzeile, Menü, Verkleinern
	r := [4]int32{0, 0, int32(px(560)), int32(px(570))}
	user.NewProc("AdjustWindowRect").Call(uintptr(unsafe.Pointer(&r)), style, 0)
	w, h := uintptr(r[2]-r[0]), uintptr(r[3]-r[1])
	sw, _, _ := user.NewProc("GetSystemMetrics").Call(0)
	sh, _, _ := user.NewProc("GetSystemMetrics").Call(1)
	win, _, _ = user.NewProc("CreateWindowExW").Call(0x10000, cls.nm, u16("Medusa Vorsetup"), style, (sw-w)/2, (sh-h)/2, w, h, 0, 0, inst, 0)
	add := func(class, label string, style, id uintptr, x, y, w, h int, f uintptr) uintptr {
		c, _, _ := user.NewProc("CreateWindowExW").Call(0, u16(class), u16(label), 0x50000000|style, px(x), px(y), px(w), px(h), win, id, inst, 0)
		user.NewProc("SendMessageW").Call(c, wmSetFont, f, 1)
		return c
	}
	const tab, border, center = 0x10000, 0x800000, 0x1
	add("STATIC", "Ψ  MEDUSA VORSETUP  Ψ", center, 100, 20, 16, 520, 36, big)
	add("STATIC", "1.  Setup-Datei", 0, 0, 30, 70, 300, 22, small)
	edFile = add("STATIC", "  noch keine ausgewählt", 0x4000|0x200, 0, 30, 94, 370, 30, small)
	add("BUTTON", "Auswählen ...", tab, idPick, 410, 93, 120, 32, small)
	add("STATIC", "2.  Empfänger", 0, 0, 30, 140, 300, 22, small)
	for i, c := range []struct {
		ed    *uintptr
		label string
	}{{&edFirst, "Vorname"}, {&edLast, "Nachname"}, {&edCity, "Stadt"}} {
		x := 30 + i*170
		*c.ed = add("EDIT", "", tab|border|0x80, 0, x, 164, 160, 28, small)
		add("STATIC", c.label, 0, 0, x, 194, 160, 22, small)
	}
	add("STATIC", "3.  Eigenes Passwort", 0, 0, 30, 228, 300, 22, small)
	edPw = add("EDIT", "", tab|border|0x80|0x20, 0, 30, 252, 370, 28, small)
	add("BUTTON", "", tab|0x3, idShow, 412, 256, 20, 20, small)
	add("STATIC", "anzeigen", 0, 0, 436, 255, 94, 22, small)
	add("STATIC", "4.  Noch einmal", 0, 0, 30, 290, 300, 22, small)
	edPw2 = add("EDIT", "", tab|border|0x80|0x20, 0, 30, 314, 370, 28, small)
	add("BUTTON", "Setup erstellen", tab|0x1, idGo, 180, 360, 200, 40, small)
	state = add("STATIC", "", center, 0, 20, 412, 520, 46, small)
	add("BUTTON", "Passwörter ansehen", tab, idView, 100, 476, 170, 34, small)
	add("BUTTON", "Exportieren ...", tab, idSave, 290, 476, 170, 34, small)
	add("BUTTON", "", tab|0x3, idLock, 100, 526, 20, 20, small)
	add("STATIC", "Export mit Passwort:", 0, 0, 124, 525, 160, 22, small)
	edLock = add("EDIT", "", tab|border|0x80, 0, 290, 522, 170, 28, small)
	for _, e := range []uintptr{edPw, edPw2} {
		user.NewProc("SendMessageW").Call(e, 0xCC, uintptr('●'), 0)
	}
	if len(os.Args) > 1 { // Datei auf das Programm gezogen
		setPath(os.Args[1])
	}
	user.NewProc("ShowWindow").Call(win, 5)
	user.NewProc("UpdateWindow").Call(win)
	mp := uintptr(unsafe.Pointer(&msg))
	for {
		if ok, _, _ := user.NewProc("GetMessageW").Call(mp, 0, 0, 0); int32(ok) <= 0 {
			return
		}
		if d, _, _ := user.NewProc("IsDialogMessageW").Call(win, mp); d == 0 {
			user.NewProc("TranslateMessage").Call(mp)
			user.NewProc("DispatchMessageW").Call(mp)
		}
	}
}
