//go:build !windows

package app

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Nur zum Entwickeln und Testen unter Linux.

func lp(p string) string { return p }

type ioFile struct {
	lx     *lxFile  // Quelle auf einer Linux-Partition
	out    *extFile // Ziel auf einer Linux-Partition
	f      *os.File
	direct bool
	closed bool
}

func openRead(path string, direct bool) (*ioFile, error) {
	if lxIs(path) {
		l, err := lxOpen(path)
		if err != nil {
			return nil, err
		}
		return &ioFile{lx: l, closed: true}, nil
	}
	f, err := os.Open(path)
	return &ioFile{f: f, direct: direct}, err
}
func openWrite(path string, size int64, direct bool) (*ioFile, error) {
	if lxIs(path) {
		f, err := lxCreate(path, size)
		if err != nil {
			return nil, err
		}
		return &ioFile{out: f}, nil
	}
	f, err := os.Create(path)
	if err == nil && size > 0 {
		err = f.Truncate(size)
		if errors.Is(err, syscall.EPERM) { // FAT über FUSE: dann ohne Reservieren
			err = nil
		}
	}
	return &ioFile{f: f, direct: direct}, err
}
func (f *ioFile) readFull(b []byte) (int, error) {
	if f.lx != nil {
		return f.lx.readFull(b)
	}
	n, err := io.ReadFull(f.f, b)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return n, err
}
func (f *ioFile) seek(off int64) error {
	if f.lx != nil {
		f.lx.pos = off
		return nil
	}
	_, err := f.f.Seek(off, 0)
	return err
}
func (f *ioFile) write(b []byte) error {
	if f.out != nil {
		return f.out.write(b)
	}
	_, err := f.f.Write(b)
	return err
}
func (f *ioFile) flush() error {
	if f.out != nil {
		return f.out.dev.Sync()
	}
	return f.f.Sync()
}
func (f *ioFile) finish(size int64, src *ioFile) error {
	if f.out != nil {
		if src.lx != nil {
			return f.out.finish(size, src.lx.in.mtime, src.lx.in.birth)
		}
		st, err := src.f.Stat()
		if err != nil {
			return err
		}
		return f.out.finish(size, st.ModTime(), time.Time{})
	}
	if st, err := f.f.Stat(); err != nil || st.Size() != size { // FAT über FUSE kann nicht kürzen
		if err := f.f.Truncate(size); err != nil {
			return err
		}
	}
	f.closed = true
	if err := f.f.Close(); err != nil {
		return err
	}
	if src.lx != nil {
		return os.Chtimes(f.f.Name(), src.lx.in.mtime, src.lx.in.mtime)
	}
	st, err := src.f.Stat()
	if err != nil {
		return err
	}
	return os.Chtimes(f.f.Name(), st.ModTime(), st.ModTime())
}
func (f *ioFile) close() {
	if f.out != nil {
		f.out.close()
		return
	}
	if !f.closed {
		f.closed = true
		f.f.Close()
	}
}
func allocAligned(n int) ([]byte, error) { return make([]byte, n), nil }
func freeAligned([]byte)                 {}
func replaceFile(a, b string) error      { return fsRename(a, b) }
func copyAttributes(a, b string)         {}
func isLocked(err error) bool            { return errors.Is(err, syscall.ETXTBSY) }
func isShaky(error) bool                 { return false }
func isGone(error) bool                  { return false }
func isDefect(err error) bool            { return errors.Is(err, syscall.EIO) }
func isNameErr(err error) bool {
	return errors.Is(err, errExtLong) || errors.Is(err, syscall.ENAMETOOLONG)
}
func isDiskFull(err error) bool { return errors.Is(err, errExtFull) || errors.Is(err, syscall.ENOSPC) }
func quietDrives() []driveInfo  { return listDrives() }
func listDrives() []driveInfo {
	f, t := freeSpace("/")
	out := []driveInfo{{root: "/", label: "root", kind: "Fest", free: f, total: t}}
	if os.Getenv("MEDUSA_DEMODRIVES") != "" {
		for _, d := range demoDisks {
			out = append(out, driveInfo{root: d.key, label: d.healthNote, kind: "Fest", free: d.bytes / 3, total: d.bytes})
		}
	}
	out = append(out, phoneDrives(mtpDevices(), adbDevices())...) // MTP (hier nur Tests) und ADB
	out = append(out, lxDrives(false)...)                         // Linux-Partitionen
	out = append(out, idevDevices()...)                           // iPhone/iPad über libimobiledevice
	return out
}

// isCannotMake: Der FAT-Treiber im Test meldet einen vollen Ordner als EPERM.
func isCannotMake(err error) bool {
	return os.Getenv("MEDUSA_FAT") != "" && errors.Is(err, syscall.EPERM)
}

