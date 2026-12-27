package app

import (
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSystemTimes = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemTimes")

func ftDur(f windows.Filetime) time.Duration {
	return time.Duration(int64(f.HighDateTime)<<32|int64(f.LowDateTime)) * 100
}

// cpuTotal: Leerlauf und gesamte Rechenzeit des PCs.
func cpuTotal() (idle, all time.Duration, ok bool) {
	var i, k, u windows.Filetime
	if n, _, _ := procSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); n == 0 {
		return 0, 0, false
	}
	return ftDur(i), ftDur(k) + ftDur(u), true // k enthält den Leerlauf
}

// cpuLoad: wie cpuTimes, aber nur Medusa und der ganze PC, ohne alle Programme
// durchzugehen.
func cpuLoad() (r cpuRaw, ok bool) {
	var born, died, k, u windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &born, &died, &k, &u) == nil {
		r.own = ftDur(k) + ftDur(u)
	}
	r.idle, r.all, ok = cpuTotal()
	return r, ok
}

// cpuTimes liest die Rechenzeit der beteiligten Programme. Für Defender reicht als
// Administrator das eingeschränkte Leserecht.
func cpuTimes() (r cpuRaw, ok bool) {
	if r.idle, r.all, ok = cpuTotal(); !ok {
		return r, false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return r, false
	}
	defer windows.CloseHandle(snap)
	me := windows.GetCurrentProcessId()
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		var to *time.Duration
		switch name := strings.ToLower(windows.UTF16ToString(e.ExeFile[:])); {
		case e.ProcessID == me:
			to = &r.own
		case name == "msmpeng.exe":
			to = &r.def
		case name == "adb.exe":
			to = &r.adb
		default:
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		var born, died, k, u windows.Filetime
		if windows.GetProcessTimes(h, &born, &died, &k, &u) == nil {
			*to += ftDur(k) + ftDur(u)
		}
		windows.CloseHandle(h)
	}
	return r, true
}
