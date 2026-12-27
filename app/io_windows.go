package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lp macht aus einem absoluten Pfad die Langform (über 260 Zeichen erlaubt).
func lp(p string) string {
	if strings.HasPrefix(p, `\\?\`) {
		return p
	}
	p = filepath.Clean(p)
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + p[2:]
	}
	if len(p) >= 2 && p[1] == ':' {
		return `\\?\` + p
	}
	return p
}

type ioFile struct {
	lx     *lxFile  // Quelle auf einer Linux-Partition
	out    *extFile // Ziel auf einer Linux-Partition
	h      windows.Handle
	direct bool
	closed bool
}

func open(path string, access, share, create uint32, direct bool) (*ioFile, error) {
	name, err := windows.UTF16PtrFromString(lp(path))
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_SEQUENTIAL_SCAN)
	if direct {
		flags = windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_FLAG_NO_BUFFERING
	}
	h, err := windows.CreateFile(name, access, share, nil, create, flags, 0)
	if err == windows.ERROR_ACCESS_DENIED && access == windows.GENERIC_READ {
		// Als Administrator mit dem Sicherungsrecht (enableReadAll) trotzdem lesen.
		h, err = windows.CreateFile(name, access, share, nil, create, flags|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	}
	if err != nil && direct && (err == windows.ERROR_INVALID_PARAMETER || err == windows.ERROR_NOT_SUPPORTED) {
		// Manche Netzlaufwerke können kein ungepuffertes E/A.
		return open(path, access, share, create, false)
	}
	if err != nil {
		return nil, err
	}
	return &ioFile{h: h, direct: direct}, nil
}

func openRead(path string, direct bool) (*ioFile, error) {
	if lxIs(path) {
		l, err := lxOpen(path)
		if err != nil {
			return nil, err
		}
		return &ioFile{lx: l, closed: true}, nil
	}
	return open(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.OPEN_EXISTING, direct)
}

func openWrite(path string, size int64, direct bool) (*ioFile, error) {
	if lxIs(path) {
		f, err := lxCreate(path, size)
		if err != nil {
			return nil, err
		}
		return &ioFile{out: f}, nil
	}
	f, err := open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, windows.CREATE_ALWAYS, direct)
	if err != nil {
		return nil, err
	}
	// Platz am Stück reservieren: weniger Zerstückelung, volle Platte fällt sofort auf.
	if size > 0 {
		if err := f.setSize(size); err != nil {
			f.close()
			os.Remove(lp(path))
			return nil, err
		}
	}
	return f, nil
}

func (f *ioFile) setSize(n int64) error {
	return windows.SetFileInformationByHandle(f.h, windows.FileEndOfFileInfo, (*byte)(unsafe.Pointer(&n)), 8)
}

func (f *ioFile) readFull(b []byte) (int, error) {
	if f.lx != nil {
		return f.lx.readFull(b)
	}
	n := 0
	for n < len(b) {
		var k uint32
		err := windows.ReadFile(f.h, b[n:], &k, nil)
		if err == windows.ERROR_HANDLE_EOF {
			break
		}
		if err != nil {
			return n, err
		}
		n += int(k)
		if k == 0 || f.direct && k%sectorAlign != 0 {
			break // Dateiende
		}
	}
	return n, nil
}

func (f *ioFile) seek(off int64) error {
	if f.lx != nil {
		f.lx.pos = off
		return nil
	}
	_, err := windows.Seek(f.h, off, 0)
	return err
}

func (f *ioFile) write(b []byte) error {
	if f.out != nil {
		return f.out.write(b)
	}
	for len(b) > 0 {
		var k uint32
		if err := windows.WriteFile(f.h, b, &k, nil); err != nil {
			return err
		}
		if k == 0 {
			return errors.New("Laufwerk nimmt keine Daten an")
		}
		b = b[k:]
	}
	return nil
}

func (f *ioFile) finish(size int64, src *ioFile) error {
	if f.out != nil {
		if src.lx != nil {
			return f.out.finish(size, src.lx.in.mtime, src.lx.in.birth)
		}
		var c, a, w windows.Filetime
		if err := windows.GetFileTime(src.h, &c, &a, &w); err != nil {
			return err
		}
		return f.out.finish(size, time.Unix(0, w.Nanoseconds()), time.Unix(0, c.Nanoseconds()))
	}
	if err := f.setSize(size); err != nil {
		return err
	}
	var c, a, w windows.Filetime
	ok := false
	if src.lx != nil {
		w = windows.NsecToFiletime(src.lx.in.mtime.UnixNano())
		c, a, ok = w, w, true
		if !src.lx.in.birth.IsZero() {
			c = windows.NsecToFiletime(src.lx.in.birth.UnixNano())
		}
	} else {
		ok = windows.GetFileTime(src.h, &c, &a, &w) == nil
	}
	if ok {
		if windows.SetFileTime(f.h, &c, &a, &w) != nil { // FAT kann nichts vor 1980
			old := windows.NsecToFiletime(fatEpoch.Add(24 * time.Hour).UnixNano())
			windows.SetFileTime(f.h, nil, nil, &old)
		}
	}
	f.closed = true
	return windows.CloseHandle(f.h)
}

func (f *ioFile) flush() error {
	if f.out != nil {
		return f.out.dev.Sync()
	}
	return windows.FlushFileBuffers(f.h)
}

func (f *ioFile) close() {
	if f.out != nil {
		f.out.close()
		return
	}
	if !f.closed {
		f.closed = true
		windows.CloseHandle(f.h)
	}
}

// VirtualAlloc liefert auf Speicherseiten ausgerichtete Puffer (Pflicht für NO_BUFFERING).
func allocAligned(n int) ([]byte, error) {
	p, err := windows.VirtualAlloc(0, uintptr(n), windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return nil, err
	}
	return unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), n), nil
}

func freeAligned(b []byte) {
	if cap(b) > 0 {
		windows.VirtualFree(uintptr(unsafe.Pointer(unsafe.SliceData(b))), 0, windows.MEM_RELEASE)
	}
}

func replaceFile(from, to string) error {
	if lxIs(from) || lxIs(to) {
		return fsRename(from, to)
	}
	a, err := windows.UTF16PtrFromString(lp(from))
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(lp(to))
	if err != nil {
		return err
	}
	err = windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING)
	if err == windows.ERROR_ACCESS_DENIED { // z. B. schreibgeschütztes Ziel
		if windows.SetFileAttributes(b, windows.FILE_ATTRIBUTE_NORMAL) == nil {
			err = windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING)
		}
	}
	return err
}

func copyAttributes(from, to string) {
	if lxIs(from) || lxIs(to) {
		return
	}
	a, e1 := windows.UTF16PtrFromString(lp(from))
	b, e2 := windows.UTF16PtrFromString(lp(to))
	if e1 != nil || e2 != nil {
		return
	}
	attr, err := windows.GetFileAttributes(a)
	if err != nil {
		return
	}
	attr &= windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE
	if attr != 0 {
		windows.SetFileAttributes(b, attr)
	}
}

// isLocked: Ein anderes Programm hält die Datei fest.
func isLocked(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// isDefect: Die Platte kann die Stelle nicht lesen, oder das Dateisystem ist beschädigt.
func isDefect(err error) bool {
	for _, e := range []error{windows.ERROR_CRC, windows.ERROR_SECTOR_NOT_FOUND, windows.ERROR_IO_DEVICE, windows.ERROR_FILE_CORRUPT, windows.ERROR_DISK_CORRUPT} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// isShaky: So meldet Windows auch ein wackliges Kabel oder zu wenig Strom am USB-Anschluss.
func isShaky(err error) bool { return errors.Is(err, windows.ERROR_IO_DEVICE) }

// isGone: Das Gerät ist nicht mehr da.
func isGone(err error) bool {
	for _, e := range []error{windows.ERROR_FILE_NOT_FOUND, windows.ERROR_NOT_READY, windows.ERROR_DEV_NOT_EXIST, windows.ERROR_NO_SUCH_DEVICE, windows.ERROR_DEVICE_NOT_CONNECTED, windows.ERROR_DEVICE_REMOVED, windows.ERROR_ACCESS_DENIED} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// isNameErr: Das Laufwerk nimmt diesen Namen nicht an (zu lang oder unerlaubte Zeichen).
func isNameErr(err error) bool {
	return errors.Is(err, errExtLong) || errors.Is(err, windows.ERROR_INVALID_NAME) || errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) || errors.Is(err, windows.ERROR_BUFFER_OVERFLOW)
}

func isDiskFull(err error) bool {
	return errors.Is(err, errExtFull) || errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}

// ---- Laufwerke ----

func listDrives() []driveInfo { return drivesNow(false) }

// quietDrives: dasselbe für den Hintergrund, ohne eine Festplatte zu wecken.
func quietDrives() []driveInfo { return drivesNow(true) }

func drivesNow(quiet bool) []driveInfo {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var all [26]*driveInfo
	var wg sync.WaitGroup
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		wg.Go(func() { // alle zugleich, sonst addieren sich die Wartezeiten
			if d, ok := driveSeen.get(root, dosDevice(root), quiet, func() (driveInfo, bool) { return askDrive(root) }); ok {
				all[i] = &d
			}
		})
	}
	wg.Wait()
	var out []driveInfo
	for _, d := range all {
		if d != nil {
			out = append(out, *d)
		}
	}
	lxLetters(out)
	out = append(out, phoneDrives(mtpDevices(), adbDevices())...) // Handys/Tablets: MTP und USB-Debugging
	out = append(out, lxDrives(quiet)...)                         // Linux-Partitionen
	out = append(out, idevDevices()...)                           // iPhone/iPad über libimobiledevice (Apple)
	return out
}

// askDrive fragt das Laufwerk selbst. ok=false: gehört nicht in die Liste.
// driveKind: die Art laut Windows, ohne das Laufwerk anzufassen.
func driveKind(root string) string {
	p, _ := windows.UTF16PtrFromString(root)
	switch windows.GetDriveType(p) {
	case windows.DRIVE_REMOVABLE:
		return "Wechsel"
	case windows.DRIVE_FIXED:
		return "Fest"
	case windows.DRIVE_REMOTE:
		return "Netz"
	case windows.DRIVE_CDROM:
		return "CD/DVD"
	case windows.DRIVE_RAMDISK:
		return ramDisk
	}
	return "?"
}

func askDrive(root string) (driveInfo, bool) {
	p, _ := windows.UTF16PtrFromString(root)
	d := driveInfo{root: root, kind: driveKind(root)}
	if d.kind != "Netz" { // nicht erreichbare Netzlaufwerke würden blockieren
		var label [260]uint16
		if windows.GetVolumeInformation(p, &label[0], 260, nil, nil, nil, nil, 0) == nil {
			d.label = windows.UTF16ToString(label[:])
		}
		d.free, d.total = freeSpace(root)
	}
	if d.kind == "Fest" && isRamName(dosDevice(root), "", d.label) {
		d.kind = ramDisk
	}
	if d.kind != "Netz" && d.kind != "CD/DVD" && d.total == 0 && d.label == "" {
		if d.kind == "Wechsel" { // leerer Kartenleser
			return d, false
		}
		d.label = notFormatted // zum Beispiel eine frische RAM-Disk
	}
	return d, true
}

// isCannotMake: Windows bekommt keinen Eintrag mehr im Ordner unter (FAT).
func isCannotMake(err error) bool { return errors.Is(err, windows.ERROR_CANNOT_MAKE) }

func volKey(path string) string { return strings.ToUpper(filepath.VolumeName(path)) + `\` }

var procDiskFree = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDiskFreeSpaceW")

func readVolume(root string) volLimit {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil || root == `\` {
		return newVolLimit("", 0, 0)
	}
	var name uint32
	var fs [32]uint16
	if windows.GetVolumeInformation(p, nil, 0, nil, &name, nil, &fs[0], uint32(len(fs))) != nil {
		return newVolLimit("", 0, 0)
	}
	var perCluster, perSector, free, total uint32
	procDiskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&perCluster)), uintptr(unsafe.Pointer(&perSector)),
		uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)))
	return newVolLimit(windows.UTF16ToString(fs[:]), int(name), int64(perCluster)*int64(perSector))
}

func freeSpace(dir string) (free, total int64) {
	if lxIs(dir) {
		return lxSpace(dir)
	}
	for { // Ziel existiert evtl. noch nicht: nächsten vorhandenen Ordner nehmen
		if p, err := windows.UTF16PtrFromString(dir); err == nil {
			var f, t uint64
			if windows.GetDiskFreeSpaceEx(p, &f, &t, nil) == nil {
				return int64(f), int64(t)
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return 0, 0
		}
		dir = up
	}
}

const (
	ioctlDeviceNumber  = 0x2D1080
	ioctlQueryProperty = 0x2D1400
)

// dosDevice: welcher Treiber hinter dem Buchstaben steckt, zum Beispiel \Device\ImDisk0.
func dosDevice(root string) string {
	p, _ := windows.UTF16PtrFromString(filepath.VolumeName(root))
	var buf [512]uint16
	if n, err := windows.QueryDosDevice(p, &buf[0], uint32(len(buf))); err != nil || n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

// physDevice: das Gerät hinter der Plattennummer, zum Beispiel \Device\Harddisk3\DR7.
// Nach jedem Anstecken heißt es anders.
func physDevice(number int) string {
	p, _ := windows.UTF16PtrFromString(fmt.Sprintf("PhysicalDrive%d", number))
	var buf [512]uint16
	windows.QueryDosDevice(p, &buf[0], uint32(len(buf)))
	return fmt.Sprint(number, windows.UTF16ToString(buf[:]))
}

func inspectDisk(path string) diskInfo {
	d := diskInfo{number: -1}
	vol := filepath.VolumeName(path)
	d.key = strings.ToUpper(vol)
	lxp := lxOf(path)
	if len(vol) != 2 && lxp == nil {
		return d
	}
	name, _ := windows.UTF16PtrFromString(`\\.\` + vol)
	if lxp != nil {
		d.key, d.bytes, name = fmt.Sprintf("linux-%d-%s", lxp.size, lxp.name), lxp.size, lxPath(lxp.disk.number)
	} else {
		root, _ := windows.UTF16PtrFromString(vol + `\`)
		var serial uint32
		var label [260]uint16
		if windows.GetVolumeInformation(root, &label[0], 260, &serial, nil, nil, nil, 0) == nil {
			d.key = fmt.Sprintf("vol-%08X", serial)
		}
		_, d.bytes = freeSpace(vol + `\`)
		d.ram = windows.GetDriveType(root) == windows.DRIVE_RAMDISK || isRamName(dosDevice(vol), "", windows.UTF16ToString(label[:]))
	}
	// Zugriff 0 genügt für die Abfrage: keine Administratorrechte nötig.
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return d
	}
	defer windows.CloseHandle(h)
	var n uint32
	var dev struct{ typ, number, part uint32 }
	if windows.DeviceIoControl(h, ioctlDeviceNumber, nil, 0, (*byte)(unsafe.Pointer(&dev)), 12, &n, nil) == nil && n >= 12 {
		d.number = int(dev.number)
	}
	geo := make([]byte, 256)
	if windows.DeviceIoControl(h, ioctlDiskGeometry, nil, 0, &geo[0], uint32(len(geo)), &n, nil) == nil && n >= 32 {
		d.whole = *(*int64)(unsafe.Pointer(&geo[24]))
	}
	var q struct {
		id, typ uint32
		extra   [4]byte
	}
	buf := make([]byte, 1024)
	if windows.DeviceIoControl(h, ioctlQueryProperty, (*byte)(unsafe.Pointer(&q)), uint32(unsafe.Sizeof(q)), &buf[0], uint32(len(buf)), &n, nil) == nil && n >= 32 {
		str := func(at int) string {
			off := int(*(*uint32)(unsafe.Pointer(&buf[at])))
			if off <= 0 || off >= int(n) {
				return ""
			}
			return strings.TrimSpace(windows.ByteSliceToString(buf[off:n]))
		}
		d.model = strings.TrimSpace(str(12) + " " + str(16))
		d.ram = d.ram || isRamName("", d.model, "")
		d.bus = busName(buf[28])
		d.conn = diskConn(h, d.number, d.bus)
	}
	q.id = 7 // StorageDeviceSeekPenaltyProperty
	if windows.DeviceIoControl(h, ioctlQueryProperty, (*byte)(unsafe.Pointer(&q)), uint32(unsafe.Sizeof(q)), &buf[0], 12, &n, nil) == nil && n >= 9 {
		d.rotating = buf[8] != 0
		d.seek = d.rotating && !d.ram && (d.bus == "SATA" || d.bus == "ATA")
	}
	if d.ram {
		d.rotating = false
		return d // hat keine Gesundheitswerte
	}
	if !d.rotating && ((d.bus != "NVMe" && d.bytes >= 3<<40 && !modelIsSSD(d.model)) || modelIsHDD(d.model)) {
		d.rotating = true // große Platte oder HDD-Modellname: mechanisch (Seek-Penalty unzuverlässig)
	}
	d.health, d.healthNote = diskHealth.get(physDevice(d.number)+"|"+d.model, time.Now(), func() (int, string) { return readHealth(d.number, d.bus) })
	return d
}

// ---- Betriebssystem ----

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procFileOp       = shell32.NewProc("SHFileOperationW")
	procExecState    = kernel32.NewProc("SetThreadExecutionState")
	procErrorMode    = kernel32.NewProc("SetErrorMode")
	procConsoleTitle = kernel32.NewProc("SetConsoleTitleW")
)

func osInit() {
	// Keine Dialoge „Kein Datenträger“ und „… funktioniert nicht mehr“. Das erben
	// auch gestartete Hilfsprogramme wie adb.exe.
	procErrorMode.Call(1 | 2 | 0x8000)
	t, _ := windows.UTF16PtrFromString("Medusa Commander — powered by Lucifer Joshua — I Am!")
	procConsoleTitle.Call(uintptr(unsafe.Pointer(t)))
}

// keepAwake verhindert den Standby, bis die zurückgegebene Funktion läuft.
func keepAwake() func() {
	stop := make(chan struct{})
	go func() {
		runtime.LockOSThread() // der Zustand hängt am Thread
		procExecState.Call(0x80000001)
		<-stop
		procExecState.Call(0x80000000)
	}()
	return func() { close(stop) }
}

func recycle(paths []string) error {
	var list []uint16
	for _, p := range paths {
		u, err := windows.UTF16FromString(p)
		if err != nil {
			return err
		}
		if len(u) > 260 {
			return fmt.Errorf("Pfad zu lang für den Papierkorb, hier geht nur „Direkt löschen“: %s", p)
		}
		list = append(list, u...)
	}
	list = append(list, 0)
	op := struct {
		hwnd    uintptr
		fn      uint32
		from    *uint16
		to      *uint16
		flags   uint16
		aborted int32
		names   uintptr
		title   *uint16
	}{fn: 3, from: &list[0], flags: 0x40 | 0x10 | 0x4000} // Papierkorb, still, aber Warnung vor endgültigem Löschen
	r, _, _ := procFileOp.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(list)
	if r != 0 {
		return fmt.Errorf("Löschen fehlgeschlagen (Code 0x%X)", r)
	}
	if op.aborted != 0 {
		return errCancelled
	}
	return nil
}

func openWith(path string, edit bool) error {
	file, dir := path, filepath.Dir(path)
	var args *uint16
	if edit {
		file = "notepad.exe"
		args, _ = windows.UTF16PtrFromString(syscall.EscapeArg(path))
	}
	f, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	d, _ := windows.UTF16PtrFromString(dir)
	return windows.ShellExecute(0, nil, f, args, d, windows.SW_SHOWNORMAL)
}

func windowsShell(line string) *exec.Cmd {
	c := exec.Command("cmd.exe")
	// cmd hat eigene Regeln für Anführungszeichen, deshalb die Zeile roh übergeben.
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /s /c "` + line + `"`}
	return c
}

