package app

import (
	"encoding/gob"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hintergrund-Index: Nach dem Programmstart werden alle festen Laufwerke und
// USB-Laufwerke einmal nach Bildern, Videos, Audios und Dokumenten durchsucht –
// das Systemlaufwerk zuerst. Die Sammelansichten (★ Bilder …) stehen dann
// sofort da. Der Index wird gespeichert (beim nächsten Start sofort verfügbar)
// und im Hintergrund aktuell gehalten. Läuft ein Kopierauftrag, pausiert die
// Suche; auf Windows läuft sie mit Hintergrund-Priorität für die Festplatte.
// Abschaltbar im Medusa-Menü.

const (
	kImg = 1 << iota
	kVid
	kAud
	kDoc
	kPdf
	kArc
	kAll = kImg | kVid | kAud | kDoc | kPdf | kArc

	// idxRules: Stand der Suchregeln. Ändern sie sich, ein weiteres Bit setzen –
	// ältere gespeicherte Listen werden dann neu gesucht.
	idxRules = kAll | 1<<7
)

var kindBit = map[string]uint8{"img": kImg, "vid": kVid, "aud": kAud, "doc": kDoc, "pdf": kPdf, "arc": kArc}

func kindOf(name string) uint8 {
	ext := strings.ToLower(filepath.Ext(name))
	var k uint8
	for id, b := range kindBit {
		if aggExt[id][ext] {
			k |= b
		}
	}
	return k
}

type idxFile struct {
	Rel   string // relativ zur Laufwerkswurzel
	Size  int64
	Mod   int64 // UnixNano
	Kind  uint8
	Flags uint8 // 1 versteckt, 2 System, 4 schreibgeschützt
}

type driveIdx struct {
	Root, Label string
	Total       int64
	When        time.Time
	Files       []idxFile
	Kinds       uint8 // welche Arten gesucht wurden (alte Indizes kennen nicht alle)
}

var (
	idxMu      sync.Mutex
	idxDrives  = map[string]*driveIdx{} // Wurzel (Großbuchstaben) -> Index
	idxForce   = map[string]bool{}      // Strg+R: Laufwerk ganz neu durchsuchen
	idxWant    = make(chan string, 16)  // Bitte um baldige Auffrischung
	idxChanged atomic.Bool              // neuer Stand: offene Sammelansichten auffrischen
	idxOff     atomic.Bool              // im Menü abgeschaltet
	idxRunning atomic.Bool
)

func idxKey(root string) string { return strings.ToUpper(filepath.Clean(root)) }

// volumeRoot: Laufwerkswurzel eines Pfads (C:\ bzw. / außerhalb von Windows).
func volumeRoot(path string) string {
	if lxIs(path) {
		return lxRoot(path)
	}
	if v := filepath.VolumeName(path); v != "" {
		return v + string(filepath.Separator)
	}
	return string(filepath.Separator)
}

func idxDir() string { return filepath.Join(appDir(), "index") }

func idxFileName(root string) string {
	n := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, root)
	return filepath.Join(idxDir(), n+".gob")
}

func indexRequest(root string) {
	if idxOff.Load() {
		return
	}
	select {
	case idxWant <- root:
	default:
	}
}

// indexLookup: Treffer aus dem Index (ok=false: kein brauchbarer Index).
// wide = ganzes Laufwerk, sonst nur unter root (Benutzerordner).
func indexLookup(root, id string, wide bool) ([]entry, bool) {
	if idxOff.Load() {
		return nil, false
	}
	vol := volumeRoot(root)
	idxMu.Lock()
	d := idxDrives[idxKey(vol)]
	idxMu.Unlock()
	if d == nil {
		return nil, false
	}
	prefix := ""
	if !wide {
		prefix = strings.ToLower(strings.TrimPrefix(filepath.Clean(root), filepath.Clean(vol)))
		prefix = strings.TrimPrefix(prefix, string(filepath.Separator))
		if prefix != "" {
			prefix += string(filepath.Separator)
		}
	}
	return idxEntries(d.Files, vol, id, prefix), true
}

// idxEntries: die Dateien einer Art, root ist der Ordner, auf den sich Rel bezieht.
func idxEntries(files []idxFile, root, id, prefix string) (out []entry) {
	bit := kindBit[id]
	for _, f := range files {
		if f.Kind&bit == 0 || prefix != "" && !strings.HasPrefix(strings.ToLower(f.Rel), prefix) {
			continue
		}
		out = append(out, entry{name: filepath.Base(f.Rel), size: f.Size, mtime: time.Unix(0, f.Mod),
			path: filepath.Join(root, f.Rel), hidden: f.Flags&1 != 0, system: f.Flags&2 != 0, readonly: f.Flags&4 != 0})
	}
	return out
}

// indexDrivesNow: die Laufwerke für den Index – Systemlaufwerk zuerst, dann
// die übrigen festen und USB-Laufwerke in Buchstabenfolge, zuletzt die
// Netzlaufwerke (sie können hängen). CDs nur auf Wunsch, sonst laufen sie ständig.
func indexDrivesNow() []driveInfo {
	var out []driveInfo
	for _, d := range quietDrives() {
		if (d.kind == "Fest" || d.kind == "Wechsel" || d.kind == ramDisk || d.kind == "Netz") && filepath.VolumeName(d.root) != "" || lxIs(d.root) && d.free+d.total > 0 && lxReadable(d.root) {
			out = append(out, d)
		}
	}
	sys := strings.ToUpper(os.Getenv("SystemDrive"))
	slices.SortStableFunc(out, func(a, b driveInfo) int {
		as, bs := sys != "" && strings.HasPrefix(strings.ToUpper(a.root), sys), sys != "" && strings.HasPrefix(strings.ToUpper(b.root), sys)
		switch {
		case as && !bs:
			return -1
		case bs && !as:
			return 1
		}
		if an, bn := a.kind == "Netz", b.kind == "Netz"; an != bn {
			if bn {
				return -1
			}
			return 1
		}
		return strings.Compare(a.root, b.root)
	})
	return out
}

