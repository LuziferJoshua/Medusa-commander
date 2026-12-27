package app

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ioctlDiskGeometry = 0x700A0 // IOCTL_DISK_GET_DRIVE_GEOMETRY_EX
	ioctlDiskLayout   = 0x70050 // IOCTL_DISK_GET_DRIVE_LAYOUT_EX
	lxIdle            = 4 * time.Second
)

// lxDev ist eine rohe Platte, ausschließlich zum Lesen geöffnet. Nach ein paar Sekunden
// Ruhe wird sie wieder geschlossen, sonst ließe sie sich nicht auswerfen.
type lxDev struct {
	number int
	mu     sync.RWMutex // Lesen: Griff in Benutzung
	h      windows.Handle
	open   bool
	timer  *time.Timer
}

func lxPath(number int) *uint16 {
	p, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, number))
	return p
}

func (d *lxDev) ReadAt(p []byte, off int64) (int, error) {
	d.mu.RLock()
	for !d.open {
		d.mu.RUnlock()
		d.mu.Lock()
		if !d.open {
			h, err := windows.CreateFile(lxPath(d.number), windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				d.mu.Unlock()
				return 0, err
			}
			d.h, d.open = h, true
			if d.timer == nil {
				d.timer = time.AfterFunc(lxIdle, d.close)
			}
		}
		d.mu.Unlock()
		d.mu.RLock()
	}
	defer d.mu.RUnlock()
	d.timer.Reset(lxIdle)
	ov := windows.Overlapped{Offset: uint32(off), OffsetHigh: uint32(off >> 32)}
	var n uint32
	err := windows.ReadFile(d.h, p, &n, &ov)
	if errors.Is(err, windows.ERROR_HANDLE_EOF) {
		err = io.EOF
	}
	return int(n), err
}

func (d *lxDev) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open {
		windows.CloseHandle(d.h)
		d.open = false
	}
}

// lxList zählt die Platten auf. Die Abfragen kommen aus dem Treiber und wecken keine
// schlafende Platte.
func lxList() (out []lxDisk) {
	for i := range 32 {
		h, err := windows.CreateFile(lxPath(i), 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var n uint32
		geo := make([]byte, 256)
		buf := make([]byte, 32<<10)
		if windows.DeviceIoControl(h, ioctlDiskGeometry, nil, 0, &geo[0], uint32(len(geo)), &n, nil) == nil && n >= 32 {
			d := lxDisk{number: i, size: *(*int64)(unsafe.Pointer(&geo[24])), sector: int64(*(*uint32)(unsafe.Pointer(&geo[20])))}
			if windows.DeviceIoControl(h, ioctlDiskLayout, nil, 0, &buf[0], uint32(len(buf)), &n, nil) != nil {
				n = 0
			}
			d.sig = fmt.Sprintf("%d %x", d.size, buf[:n])
			if d.size > 0 && d.sector >= 512 && d.sector <= 64<<10 {
				d.dev = lxAligned{&lxDev{number: i}, d.sector}
				out = append(out, d)
			}
		}
		windows.CloseHandle(h)
	}
	return out
}
