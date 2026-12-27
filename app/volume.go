package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Was das Dateisystem am Ziel aushält. Alte Formate wie FAT16, FAT32 und UDF haben
// Grenzen, die Windows erst mitten im Kopieren und mit irreführenden Meldungen nennt.

type volLimit struct {
	fs      string // wie Windows es nennt: NTFS, FAT, FAT32, exFAT, UDF, "" = unbekannt
	name    int    // längster Name in Zeichen
	file    int64  // größte Datei, 0 = keine Grenze
	total   int64  // Größe der Partition, 0 = unbekannt
	cluster int64  // so viel belegt schon eine winzige Datei
	fat     bool   // Zeiten in Ortszeit und auf 2 s genau, Hauptordner begrenzt
}

const fatFile = 4<<30 - 1

var (
	errTooBig  = errors.New("Datei zu groß für dieses Laufwerk")
	errDirFull = errors.New("Ordner ist voll")
)

func newVolLimit(fs string, name int, cluster int64) volLimit {
	v := volLimit{fs: fs, name: maxName, cluster: cluster}
	if name > 0 {
		v.name = min(name, maxName)
	}
	switch strings.ToUpper(fs) {
	case "FAT", "FAT12", "FAT16", "FAT32":
		v.fat, v.file = true, fatFile
	}
	return v
}

// title: Windows sagt zu FAT12 und FAT16 nur „FAT“. Den Unterschied macht allein die
// Zahl der Einheiten.
func (v volLimit) title() string {
	if v.fs == "FAT" {
		if v.total > 0 && v.cluster > 0 && v.total/v.cluster < 4085 {
			return "FAT12"
		}
		return "FAT16"
	}
	return v.fs
}

// nameMax: UDF speichert Namen mit Zeichen außerhalb von Latin-1 doppelt so breit.
func (v volLimit) nameMax(name string) int {
	if v.fs == "UDF" && strings.ContainsFunc(name, func(r rune) bool { return r > 0xFF }) {
		return min(v.name, 127)
	}
	return v.name
}

var vols struct {
	sync.Mutex
	m map[string]volSeen
}

type volSeen struct {
	volLimit
	at time.Time
}

// volOf: die Grenzen des Laufwerks, auf dem path liegt. Eine Weile gemerkt, unter
// demselben Buchstaben kann später ein anderer Stick stecken.
func volOf(path string) volLimit {
	if path == "" || isDevicePath(path) {
		return newVolLimit("", 0, 0)
	}
	if lxIs(path) {
		return newVolLimit("Linux", 0, 0)
	}
	key := volKey(path)
	vols.Lock()
	s, ok := vols.m[key]
	vols.Unlock()
	if ok && time.Since(s.at) < 10*time.Second {
		return s.volLimit
	}
	v := readVolume(key)
	_, v.total = freeSpace(key)
	vols.Lock()
	if vols.m == nil {
		vols.m = map[string]volSeen{}
	}
	vols.m[key] = volSeen{v, time.Now()}
	vols.Unlock()
	return v
}

// checkSize sagt vor dem Kopieren, ob die Datei zu groß ist. Windows meldet sonst nach
// 4 GB „Platte voll“.
func checkSize(f *fileItem) error {
	v := volOf(f.dst)
	switch {
	case v.total > 0 && f.size > v.total:
		return fmt.Errorf("%w: %s, die ganze Partition hat nur %s", errTooBig, human(f.size), human(v.total))
	case v.file > 0 && f.size > v.file:
		t := fmt.Errorf("%w: %s, %s erlaubt höchstens 4 GB je Datei", errTooBig, human(f.size), v.title())
		if q := volOf(f.src); q.fs != "" && q.file == 0 {
			t = fmt.Errorf("%w, die Quelle (%s) mehr", t, q.title())
		}
		return t
	}
	return nil
}