func fileMeta(fi os.FileInfo) (hidden, system, readonly bool, created time.Time) {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		hidden = d.FileAttributes&windows.FILE_ATTRIBUTE_HIDDEN != 0
		system = d.FileAttributes&windows.FILE_ATTRIBUTE_SYSTEM != 0
		readonly = d.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0
		created = time.Unix(0, d.CreationTime.Nanoseconds())
	}
	return
}

type sendItem struct{ name, target string }

// sendToEntries liest den klassischen "Senden an"-Ordner des Benutzers.
func sendToEntries() []sendItem {
	dir := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "SendTo")
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []sendItem
	for _, d := range list {
		if d.IsDir() {
			continue
		}
		name := d.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".ini" {
			continue
		}
		out = append(out, sendItem{name: strings.TrimSuffix(name, filepath.Ext(name)), target: filepath.Join(dir, name)})
	}
	return out
}

// sendToRun übergibt die Dateien an einen "Senden an"-Eintrag (Verknüpfung).
func sendToRun(target string, paths []string) error {
	var params strings.Builder
	for i, p := range paths {
		if i > 0 {
			params.WriteByte(' ')
		}
		params.WriteString(`"` + p + `"`)
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(target)
	par, _ := windows.UTF16PtrFromString(params.String())
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(paths[0]))
	return windows.ShellExecute(0, verb, file, par, dir, windows.SW_SHOWNORMAL)
}

