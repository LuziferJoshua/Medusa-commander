package app

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Treiber beim Sortieren: Ordner mit Treiberpaketen als Ganzes, einzelne Setup-Dateien und
// das, was in einem Windows eingerichtet ist. Für alte Rechner findet man oft nichts mehr.

const (
	kindDrv = "Treiber"
	drvTool = "Treiber installieren.cmd"
	drvPS   = "Medusa-Treiber.ps1"
)

//go:embed treiber.ps1
var drvScript string

var (
	// So heißt eine Setup-Datei mit einem Treiber.
	drvWords = regexp.MustCompile(`(^|[^a-z])(driver|treiber|drv|whql|dch|chipsatz|chipset|geforce|adrenalin|catalyst)`)
	drvFiles = setOf(".exe", ".msi", ".zip", ".7z", ".rar", ".cab")
	// Unterordner eines Treibers, deren Name allein nichts sagt.
	drvPlain = regexp.MustCompile(`^(x64|x86|x32|amd64|arm64|i386|ia64|win.*|w(7|8|10|11).*|(32|64)[ _-]?bit|drivers?|treiber|disk1|inf|whql|production)$`)
)

func isDriverFile(name string) bool {
	l := strings.ToLower(name)
	return drvFiles[filepath.Ext(l)] && drvWords.MatchString(l)
}

// isDriverDir: Ist path ein Treiberpaket? Es zählt auch, wenn die Dateien erst in
// Unterordnern wie x64 oder Win10 liegen.
func isDriverDir(path string, names []string, deep int) bool {
	l := strings.ToLower(filepath.Base(path))
	if mediaDowns[l] || l == "desktop" || l == "schreibtisch" || isDriveRoot(path) {
		return false
	}
	inf, more := false, false
	for _, n := range names {
		x := strings.ToLower(filepath.Ext(n))
		inf, more = inf || x == ".inf" && !strings.EqualFold(n, "autorun.inf"), more || x == ".sys" || x == ".cat"
	}
	if inf && more {
		return true
	}
	return deep > 0 && slices.ContainsFunc(names, func(n string) bool {
		if !drvPlain.MatchString(strings.ToLower(n)) {
			return false
		}
		p := filepath.Join(path, n)
		return isDriverDir(p, dirNames(p), deep-1)
	})
}

// drvClass: So heißen die Gerätearten von Windows hier.
var drvClass = map[string]string{"net": "Netzwerk", "display": "Grafik", "media": "Audio", "audioprocessingobject": "Audio", "printer": "Drucker", "usb": "USB", "usbdevice": "USB",
	"hdc": "Laufwerke", "scsiadapter": "Laufwerke", "diskdrive": "Laufwerke", "system": "Chipsatz und System", "bluetooth": "Bluetooth", "image": "Kamera und Scanner", "camera": "Kamera und Scanner",
	"mouse": "Maus und Tastatur", "keyboard": "Maus und Tastatur", "hidclass": "Maus und Tastatur", "monitor": "Monitor", "ports": "Anschlüsse", "firmware": "Firmware",
	"extension": "Erweiterungen", "softwarecomponent": "Erweiterungen"}

