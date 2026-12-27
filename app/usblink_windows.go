//go:build windows

package app

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var guidUSBHub = windows.GUID{Data1: 0xf18a0e88, Data2: 0xc30c, Data3: 0x11d0, Data4: [8]byte{0x88, 0x15, 0x00, 0xa0, 0xc9, 0x06, 0xbe, 0xd8}}

const (
	ioctlUsbNodeInfo   = 0x22<<16 | 258<<2
	ioctlUsbConnInfo   = 0x22<<16 | 274<<2
	ioctlUsbConnInfoV2 = 0x22<<16 | 279<<2
)

var reVidPid = regexp.MustCompile(`(?i)VID_([0-9A-F]{4})&PID_([0-9A-F]{4})`)

// usbLinkOf fragt den USB-Hub, mit welcher Geschwindigkeit das Gerät wirklich
// verbunden ist (nicht, was es theoretisch könnte).
func usbLinkOf(dev string) usbLink {
	out, err := psTimeout("Get-PnpDevice -PresentOnly -ErrorAction SilentlyContinue | Where-Object { $_.FriendlyName -like "+
		psQuote("*"+dev+"*")+" -or $_.InstanceId -like "+psQuote("USB\\*\\"+dev)+" } | ForEach-Object { $_.InstanceId }\n", 20*time.Second)
	if id := firstLine(strings.TrimSpace(string(out))); id != "" {
		usbIDs.Store(dev, id)
	}
	if reVidPid.FindString(string(out)) == "" {
		devLog("USB: keine Gerätekennung zu %q gefunden (%v): %s", dev, err, strings.TrimSpace(string(out)))
		return usbLink{}
	}
	return usbConnOf(string(out))
}

// usbConnOf: dasselbe für eine bekannte Gerätekennung, ohne PowerShell.
func usbConnOf(id string) usbLink {
	m := reVidPid.FindStringSubmatch(id)
	if m == nil {
		return usbLink{}
	}
	vid, _ := strconv.ParseUint(m[1], 16, 16)
	pid, _ := strconv.ParseUint(m[2], 16, 16)
	hubs, err := windows.CM_Get_Device_Interface_List("", &guidUSBHub, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		devLog("USB: Hubs nicht lesbar: %v", err)
		return usbLink{}
	}
	for _, h := range hubs {
		if l, ok := usbFindOnHub(h, uint16(vid), uint16(pid)); ok {
			return l
		}
	}
	devLog("USB: %s an keinem von %d Hubs gefunden", m[0], len(hubs))
	return usbLink{}
}

var (
	guidDisk     = windows.GUID{Data1: 0x53f56307, Data2: 0xb6bf, Data3: 0x11d0, Data4: [8]byte{0x94, 0xf2, 0x00, 0xa0, 0xc9, 0x1e, 0xfb, 0x8b}}
	pCMParent    = cfgmgr.NewProc("CM_Get_Parent")
	pCMDeviceID  = cfgmgr.NewProc("CM_Get_Device_IDW")
	ioctlHotplug = uint32(0x2D0C14) // IOCTL_STORAGE_GET_HOTPLUG_INFO
)

// diskConn: genauer als die Anschlussart, die Windows für Platten nennt. Bei USB die
// wirkliche Verbindung. eSATA ist für Windows gewöhnliches SATA; Medusa erkennt nur,
// dass der Anschluss für das Anstecken im Betrieb gedacht ist, deshalb mit „?".
func diskConn(vol windows.Handle, number int, bus string) string {
	switch bus {
	case "SATA":
		var hot [8]byte // Größe, Medium wechselbar, Medium steckbar, Gerät steckbar, Schreibcache
		var n uint32
		if windows.DeviceIoControl(vol, ioctlHotplug, nil, 0, &hot[0], 8, &n, nil) == nil && n >= 7 && hot[6] != 0 {
			return "eSATA?"
		}
	case "USB":
		return usbConnOf(diskUsbID(number)).short()
	}
	return ""
}