var mapi32 = windows.NewLazySystemDLL("mapi32.dll")

type mapiFileDesc struct {
	reserved, flags, position uint32
	pathName, fileName        *byte
	fileType                  uintptr
}
type mapiMessage struct {
	reserved                                             uint32
	subject, noteText, messageType, dateReceived, convID *byte
	flags                                                uint32
	originator, recips                                   uintptr
	recipCount, fileCount                                uint32
	files                                                *mapiFileDesc
}

// mapiSend hängt die Dateien an eine neue Mail im Standard-Mailprogramm.
func mapiSend(paths []string) error {
	proc := mapi32.NewProc("MAPISendMail")
	if err := proc.Find(); err != nil {
		return fmt.Errorf("kein MAPI-Mailprogramm eingerichtet")
	}
	files := make([]mapiFileDesc, len(paths))
	for i, p := range paths {
		pn, _ := windows.BytePtrFromString(p)
		fn, _ := windows.BytePtrFromString(filepath.Base(p))
		files[i] = mapiFileDesc{position: 0xFFFFFFFF, pathName: pn, fileName: fn}
	}
	subj, _ := windows.BytePtrFromString("")
	note, _ := windows.BytePtrFromString("")
	msg := mapiMessage{subject: subj, noteText: note, fileCount: uint32(len(files)), files: &files[0]}
	const MAPI_LOGON_UI, MAPI_DIALOG = 0x1, 0x8
	r, _, _ := proc.Call(0, 0, uintptr(unsafe.Pointer(&msg)), MAPI_LOGON_UI|MAPI_DIALOG, 0)
	switch r {
	case 0, 1: // Erfolg oder vom Benutzer abgebrochen
		return nil
	default:
		return fmt.Errorf("Mailprogramm meldete Fehler %d", r)
	}
}

