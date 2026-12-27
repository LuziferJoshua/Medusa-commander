//go:build windows

package main

import (
	_ "embed"
	"encoding/xml"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"medusa2/app"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ============================ Autostart ============================

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runName = "MedusaCommander2"

func exePath() string {
	p, _ := os.Executable()
	return p
}

// Medusa läuft als Administrator. Solche Programme startet Windows über den
// Run-Schlüssel nicht mit – dafür gibt es die Aufgabenplanung: Aufgabe „bei
// Anmeldung“ mit höchsten Rechten, ganz ohne Nachfrage.
const taskName = "MedusaCommander2"

func schtasks(args ...string) error {
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe"), args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c.Run()
}

// autostartXML: ohne die Vorgaben von schtasks, die Medusa nach 3 Tagen beenden,
// im Akkubetrieb nicht starten und mit niedriger Priorität laufen ließen.
func autostartXML(user, exe string) string {
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
 <Triggers><LogonTrigger><Enabled>true</Enabled><UserId>` + esc(user) + `</UserId></LogonTrigger></Triggers>
 <Principals><Principal id="Author"><UserId>` + esc(user) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
 <Settings>
  <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
  <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
  <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
  <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  <Priority>5</Priority>
 </Settings>
 <Actions Context="Author"><Exec><Command>` + esc(exe) + `</Command><Arguments>/tray</Arguments></Exec></Actions>
</Task>`
}

func enableAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		k.DeleteValue(runName)
		schtasks("/Delete", "/TN", taskName, "/F")
		return nil
	}
	if app.IsAdmin() {
		if u, err := user.Current(); err == nil {
			f := filepath.Join(os.TempDir(), "medusa-autostart.xml")
			b := []byte{0xff, 0xfe} // UTF-16 mit Kennung, wie es schtasks verlangt
			for _, c := range utf16.Encode([]rune(autostartXML(u.Username, exePath()))) {
				b = append(b, byte(c), byte(c>>8))
			}
			err := os.WriteFile(f, b, 0o600)
			if err == nil {
				err = schtasks("/Create", "/TN", taskName, "/XML", f, "/F")
				os.Remove(f)
			}
			if err == nil {
				k.DeleteValue(runName) // alter Eintrag ohne Adminrechte
				return nil
			}
		}
	}
	return k.SetStringValue(runName, `"`+exePath()+`" /tray`)
}

func runKeySet() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runName)
	return err == nil && v != ""
}

func autostartEnabled() bool { return runKeySet() || schtasks("/Query", "/TN", taskName) == nil }

// winElevate startet Medusa als Administrator neu, falls nötig (Windows fragt
// nach). Lehnt man ab, läuft Medusa ohne Adminrechte weiter. Läuft Medusa schon,
// wird nur das vorhandene Fenster gezeigt.
func winElevate(title string) {
	if app.IsAdmin() {
		if runKeySet() {
			enableAutostart(true) // alten Autostart auf die Aufgabenplanung umstellen
		}
		return
	}
	name, _ := syscall.UTF16PtrFromString(mutexName)
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err == nil {
		windows.CloseHandle(h)
	}
	if err == nil || err == windows.ERROR_ACCESS_DENIED {
		showExisting(title)
		return
	}
	args := make([]string, 0, len(os.Args))
	for _, a := range os.Args[1:] {
		args = append(args, syscall.EscapeArg(a))
	}
	if app.RelaunchAsAdmin(strings.Join(args, " ")) {
		os.Exit(0)
	}
}

const mutexName = "Medusa-Commander-2-SingleInstance"

func showFlag() string {
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "MedusaCommander", "zeigen.flag")
}

// showExisting holt das Fenster der laufenden Medusa nach vorn und beendet diese
// zweite Instanz. Ein Programm ohne Adminrechte darf einem mit Adminrechten keine
// Fensterbefehle schicken – darum zusätzlich eine kleine Merkdatei, die die
// laufende Medusa bemerkt (watchShowFlag).
func showExisting(title string) {
	t, _ := syscall.UTF16PtrFromString(title)
	if h, _, _ := pFindWindow.Call(0, uintptr(unsafe.Pointer(t))); h != 0 {
		os.WriteFile(showFlag(), nil, 0o644)
		pShowWindow.Call(h, swShow)
		pShowWindow.Call(h, swRestore)
		pSetForegroundWindow.Call(h)
		os.Exit(0) // Steuerung an die vorhandene Instanz
	}
	// Fenster nicht gefunden -> zur Not normal weiterlaufen
}

