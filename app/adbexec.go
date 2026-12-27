package app

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ADB-Automatik: Wenn ein Android-Gerät USB-Debugging an hat (und am PC
// freigegeben ist), greift Medusa darüber zu – voller Zugriff und zuverlässiges
// rekursives Kopieren (adb pull/push). adb selbst kann auf Linux wie Windows
// laufen; für Tests kann über MEDUSA_ADBBIN ein (Mock-)adb gesetzt werden.
// Aufruf und Absturzschutz: adbguard.go.

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var (
	adbMu         sync.Mutex
	adbDevCache   []driveInfo
	adbDevAt      time.Time
	adbRefreshing bool
	adbListCache  = map[string]adbCacheEntry{}
)

type adbCacheEntry struct {
	at   time.Time
	list []mtpEntry
}

// adbDevices: nicht-blockierend; liefert den Cache und frischt im Hintergrund.
func adbDevices() []driveInfo {
	adbMu.Lock()
	d, fresh, busy := adbDevCache, time.Since(adbDevAt) < 6*time.Second, adbRefreshing
	if !fresh && !busy && !mtpCopying.Load() && !adbCopying.Load() { // während einer Kopie das Handy nicht zusätzlich beschäftigen
		adbRefreshing = true
		go adbEnumerate()
	}
	adbMu.Unlock()
	return d
}

func adbEnumerate() {
	out, err := "", error(nil)
	if !adbIsOff() && adbWanted(adbNodes()) { // ohne Handy mit USB-Debugging bleibt adb aus
		out, err = adbRunT(adbQuick, "devices", "-l")
	}
	if err != nil && !adbIsOff() { // Aussetzer oder Pause: Das Handy ist noch da
		adbMu.Lock()
		adbDevAt, adbRefreshing = time.Now(), false
		adbMu.Unlock()
		return
	}
	var devs []driveInfo
	var waiting, ready []string
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "List of devices") {
				continue
			}
			f := strings.Fields(line)
			if len(f) >= 2 && f[1] == "unauthorized" { // angeschlossen, aber am Handy nicht bestätigt
				waiting = append(waiting, f[0])
				devs = append(devs, driveInfo{root: adbPrefix + f[0] + "/", kind: "ADB",
					label: "Handy " + f[0] + " – bitte am Handy „USB-Debugging zulassen“ antippen (ADB)"})
				continue
			}
			if len(f) < 2 || f[1] != "device" { // nur freigegebene Geräte
				continue
			}
			serial := f[0]
			ready = append(ready, serial)
			model := serial
			for _, tok := range f[2:] {
				if strings.HasPrefix(tok, "model:") {
					model = strings.ReplaceAll(strings.TrimPrefix(tok, "model:"), "_", " ")
				}
			}
			// je Speicher einen Eintrag: interner Speicher + evtl. SD-Karten
			added := false
			for _, st := range adbStoragesKnown(serial) {
				tot, free := adbCapKnown(serial, st.path)
				devs = append(devs, driveInfo{root: "adb://" + serial + st.path,
					label: model + " · " + st.name + " (ADB)", kind: "ADB", total: tot, free: free})
				added = true
			}
			if !added {
				tot, free := adbCapKnown(serial, "/sdcard")
				devs = append(devs, driveInfo{root: "adb://" + serial + "/sdcard",
					label: model + " (ADB)", kind: "ADB", total: tot, free: free})
			}
			devs = append(devs, driveInfo{root: adbPrefix + serial + "/", kind: "ADB",
				label: model + " · Stammverzeichnis / (ADB)"})
		}
	}
	if err == nil {
		adbNoteWaiting(waiting)
		adbNoteNoMtp(ready)
	}
	adbMu.Lock()
	adbDevCache, adbDevAt, adbRefreshing = devs, time.Now(), false
	adbMu.Unlock()
}

type adbStorage struct{ name, path string }

// adbStorageDF liest Gesamt-/freien Platz eines Speichers (df -P, 1K-Blöcke).
func adbStorageDF(serial, path string) (total, free int64) {
	out, err := adbRunT(adbQuick, "-s", serial, "shell", "df", "-P", shq(path))
	if err != nil {
		return 0, 0
	}
	lines := strings.Split(out, "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "Filesystem") || strings.TrimSpace(l) == "" {
			continue
		}
		f := strings.Fields(l)
		if len(f) >= 4 {
			t, _ := strconv.ParseInt(f[1], 10, 64)
			av, _ := strconv.ParseInt(f[3], 10, 64)
			if t > 0 {
				return t * 1024, av * 1024
			}
		}
	}
	return 0, 0
}