// busName übersetzt STORAGE_BUS_TYPE in einen kurzen Namen.
func busName(b byte) string {
	switch b {
	case 3:
		return "ATA"
	case 4:
		return "FireWire"
	case 7:
		return "USB"
	case 8:
		return "RAID"
	case 9:
		return "iSCSI"
	case 10:
		return "SAS"
	case 11:
		return "SATA"
	case 12, 13:
		return "SD"
	case 17:
		return "NVMe"
	}
	return ""
}

const ioctlPredictFailure = 0x2D1100

// readHealth liest den Gesundheitszustand der physischen Platte über die
// Windows-Fehlervorhersage (SMART). Keine Adminrechte nötig; bei Misserfolg
// bleibt der Zustand "unbekannt".
func readHealth(number int, bus string) (int, string) {
	if number < 0 {
		return healthUnknown, ""
	}
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, number))
	if err != nil {
		return healthUnknown, ""
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return healthUnknown, ""
	}
	defer windows.CloseHandle(h)
	var out struct {
		predict uint32
		data    [512]byte
	}
	var n uint32
	if windows.DeviceIoControl(h, ioctlPredictFailure, nil, 0, (*byte)(unsafe.Pointer(&out)), uint32(unsafe.Sizeof(out)), &n, nil) != nil {
		return healthUnknown, ""
	}
	if out.predict != 0 {
		return healthCrit, "SMART meldet einen drohenden Ausfall – Daten sofort sichern!"
	}
	// ATA-SMART-Attribute auswerten (bei NVMe nicht in diesem Format).
	if bus == "NVMe" {
		return healthGood, "SMART: keine Fehler gemeldet"
	}
	realloc, pending, uncorr, hours := int64(-1), int64(-1), int64(-1), int64(-1)
	raw := func(off int) int64 {
		var v int64
		for i := range 6 {
			v |= int64(out.data[off+5+i]) << (8 * i)
		}
		return v
	}
	valid := false
	for i := 2; i+12 <= 362; i += 12 {
		id := out.data[i]
		if id == 0 {
			continue
		}
		valid = true
		switch id {
		case 5:
			realloc = raw(i)
		case 197:
			pending = raw(i)
		case 198:
			uncorr = raw(i)
		case 9:
			hours = raw(i) & 0xFFFFFF
		}
	}
	if !valid {
		return healthGood, "SMART: keine Fehler gemeldet"
	}
	note := ""
	if hours > 0 {
		note = fmt.Sprintf("%d Betriebsstunden. ", hours)
	}
	bad := realloc + max(pending, 0) + max(uncorr, 0)
	switch {
	case realloc > 50 || uncorr > 0:
		return healthWarn, note + fmt.Sprintf("%d umgelagerte, %d unlesbare Sektoren – Platte beobachten.", max(realloc, 0), max(uncorr, 0))
	case bad > 0:
		return healthWarn, note + fmt.Sprintf("%d umgelagerte/schwebende Sektoren – noch unkritisch, aber beobachten.", bad)
	}
	return healthGood, note + "keine umgelagerten Sektoren, SMART in Ordnung"
}