func watchShowFlag(title string) {
	os.Remove(showFlag())
	for range time.Tick(400 * time.Millisecond) {
		if os.Remove(showFlag()) == nil {
			winShow(title)
		}
	}
}

// ======================= Explorer-Rechtsklick =======================

// classRoots: worauf der Rechtsklick wirkt. %1 = angeklickter Ordner/Laufwerk.
var classRoots = []struct{ base, arg string }{
	{`Software\Classes\Directory\shell\Medusa`, "%1"},
	{`Software\Classes\Drive\shell\Medusa`, "%1"},
	{`Software\Classes\Directory\Background\shell\Medusa`, "%V"},
}

func registerExplorer(on bool) error {
	exe := exePath()
	for _, r := range classRoots {
		if !on {
			registry.DeleteKey(registry.CURRENT_USER, r.base+`\shell\02orch\command`)
			registry.DeleteKey(registry.CURRENT_USER, r.base+`\shell\02orch`)
			registry.DeleteKey(registry.CURRENT_USER, r.base+`\shell\01copy\command`)
			registry.DeleteKey(registry.CURRENT_USER, r.base+`\shell\01copy`)
			registry.DeleteKey(registry.CURRENT_USER, r.base+`\shell`)
			registry.DeleteKey(registry.CURRENT_USER, r.base)
			continue
		}
		// Hauptpunkt "Medusa" mit Untermenü (subcommands="" -> shell-Unterschlüssel)
		k, _, err := registry.CreateKey(registry.CURRENT_USER, r.base, registry.SET_VALUE)
		if err != nil {
			return err
		}
		k.SetStringValue("MUIVerb", "Medusa")
		k.SetStringValue("Icon", exe)
		k.SetStringValue("subcommands", "")
		k.Close()
		// Untereinträge
		set := func(sub, label, verb string) error {
			kk, _, err := registry.CreateKey(registry.CURRENT_USER, r.base+`\shell\`+sub, registry.SET_VALUE)
			if err != nil {
				return err
			}
			kk.SetStringValue("MUIVerb", label)
			kk.Close()
			c, _, err := registry.CreateKey(registry.CURRENT_USER, r.base+`\shell\`+sub+`\command`, registry.SET_VALUE)
			if err != nil {
				return err
			}
			c.SetStringValue("", `"`+exe+`" `+verb+` "`+r.arg+`"`)
			c.Close()
			return nil
		}
		if err := set("01copy", "Kopieren nach …", "/copy"); err != nil {
			return err
		}
		if err := set("02orch", "Orchestrieren …", "/orchestrate"); err != nil {
			return err
		}
	}
	return nil
}

func explorerRegistered() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, classRoots[0].base, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// Erstinstallation: einmalig Autostart + Explorer einrichten.
const installedKey = `Software\MedusaCommander2`

func firstRunSetup() {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, installedKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if v, _, e := k.GetIntegerValue("Installed"); e == nil && v == 1 {
		return
	}
	enableAutostart(true)
	registerExplorer(true)
	k.SetDWordValue("Installed", 1)
}

// ============================ Win32-API ============================

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassEx     = user32.NewProc("RegisterClassExW")
	pCreateWindowEx      = user32.NewProc("CreateWindowExW")
	pDefWindowProc       = user32.NewProc("DefWindowProcW")
	pGetMessage          = user32.NewProc("GetMessageW")
	pTranslateMessage    = user32.NewProc("TranslateMessage")
	pDispatchMessage     = user32.NewProc("DispatchMessageW")
	pShowWindow          = user32.NewProc("ShowWindow")
	pShowWindowAsync     = user32.NewProc("ShowWindowAsync")
	pFindWindow          = user32.NewProc("FindWindowW")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pPostQuitMessage     = user32.NewProc("PostQuitMessage")
	pCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	pAppendMenu          = user32.NewProc("AppendMenuW")
	pTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	pGetCursorPos        = user32.NewProc("GetCursorPos")
	pDestroyMenu         = user32.NewProc("DestroyMenu")
	pLoadIcon            = user32.NewProc("LoadIconW")
	pLoadImage           = user32.NewProc("LoadImageW")
	pPostMessage         = user32.NewProc("PostMessageW")
	pShellNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandle     = kernel32.NewProc("GetModuleHandleW")

	pEnumWindows              = user32.NewProc("EnumWindows")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pGetClassName             = user32.NewProc("GetClassNameW")
	pGetWindowText            = user32.NewProc("InternalGetWindowText") // fragt nicht beim Fenster nach, kann also nicht hängen
	pGetWindowLongPtr         = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtr         = user32.NewProc("SetWindowLongPtrW")
	pCallWindowProc           = user32.NewProc("CallWindowProcW")
)

const (
	wmClose     = 0x0010
	gwlpWndProc = ^uintptr(3) // -4
)

var (
	origWndProc    uintptr
	closeCb        uintptr
	closeInstalled bool
)

// winInstallClose fängt das Schließen (WM_CLOSE) direkt im Fenster ab und
// versteckt es nur, statt zu beenden. Das passiert synchron in der eigenen
// Nachrichtenschleife des Fensters – kann also nicht „hängen". Echtes Beenden
// geht nur noch übers Tray-Menü.
func winInstallClose(title string) bool {
	if closeInstalled {
		return true
	}
	h := findMain(title)
	if h == 0 {
		return false
	}
	origWndProc, _, _ = pGetWindowLongPtr.Call(h, gwlpWndProc)
	closeCb = syscall.NewCallback(subclassProc)
	pSetWindowLongPtr.Call(h, gwlpWndProc, closeCb)
	closeInstalled = true
	return true
}

func subclassProc(hwnd, message, wparam, lparam uintptr) uintptr {
	if message == wmClose {
		pShowWindow.Call(hwnd, swHide)    // X: ins Tray verstecken statt schließen
		atomic.StoreInt32(&hiddenFlag, 1) // Rendering aussetzen (GLFW merkt SW_HIDE nicht)
		return 0
	}
	r, _, _ := pCallWindowProc.Call(origWndProc, hwnd, message, wparam, lparam)
	return r
}

var hiddenFlag int32

// winIsHidden meldet, ob das Fenster per Win32 versteckt wurde (X -> Tray oder
// Autostart). ebiten/GLFW bemerkt SW_HIDE nicht als Fokusverlust, darum setzen
// Update/Draw anhand dieses Flags selbst aus – sonst liefe die GPU weiter.
func winIsHidden() bool { return atomic.LoadInt32(&hiddenFlag) == 1 }

type point struct{ X, Y int32 }
type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}
type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}
type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     windows.Handle
}

const (
	wmApp           = 0x8000
	trayCallback    = wmApp + 1
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmCommand       = 0x0111
	wmDestroy       = 0x0002
	nimAdd          = 0
	nimModify       = 1
	wmTimer         = 0x0113
	nimDelete       = 2
	nifMessage      = 1
	nifIcon         = 2
	nifTip          = 4
	idiApplication  = 32512
	swHide          = 0
	swShow          = 5
	swRestore       = 9
	mfString        = 0x0000
	mfSeparator     = 0x0800
	mfChecked       = 0x0008
	tpmRightButton  = 0x0002

	idOpen = 1
	idAuto = 2
	idExp  = 3
	idQuit = 4
)

var (
	winTitle string
	trayHwnd uintptr
)

//go:embed assets/medusa.ico
var icoBytes []byte

const (
	imageIcon      = 1
	lrLoadFromFile = 0x0010
	lrDefaultSize  = 0x0040
)

var trayIcon uintptr

// loadTrayIcon lädt den eingebetteten Medusa-Kopf als HICON (über eine Temp-Datei).
func loadTrayIcon() uintptr {
	if trayIcon != 0 {
		return trayIcon
	}
	p := filepath.Join(os.TempDir(), "medusa_tray.ico")
	if err := os.WriteFile(p, icoBytes, 0o644); err == nil {
		wp, _ := syscall.UTF16PtrFromString(p)
		h, _, _ := pLoadImage.Call(0, uintptr(unsafe.Pointer(wp)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
		trayIcon = h
	}
	if trayIcon == 0 {
		trayIcon, _, _ = pLoadIcon.Call(0, idiApplication)
	}
	return trayIcon
}

func winShow(title string) {
	h := findMain(title)
	if h != 0 {
		pShowWindowAsync.Call(h, swShow)
		pShowWindowAsync.Call(h, swRestore)
		pSetForegroundWindow.Call(h)
	}
	atomic.StoreInt32(&hiddenFlag, 0) // Rendering wieder aufnehmen
}

// winHide versteckt das Fenster im Infobereich. Wichtig: ShowWindowAsync. ShowWindow
// wartet, bis das Fenster antwortet, und das kann es nicht, solange Update läuft:
// Medusa bliebe stehen.
func winHide(title string) bool {
	if h := findMain(title); h != 0 {
		pShowWindowAsync.Call(h, swHide)
		atomic.StoreInt32(&hiddenFlag, 1)
		return true
	}
	return false // Fenster noch nicht da -> aufrufer soll erneut versuchen
}
func winCloseToTray() bool { return true }

// winMarkHidden: Das Fenster ist von Anfang an versteckt.
func winMarkHidden() { atomic.StoreInt32(&hiddenFlag, 1) }

var mainHwnd uintptr

// findMain sucht das eigene Programmfenster über die Prozess-ID (nicht über den
// Titel – Sonderzeichen wie „—" oder „✦" würden die Titelsuche scheitern lassen,
// das Fenster bliebe sichtbar und Windows meldete „reagiert nicht"). Das gefundene
// Handle wird gemerkt, damit es auch im versteckten Zustand (fürs Wieder-Anzeigen)
// erreichbar bleibt.
func findMain(title string) uintptr {
	if mainHwnd != 0 {
		return mainHwnd
	}
	pid := uint32(windows.GetCurrentProcessId())
	cb := syscall.NewCallback(func(h uintptr, _ uintptr) uintptr {
		var wp uint32
		pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&wp)))
		if wp != pid || h == trayHwnd {
			return 1 // weiter
		}
		var buf [64]uint16
		pGetClassName.Call(h, uintptr(unsafe.Pointer(&buf[0])), 64)
		cls := syscall.UTF16ToString(buf[:])
		if strings.HasPrefix(cls, "GLFW") { // ebiten/GLFW-Fenster, auch wenn es versteckt ist
			var name [128]uint16
			pGetWindowText.Call(h, uintptr(unsafe.Pointer(&name[0])), 128)
			if strings.HasPrefix(syscall.UTF16ToString(name[:]), "GLFW") { // Hilfsfenster für Meldungen
				return 1
			}
			mainHwnd = h
			return 0 // Suche beenden
		}
		return 1
	})
	pEnumWindows.Call(cb, 0)
	return mainHwnd
}

// winInit richtet (einmalig) Autostart + Explorer ein und startet den Tray.
func winInit(title string) {
	winTitle = title
	firstRunSetup()
	go trayLoop(title)
	go watchShowFlag(title)
}

func trayLoop(title string) {
	// WICHTIG: Fenster + Nachrichtenschleife MÜSSEN dauerhaft auf DEMSELBEN
	// OS-Thread laufen. Ein Win32-Fenster gehört dem erzeugenden Thread, und
	// GetMessage liefert nur Nachrichten für Fenster DIESES Threads. Ohne
	// LockOSThread verschiebt Go die Goroutine irgendwann auf einen anderen
	// Thread – dann kommen keine Tray-Klicks mehr an (Tray „stirbt" nach einer
	// Weile). Das Pinnen verhindert genau das. Kein Unlock (Thread bleibt fürs Tray).
	runtime.LockOSThread()

	// eigener OS-Thread + eigene Nachrichtenschleife für das Tray-Symbol
	hinst, _, _ := pGetModuleHandle.Call(0)
	className, _ := syscall.UTF16PtrFromString("MedusaTrayClass")
	icon := loadTrayIcon()

	wc := wndClassEx{
		Style:         0,
		LpfnWndProc:   syscall.NewCallback(trayProc),
		HInstance:     windows.Handle(hinst),
		HIcon:         windows.Handle(icon),
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))

	wname, _ := syscall.UTF16PtrFromString("MedusaTray")
	hwnd, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(wname)), 0, 0, 0, 0, 0, 0, 0, hinst, 0)
	trayHwnd = hwnd

	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = trayCallback
	nid.HIcon = windows.Handle(icon)
	tip, _ := syscall.UTF16FromString("Medusa Commander 2.0")
	copy(nid.SzTip[:], tip)
	trayNid = &nid
	name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	taskbarNew, _, _ = user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
	if p := user32.NewProc("ChangeWindowMessageFilterEx"); p.Find() == nil { // sonst kommt sie bei einem Admin-Programm nicht an
		p.Call(hwnd, taskbarNew, 1, 0)
	}
	trayKeep()
	user32.NewProc("SetTimer").Call(hwnd, 1, 3000, 0)

	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	pShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

var (
	trayNid    *notifyIconData
	taskbarNew uintptr // Meldung vom Explorer: Die Taskleiste ist neu da
	trayThere  bool
)

// trayKeep sorgt dafür, dass das Symbol im Infobereich ist. Beim Anmelden ist die
// Taskleiste oft noch nicht fertig, und stürzt der Explorer ab, sind alle Symbole weg.
func trayKeep() {
	nid := uintptr(unsafe.Pointer(trayNid))
	if r, _, _ := pShellNotifyIcon.Call(nimModify, nid); r != 0 {
		trayThere = true
		return
	}
	r, _, _ := pShellNotifyIcon.Call(nimAdd, nid)
	if there := r != 0; there != trayThere {
		trayThere = there
		app.Note("Symbol im Infobereich: da=%v", there)
	}
}

func trayProc(hwnd, message, wparam, lparam uintptr) uintptr {
	if trayNid != nil && (message == wmTimer || message == taskbarNew && taskbarNew != 0) {
		trayKeep()
		return 0
	}
	switch message {
	case trayCallback:
		switch uint32(lparam) {
		case wmLButtonUp, wmLButtonDblClk:
			winShow(winTitle)
		case wmRButtonUp:
			showTrayMenu(hwnd)
		}
	case wmCommand:
		switch uint32(wparam) & 0xffff {
		case idOpen:
			winShow(winTitle)
		case idAuto:
			enableAutostart(!autostartEnabled())
		case idExp:
			registerExplorer(!explorerRegistered())
		case idQuit:
			app.ExitNow() // speichert und beendet zuverlässig (auch versteckt)
		}
	case wmDestroy:
		pPostQuitMessage.Call(0)
	default:
		r, _, _ := pDefWindowProc.Call(hwnd, message, wparam, lparam)
		return r
	}
	return 0
}

func showTrayMenu(hwnd uintptr) {
	hMenu, _, _ := pCreatePopupMenu.Call()
	add := func(flags, id uintptr, label string) {
		p, _ := syscall.UTF16PtrFromString(label)
		pAppendMenu.Call(hMenu, flags, id, uintptr(unsafe.Pointer(p)))
	}
	add(mfString, idOpen, "Öffnen")
	add(mfSeparator, 0, "")
	af := uintptr(mfString)
	if autostartEnabled() {
		af |= mfChecked
	}
	add(af, idAuto, "Mit Windows starten")
	ef := uintptr(mfString)
	if explorerRegistered() {
		ef |= mfChecked
	}
	add(ef, idExp, "Explorer-Rechtsklick")
	add(mfSeparator, 0, "")
	add(mfString, idQuit, "Beenden")

	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(hwnd)
	pTrackPopupMenu.Call(hMenu, tpmRightButton, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	pPostMessage.Call(hwnd, 0, 0, 0)
	pDestroyMenu.Call(hMenu)
}

func startHidden() bool {
	for _, a := range os.Args[1:] {
		if strings.EqualFold(a, "/tray") {
			return true
		}
	}
	return false
}

func winStartHidden() bool { return startHidden() }

// ===================== Setup/Uninstaller-Hilfen =====================

// maybeRunSetupCLI führt Registry-Aufgaben für das Setup/den Uninstaller aus
// und beendet dann (ohne Fenster). So liegt die Registry-Logik nur hier.
func maybeRunSetupCLI() bool {
	for _, a := range os.Args[1:] {
		switch a {
		case "--register-explorer":
			registerExplorer(true)
			return true
		case "--unregister-explorer":
			registerExplorer(false)
			return true
		case "--register-autostart":
			enableAutostart(true)
			return true
		case "--unregister-autostart":
			enableAutostart(false)
			return true
		case "--purge-data":
			purgeConfigData()
			return true
		}
	}
	return false
}

// purgeConfigData löscht die Einstellungsdaten (für den Uninstaller), nicht den Merker
// für die Laufzeit.
func purgeConfigData() {
	app.PurgeLogins() // gespeicherte Netzwerk-Anmeldungen
	d, err := os.UserConfigDir()
	if err != nil {
		return
	}
	d = filepath.Join(d, "MedusaCommander")
	l, _ := os.ReadDir(d)
	for _, e := range l {
		if e.Name() != app.FristFile { // sein Gegenstück in der Registry bleibt auch: Sonst wäre eine Neuinstallation gesperrt
			os.RemoveAll(filepath.Join(d, e.Name()))
		}
	}
	os.Remove(d) // nur, wenn nichts mehr darin liegt
}

// winSingleInstance sorgt dafür, dass nur EINE Medusa läuft: Startet man eine
// zweite (z. B. per Verknüpfung, während die Autostart-/Tray-Instanz schon
// läuft), wird das vorhandene Fenster angezeigt – auch das versteckte – und die
// zweite Instanz beendet sich sofort.
func winSingleInstance(title string) {
	name, _ := syscall.UTF16PtrFromString(mutexName)
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_ACCESS_DENIED {
		showExisting(title)
	}
}
