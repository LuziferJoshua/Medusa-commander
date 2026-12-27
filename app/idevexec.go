package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Apple-Bridge: iPhones/iPads über libimobiledevice (idevice_id, ideviceinfo,
// afcclient, idevicebackup2). So kommt Medusa ohne Jailbreak an Fotos/Videos
// (AFC-Medienpartition) und kann ein komplettes Geräte-Backup ziehen –
// plattformübergreifend (Windows/Mac/Linux). Für Tests zeigt MEDUSA_IDEVDIR auf
// einen Ordner mit Mock-Tools.
func idevExe(tool string) string {
	if d := os.Getenv("MEDUSA_IDEVDIR"); d != "" {
		return filepath.Join(d, tool) // Mock/Tests
	}
	name := tool
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, c := range []string{
			filepath.Join(dir, "imobiledevice", name),
			filepath.Join(dir, name),
		} {
			if st, e := os.Stat(c); e == nil && !st.IsDir() {
				return c
			}
		}
	}
	return tool // aus dem PATH
}

func idevRun(tool string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, idevExe(tool), args...)
	hideCmd(cmd)
	out, err := cmd.Output()
	return string(out), err
}

var (
	idevMu         sync.Mutex
	idevDevCache   []driveInfo
	idevDevAt      time.Time
	idevRefreshing bool
	idevListCache  = map[string]adbCacheEntry{}
)

// idevDevices: nicht-blockierend; Cache + Hintergrund-Aktualisierung.
func idevDevices() []driveInfo {
	idevMu.Lock()
	d, fresh, busy := idevDevCache, time.Since(idevDevAt) < 6*time.Second, idevRefreshing
	if !fresh && !busy {
		idevRefreshing = true
		go idevEnumerate()
	}
	idevMu.Unlock()
	return d
}

// idevWanted: Steckt überhaupt etwas von Apple am USB? nil = nicht bekannt.
func idevWanted(nodes []usbNode) bool {
	return len(nodes) == 0 || slices.ContainsFunc(nodes, func(n usbNode) bool { return strings.Contains(strings.ToUpper(n.id), "VID_05AC") })
}

func idevEnumerate() {
	out, err := "", errors.New("kein Gerät von Apple")
	if idevWanted(adbNodes()) { // sonst bei jeder Runde ein Programm starten?
		out, err = idevRun("idevice_id", "-l")
	}
	var devs []driveInfo
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			udid := strings.TrimSpace(line)
			if udid == "" {
				continue
			}
			name := strings.TrimSpace(firstLine(mustRun("ideviceinfo", "-u", udid, "-k", "DeviceName")))
			if name == "" {
				name = "Apple-Gerät"
			}
			tot, free := idevCapacity(udid)
			devs = append(devs, driveInfo{root: idevPrefix + udid + "/",
				label: name + " (Apple)", kind: "APPLE", total: tot, free: free})
		}
	}
	idevMu.Lock()
	idevDevCache, idevDevAt, idevRefreshing = devs, time.Now(), false
	idevMu.Unlock()
}

func mustRun(tool string, args ...string) string { out, _ := idevRun(tool, args...); return out }

// idevCapacity liest Gesamt-/freien Speicher (Bytes) via ideviceinfo.
func idevCapacity(udid string) (total, free int64) {
	total, _ = strconv.ParseInt(strings.TrimSpace(firstLine(mustRun("ideviceinfo", "-u", udid, "-q", "com.apple.disk_usage", "-k", "TotalDiskCapacity"))), 10, 64)
	free, _ = strconv.ParseInt(strings.TrimSpace(firstLine(mustRun("ideviceinfo", "-u", udid, "-q", "com.apple.disk_usage", "-k", "TotalDataAvailable"))), 10, 64)
	return
}
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// idevListReal listet einen AFC-Ordner (afcclient ls -l) und cacht das Ergebnis.
// Erwartetes Zeilenformat (Tab-getrennt):  typ \t groesse \t YYYY-MM-DD HH:MM \t name
// (typ: d=Ordner, f=Datei). Weicht ein echtes afcclient davon ab, wird der
// Parser nach dem ersten Test am Gerät angepasst – wie beim ADB-ls.
func idevListReal(path string) ([]mtpEntry, error) {
	idevMu.Lock()
	if c, ok := idevListCache[path]; ok && time.Since(c.at) < 15*time.Second {
		l := c.list
		idevMu.Unlock()
		return l, nil
	}
	idevMu.Unlock()

	udid, afc := idevUDID(path), idevAfcPath(path)
	out, err := idevRun("afcclient", "-u", udid, "ls", "-l", afc)
	if err != nil {
		return nil, err
	}
	list := parseAfc(out)
	idevMu.Lock()
	if len(idevListCache) > 200 {
		idevListCache = map[string]adbCacheEntry{}
	}
	idevListCache[path] = adbCacheEntry{time.Now(), list}
	idevMu.Unlock()
	return list, nil
}

func parseAfc(out string) []mtpEntry {
	var res []mtpEntry
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		f := strings.SplitN(line, "\t", 4)
		if len(f) < 4 {
			continue
		}
		name := strings.TrimSpace(f[3])
		if name == "" || name == "." || name == ".." {
			continue
		}
		dir := f[0] == "d"
		size, _ := strconv.ParseInt(strings.TrimSpace(f[1]), 10, 64)
		var mt time.Time
		if t, e := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(f[2]), time.Local); e == nil {
			mt = t
		}
		e := mtpEntry{name: name, dir: dir, mtime: mt, size: size}
		if dir {
			e.size = -1
		}
		res = append(res, e)
	}
	return res
}

func idevInvalidate(path string) {
	idevMu.Lock()
	delete(idevListCache, path)
	idevMu.Unlock()
}