// adbStorages ermittelt die Datenträger (interner Speicher, SD-Karten).
func adbStorages(serial string) []adbStorage {
	out, err := adbRunT(adbQuick, "-s", serial, "shell", "ls", "-1", "/storage")
	var st []adbStorage
	if err == nil {
		for _, n := range strings.Split(out, "\n") {
			n = strings.TrimSpace(strings.TrimSuffix(n, "/"))
			switch n {
			case "", "self":
				continue
			case "emulated":
				st = append(st, adbStorage{"Interner Speicher", "/sdcard"})
			default:
				st = append(st, adbStorage{"SD-Karte " + n, "/storage/" + n})
			}
		}
	}
	return st
}

// Antwortet ein beschäftigtes Handy einmal zu spät, bleibt der letzte bekannte
// Stand stehen. Sonst verschwindet die Kapazität in der Anzeige und kommt wieder.
var (
	adbKnownMu  sync.Mutex
	adbKnownSt  = map[string][]adbStorage{}
	adbKnownCap = map[string][2]int64{}
)

func adbStoragesKnown(serial string) []adbStorage {
	st := adbStorages(serial)
	adbKnownMu.Lock()
	defer adbKnownMu.Unlock()
	if len(st) == 0 {
		return adbKnownSt[serial]
	}
	adbKnownSt[serial] = st
	return st
}

func adbCapKnown(serial, path string) (total, free int64) {
	total, free = adbStorageDF(serial, path)
	adbKnownMu.Lock()
	defer adbKnownMu.Unlock()
	if total == 0 {
		c := adbKnownCap[serial+path]
		return c[0], c[1]
	}
	adbKnownCap[serial+path] = [2]int64{total, free}
	return total, free
}

// adbListReal listet einen Ordner (adb shell ls -Al) und cacht das Ergebnis.
func adbListReal(path string) ([]mtpEntry, error) {
	adbMu.Lock()
	if c, ok := adbListCache[path]; ok && time.Since(c.at) < 15*time.Second {
		l := c.list
		adbMu.Unlock()
		return l, nil
	}
	adbMu.Unlock()

	serial, unix := adbSerial(path), adbUnixPath(path)
	// Schrägstrich am Ende: Verknüpfungen wie /sdcard öffnen statt nur anzeigen.
	// Danach die Verknüpfungen, die auf Ordner zeigen (z. B. /etc, /sdcard).
	dir := shq(strings.TrimRight(unix, "/") + "/")
	out, err := adbRun("-s", serial, "shell", "ls -Al "+dir+"; echo @@; cd "+dir+` && for f in * .*; do [ -L "$f" ] && [ -d "$f" ] && echo "$f"; done; echo @@`)
	if err != nil && out == "" {
		return nil, err
	}
	parts := strings.Split(out, "@@")
	list := parseLs(parts[0])
	if len(parts) > 1 {
		links := map[string]bool{}
		for _, l := range strings.Split(parts[1], "\n") {
			links[strings.TrimSpace(l)] = true
		}
		for i := range list {
			if links[list[i].name] {
				list[i].dir, list[i].size = true, -1
			}
		}
	}
	if len(list) == 0 { // leer oder kein Zugriff? ls selbst sagt es
		if _, e := adbRun("-s", serial, "shell", "ls "+dir+" >/dev/null"); e != nil {
			return nil, errAdbDenied
		}
	}
	adbMu.Lock()
	if len(adbListCache) > 200 {
		adbListCache = map[string]adbCacheEntry{}
	}
	adbListCache[path] = adbCacheEntry{time.Now(), list}
	adbMu.Unlock()
	return list, nil
}

var errAdbDenied = errors.New("kein Zugriff")

// adbExplain macht aus ADB-Fehlern eine verständliche Meldung.
func adbExplain(path string, err error) error {
	serial := adbSerial(path)
	for _, s := range adbDeviceStates() {
		if s.serial == serial && s.state == "unauthorized" {
			return errors.New("Das Handy hat diesen PC noch nicht freigegeben.\nBitte am Handy entsperren und „USB-Debugging zulassen“ antippen.")
		}
	}
	if errors.Is(err, errAdbDenied) {
		return errors.New("Android gibt „" + adbUnixPath(path) + "“ nicht frei.\nDafür müsste das Handy gerootet sein.")
	}
	return err
}

