package app

import (
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// awakeRaw liest 4 KB vom Laufwerk selbst, jedes Mal 512 MB weiter und nur dort, wo etwas
// liegt: Leeren Platz beantworten manche Platten, ohne sich zu rühren. Braucht
// Administratorrechte. Das Laufwerk bleibt nicht geöffnet, sonst ließe es sich nicht
// sicher entfernen.
func awakeRaw(root string, n int) (time.Duration, bool) {
	vol := filepath.VolumeName(root)
	if len(vol) != 2 {
		return 0, false
	}
	start := time.Now()
	name, _ := windows.UTF16PtrFromString(`\\.\` + vol)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_NO_BUFFERING, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	r, _ := windows.UTF16PtrFromString(vol + `\`)
	var spc, bps, free, total uint32
	if ok, _, _ := procFree.Call(uintptr(unsafe.Pointer(r)), uintptr(unsafe.Pointer(&spc)), uintptr(unsafe.Pointer(&bps)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total))); ok == 0 || spc == 0 || bps == 0 || total == 0 {
		return 0, false
	}
	cluster := int64(spc) * int64(bps)
	step := max(512<<20/cluster, 1)
	lcn := int64(n) * step % int64(total)
	bm := make([]byte, 16+16<<10)
	for range 8 {
		var k uint32
		err := windows.DeviceIoControl(h, fsctlGetVolumeBitmap, (*byte)(unsafe.Pointer(&lcn)), 8, &bm[0], uint32(len(bm)), &k, nil)
		if err != nil && err != windows.ERROR_MORE_DATA || k <= 16 {
			break // dann eben ungeprüft
		}
		if at := firstBit(bm[16:k]); at >= 0 {
			lcn = *(*int64)(unsafe.Pointer(&bm[0])) + int64(at)
			break
		}
		lcn = (lcn + step) % int64(total)
	}
	buf, err := allocAligned(sectorAlign)
	if err != nil {
		return 0, false
	}
	defer freeAligned(buf)
	off := lcn * cluster &^ (sectorAlign - 1)
	ov := windows.Overlapped{Offset: uint32(off), OffsetHigh: uint32(off >> 32)}
	var k uint32
	err = windows.ReadFile(h, buf[:sectorAlign], &k, &ov)
	return time.Since(start), err == nil && k > 0
}