// diskUsbID: Kennung des USB-Geräts, in dem die Platte steckt.
func diskUsbID(number int) string {
	disks, err := windows.CM_Get_Device_Interface_List("", &guidDisk, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil || number < 0 {
		return ""
	}
	for _, p := range disks {
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var dev struct{ typ, number, part uint32 }
		var n uint32
		err = windows.DeviceIoControl(h, ioctlDeviceNumber, nil, 0, (*byte)(unsafe.Pointer(&dev)), 12, &n, nil)
		windows.CloseHandle(h)
		if err != nil || int(dev.number) != number {
			continue
		}
		inst, err := cmLocate(ifaceID(p))
		for i := 0; err == nil && i < 4; i++ { // Platte → Speichertreiber → USB-Gerät
			var up uint32
			if r, _, _ := pCMParent.Call(uintptr(unsafe.Pointer(&up)), uintptr(inst), 0); r != 0 {
				break
			}
			inst = up
			var b [256]uint16
			if r, _, _ := pCMDeviceID.Call(uintptr(inst), uintptr(unsafe.Pointer(&b[0])), 256, 0); r != 0 {
				break
			}
			if id := windows.UTF16ToString(b[:]); reVidPid.MatchString(id) {
				return id
			}
		}
	}
	return ""
}

func usbFindOnHub(hub string, vid, pid uint16) (usbLink, bool) {
	p, err := windows.UTF16PtrFromString(hub)
	if err != nil {
		return usbLink{}, false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, windows.FILE_SHARE_WRITE|windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return usbLink{}, false
	}
	defer windows.CloseHandle(h)
	ioctl := func(code uint32, buf []byte) bool {
		var n uint32
		return windows.DeviceIoControl(h, code, &buf[0], uint32(len(buf)), &buf[0], uint32(len(buf)), &n, nil) == nil
	}
	// USB_NODE_INFORMATION: 4 Byte Typ, dann Hub-Deskriptor (3. Byte = Anschlüsse)
	info := make([]byte, 76)
	if !ioctl(ioctlUsbNodeInfo, info) {
		return usbLink{}, false
	}
	for port := 1; port <= int(info[6]); port++ {
		// USB_NODE_CONNECTION_INFORMATION_EX (gepackt): Anschluss 0–3, Geräte-
		// deskriptor 4–21 (Hersteller 12, Produkt 14), Geschwindigkeit 23
		c := make([]byte, 35+30*11)
		binary.LittleEndian.PutUint32(c, uint32(port))
		if !ioctl(ioctlUsbConnInfo, c) || binary.LittleEndian.Uint16(c[12:]) != vid || binary.LittleEndian.Uint16(c[14:]) != pid {
			continue
		}
		v2 := make([]byte, 16) // Anschluss, Länge, unterstützte Protokolle (Bit 2 = USB 3), Merkmale
		binary.LittleEndian.PutUint32(v2, uint32(port))
		binary.LittleEndian.PutUint32(v2[4:], 16)
		binary.LittleEndian.PutUint32(v2[8:], 7)
		var flags uint32
		if ioctl(ioctlUsbConnInfoV2, v2) {
			flags = binary.LittleEndian.Uint32(v2[12:])
		}
		return usbLinkName(c[23], flags), true
	}
	return usbLink{}, false
}

var (
	usbIDs      sync.Map // Gerätename -> Gerätekennung, für den schnellen Reset
	cfgmgr      = windows.NewLazySystemDLL("cfgmgr32.dll")
	pCMLocate   = cfgmgr.NewProc("CM_Locate_DevNodeW")
	pCMDisable  = cfgmgr.NewProc("CM_Disable_DevNode")
	pCMEnable   = cfgmgr.NewProc("CM_Enable_DevNode")
	pCMStatus   = cfgmgr.NewProc("CM_Get_DevNode_Status")
	pCMRescan   = cfgmgr.NewProc("CM_Reenumerate_DevNode")
	pUninstall  = windows.NewLazySystemDLL("newdev.dll").NewProc("DiUninstallDevice")
	usbFastWait = 12 * time.Second
)

// usbReenumFast schaltet das Gerät direkt über die Windows-Geräteverwaltung aus
// und wieder ein – ohne den Umweg über PowerShell, der mehrere Sekunden kostet.
// Das Ausschalten ist nur vorübergehend: Neustart oder Umstecken hebt es auf.
func usbReenumFast(dev string) error {
	v, _ := usbIDs.Load(dev)
	old, _ := v.(string)
	for _, id := range []string{old, mtpUsbID(dev)} { // die Kennung kann sich nach einem Neustart ändern
		if id == "" {
			continue
		}
		if _, err := cmLocate(id); err == nil {
			return usbBounce(id)
		}
	}
	for _, n := range usbNodes() {
		if n.mtp && n.name == dev {
			return usbBounce(n.id)
		}
	}
	return errors.New("Gerätekennung unbekannt")
}

func cmLocate(id string) (inst uint32, err error) {
	p, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return 0, err
	}
	if r, _, _ := pCMLocate.Call(uintptr(unsafe.Pointer(&inst)), uintptr(unsafe.Pointer(p)), 0); r != 0 {
		return 0, fmt.Errorf("Gerät nicht gefunden (Code %d)", r)
	}
	return inst, nil
}

