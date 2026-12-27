package app

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func procList() (l []procInfo, ok bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		l = append(l, procInfo{e.ProcessID, e.ParentProcessID, windows.UTF16ToString(e.ExeFile[:])})
	}
	return l, len(l) > 0
}

// procMem: Arbeitsspeicher oder zugesagter Speicher, je nachdem, was mehr ist.
func procMem(pid uint32) uint64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var m struct { // PROCESS_MEMORY_COUNTERS_EX
		cb, faults              uint32
		peak, work              uintptr
		quota                   [4]uintptr
		page, peakPage, private uintptr
	}
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, _ := pMemInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r == 0 {
		return 0
	}
	return uint64(max(m.work, m.private))
}

func procCPU(pid uint32) time.Duration {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var born, died, k, u windows.Filetime
	if windows.GetProcessTimes(h, &born, &died, &k, &u) != nil {
		return 0
	}
	return ftDur(k) + ftDur(u)
}

// Grafikspeicher je Prozess, wie im Task-Manager. Das gibt es ab Windows 10 1709.
var (
	pdhDLL     = windows.NewLazySystemDLL("pdh.dll")
	pdhOpen    = pdhDLL.NewProc("PdhOpenQueryW")
	pdhAdd     = pdhDLL.NewProc("PdhAddEnglishCounterW")
	pdhCollect = pdhDLL.NewProc("PdhCollectQueryData")
	pdhArray   = pdhDLL.NewProc("PdhGetFormattedCounterArrayW")

	gpuQuery, gpuHeld, gpuAll uintptr // nur watchBgAI
)

const (
	pdhLarge    = 0x400
	pdhMoreData = 0x800007D2
)

// procGPU: Grafikspeicher je Prozess auf der Karte, auf der Medusa läuft, und auf den
// übrigen. ok = false: Dieses Windows kann es nicht.
func procGPU() (near, far map[uint32]uint64, ok bool) {
	for _, p := range []*windows.LazyProc{pdhOpen, pdhAdd, pdhCollect, pdhArray} {
		if p.Find() != nil {
			return nil, nil, false
		}
	}
	if gpuQuery == 0 {
		if r, _, _ := pdhOpen.Call(0, 0, uintptr(unsafe.Pointer(&gpuQuery))); uint32(r) != 0 {
			return nil, nil, false
		}
		for _, c := range []struct {
			name string
			to   *uintptr
		}{{"Dedicated Usage", &gpuHeld}, {"Total Committed", &gpuAll}} {
			path, _ := windows.UTF16PtrFromString(`\GPU Process Memory(*)\` + c.name)
			if r, _, _ := pdhAdd.Call(gpuQuery, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(c.to))); uint32(r) != 0 {
				return nil, nil, false
			}
		}
	}
	if r, _, _ := pdhCollect.Call(gpuQuery); uint32(r) != 0 {
		return nil, nil, true // gerade nutzt niemand die Grafikkarte
	}
	held := pdhList(gpuHeld)
	if held == nil {
		return nil, nil, true
	}
	near, far = gpuSplit(held, pdhList(gpuAll), windows.GetCurrentProcessId())
	return near, far, true
}

func pdhList(counter uintptr) map[gpuKey]uint64 {
	var size, n uint32
	for range 4 { // zwischendurch kann ein Prozess dazukommen
		// Als Zahlen, nicht als Zeiger: Hinter den Einträgen stehen die Namen, und die
		// hielte die Speicherverwaltung sonst für kaputte Zeiger.
		buf := make([]uint64, size/8+1)
		var to unsafe.Pointer
		if size > 0 {
			to = unsafe.Pointer(&buf[0])
		}
		r, _, _ := pdhArray.Call(counter, pdhLarge, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(to))
		if uint32(r) == pdhMoreData {
			size += size/4 + 64
			continue
		}
		if uint32(r) != 0 || to == nil {
			return nil
		}
		return pdhRead(buf, uint64(uintptr(to)), int(n))
	}
	return nil
}