// dirFull erkennt den vollen Ordner: Der Platz reicht, trotzdem geht kein Eintrag mehr.
func dirFull(path string, size int64, err error) error {
	if err == nil || !isCannotMake(err) && !isDiskFull(err) {
		return err
	}
	v := volOf(path)
	if free, _ := freeSpace(filepath.Dir(path)); !v.fat || free < size+4*max(v.cluster, 1<<15) {
		return err
	}
	if up := filepath.Dir(path); filepath.Dir(up) == up || volKey(path) == filepath.Clean(up) {
		return fmt.Errorf("%w: Der Hauptordner von %s fasst nur wenige hundert Einträge, lange Namen zählen mehrfach. Lege am Ziel einen Unterordner an und kopiere dorthin", errDirFull, v.title())
	}
	return fmt.Errorf("%w: %s erlaubt höchstens 65.000 Einträge je Ordner, lange Namen zählen mehrfach", errDirFull, v.title())
}

var fatEpoch = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// sameTime: gleich alt, soweit das Dateisystem es ausdrücken kann. FAT speichert
// Ortszeit: Nach der Zeitumstellung zeigt Windows alle Dateien um genau eine Stunde
// verschoben an. Älter als 1980 kann FAT nicht.
func sameTime(it *fileItem, have time.Time) bool {
	d := it.mtime.Sub(have).Abs()
	if d <= 2*time.Second {
		return true
	}
	hour := (d - time.Hour).Abs() <= 2*time.Second
	old := it.mtime.Before(fatEpoch.Add(24*time.Hour)) && have.Sub(fatEpoch).Abs() < 72*time.Hour
	return (hour || old) && (volOf(it.dst).fat || volOf(it.src).fat)
}

// onDisk: So viel Platz brauchen die Dateien am Ziel wirklich.
func (p *plan) onDisk(cluster int64) (n int64) {
	if cluster <= 0 {
		return p.bytes
	}
	for i := range p.files {
		n += (p.files[i].size + cluster - 1) / cluster * cluster
	}
	return n
}

// volumeInfo: Zeilen für das Kopierfenster.
func (p *plan) volumeInfo(dst string) (out []string) {
	v := volOf(dst)
	big, huge := 0, 0
	for i := range p.files {
		if n := p.files[i].size; v.total > 0 && n > v.total {
			huge++
		} else if v.file > 0 && n > v.file {
			big++
		}
	}
	if v.file > 0 {
		out = append(out, fmt.Sprintf("Das Ziel ist mit %s formatiert: höchstens 4 GB je Datei", v.title()))
	}
	if big > 0 {
		out = append(out, fmt.Sprintf("!Zu groß für %s: %d Dateien über 4 GB. Sie werden ausgelassen.", v.title(), big))
	}
	if huge > 0 {
		out = append(out, fmt.Sprintf("!Größer als die ganze Partition (%s): %d Dateien. Sie werden ausgelassen.", human(v.total), huge))
	}
	deep := 0
	for i := range p.files {
		if p.files[i].deep() {
			deep++
		}
	}
	if deep > 0 {
		out = append(out, fmt.Sprintf("!%d Dateien: zu lang wegen tieferer Ordnerstruktur am Ziel.", deep), "!Am Ende kommt eine Liste: kürzen oder auslassen.")
	}
	if free, total := freeSpace(dst); total > 0 {
		need := p.onDisk(v.cluster)
		if p.bytes > free {
			out = append(out, fmt.Sprintf("!ACHTUNG: nur %s frei. Der Platz reicht nicht!", human(free)))
		} else if need > free {
			out = append(out, fmt.Sprintf("!ACHTUNG: nur %s frei, gebraucht werden %s: Hier belegt jede Datei mindestens %s", human(free), human(need), human(v.cluster)))
		}
	}
	return out
}

func mkdirAll(dir string) error {
	return dirFull(dir, 0, os.MkdirAll(lp(dir), 0o777))
}

const ramDisk = "RAM-Disk"

// isRamName: Verrät der Name des Treibers, des Modells oder des Laufwerks eine RAM-Disk?
// Die meisten Programme melden sich bei Windows als gewöhnliche Festplatte.
func isRamName(device, model, label string) bool {
	device = strings.ToLower(device)
	if strings.HasPrefix(device, `\device\`) && (strings.Contains(device, "imdisk") || strings.Contains(device, "ram")) {
		return true
	}
	for _, s := range []string{model, label} {
		s = strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.ToLower(s))
		if strings.Contains(s, "ramdisk") || strings.Contains(s, "ramdrive") {
			return true
		}
	}
	return false
}