// usbLimited führt f in einem eigenen Faden aus: Hängt der Treiber, wartet
// Medusa nicht ewig.
func usbLimited(f func() error) error {
	res := make(chan error, 1)
	go func() { res <- f() }()
	select {
	case err := <-res:
		return err
	case <-time.After(usbFastWait):
		return errUsbBusy
	}
}

func usbBounce(id string) error {
	return usbLimited(func() error {
		inst, err := cmLocate(id)
		if err != nil {
			return err
		}
		usbOffNote(id)                                            // falls Medusa mittendrin beendet wird: beim nächsten Start wieder einschalten
		if r, _, _ := pCMDisable.Call(uintptr(inst), 4); r != 0 { // 4 = keine Rückfrage von Windows
			usbOffNote("")
			return fmt.Errorf("Ausschalten abgelehnt (Code %d)", r)
		}
		time.Sleep(400 * time.Millisecond)
		return usbOnNow(id, inst)
	})
}

// usbEnable schaltet ein ausgeschaltetes Gerät wieder ein.
func usbEnable(id string) error {
	return usbLimited(func() error {
		inst, err := cmLocate(id)
		if err != nil {
			return err
		}
		return usbOnNow(id, inst)
	})
}

func usbOnNow(id string, inst uint32) error {
	var r uintptr
	for i := 0; i < 10; i++ {
		if r, _, _ = pCMEnable.Call(uintptr(inst), 0); r == 0 && usbProblem(inst) != usbDisabled {
			usbOffNote("")
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	out, e := psRun("Enable-PnpDevice -InstanceId "+psQuote(id)+" -Confirm:$false -ErrorAction Stop\n", 30*time.Second)
	devLog("Einschalten über Umweg (Code %d): %v %s", r, e, strings.TrimSpace(string(out)))
	if e == nil && usbProblem(inst) != usbDisabled {
		usbOffNote("")
		return nil
	}
	return fmt.Errorf("Einschalten abgelehnt (Code %d)", r)
}

// usbReinstall richtet den Treiber eines Geräts neu ein: Gerät in Windows
// deinstallieren (wie im Geräte-Manager, auf dem Handy ändert sich nichts), dann
// neu suchen lassen. Windows nimmt dafür seinen eigenen MTP-Treiber.
func usbReinstall(id string) error {
	if err := pUninstall.Find(); err != nil {
		return err
	}
	res := make(chan error, 1)
	go func() { res <- usbReinstallNow(id) }()
	select {
	case err := <-res:
		return err
	case <-time.After(60 * time.Second):
		return errUsbBusy
	}
}

func usbReinstallNow(id string) error {
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return err
	}
	defer set.Close()
	for i := 0; i < 1000; i++ {
		d, err := set.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			break
		}
		if err != nil {
			continue
		}
		if s, e := set.DeviceInstanceID(d); e != nil || !strings.EqualFold(s, id) {
			continue
		}
		var reboot int32
		ok, _, e := pUninstall.Call(0, uintptr(set), uintptr(unsafe.Pointer(d)), 0, uintptr(unsafe.Pointer(&reboot)))
		if ok == 0 {
			return fmt.Errorf("Deinstallieren abgelehnt: %v", e)
		}
		usbOffNote("")
		time.Sleep(time.Second)
		var root uint32
		if r, _, _ := pCMLocate.Call(uintptr(unsafe.Pointer(&root)), 0, 0); r != 0 {
			return fmt.Errorf("Neue Suche ging nicht (Code %d)", r)
		}
		if r, _, _ := pCMRescan.Call(uintptr(root), 1); r != 0 { // 1 = warten, bis die Suche fertig ist
			return fmt.Errorf("Neue Suche ging nicht (Code %d)", r)
		}
		if reboot != 0 {
			return errors.New("Windows verlangt dafür einen Neustart")
		}
		return nil
	}
	return errors.New("Gerät nicht gefunden")
}

