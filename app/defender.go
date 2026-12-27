//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows Defender prüft jede gelesene und geschriebene Datei in Echtzeit mit.
// Bei großen Kopien kostet das spürbar Tempo, obwohl die Dateien längst auf dem
// Rechner liegen. Wie Medusa sich davon ausnimmt, steht in defhold.go.

var (
	shell32El       = windows.NewLazySystemDLL("shell32.dll")
	procShellExec   = shell32El.NewProc("ShellExecuteExW")
	procIsUserAdmin = shell32El.NewProc("IsUserAnAdmin")
)

func isAdmin() bool {
	r, _, _ := procIsUserAdmin.Call()
	return r != 0
}

// relaunchAsAdmin startet das Programm mit Adminrechten neu (UAC-Abfrage) und
// gibt true zurück, wenn der Start lief; der alte Prozess beendet sich dann.
func relaunchAsAdmin(extraArg string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	args, _ := windows.UTF16PtrFromString(extraArg)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	info := struct {
		cbSize   uint32
		fMask    uint32
		hwnd     uintptr
		verb     *uint16
		file     *uint16
		params   *uint16
		dir      *uint16
		show     int32
		instApp  uintptr
		idList   uintptr
		class    *uint16
		keyClass uintptr
		hotkey   uint32
		iconMon  uintptr
		process  uintptr
	}{show: windows.SW_SHOWNORMAL, verb: verb, file: file, params: args, dir: dir}
	info.cbSize = uint32(unsafe.Sizeof(info))
	r, _, _ := procShellExec.Call(uintptr(unsafe.Pointer(&info)))
	return r != 0
}

// powershell führt einen Defender-Befehl ohne eigenes Fenster aus.
func powershell(script string) error {
	c := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	hideCmd(c)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func defenderPresent() bool {
	if slowEdition {
		return false
	}
	return powershell("if (Get-Command Add-MpPreference -ErrorAction SilentlyContinue) { exit 0 } else { exit 1 }") == nil
}

func powershellOut(script string) (string, error) {
	c := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	hideCmd(c)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := c.CombinedOutput()
	return string(out), err
}

// defenderStatus fragt den echten Zustand ab: Echtzeit- und Manipulationsschutz,
// Adminrechte und ob ein Test-Ausschluss tatsächlich greift (sonst blockiert der
// Manipulationsschutz Medusas Ausschlüsse).
func defenderStatus() defenderInfo {
	info := defenderInfo{present: defenderPresent(), admin: isAdmin()}
	if slowEdition || !info.present {
		return info
	}
	if out, err := powershellOut(`$s=Get-MpComputerStatus; 'RT='+$s.RealTimeProtectionEnabled; 'TP='+$s.IsTamperProtected`); err == nil {
		for _, ln := range strings.Split(out, "\n") {
			ln = strings.TrimSpace(ln)
			switch {
			case strings.HasPrefix(ln, "RT="):
				info.realtime = strings.EqualFold(strings.TrimPrefix(ln, "RT="), "True")
			case strings.HasPrefix(ln, "TP="):
				info.tamper = strings.EqualFold(strings.TrimPrefix(ln, "TP="), "True")
			}
		}
	}
	if _, own := defOwn(); own { // steht dauerhaft drin: nur nachsehen, nichts umschalten
		_, _, missing, e := addExclusions(nil, []string{defExe()})
		info.exclWorks = e == nil && len(missing) == 0
	} else if undo, blocked, e := defTrial(filepath.Join(appDir(), "defender-test")); e == nil {
		info.exclWorks = !blocked
		undo()
	}
	return info
}

// addExclusions trägt Ordner und Programme als Ausnahme ein, soweit sie noch fehlen.
// newPaths und newProcs sind nur die wirklich neuen: Allein die darf Medusa später
// wieder entfernen, sonst löschte es fremde Ausnahmen. Danach wird nachgelesen, denn
// der Manipulationsschutz kann das Eintragen still blockieren (missing).
func addExclusions(paths, procs []string) (newPaths, newProcs, missing []string, err error) {
	if slowEdition {
		return nil, nil, nil, errors.New("in der Slow-Version nicht enthalten")
	}
	out, err := powershellOut(addScript(paths, procs))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s", strings.TrimSpace(out))
	}
	newPaths, newProcs, missing = parseExclusions(out)
	return newPaths, newProcs, missing, nil
}

// removeExclusions trägt wieder zur Prüfung ein und sieht nach, ob es geklappt hat.
func removeExclusions(paths, procs []string) error {
	return powershell(removeScript(paths, procs))
}
