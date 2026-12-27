package app

import (
	"encoding/gob"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Eine Suche nach Mediendateien, an der beliebig viele Threads mitarbeiten: Im
// Hintergrund ist es einer mit niedriger Priorität. Öffnet der Benutzer eine
// ★-Ansicht, bevor die Suche fertig ist, steigen alle Threads mit hoher
// Priorität ein, genau dort, wo sie gerade steht.
type idxRun struct {
	seen map[uint32]bool // Ordner einer Linux-Partition, die schon dran waren
	d    driveInfo       // Laufwerk bzw. nur root = der durchsuchte Ordner
	wide bool

	mu    sync.Mutex
	cond  *sync.Cond
	todo  []string // Ordner, die noch zu lesen sind
	busy  int      // Ordner, die gerade gelesen werden
	files []idxFile
	dirs  int
	last  string
	err   error // Wurzel nicht lesbar

	start  time.Time
	boost  atomic.Bool
	done   chan struct{}
	commit sync.Once
}

func newIdxRun(d driveInfo, wide bool) *idxRun {
	r := &idxRun{d: d, wide: wide, todo: []string{d.root}, done: make(chan struct{}), start: time.Now(), seen: map[uint32]bool{2: true}} // 2 = Wurzel
	r.cond = sync.NewCond(&r.mu)
	return r
}

// work liest Ordner, bis alles gelesen ist oder stop es beendet.
func (r *idxRun) work(stop func() bool, rest func()) {
	for !stop() {
		r.mu.Lock()
		if len(r.todo) == 0 {
			if r.busy == 0 {
				r.mu.Unlock()
				return
			}
			r.cond.Wait()
			r.mu.Unlock()
			continue
		}
		dir := r.todo[len(r.todo)-1]
		r.todo = r.todo[:len(r.todo)-1]
		r.busy++
		r.last = dir
		r.mu.Unlock()

		list, err := rdDir(dir)
		var files []idxFile
		var subs []string
		for _, de := range list {
			full := filepath.Join(dir, de.Name())
			if de.IsDir() {
				if no := lxDirNo(de); no != 0 { // beschädigte Partition: nicht im Kreis laufen
					r.mu.Lock()
					again := r.seen[no]
					r.seen[no] = true
					r.mu.Unlock()
					if again {
						continue
					}
				}
				if !mediaSkipDir(r.d.root, dir, de.Name(), r.wide) {
					subs = append(subs, full)
				}
			} else if de.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
				if f, ok := idxEntry(r.d.root, full, de); ok {
					files = append(files, f)
				}
			}
		}
		r.mu.Lock()
		if err != nil && len(list) == 0 && dir == r.d.root {
			r.err = err
		}
		for i := len(subs) - 1; i >= 0; i-- { // der erste zuerst: nah beieinander bleiben
			r.todo = append(r.todo, subs[i])
		}
		r.files = append(r.files, files...)
		r.dirs++
		if r.busy--; r.busy == 0 && len(r.todo) == 0 {
			close(r.done)
		}
		r.cond.Broadcast()
		r.mu.Unlock()
		if rest != nil {
			rest()
		}
	}
	r.mu.Lock()
	r.cond.Broadcast()
	r.mu.Unlock()
}

func (r *idxRun) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// all: auf allen Threads mit hoher Priorität, bis fertig oder stop.
func (r *idxRun) all(stop func() bool) {
	r.boost.Store(true)
	defer r.boost.Store(false)
	for range runtime.NumCPU() {
		go func() {
			foregroundIO()
			r.work(stop, nil)
		}()
	}
	for !r.finished() && !stop() { // nicht auf die Threads warten: einer kann an einem Netzlaufwerk hängen
		time.Sleep(5 * time.Millisecond)
	}
}

// idxRuns: angefangene Suchen je Laufwerk (idxMu).
var idxRuns = map[string]*idxRun{}

// idxFailed: Laufwerke, deren letzte Suche nicht ging (idxMu).
var idxFailed = map[string]idxFail{}

type idxFail struct {
	what string
	at   time.Time
}

// idxWhat: woran zu merken ist, dass hinter dem Buchstaben etwas anderes steckt.
func idxWhat(d driveInfo) string { return fmt.Sprint("|", d.label, "|", d.total) }

// idxRetry: frisch angesteckt, also auch ein Laufwerk, das sich nicht lesen ließ, neu versuchen.
func idxRetry(root string) {
	idxMu.Lock()
	delete(idxFailed, idxKey(root))
	idxMu.Unlock()
}

func idxRunFor(d driveInfo) *idxRun {
	idxMu.Lock()
	defer idxMu.Unlock()
	key := idxKey(d.root)
	r := idxRuns[key]
	if r == nil || r.d.label != d.label || r.d.total != d.total {
		if r != nil {
			idxScans--
		}
		r = newIdxRun(d, true)
		idxRuns[key] = r
		idxScans++
	}
	delete(idxForce, key)
	return r
}