// idxDue: Soll das Laufwerk jetzt von selbst durchsucht werden? Eines, das sich nicht
// lesen ließ (fremde Partition, kaputt), erst nach Stunden wieder, sonst liefe die
// Platte dafür jede Minute an.
func idxDue(d driveInfo) bool {
	idxMu.Lock()
	force := idxForce[idxKey(d.root)]
	bad, failed := idxFailed[idxKey(d.root)]
	idxMu.Unlock()
	if force {
		return true
	}
	if cur := idxHave(d); cur != nil {
		return idxOld(d, cur.When, 30*time.Minute, 3*time.Hour)
	}
	return !failed || bad.what != idxWhat(d) || time.Since(bad.at) > 3*time.Hour
}

// startIndexer läuft einmal je Programmstart im Hintergrund.
func (a *app) startIndexer() {
	idxOff.Store(a.cfg.NoIndex)
	if !idxRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		backgroundIO() // Windows: Festplatten-Hintergrundpriorität für diesen Thread
		// gespeicherte Indizes laden (nur wenn Name und Größe des Laufwerks passen)
		for _, d := range indexDrivesNow() {
			idxHave(d)
		}
		time.Sleep(8 * time.Second) // Programmstart nicht ausbremsen
		for n := 0; startOpen.Load() > 0 && n < 600; n++ {
			time.Sleep(time.Second)
		}
		for {
			if !idxOff.Load() {
				for _, d := range indexDrivesNow() {
					if idxDue(d) {
						a.indexScan(d)
					}
					if idxOff.Load() {
						break
					}
				}
			}
			// warten: auf eine Bitte (Sammelansicht geöffnet, Datei geändert) oder 1 Minute
			select {
			case root := <-idxWant:
				time.Sleep(1500 * time.Millisecond) // mehrere Bitten zusammenfassen
				for len(idxWant) > 0 {
					<-idxWant
				}
				if idxOff.Load() {
					continue
				}
				for _, d := range indexDrivesNow() {
					if strings.EqualFold(volumeRoot(root), d.root) {
						idxMu.Lock()
						force := idxForce[idxKey(d.root)]
						idxMu.Unlock()
						if cur := idxHave(d); cur == nil || force || idxOld(d, cur.When, 2*time.Minute, 30*time.Minute) {
							a.indexScan(d)
						}
					}
				}
			case <-time.After(time.Minute):
			}
		}
	}()
}

var idxMedias sync.Map // Laufwerk → „HDD“, „SSD“ …

// idxMedia: Was für eine Platte das ist, ändert sich nicht. Jede Minute nach ihrem
// Zustand zu fragen, würde sie wecken.
func idxMedia(d driveInfo) string {
	key := d.root + idxWhat(d)
	if m, ok := idxMedias.Load(key); ok {
		return m.(string)
	}
	m := inspectDisk(d.root).media()
	idxMedias.Store(key, m)
	return m
}

// idxOld: Muss das Laufwerk neu durchsucht werden? Was Medusa selbst ändert, ist
// nachgetragen, es geht nur um andere Programme. Eine mechanische Platte wird
// dafür seltener bewegt.
func idxOld(d driveInfo, at time.Time, ssd, hdd time.Duration) bool {
	age := time.Since(at)
	return age > ssd && (age > hdd || d.kind != "Netz" && idxMedia(d) != "HDD")
}

func idxEntry(root, full string, de fs.DirEntry) (f idxFile, ok bool) {
	k := kindOf(de.Name())
	if k == 0 {
		return f, false
	}
	info, err := de.Info()
	if err != nil {
		return f, false
	}
	h, s, ro, _ := fileMeta(info)
	if sysFile(de.Name(), s) {
		return f, false
	}
	var fl uint8
	if h {
		fl |= 1
	}
	if s {
		fl |= 2
	}
	if ro {
		fl |= 4
	}
	return idxFile{Rel: strings.TrimPrefix(strings.TrimPrefix(full, root), string(filepath.Separator)),
		Size: info.Size(), Mod: info.ModTime().UnixNano(), Kind: k, Flags: fl}, true
}

func (di *driveIdx) save() {
	name := idxFileName(di.Root)
	os.MkdirAll(idxDir(), 0o755)
	if f, err := os.Create(name + ".tmp"); err == nil {
		err := gob.NewEncoder(f).Encode(di)
		f.Close()
		if err == nil {
			os.Rename(name+".tmp", name)
		}
	}
}

// indexSetOff schaltet den Index ab (und löscht den gespeicherten) bzw. an.
func (a *app) indexSetOff(off bool) {
	idxOff.Store(off)
	if off {
		idxMu.Lock()
		idxDrives = map[string]*driveIdx{}
		idxForce = map[string]bool{}
		idxRuns = map[string]*idxRun{}
		idxFailed = map[string]idxFail{}
		idxScans, idxLate = 0, nil
		idxMu.Unlock()
		os.RemoveAll(idxDir())
		return
	}
	a.startIndexer()
	indexRequest(volumeRoot(os.Getenv("SystemDrive") + string(filepath.Separator)))
}

func dbgIndex(format string, args ...any) { dbg(format, args...) }