// Zum Testen: MEDUSA_FAT=/ordner behandelt alles darunter wie ein FAT-Laufwerk.
func volKey(path string) string {
	if d := os.Getenv("MEDUSA_FAT"); d != "" && (path == d || strings.HasPrefix(path, d+"/")) {
		return d
	}
	return "/"
}

func readVolume(root string) volLimit {
	if root == "/" {
		return newVolLimit("", 0, 0)
	}
	var s syscall.Statfs_t
	syscall.Statfs(root, &s)
	return newVolLimit("FAT", 255, int64(s.Bsize))
}

func freeSpace(dir string) (int64, int64) {
	if lxIs(dir) {
		return lxSpace(dir)
	}
	var s syscall.Statfs_t
	for syscall.Statfs(dir, &s) != nil {
		if up := filepath.Dir(dir); up != dir {
			dir = up
			continue
		}
		return 0, 0
	}
	return int64(s.Bavail) * int64(s.Bsize), int64(s.Blocks) * int64(s.Bsize)
}

// demoDisks: nur zum Vorführen unter Linux (MEDUSA_DEMODRIVES).
var demoDisks = []diskInfo{
	{key: `C:\`, bus: "SATA", model: "Samsung SSD 850 EVO 500GB", healthNote: "System", bytes: 500e9},
	{key: `D:\`, bus: "NVMe", model: "Samsung SSD 980", healthNote: "Spiele", bytes: 1e12},
	{key: `F:\`, bus: "SATA", model: "ST8000DM004-2CX188", healthNote: "Daten 8 TB", bytes: 8e12, rotating: true},
	{key: `G:\`, bus: "USB", conn: "USB 3.0", model: "ST10000DM0004", healthNote: "Archiv", bytes: 10e12, rotating: true},
}

func inspectDisk(path string) diskInfo {
	if os.Getenv("MEDUSA_DEMODRIVES") != "" {
		for _, d := range demoDisks {
			if d.key == path {
				return d
			}
		}
	}
	if p := lxOf(path); p != nil {
		return lxInspect(p)
	}
	d := diskInfo{number: -1, key: "linux-" + filepath.VolumeName(path), health: healthUnknown}
	_, d.bytes = freeSpace(path)
	// Nur zum Vorführen unter Linux: MEDUSA_DEMOHEALTH setzt Beispielwerte.
	switch os.Getenv("MEDUSA_DEMOHEALTH") {
	case "good":
		d.health, d.bus, d.healthNote = healthGood, "SATA", "12000 Betriebsstunden. keine umgelagerten Sektoren, SMART in Ordnung"
	case "warn":
		d.health, d.bus, d.rotating, d.healthNote = healthWarn, "SATA", true, "41000 Betriebsstunden. 7 umgelagerte/schwebende Sektoren – beobachten."
	case "crit":
		d.health, d.bus, d.rotating, d.healthNote = healthCrit, "USB", true, "SMART meldet einen drohenden Ausfall – Daten sofort sichern!"
	}
	return d
}
func osInit()           {}
func keepAwake() func() { return func() {} }
func recycle(paths []string) error {
	return errors.New("nur unter Windows")
}
func openWith(string, bool) error   { return errors.New("nur unter Windows") }
func windowsShell(string) *exec.Cmd { return nil }

func fileMeta(fi os.FileInfo) (hidden, system, readonly bool, created time.Time) {
	return false, false, false, time.Time{}
}

type sendItem struct{ name, target string }

func sendToEntries() []sendItem        { return nil }
func sendToRun(string, []string) error { return errors.New("nur unter Windows") }
func mapiSend([]string) error          { return errors.New("nur unter Windows") }

func spinDrive(string) error { return errors.New("nur unter Windows") }

func getAttr(path string) (ro, hidden, system bool, err error) {
	st, err := os.Lstat(path)
	if err != nil {
		return false, false, false, err
	}
	return st.Mode()&0o200 == 0, false, false, nil
}
func setAttr(path string, ro, _, _ bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	m := st.Mode()
	if ro {
		m &^= 0o222
	} else {
		m |= 0o200
	}
	return os.Chmod(path, m)
}
func writable(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&0o200 != 0
}

func driveKind(string) string { return "Fest" }

func diskPower(int) (powerState, error) { return 0, errNoPower }
func diskOps(int) (int64, bool, bool)   { return 0, false, false }

func awakeRaw(string, int) (time.Duration, bool) { return 0, false }

func backgroundIO() {}
func foregroundIO() {}

func isDisk(root string) bool { return true }

func isLocalDisk(root string) bool { return true }

// measureAccess: unter Linux nur nachgestellt (MEDUSA_DEMOACCESS in ms).
func measureAccess(string) (float64, bool) {
	ms, _ := strconv.ParseFloat(os.Getenv("MEDUSA_DEMOACCESS"), 64)
	return ms, ms > 0
}

func isVault(string) bool { return false }

func volumeAt(string) (disk int, off int64, ok bool) { return 0, 0, false }

func isUnknownFS(error) bool { return false }