// parseLsEntry wertet EINE "ls -Al"-Zeile aus (toybox/busybox, ISO-Datum).
func parseLsEntry(line string) (mtpEntry, bool) {
	line = strings.TrimRight(line, "\r")
	if line == "" || strings.HasPrefix(line, "total ") {
		return mtpEntry{}, false
	}
	f := strings.Fields(line)
	if len(f) > 1 && strings.Contains(f[0], "?") { // ohne Root nicht näher lesbar: nur der Name
		return mtpEntry{name: f[len(f)-1], dir: f[0][0] == 'd', size: -1}, true
	}
	if len(f) < 8 || f[0] == "" {
		return mtpEntry{}, false
	}
	perms := f[0]
	size, _ := strconv.ParseInt(f[4], 10, 64)
	var mt time.Time
	if t, e := time.ParseInLocation("2006-01-02 15:04", f[5]+" "+f[6], time.Local); e == nil {
		mt = t
	}
	name := strings.Join(f[7:], " ")
	if i := strings.Index(line, f[5]+" "+f[6]+" "); i >= 0 { // Namen genau übernehmen (doppelte Leerzeichen)
		name = line[i+len(f[5])+len(f[6])+2:]
	}
	if i := strings.Index(name, " -> "); i >= 0 {
		name = name[:i]
	}
	if name == "." || name == ".." || name == "" {
		return mtpEntry{}, false
	}
	dir := perms[0] == 'd' || (perms[0] == 'l' && size == 0)
	e := mtpEntry{name: name, dir: dir, mtime: mt, size: size}
	if dir {
		e.size = -1
	}
	return e, true
}

// parseLs wertet die Ausgabe von "ls -Al" aus.
func parseLs(out string) []mtpEntry {
	var res []mtpEntry
	for _, line := range strings.Split(out, "\n") {
		if e, ok := parseLsEntry(line); ok {
			res = append(res, e)
		}
	}
	return res
}

// adbAggregateReal: alle Dateien des Typs id unter scanRoot. Die Liste des ganzen
// Speichers (ls -AlR) gilt für alle Arten und bleibt 10 Minuten gemerkt.
func adbAggregateReal(scanRoot, id string) ([]mtpEntry, error) {
	adbTreeMu.Lock()
	defer adbTreeMu.Unlock()
	t, ok := adbTrees[scanRoot]
	if !ok || time.Since(t.at) > 10*time.Minute {
		l, err := adbTreeList(scanRoot)
		if err != nil {
			return nil, err
		}
		t.at, t.list = time.Now(), l
		if len(l) > 0 {
			adbTrees[scanRoot] = t
		}
	}
	return adbMedia(t.list, id), nil
}

var (
	adbTreeMu sync.Mutex
	adbTrees  = map[string]struct {
		at   time.Time
		list []mtpEntry
	}{}
)

// adbTreeDrop: beim nächsten Mal frisch lesen (Strg+R, etwas aufs Handy kopiert).
func adbTreeDrop() {
	adbTreeMu.Lock()
	clear(adbTrees)
	adbTreeMu.Unlock()
}

func adbTreeList(scanRoot string) ([]mtpEntry, error) {
	serial, unix := adbSerial(scanRoot), adbUnixPath(scanRoot)
	out, err := adbRun("-s", serial, "shell", "ls", "-AlR", shq(strings.TrimRight(unix, "/")+"/"))
	if err != nil && out == "" { // einzelne gesperrte Ordner stören nicht
		return nil, err
	}
	var res []mtpEntry
	cur := unix
	for _, line := range strings.Split(out, "\n") {
		l := strings.TrimRight(line, "\r")
		if strings.HasPrefix(l, "/") && strings.HasSuffix(l, ":") {
			cur = strings.ReplaceAll(strings.TrimSuffix(l, ":"), "//", "/")
			continue
		}
		if e, ok := parseLsEntry(l); ok && !e.dir {
			full := "adb://" + serial + strings.TrimRight(cur, "/") + "/" + e.name
			res = append(res, mtpEntry{name: e.name, size: e.size, mtime: e.mtime, path: full})
		}
	}
	return res, nil
}

func adbExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
