package app

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const ioctlAtaPassThrough = 0x4D02C

// ataPassThrough ist ATA_PASS_THROUGH_EX aus ntddscsi.h.
type ataPassThrough struct {
	Length             uint16
	AtaFlags           uint16
	PathId             byte
	TargetId           byte
	Lun                byte
	_                  byte
	DataTransferLength uint32
	TimeOutValue       uint32
	_                  uint32
	DataBufferOffset   uintptr
	Previous           [8]byte
	Current            [8]byte // Fehler/Merkmal, Zahl, 3 × Adresse, Gerät, Status/Befehl, frei
}

// diskPower fragt die Platte nach ihrem Zustand, ohne Daten zu lesen oder sie zu wecken.
func diskPower(number int) (powerState, error) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, number))
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	c := ataPassThrough{AtaFlags: 1, TimeOutValue: 60} // ATA_FLAGS_DRDY_REQUIRED, keine Daten; lange Frist, weil Windows danach die Platte zurücksetzt
	c.Length = uint16(unsafe.Sizeof(c))
	c.Current[6] = 0xE5 // CHECK POWER MODE
	var n uint32
	p := (*byte)(unsafe.Pointer(&c))
	if err := windows.DeviceIoControl(h, ioctlAtaPassThrough, p, uint32(unsafe.Sizeof(c)), p, uint32(unsafe.Sizeof(c)), &n, nil); err != nil {
		return 0, errNoPower
	}
	if c.Current[6]&1 != 0 { // Fehler: Befehl nicht bekannt
		return 0, errNoPower
	}
	return powerState(c.Current[1]), nil
}

const ioctlDiskPerformance = 0x70020

// diskPerformance ist DISK_PERFORMANCE aus winioctl.h.
type diskPerformance struct {
	BytesRead, BytesWritten, ReadTime, WriteTime, IdleTime int64
	ReadCount, WriteCount, QueueDepth, SplitCount          uint32
	QueryTime                                              int64
	StorageDeviceNumber                                    uint32
	StorageManagerName                                     [8]uint16
}

// diskOps: wie viele Zugriffe Windows auf dieser Platte gezählt hat. Die Platte selbst
// merkt davon nichts.
func diskOps(number int) (n int64, busy, ok bool) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, number))
	if err != nil {
		return 0, false, false
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, false, false
	}
	defer windows.CloseHandle(h)
	var p diskPerformance
	var k uint32
	if windows.DeviceIoControl(h, ioctlDiskPerformance, nil, 0, (*byte)(unsafe.Pointer(&p)), uint32(unsafe.Sizeof(p)), &k, nil) != nil {
		return 0, false, false
	}
	return int64(p.ReadCount) + int64(p.WriteCount), p.QueueDepth > 0, true
}
