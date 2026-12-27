package app

import (
	"math/rand"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procQPC  = kernel32.NewProc("QueryPerformanceCounter") // Gos Uhr ist hier zu grob
	procQPF  = kernel32.NewProc("QueryPerformanceFrequency")
	procFree = kernel32.NewProc("GetDiskFreeSpaceW")
)

const fsctlGetVolumeBitmap = 0x9006F

// measureAccess liest kleine Blöcke an zufälligen Stellen des Laufwerks, am
// Windows-Cache vorbei. Es wird nur gelesen. Braucht Administratorrechte.
func measureAccess(path string) (float64, bool) {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 {
		return 0, false
	}
	root, _ := windows.UTF16PtrFromString(vol + `\`)
	if t := windows.GetDriveType(root); t != windows.DRIVE_FIXED && t != windows.DRIVE_REMOVABLE {
		return 0, false
	}
	var spc, bps, free, total uint32
	if r, _, _ := procFree.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&spc)), uintptr(unsafe.Pointer(&bps)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total))); r == 0 {
		return 0, false
	}
	cluster := int64(spc) * int64(bps)
	name, _ := windows.UTF16PtrFromString(`\\.\` + vol)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_NO_BUFFERING|windows.FILE_FLAG_RANDOM_ACCESS, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	buf, err := allocAligned(sectorAlign)
	if err != nil {
		return 0, false
	}
	defer freeAligned(buf)

	// Belegungskarte: 16 Byte Kopf (erster Block, Zahl der Blöcke ab dort), dann ein Bit je Block
	bm := make([]byte, 16+16<<10)
	bitmap := func(lcn int64) (start, rest int64, bits []byte) {
		var n uint32
		err := windows.DeviceIoControl(h, fsctlGetVolumeBitmap, (*byte)(unsafe.Pointer(&lcn)), 8, &bm[0], uint32(len(bm)), &n, nil)
		if err != nil && err != windows.ERROR_MORE_DATA || n <= 16 {
			return 0, 0, nil
		}
		return *(*int64)(unsafe.Pointer(&bm[0])), *(*int64)(unsafe.Pointer(&bm[8])), bm[16:n]
	}
	_, clusters, _ := bitmap(0)
	if clusters <= 0 || cluster <= 0 || clusters*cluster < 1<<30 { // zu klein: der Kopf hätte kaum Weg
		return 0, false
	}
	var freq int64
	if procQPF.Call(uintptr(unsafe.Pointer(&freq))); freq <= 0 {
		return 0, false
	}
	read := func(lcn int64) (time.Duration, bool) {
		off := lcn * cluster &^ (sectorAlign - 1)
		ov := windows.Overlapped{Offset: uint32(off), OffsetHigh: uint32(off >> 32)}
		var n uint32
		var a, b int64
		procQPC.Call(uintptr(unsafe.Pointer(&a)))
		err := windows.ReadFile(h, buf[:sectorAlign], &n, &ov)
		procQPC.Call(uintptr(unsafe.Pointer(&b)))
		return time.Duration(float64(b-a) / float64(freq) * 1e9), err == nil && n == sectorAlign
	}
	read(clusters / 2) // weckt eine schlafende Platte, zählt nicht
	const want = 24
	end := time.Now().Add(3 * time.Second)
	sample := func(next func() int64) (out []time.Duration, at []int64) {
		seen := map[int64]bool{}
		for tries := 0; len(out) < want && tries < 600 && time.Now().Before(end); tries++ {
			if lcn := next(); lcn >= 0 && !seen[lcn] {
				seen[lcn] = true
				if d, ok := read(lcn); ok {
					out, at = append(out, d), append(at, lcn*cluster)
				}
			}
		}
		return out, at
	}
	d, at := sample(func() int64 { // belegte Blöcke
		start, _, bits := bitmap(rand.Int63n(clusters))
		if len(bits) == 0 {
			return -1
		}
		at := rand.Intn(len(bits))
		for i := range bits {
			if b := bits[(at+i)%len(bits)]; b != 0 {
				for k := range 8 {
					if lcn := start + int64((at+i)%len(bits)*8+k); b&(1<<k) != 0 && lcn < clusters {
						return lcn
					}
				}
			}
		}
		return -1
	})
	if ms, ok := accessOf(d, spread(at)); ok {
		return ms, true
	}
	end = time.Now().Add(time.Second) // fast leer: irgendwo lesen
	d, _ = sample(func() int64 { return rand.Int63n(clusters) })
	return accessOf(d, false)
}