// usbNodes: alle angesteckten USB-Geräte, wie der Geräte-Manager sie sieht –
// auch ausgeschaltete. Ohne PowerShell, dauert nur Millisekunden.
func adbNodes() []usbNode { return usbNodes() }

func usbNodes() (out []usbNode) {
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		devLog("USB-Geräte nicht lesbar: %v", err)
		return nil
	}
	defer set.Close()
	for i := 0; ; i++ {
		d, err := set.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS || i > 1000 {
			return out
		}
		if err != nil {
			continue
		}
		id, err := set.DeviceInstanceID(d)
		if err != nil {
			continue
		}
		text := func(p windows.SPDRP) string {
			v, _ := set.DeviceRegistryProperty(d, p)
			s, _ := v.(string)
			return s
		}
		n := usbNode{id: id, class: text(windows.SPDRP_CLASS), name: text(windows.SPDRP_FRIENDLYNAME)}
		if n.name == "" {
			n.name = text(windows.SPDRP_DEVICEDESC)
		}
		v, _ := set.DeviceRegistryProperty(d, windows.SPDRP_COMPATIBLEIDS)
		compat, _ := v.([]string)
		n.mtp, n.adb = usbIsMtp(n.class, compat), usbIsAdb(compat)
		if inst, e := cmLocate(id); e == nil {
			n.problem = usbProblem(inst)
		}
		out = append(out, n)
	}
}

// usbRescan lässt Windows neu nach Geräten suchen.
func usbRescan() {
	err := usbLimited(func() error {
		var root uint32
		if r, _, _ := pCMLocate.Call(uintptr(unsafe.Pointer(&root)), 0, 0); r != 0 {
			return fmt.Errorf("Code %d", r)
		}
		if r, _, _ := pCMRescan.Call(uintptr(root), 0); r != 0 {
			return fmt.Errorf("Code %d", r)
		}
		return nil
	})
	devLog("Windows sucht neu nach Geräten: %v", err)
}

func usbProblem(inst uint32) int {
	var status, problem uint32
	if r, _, _ := pCMStatus.Call(uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&problem)), uintptr(inst), 0); r != 0 {
		return 0
	}
	return int(problem)
}

func usbOffPath() string { return filepath.Join(appDir(), "usb-aus.txt") }

func usbOffNote(id string) {
	if id == "" {
		os.Remove(usbOffPath())
		return
	}
	os.WriteFile(usbOffPath(), []byte(id), 0o644)
}

func usbOffNoted() string {
	b, _ := os.ReadFile(usbOffPath())
	return strings.TrimSpace(string(b))
}

var pGetProcessIoCounters = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIoCounters")

// procWritten: wie viele Bytes der Prozess bisher geschrieben hat (0 = unbekannt).
func procWritten(pid int) int64 {
	if pid == 0 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c [6]uint64 // Lese-, Schreib-, sonstige Vorgänge; gelesene, geschriebene, sonstige Bytes
	if r, _, _ := pGetProcessIoCounters.Call(uintptr(h), uintptr(unsafe.Pointer(&c[0]))); r == 0 {
		return 0
	}
	return int64(c[4])
}
