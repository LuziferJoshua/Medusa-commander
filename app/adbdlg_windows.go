package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Stürzt adb.exe ab, zeigt Windows eine Meldung und hält alles an, bis jemand sie
// anklickt. Medusa schließt sie von selbst. Abgemeldet von der Fehlermeldung wird
// adb.exe nicht: Sonst fehlte der Eintrag, in dem steht, wo es abstürzte.

func procImage(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var b [600]uint16
	n := uint32(len(b))
	if windows.QueryFullProcessImageName(h, 0, &b[0], &n) != nil {
		return ""
	}
	return strings.ToLower(filepath.Base(windows.UTF16ToString(b[:n])))
}

// adbDialogs schließt Absturzmeldungen zu adb.exe. seen: seit wann sie da sind.
func adbDialogs(seen map[windows.HWND]time.Time) {
	dlgMu.Lock()
	defer dlgMu.Unlock()
	dlgFound = dlgFound[:0]
	windows.EnumWindows(dlgEnum, nil)
	for _, w := range dlgFound {
		if !windows.IsWindowVisible(w) {
			continue
		}
		var pid uint32
		windows.GetWindowThreadProcessId(w, &pid)
		text := winText(w)
		switch procImage(pid) {
		case "adb.exe":
		case "werfault.exe":
			dlgKids = dlgKids[:0]
			windows.EnumChildWindows(w, dlgKidEnum, nil)
			for _, k := range dlgKids {
				text += " " + winText(k)
			}
			if !adbNamed(text) {
				continue
			}
		default:
			continue
		}
		t, known := seen[w]
		if !known {
			seen[w] = time.Now()
			devLog("Windows-Meldung zum Absturz von adb.exe geschlossen: %.200s", strings.Join(strings.Fields(text), " "))
		} else if time.Since(t) > 3*time.Second { // lässt sich nicht wegklicken
			if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
				windows.TerminateProcess(h, 1)
				windows.CloseHandle(h)
			}
			continue
		}
		closeDialog(uintptr(w))
	}
}

// adbWatch läuft, solange adb.exe arbeitet.
func adbWatch(done <-chan struct{}) {
	seen := map[windows.HWND]time.Time{}
	for n := 0; ; n++ {
		if n%40 == 20 { // nach 5 s, dann alle 10 s
			adbMemSee()
		}
		select {
		case <-done:
			return
		case <-time.After(250 * time.Millisecond):
			adbDialogs(seen)
		}
	}
}

var pMemInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
var pHandles = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")

// adbPrioSaid: für diese Prozesse steht es schon im Protokoll.
var adbPrioSaid sync.Map

// adbBoost bringt alle laufenden adb.exe auf die eingestellte Priorität.
func adbBoost() {
	want := []uint32{windows.REALTIME_PRIORITY_CLASS, windows.HIGH_PRIORITY_CLASS, windows.NORMAL_PRIORITY_CLASS}[adbPrioWant.Load()]
	if want == windows.REALTIME_PRIORITY_CLASS && runtime.NumCPU() < 4 { // sonst könnte ein hängendes adb.exe den PC lahmlegen
		want = windows.HIGH_PRIORITY_CLASS
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "adb.exe") {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		was, err := windows.GetPriorityClass(h)
		if err == nil && was != want {
			err = windows.SetPriorityClass(h, want)
			now, _ := windows.GetPriorityClass(h)
			adbPrioIs.Store(prioName(now))
			line := fmt.Sprintf("%d %x %x", e.ProcessID, want, now)
			if _, said := adbPrioSaid.LoadOrStore(line, true); !said || was != now {
				devLog("adb.exe (Prozess %d): Priorität war %s, gewünscht %s, jetzt %s (%v)", e.ProcessID, prioName(was), prioName(want), prioName(now), err)
			}
		} else if err == nil {
			adbPrioIs.Store(prioName(was))
		}
		windows.CloseHandle(h)
	}
}

func prioName(c uint32) string {
	switch c {
	case windows.REALTIME_PRIORITY_CLASS:
		return "Echtzeit"
	case windows.HIGH_PRIORITY_CLASS:
		return "Hoch"
	case windows.NORMAL_PRIORITY_CLASS:
		return "Normal"
	case windows.BELOW_NORMAL_PRIORITY_CLASS:
		return "Niedriger als normal"
	case windows.IDLE_PRIORITY_CLASS:
		return "Niedrig"
	}
	return fmt.Sprintf("0x%X", c)
}

// adbMemSee merkt sich, wie viel Speicher adb.exe gerade belegt. Nach einem
// Absturz ist es dafür zu spät.
func adbMemSee() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	var l []string
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "adb.exe") {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		var m struct {
			cb, faults                                                        uint32
			peakWork, work, peakPaged, paged, peakNon, non, pageFile, peakPag uintptr
		}
		m.cb = uint32(unsafe.Sizeof(m))
		var handles uint32
		pMemInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb))
		pHandles.Call(uintptr(h), uintptr(unsafe.Pointer(&handles)))
		windows.CloseHandle(h)
		l = append(l, fmt.Sprintf("Prozess %d: %s Arbeitsspeicher (höchstens %s), %s zugesagt, %d Handles, %d Threads", e.ProcessID,
			human(int64(m.work)), human(int64(m.peakWork)), human(int64(m.pageFile)), handles, e.Threads))
	}
	if len(l) > 0 {
		adbMem.Store(time.Now().Format("15:04:05") + "  " + strings.Join(l, " · "))
	}
}
