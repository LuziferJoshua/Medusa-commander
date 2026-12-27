package app

import (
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
