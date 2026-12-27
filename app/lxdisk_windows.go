package app

import (
	"errors"
	"fmt"
	"io"
	"strings"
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

// lxRW ist eine rohe Platte, zum Schreiben geöffnet. Offen ist sie nur, solange etwas
// aussteht.
type lxRW struct {
	mu sync.RWMutex // Lesen: Griff in Benutzung. Nach dem Schließen vergibt Windows ihn neu!
	h  windows.Handle
	ss int64
}

func lxOpenRW(number int, sector int64) (extDev, error) {
	h, err := windows.CreateFile(lxPath(number), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, lxWhy(err)
	}
	return &lxRW{h: h, ss: sector}, nil
}

func lxWhy(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_WRITE_PROTECT):
		return fmt.Errorf("die Platte ist schreibgeschützt: %w", err)
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return fmt.Errorf("Windows lässt Medusa nicht auf die Platte schreiben (kein Administrator, oder ein anderes Programm hat die Partition belegt): %w", err)
	}
	return err
}

func (d *lxRW) use(f func() error) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.h == 0 {
		return errors.New("die Platte ist schon geschlossen")
	}
	return lxWhy(f())
}

func (d *lxRW) ReadAt(p []byte, off int64) (n int, err error) {
	err = d.use(func() (err error) {
		n, err = lxAligned{lxRaw(d.h), d.ss}.ReadAt(p, off)
		return err
	})
	return n, err
}

func (d *lxRW) WriteAt(p []byte, off int64) (n int, err error) {
	if off%d.ss != 0 || int64(len(p))%d.ss != 0 {
		return 0, errExtBad
	}
	err = d.use(func() error {
		for n < len(p) {
			at := off + int64(n)
			ov := windows.Overlapped{Offset: uint32(at), OffsetHigh: uint32(at >> 32)}
			var k uint32
			if err := windows.WriteFile(d.h, p[n:], &k, &ov); err != nil {
				return err
			}
			if k == 0 || int64(k)%d.ss != 0 {
				return errors.New("die Platte nimmt keine Daten an")
			}
			n += int(k)
		}
		return nil
	})
	return n, err
}

// Sync leert den Schreibpuffer der Platte. Manche USB-Gehäuse kennen den Befehl nicht.
func (d *lxRW) Sync() error {
	return d.use(func() error {
		err := windows.FlushFileBuffers(d.h)
		if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
			err = nil
		}
		return err
	})
}

func (d *lxRW) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.h == 0 {
		return nil
	}
	h := d.h
	d.h = 0
	return windows.CloseHandle(h)
}

type lxRaw windows.Handle

func (h lxRaw) ReadAt(p []byte, off int64) (int, error) {
	ov := windows.Overlapped{Offset: uint32(off), OffsetHigh: uint32(off >> 32)}
	var n uint32
	err := windows.ReadFile(windows.Handle(h), p, &n, &ov)
	if errors.Is(err, windows.ERROR_HANDLE_EOF) {
		err = io.EOF
	}
	return int(n), err
}

// lxDevices: welche Platten angeschlossen sind. Das steht in der Namensliste von Windows,
// keine Platte merkt etwas davon. Nach jedem Anstecken heißt das Gerät dahinter anders.
func lxDevices() string {
	var b strings.Builder
	var to [512]uint16
	for i := range 32 {
		p, _ := windows.UTF16PtrFromString(fmt.Sprintf("PhysicalDrive%d", i))
		if n, err := windows.QueryDosDevice(p, &to[0], uint32(len(to))); err == nil && n > 0 {
			fmt.Fprintf(&b, "%d=%s;", i, windows.UTF16ToString(to[:]))
		}
	}
	b.WriteString(".")
	return b.String()
}

// lxList zählt die Platten auf und fragt jede nach Größe und Aufteilung. Das kann eine
// schlafende Platte wecken, darum nie im Takt aufrufen (lxLook).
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
				d.dev = lxAligned{lxRetry{&lxDev{number: i}, i}, d.sector}
				d.rw = func() (extDev, error) { return lxOpenRW(i, d.sector) }
				out = append(out, d)
			}
		}
		windows.CloseHandle(h)
	}
	return out
}
