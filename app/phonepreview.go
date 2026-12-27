package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Medienvorschau vom Handy, über MTP oder USB-Debugging, aber nur, wenn der Test
// schnell genug war (previewRate). Dafür holt Medusa die eine Datei in einen
// Temp-Ordner, immer nur eine zur Zeit, und nie während einer Kopie.

const (
	pvMax  = 300 << 20 // größere Dateien nicht
	pvKeep = 12        // so viele zuletzt gezeigte bleiben liegen
)

type phonePreview struct {
	mu   sync.Mutex
	dir  string
	want string // darauf ruht gerade der Zeiger
	job  bool
	n    int
	done []pvFile
}

type pvFile struct{ key, local, err string }

var phonePv phonePreview

// file liefert die Datei am PC, sobald sie da ist. Sonst sagt note, was los ist.
func (v *phonePreview) file(path string, size int64, pull func(path, local string, stop func() bool) error) (local, note string) {
	if size > pvMax {
		return "", "Für die Vorschau vom Handy zu groß (über " + human(pvMax) + ")"
	}
	if size < 0 { // am Handy noch nicht abgefragt
		return "", "Größe der Datei noch unbekannt"
	}
	key := path + "|" + strconv.FormatInt(size, 10)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.want = key
	for _, f := range v.done {
		if f.key == key {
			return f.local, f.err
		}
	}
	if !v.job {
		v.job = true
		go v.fetch(key, path, size, pull)
	}
	return "", phoneBase(path) + " wird vom Handy geholt ..."
}

// leave: Der Zeiger ruht auf keiner Handy-Datei mehr, laufendes Holen abbrechen.
func (v *phonePreview) leave() {
	v.mu.Lock()
	v.want = ""
	v.mu.Unlock()
}

func (v *phonePreview) fetch(key, path string, size int64, pull func(path, local string, stop func() bool) error) {
	defer wake() // neu zeichnen; will der Zeiger inzwischen etwas anderes, geht es dann damit weiter
	stop := func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.want != key
	}
	local, err := v.place(path)
	if err == nil {
		err = pull(path, local, stop)
	}
	if st, e := os.Stat(lp(local)); err == nil && (e != nil || st.Size() != size) {
		err = os.ErrInvalid
	}
	gone := stop()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.job = false
	f := pvFile{key: key, local: local}
	if err != nil {
		os.RemoveAll(lp(filepath.Dir(local)))
		if gone || err == errCancelled {
			return // abgebrochen: beim nächsten Mal von vorn
		}
		f.local, f.err = "", "Vom Handy nicht lesbar"
	}
	v.done = append(v.done, f)
	if len(v.done) > pvKeep {
		if old := v.done[0].local; old != "" {
			os.RemoveAll(lp(filepath.Dir(old)))
		}
		v.done = v.done[1:]
	}
}

// place legt für die Datei einen eigenen Unterordner an, damit ihr Name bleibt.
func (v *phonePreview) place(path string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dir == "" {
		old, _ := filepath.Glob(filepath.Join(os.TempDir(), "medusa-vorschau-*"))
		for _, o := range old { // Reste nach einem Absturz
			if st, err := os.Stat(o); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
				os.RemoveAll(o)
			}
		}
		d, err := os.MkdirTemp("", "medusa-vorschau-*")
		if err != nil {
			return "", err
		}
		v.dir = d
	}
	v.n++
	sub := filepath.Join(v.dir, strconv.Itoa(v.n))
	return filepath.Join(sub, safeName(phoneBase(path))), os.Mkdir(sub, 0o777)
}

// phoneBase: der Dateiname am Ende eines Gerätepfads.
func phoneBase(path string) string { return path[strings.LastIndexAny(path, `/\`)+1:] }

// clean löscht alles beim Beenden.
func (v *phonePreview) clean() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.want = ""; v.dir != "" {
		os.RemoveAll(v.dir)
	}
	v.dir, v.done = "", nil
}

func (a *app) pullPreview(path, local string, stop func() bool) error {
	if mtpIsPath(path) { // verträgt nur einen Zugriff zur Zeit und keinen Abbruch mittendrin, außer für eine Kopie
		mtpMu.Lock()
		defer mtpMu.Unlock()
		if a.copying() || stop() {
			return errCancelled
		}
		return a.streamHeld(a.copying, func(string) {}, nil, psExe(), append(psArgs(), mtpItemJob("", path, local, "", "").script)...)
	}
	return a.streamCmdPid(func() bool { return stop() || a.copying() }, func(string) {}, nil,
		adbBin(), "-s", adbSerial(path), "pull", "-a", adbUnixPath(path), local)
}

// previewText sagt im Testergebnis, ob es damit eine Medienvorschau gibt.
func previewText(rate float64) string {
	if rate >= previewRate {
		return "Medienvorschau:  an (schnellstes Lesen " + mbs(rate) + ", nötig sind " + mbs100 + ")"
	}
	return "Medienvorschau:  aus (schnellstes Lesen " + mbs(rate) + ", nötig sind " + mbs100 + ")"
}

const mbs100 = "100 MB/s"