// infInfo liest Geräteart, Hersteller und Version aus einer .inf-Datei.
func infInfo(path string) (class, maker, version string) {
	class = "Andere"
	f, err := rdOpen(path)
	if err != nil {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	f.Close()
	text := ""
	if len(b) > 1 && b[0] == 0xFF && b[1] == 0xFE {
		u := make([]uint16, len(b)/2-1)
		for i := range u {
			u[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
		}
		text = string(utf16.Decode(u))
	} else if utf8.Valid(b) {
		text = strings.TrimPrefix(string(b), "\uFEFF")
	} else {
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		text = string(r)
	}
	sect, vals, names := "", map[string]string{}, map[string]string{}
	for l := range strings.Lines(text) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			sect = strings.ToLower(strings.Trim(strings.SplitN(l, "]", 2)[0], "[ "))
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.HasPrefix(l, ";") || sect != "version" && sect != "strings" {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if v = strings.TrimSpace(v); strings.HasPrefix(v, `"`) {
			v, _, _ = strings.Cut(v[1:], `"`)
		} else {
			v, _, _ = strings.Cut(v, ";")
		}
		if m := vals; sect == "strings" {
			names[k] = strings.TrimSpace(v)
		} else {
			m[k] = strings.TrimSpace(v)
		}
	}
	get := func(k string) string {
		v := vals[k]
		if n := strings.Trim(v, "%"); n != v {
			v = names[strings.ToLower(n)]
		}
		return v
	}
	if c := get("class"); c != "" {
		if class = drvClass[strings.ToLower(c)]; class == "" {
			class = c
		}
	}
	if _, v, ok := strings.Cut(get("driverver"), ","); ok {
		version = strings.TrimSpace(v)
	}
	return class, get("provider"), version
}

// winSystems nennt die Windows-Ordner in der Auswahl. Sie zählen nur, wenn das ganze
// Laufwerk oder der Ordner selbst ausgewählt ist.
func winSystems(src []source) (out []string) {
	for _, s := range src {
		p := filepath.Clean(s.path)
		for _, w := range []string{p, filepath.Join(p, "Windows"), filepath.Join(p, "Windows.old", "Windows")} {
			if !slices.ContainsFunc(out, func(o string) bool { return samePath(o, w) }) && exists(filepath.Join(w, "System32", "DriverStore", "FileRepository")) {
				out = append(out, w)
			}
		}
	}
	return out
}

// drvHome: der Ordner für die Treiber aus diesem Windows. Jeder Rechner bekommt seinen.
func drvHome(win string) string {
	if d := os.Getenv("SystemRoot"); d != "" && samePath(d, win) {
		if n, err := os.Hostname(); err == nil && n != "" {
			return "Rechner " + sanitizeName(n)
		}
	}
	root := filepath.Dir(win)
	n := strings.Trim(filepath.VolumeName(root), `:\`)
	if n == "" || !isDriveRoot(root) {
		n = filepath.Base(root)
	}
	return "Windows von " + sanitizeName(n)
}

// winDrivers sammelt die nachträglich eingerichteten Treiber aus einem Windows. Was Windows
// selbst mitbringt, liegt unter demselben Namen in Windows\INF; fremde heißen dort oem1.inf.
func winDrivers(win string, stop func() bool, tell, bad func(string)) (out []*sortSet, err error) {
	own := map[string]bool{}
	for _, n := range dirNames(filepath.Join(win, "INF")) {
		own[strings.ToLower(n)] = true
	}
	store := filepath.Join(win, "System32", "DriverStore", "FileRepository")
	if len(own) == 0 {
		bad(filepath.Join(win, "INF"))
		return nil, nil
	}
	home := drvHome(win)
	names := dirNames(store)
	slices.Sort(names)
	for _, n := range names {
		inf, _, ok := strings.Cut(strings.ToLower(n), ".inf_")
		if !ok || own[inf+".inf"] {
			continue
		}
		if stop() {
			return nil, errCancelled
		}
		dir := filepath.Join(store, n)
		tell(dir)
		s, err := wholeDir(kindDrv, dir, dir, stop, bad)
		if err != nil {
			return nil, err
		}
		if len(s.parts) == 0 {
			continue
		}
		class, maker, version := infInfo(filepath.Join(dir, inf+".inf"))
		s.sub = filepath.Join(home, sanitizeName(class))
		s.name = strings.Join(slices.DeleteFunc([]string{maker, inf, version}, func(x string) bool { return x == "" }), " ")
		if r := []rune(s.name); len(r) > 60 {
			s.name = string(r[:60])
		}
		out = append(out, s)
	}
	return out, nil
}

// putDrvTool legt den Installer zu den Treibern: in den Ordner für alle und in den jedes Rechners.
func putDrvTool(target string, p *plan) error {
	root := filepath.Join(target, kindDrv)
	dirs := map[string]bool{}
	for _, f := range p.files {
		if !isInside(f.dst, root) {
			continue
		}
		dirs[root] = true
		if rel, err := filepath.Rel(root, f.dst); err == nil {
			if d := strings.Split(rel, string(filepath.Separator)); len(d) > 2 && (strings.HasPrefix(d[0], "Rechner ") || strings.HasPrefix(d[0], "Windows von ")) {
				dirs[filepath.Join(root, d[0])] = true
			}
		}
	}
	var all error
	for d := range dirs {
		if lxIs(d) { // auf einer Linux-Partition nützt er nichts
			continue
		}
		err := fsMkdirAll(d)
		for name, text := range map[string]string{
			drvTool: "@echo off\r\npowershell -NoProfile -ExecutionPolicy Bypass -File \"%~dp0" + drvPS + "\"\r\nif errorlevel 1 pause\r\n",
			drvPS:   "\uFEFF" + strings.ReplaceAll(strings.ReplaceAll(drvScript, "\r\n", "\n"), "\n", "\r\n"), // mit Kennung, sonst liest PowerShell keine Umlaute
		} {
			if err == nil {
				err = os.WriteFile(lp(filepath.Join(d, name)), []byte(text), 0o644)
			}
		}
		all = errors.Join(all, err)
	}
	return all
}