const ioctlScsiPassThroughDirect = 0x4D014

type scsiPassThroughDirect struct {
	Length             uint16
	ScsiStatus         byte
	PathId             byte
	TargetId           byte
	Lun                byte
	CdbLength          byte
	SenseInfoLength    byte
	DataIn             byte
	DataTransferLength uint32
	TimeOutValue       uint32
	DataBuffer         uintptr
	SenseInfoOffset    uint32
	Cdb                [16]byte
}

func systemDriveNumber() int {
	sys := os.Getenv("SystemDrive")
	if sys == "" {
		sys = "C:"
	}
	return inspectDisk(sys + `\`).number
}

// spinDrive fährt die Platte, auf der dst liegt, kurz herunter und wieder hoch –
// über den Standard-SCSI-Befehl START STOP UNIT, den Windows für alle Platten
// übersetzt. Streng abgesichert: nur mit Adminrechten und NIE die Systemplatte.
func spinDrive(dst string) error {
	if !isAdmin() {
		return fmt.Errorf("Administratorrechte nötig")
	}
	d := inspectDisk(dst)
	if d.number < 0 {
		return fmt.Errorf("Platte nicht bestimmbar")
	}
	if sys := systemDriveNumber(); d.number == sys {
		return fmt.Errorf("Systemplatte wird nicht angetastet")
	}
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, d.number))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	send := func(start byte) error {
		var sp struct {
			p     scsiPassThroughDirect
			sense [32]byte
		}
		sp.p.Length = uint16(unsafe.Sizeof(sp.p))
		sp.p.CdbLength = 6
		sp.p.SenseInfoLength = 32
		sp.p.DataIn = 2 // SCSI_IOCTL_DATA_UNSPECIFIED
		sp.p.TimeOutValue = 20
		sp.p.SenseInfoOffset = uint32(unsafe.Offsetof(sp.sense))
		sp.p.Cdb[0] = 0x1B // START STOP UNIT
		sp.p.Cdb[4] = start
		var n uint32
		return windows.DeviceIoControl(h, ioctlScsiPassThroughDirect,
			(*byte)(unsafe.Pointer(&sp)), uint32(unsafe.Sizeof(sp)),
			(*byte)(unsafe.Pointer(&sp)), uint32(unsafe.Sizeof(sp)), &n, nil)
	}
	if err := send(0); err != nil { // anhalten (Spindown)
		return err
	}
	time.Sleep(4 * time.Second)
	return send(1) // wieder anlaufen lassen
}

func getAttr(path string) (ro, hidden, system bool, err error) {
	p, err := windows.UTF16PtrFromString(lp(path))
	if err != nil {
		return
	}
	a, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	return a&windows.FILE_ATTRIBUTE_READONLY != 0, a&windows.FILE_ATTRIBUTE_HIDDEN != 0, a&windows.FILE_ATTRIBUTE_SYSTEM != 0, nil
}

func setAttr(path string, ro, hidden, system bool) error {
	p, err := windows.UTF16PtrFromString(lp(path))
	if err != nil {
		return err
	}
	a, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	set := func(bit uint32, on bool) {
		if on {
			a |= bit
		} else {
			a &^= bit
		}
	}
	set(windows.FILE_ATTRIBUTE_READONLY, ro)
	set(windows.FILE_ATTRIBUTE_HIDDEN, hidden)
	set(windows.FILE_ATTRIBUTE_SYSTEM, system)
	if a == 0 {
		a = windows.FILE_ATTRIBUTE_NORMAL
	}
	return windows.SetFileAttributes(p, a)
}

// writable prüft, ob der aktuelle Benutzer in die Datei schreiben darf.
func writable(path string) bool {
	p, err := windows.UTF16PtrFromString(lp(path))
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

var (
	pSetThreadPriority = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadPriority")
)

// backgroundIO: dieser Thread (der Index-Suche) bekommt Festplatten- und
// CPU-Hintergrundpriorität – andere Programme und Kopieraufträge haben Vorrang.
func backgroundIO() {
	runtime.LockOSThread()
	const threadModeBackgroundBegin = 0x00010000
	pSetThreadPriority.Call(uintptr(windows.CurrentThread()), threadModeBackgroundBegin)
}

// foregroundIO: dieser Thread soll zügig fertig werden, jemand wartet darauf.
func foregroundIO() {
	runtime.LockOSThread()
	const threadPriorityHighest = 2
	pSetThreadPriority.Call(uintptr(windows.CurrentThread()), threadPriorityHighest)
}

// isDisk: jedes Laufwerk mit Buchstaben, auch Netz und CD.
func isDisk(root string) bool {
	p, err := windows.UTF16PtrFromString(root)
	return err == nil && windows.GetDriveType(p) > windows.DRIVE_NO_ROOT_DIR
}

// isLocalDisk: festes Laufwerk oder USB-/Wechsellaufwerk (kein Netz, keine CD).
func isLocalDisk(root string) bool {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	t := windows.GetDriveType(p)
	return t == windows.DRIVE_FIXED || t == windows.DRIVE_REMOVABLE
}

// isVault: ein geöffneter VeraCrypt- oder TrueCrypt-Container.
func isVault(root string) bool {
	dev := strings.ToLower(dosDevice(root))
	return strings.Contains(dev, "veracrypt") || strings.Contains(dev, "truecrypt")
}

// volumeAt: auf welcher Platte und ab welcher Stelle ein Laufwerk liegt. Das weiß Windows,
// ohne die Platte zu fragen.
func volumeAt(root string) (disk int, off int64, ok bool) {
	vol := filepath.VolumeName(root)
	if len(vol) != 2 {
		return 0, 0, false
	}
	name, _ := windows.UTF16PtrFromString(`\\.\` + vol)
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, 0, false
	}
	defer windows.CloseHandle(h)
	var x struct {
		count uint32
		_     uint32
		disk  uint32
		_     uint32
		off   int64
		size  int64
	}
	var n uint32
	const ioctlExtents = 0x560000 // IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS
	if windows.DeviceIoControl(h, ioctlExtents, nil, 0, (*byte)(unsafe.Pointer(&x)), uint32(unsafe.Sizeof(x)), &n, nil) != nil || x.count != 1 {
		return 0, 0, false
	}
	return int(x.disk), x.off, true
}

func isUnknownFS(err error) bool { return errors.Is(err, windows.ERROR_UNRECOGNIZED_VOLUME) }