// store übernimmt eine fertige Suche als Index.
func (r *idxRun) store() {
	r.commit.Do(func() {
		key := idxKey(r.d.root)
		_, gone := rdDir(r.d.root) // zwischendurch abgezogen? Dann zählt es nicht
		idxMu.Lock()
		mine := idxRuns[key] == r
		if mine {
			delete(idxRuns, key)
		}
		var di *driveIdx
		if r.err == nil && gone == nil && !idxOff.Load() && mine {
			di = &driveIdx{Root: r.d.root, Label: r.d.label, Total: r.d.total, When: time.Now(), Files: r.files, Kinds: idxRules}
			idxDrives[key] = di
			delete(idxFailed, key)
		} else if mine {
			idxFailed[key] = idxFail{idxWhat(r.d), time.Now()}
		}
		idxMu.Unlock()
		if mine {
			idxCatchUp()
		}
		if di != nil {
			dbgIndex("Index %s: %d Mediendateien in %d Ordnern, %v", di.Root, len(di.Files), r.dirs, time.Since(r.start).Round(time.Millisecond))
			idxMu.Lock()
			di = idxDrives[key] // evtl. schon mit Nachträgen
			idxMu.Unlock()
			if di != nil {
				di.save()
			}
			idxChanged.Store(true)
			wake()
		}
	})
}

// idxHave: Gibt es für dieses Laufwerk schon einen Index? Sonst den
// gespeicherten laden, wenn Name und Größe passen (z. B. nach dem Anstecken).
func idxHave(d driveInfo) *driveIdx {
	key := idxKey(d.root)
	idxMu.Lock()
	cur := idxDrives[key]
	idxMu.Unlock()
	if cur != nil && cur.Label == d.label && cur.Total == d.total {
		return cur
	}
	f, err := os.Open(idxFileName(d.root))
	if err != nil {
		return nil
	}
	defer f.Close()
	var di driveIdx
	if gob.NewDecoder(f).Decode(&di) != nil || di.Label != d.label || di.Total != d.total || di.Kinds != idxRules {
		return nil
	}
	idxMu.Lock()
	defer idxMu.Unlock()
	if idxDrives[key] == cur {
		idxDrives[key] = &di
		idxChanged.Store(true)
	}
	return idxDrives[key]
}

// aggReady: Ergebnis einer Suche, die nicht in den Index gehört (nur ein Ordner,
// oder der Index ist abgeschaltet). loadLocalAgg holt es ab.
var aggReady struct {
	root  string
	files []idxFile
}

// aggOpen sorgt dafür, dass eine ★-Ansicht gleich geladen werden kann. Ist das
// Laufwerk noch nicht durchsucht, geschieht das jetzt auf allen Threads. force:
// auch dann, wenn es schon eine Liste gibt. false: abgebrochen oder nicht lesbar.
func (a *app) aggOpen(path string, force bool) bool {
	root, id, wide := localAggType(path)
	if id == "" {
		return true
	}
	vol := volumeRoot(root)
	d := driveInfo{root: vol}
	for _, x := range a.drives {
		if strings.EqualFold(x.root, vol) {
			d = x
		}
	}
	off := idxOff.Load()
	if !off && !force && idxHave(d) != nil {
		return true
	}
	var r *idxRun
	if off || !wide {
		r = newIdxRun(driveInfo{root: root}, wide)
	} else {
		r = idxRunFor(d)
	}
	err := a.busyLive("", "   (sucht dann im Hintergrund weiter)", 70, 5, nil, func(stop func() bool, show func(string, []string)) error {
		quit := make(chan struct{})
		defer close(quit)
		view := func() {
			r.mu.Lock()
			n, k, last := r.dirs, len(r.files), r.last
			r.mu.Unlock()
			show("Suche Mediendateien auf "+r.d.root, []string{
				fmt.Sprintf("Auf allen %d Threads mit hoher Priorität", runtime.NumCPU()),
				"",
				fmt.Sprintf("Durchsucht: %s Ordner", thousands(int64(n))),
				fmt.Sprintf("Gefunden:   %s Dateien", thousands(int64(k))),
				"► " + tail(last, 62),
			})
		}
		view()
		go func() {
			for {
				select {
				case <-quit:
					return
				case <-time.After(150 * time.Millisecond):
					view()
				}
			}
		}()
		r.all(stop)
		if !r.finished() {
			return errCancelled
		}
		return r.err
	})
	if err != nil {
		if err != errCancelled {
			a.fault(err)
		}
		if !off && wide {
			if r.finished() {
				r.store()
			} else {
				indexRequest(vol)
			}
		}
		return false
	}
	if off || !wide {
		aggReady.root, aggReady.files = root, r.files
	} else {
		r.store()
		idxChanged.Store(false) // wird gleich frisch angezeigt
	}
	return true
}

// indexScan durchsucht ein Laufwerk im Hintergrund auf diesem einen Thread.
func (a *app) indexScan(d driveInfo) {
	r := idxRunFor(d)
	n := 0
	r.work(func() bool {
		for (Active() > 0 || mtpCopying.Load()) && !idxOff.Load() && !r.boost.Load() { // Kopierauftrag läuft: Pause
			time.Sleep(500 * time.Millisecond)
		}
		return idxOff.Load()
	}, func() {
		if n++; n%200 == 0 && !r.boost.Load() {
			time.Sleep(5 * time.Millisecond) // anderen Programmen Luft lassen
		}
	})
	if r.finished() {
		r.store()
	}
}
