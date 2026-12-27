package app

import (
	"cmp"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var errStallRetry = fmt.Errorf("Hänger – Datei wird neu begonnen")

// maxGone: so viele verschwundene Quelldateien halten den Auftrag an.
const maxGone = 3

// errSourceGone: eine Quelldatei, die beim Einlesen noch da war, ist beim
// Kopieren plötzlich weg – typisch, wenn der Virenschutz sie währenddessen
// löscht. Dann wird der ganze Vorgang angehalten, damit nicht stillschweigend
// weiterkopiert wird, während die Quelle vernichtet wird.
var errSourceGone = fmt.Errorf("Quelle verschwand während des Vorgangs (evtl. vom Virenschutz entfernt)")

const (
	maxWorkers  = 64
	maxBlockMB  = 256      // Obergrenze der Blockgröße beim Kopieren
	bufferCap   = 1 << 30  // Gesamt-Puffergrenze (~1 GiB), schützt vor zu viel RAM
	directMin   = 64 << 10 // ab hier am Windows-Dateicache vorbei
	sectorAlign = 4096
	guardWindow = 10 * time.Second
	guardBusy   = 6 * time.Second
	maxRest     = 300 * time.Second
	maxStrikes  = 4
)

type options struct {
	Workers    int  // gleichzeitige Dateien
	Auto       bool // Autopilot regelt Workers
	AutoMax    int  // Obergrenze des Autopiloten
	BlockMB    int
	Guard      bool
	GuardMB    int // Einbruch, wenn darunter
	RestSec    int // erste Erholungspause
	LimitMB    int // 0 = unbegrenzt
	Verify     bool
	Move       bool
	TopDown    bool // von oben nach unten statt aus der Tiefe zurück
	DirsFirst  bool // erst alle Ordner anlegen, dann Dateien
	ByDir      bool // ein Ordner muss fertig sein, bevor der nächste drankommt
	StallGuard bool // bei echtem Stillstand (Platte verhangen) neu anstoßen
	StallSpin  bool // zusätzlich Platte herunter- und hochfahren (Admin)
	SameDisk   bool // Lesen und Schreiben abwechselnd statt überlappend
	Device     bool // MTP/FTP-artiges Gerät: gepuffert, Datei für Datei, keine Bulk-/Direkt-I/O
}

type slot struct {
	name   string
	size   int64
	done   atomic.Int64
	parked atomic.Bool
	phase  atomic.Value // string
}

type job struct {
	gone atomic.Int32 // verschwundene Quelldateien

	plan  *plan
	opt   options
	start time.Time

	mu       sync.Mutex // schützt die folgenden Felder
	workers  int
	auto     bool
	autoCap  int
	blockMB  int
	limitMB  int
	guardOn  bool
	paused   bool
	resting  bool
	restEnd  time.Time // Null: wartet noch auf laufende Zugriffe
	restNo   int
	events   []string
	power    *powerSet // Zustand der Platten, steht vor run fest
	errs     []string
	dirErrs  []string   // Fehler bei Ordnern
	badNames []fileItem // Name geht am Ziel nicht
	slots    [maxWorkers]*slot
	nextFile int
	nextTime time.Time // Tempolimit
	dirsMade map[string]bool
	inDir    int        // Ordner, aus dem gerade kopiert wird (nur ByDir)
	busy     int        // so viele Dateien sind in Arbeit
	idle     *sync.Cond // mu: eine Datei ist fertig
	fatal    error

	g         *gate
	rd, wr    meter
	done      atomic.Int64
	filesOK   atomic.Int64
	bytesOK   atomic.Int64 // Größe der fertigen Dateien
	cancelled atomic.Bool
	finished  chan struct{}
	eta       jobEta
	move      lastMove     // mu
	dirStep   atomic.Int32 // 1 = legt Ordner an, 2 = setzt am Ende ihr Datum
	dirAt     atomic.Int64 // der wievielte

	stall                               atomic.Bool // Workers sollen die laufende Datei abbrechen
	stalling                            bool        // gerade ein Hänger-Neustart (mu)
	retry                               []fileItem  // abgebrochene Dateien, neu einzureihen (mu)
	lastStall                           time.Time
	spinFn                              func() error  // optionaler, abgesicherter Spindown der Zielplatte
	kickAfter                           time.Duration // so lange ohne jeden Zugriff, dann Platz freigeben
	stallDetect, stallGap, stallRestDur time.Duration
	stallRate                           float64
	stalls                              int

	tick     time.Duration // Takt der Überwachung
	winSpan  time.Duration
	busyMin  time.Duration
	restUnit time.Duration
	autoSpan time.Duration
	simulate func(n int) // nur Tests: künstliche Laufwerksbremse
}

func newJob(p *plan, o options) *job {
	o.Workers = clamp(o.Workers, 1, maxWorkers)
	o.AutoMax = clamp(o.AutoMax, 1, maxWorkers)
	o.BlockMB = clamp(o.BlockMB, 1, maxBlockMB)
	if o.RestSec < 5 {
		o.RestSec = 30
	}
	j := &job{plan: p, opt: o, workers: o.Workers, auto: o.Auto, autoCap: o.AutoMax,
		blockMB: o.BlockMB, limitMB: o.LimitMB, guardOn: o.Guard, g: newGate(o.Workers),
		dirsMade: map[string]bool{}, finished: make(chan struct{}),
		tick: 500 * time.Millisecond, winSpan: guardWindow, busyMin: guardBusy,
		restUnit: time.Second, autoSpan: 8 * time.Second,
		kickAfter: 20 * time.Second, stallDetect: 25 * time.Second, stallGap: 60 * time.Second, stallRestDur: 12 * time.Second, stallRate: 300 << 10}
	j.idle = sync.NewCond(&j.mu)
	return j
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }

// ---- Bedienung während des Kopierens ----

func (j *job) applyLimit() { // mu gehalten
	n := j.workers
	if j.paused || j.resting {
		n = 0
	}
	j.g.setLimit(n)
}
func (j *job) setWorkers(n int) {
	j.mu.Lock()
	j.workers = clamp(n, 1, maxWorkers)
	j.applyLimit()
	j.mu.Unlock()
}
func (j *job) userWorkers(delta int) {
	j.mu.Lock()
	j.auto = false
	n := j.workers + delta
	j.mu.Unlock()
	j.setWorkers(n)
}
func (j *job) toggleAuto() {
	j.mu.Lock()
	j.auto = !j.auto
	j.mu.Unlock()
}
func (j *job) togglePause() {
	j.mu.Lock()
	j.paused = !j.paused
	j.applyLimit()
	j.mu.Unlock()
}
func (j *job) toggleGuard() {
	j.mu.Lock()
	j.guardOn = !j.guardOn
	j.mu.Unlock()
}
func (j *job) skipRest() {
	j.mu.Lock()
	j.resting = false
	j.applyLimit()
	j.mu.Unlock()
}
func (j *job) scaleBlock(up bool) {
	j.mu.Lock()
	if up {
		j.blockMB = min(j.blockMB*2, maxBlockMB)
	} else {
		j.blockMB = max(j.blockMB/2, 1)
	}
	j.mu.Unlock()
}
func (j *job) changeLimit(delta int) {
	j.mu.Lock()
	j.limitMB = clamp(j.limitMB+delta, 0, 2000)
	j.nextTime = time.Time{}
	j.mu.Unlock()
}
func (j *job) cancel() {
	j.cancelled.Store(true)
	j.g.close()
	j.mu.Lock()
	j.idle.Broadcast()
	j.mu.Unlock()
}

func (j *job) event(format string, a ...any) {
	j.mu.Lock()
	j.events = append(j.events, time.Now().Format("15:04:05 ")+fmt.Sprintf(format, a...))
	j.mu.Unlock()
}
func (j *job) fail(path string, err error) {
	j.mu.Lock()
	j.errs = append(j.errs, path+": "+err.Error())
	j.mu.Unlock()
}

// ---- Ablauf ----

func (j *job) run() {
	j.start = time.Now()
	if j.opt.TopDown {
		j.plan.topDown()
	}
	j.plan.number()
	if j.opt.DirsFirst {
		j.dirStep.Store(1)
		for i, d := range j.plan.dirs {
			j.dirAt.Store(int64(i + 1))
			if j.cancelled.Load() {
				break
			}
			if err := j.ensureDir(d.dst); err != nil {
				j.failDir(d.dst, err)
			}
		}
		j.dirStep.Store(0)
		j.event("Verzeichnisstruktur angelegt: %d Ordner", len(j.plan.dirs))
	}
	stop := make(chan struct{})
	var sup sync.WaitGroup
	sup.Add(1)
	go func() { defer sup.Done(); j.supervise(stop) }()
	var wg sync.WaitGroup
	for i := range maxWorkers {
		wg.Add(1)
		go func() { defer wg.Done(); j.worker(i) }()
	}
	wg.Wait()
	close(stop)
	sup.Wait()
	if !j.cancelled.Load() {
		j.finishDirs()
	}
	if err := lxSync(); err != nil { // erst jetzt sind die letzten Dateien sicher drauf
		j.fail("Linux-Partition", fmt.Errorf("Die zuletzt kopierten Dateien sind vielleicht nicht angekommen: %w", err))
	}
	close(j.finished)
}

// ready: take hätte jetzt etwas zu tun oder zu melden (mu gehalten).
func (j *job) ready() bool {
	return j.cancelled.Load() || len(j.retry) > 0 || j.nextFile >= len(j.plan.files) ||
		!j.opt.ByDir || j.busy == 0 || j.plan.files[j.nextFile].dir == j.inDir
}

// take: die nächste Datei, nil = keine mehr. wait: Erst muss der Ordner davor
// fertig werden.
func (j *job) take() (f *fileItem, wait bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.ready() {
		return nil, true
	}
	if n := len(j.retry); n > 0 {
		f := j.retry[n-1]
		j.retry = j.retry[:n-1]
		j.busy++
		return &f, false
	}
	if j.nextFile >= len(j.plan.files) || j.cancelled.Load() {
		return nil, false
	}
	f = &j.plan.files[j.nextFile]
	j.nextFile++
	j.busy++
	if j.inDir != f.dir {
		j.inDir = f.dir
		j.idle.Broadcast() // aus diesem Ordner dürfen jetzt alle holen
	}
	return f, false
}

// waitDir wartet auf das Ende des Ordners. Dabei darf kein Platz im gate belegt
// sein: Sinkt inzwischen das Limit, bekäme sonst die angefangene Datei keinen
// mehr, und beide warteten für immer aufeinander.
func (j *job) waitDir() {
	j.mu.Lock()
	for !j.ready() {
		j.idle.Wait()
	}
	j.mu.Unlock()
}

// took: Die Datei aus take ist erledigt (oder steht wieder in retry).
func (j *job) took() {
	j.mu.Lock()
	j.busy--
	j.idle.Broadcast()
	j.mu.Unlock()
}

func (j *job) worker(id int) {
	var bufs [3][]byte // werden erst bei Bedarf angelegt
	defer func() {
		for _, b := range bufs {
			freeAligned(b)
		}
	}()
	for {
		if !j.g.acquire() {
			return
		}
		f, wait := j.take()
		if f == nil {
			j.g.release()
			if wait {
				j.waitDir()
				continue
			}
			return
		}
		s := &slot{name: f.src, size: f.size}
		s.phase.Store("")
		j.mu.Lock()
		j.slots[id] = s
		j.mu.Unlock()
		err := j.copyFile(f, s, &bufs)
		// MTP/FTP-artige Geräte melden oft kurzzeitig „busy": im Gerätemodus die
		// einzelne Datei ein paar Mal erneut versuchen, bevor sie als Fehler gilt.
		for tries := 0; j.opt.Device && err != nil && tries < 3 &&
			!errors.Is(err, errCancelled) && !errors.Is(err, errStallRetry) &&
			!j.cancelled.Load() && !isDiskFull(err) && !errors.Is(err, errTooBig) && !errors.Is(err, errBadName) && !errors.Is(err, errLongPath); tries++ {
			s.phase.Store("neuer Versuch")
			time.Sleep(time.Duration(tries+1) * 250 * time.Millisecond)
			err = j.copyFile(f, s, &bufs)
		}
		j.mu.Lock()
		j.slots[id] = nil
		j.mu.Unlock()
		j.g.release()
		switch {
		case err == nil:
			j.bytesOK.Add(f.size)
			j.filesOK.Add(1)
			live.add(f.dst, f.size, f.mtime)
			j.plan.result(f, stNew, "")
		case errors.Is(err, errStallRetry):
			j.mu.Lock()
			j.retry = append(j.retry, *f) // später von vorn kopieren
			j.mu.Unlock()
		case errors.Is(err, errCancelled) || j.cancelled.Load():
		default:
			j.done.Add(f.size - s.done.Load()) // Fortschritt trotzdem weiterführen
			j.fail(f.src, err)
			j.plan.result(f, errState(err), err.Error())
			if errors.Is(err, errBadName) || errors.Is(err, errLongPath) {
				j.mu.Lock()
				j.badNames = append(j.badNames, *f)
				j.mu.Unlock()
			}
			// Eine einzelne verschwundene Datei (z. B. eine temporäre) wird nur
			// gemeldet; verschwinden mehrere, räumt wohl der Virenschutz auf.
			if isDiskFull(err) || errors.Is(err, errSourceGone) && j.gone.Add(1) >= maxGone {
				j.mu.Lock()
				j.fatal = err
				j.mu.Unlock()
				j.cancel() // Vorgang anhalten (Platte voll ODER Quelle verschwindet)
			}
		}
		j.took()
	}
}

func (j *job) ensureDir(dir string) error {
	j.mu.Lock()
	ok := j.dirsMade[dir]
	j.mu.Unlock()
	if ok {
		return nil
	}
	if err := mkdirAll(dir); err != nil {
		return err
	}
	j.mu.Lock()
	j.dirsMade[dir] = true
	j.mu.Unlock()
	return nil
}

func buffer(b *[]byte, size int) ([]byte, error) {
	if len(*b) < size {
		freeAligned(*b)
		*b = nil
		n, err := allocAligned(size)
		if err != nil {
			return nil, fmt.Errorf("zu wenig Arbeitsspeicher: %w", err)
		}
		*b = n
	}
	return (*b)[:size], nil
}

func roundUp(n int) int { return (n + sectorAlign - 1) &^ (sectorAlign - 1) }

// timedWrite schreibt n Nutzbytes aus buf (bei direct auf Sektoren aufgefüllt).
func (j *job) timedWrite(w *ioFile, buf []byte, n int) error {
	j.throttle(n)
	out := buf[:n]
	if w.direct && n%sectorAlign != 0 {
		out = buf[:roundUp(n)]
		clear(out[n:])
	}
	j.wr.begin()
	if j.simulate != nil {
		j.simulate(n)
	}
	err := w.write(out)
	if err != nil {
		n = 0
	}
	j.wr.end(n)
	return err
}

func (j *job) timedRead(r *ioFile, buf []byte) (int, error) {
	j.rd.begin()
	n, err := r.readFull(buf)
	j.rd.end(n)
	return n, err
}

func (j *job) throttle(n int) {
	j.mu.Lock()
	if j.limitMB == 0 {
		j.mu.Unlock()
		return
	}
	now := time.Now()
	if j.nextTime.Before(now) {
		j.nextTime = now
	}
	wait := j.nextTime.Sub(now)
	j.nextTime = j.nextTime.Add(time.Duration(float64(n) / float64(j.limitMB<<20) * 1e9))
	j.mu.Unlock()
	for wait > 0 && !j.cancelled.Load() {
		d := min(wait, 200*time.Millisecond)
		time.Sleep(d)
		wait -= d
	}
}

func (j *job) blockSize(remaining int64) int {
	j.mu.Lock()
	b := j.blockMB << 20
	workers := j.workers
	j.mu.Unlock()
	// Große Blöcke nur bei wenigen Strömen zulassen: sonst würde
	// Blockgröße × Ströme (× bis zu 3 Puffer beim Überlappen) den RAM sprengen.
	if cap := bufferCap / (max(workers, 1) * 3); b > cap {
		b = max(cap&^(sectorAlign-1), 1<<20)
	}
	if remaining < int64(b) {
		b = max(roundUp(int(remaining)), sectorAlign)
	}
	return b
}

var crcTable = crc32.MakeTable(crc32.Castagnoli)

func (j *job) copyFile(f *fileItem, s *slot, bufs *[3][]byte) (err error) {
	if err := j.ensureDir(filepath.Dir(f.dst)); err != nil {
		return err
	}
	if err := cmp.Or(checkSize(f), checkPath(f)); err != nil {
		return err
	}
	direct := f.size >= directMin && !j.opt.Device
	j.rd.begin() // eine schlafende Platte braucht schon zum Öffnen ihre Zeit
	r, err := openRead(f.src, direct)
	j.rd.end(0)
	if err != nil {
		if os.IsNotExist(err) { // war beim Einlesen da, jetzt weg -> Virenschutz?
			return fmt.Errorf("%w: %s", errSourceGone, f.src)
		}
		return err
	}
	defer r.close()

	if !nameFits(f.dst) {
		return badName(f)
	}
	tmp := addName(f.dst, tmpSuffix)
	j.wr.begin()
	w, err := openWrite(tmp, f.size, direct)
	j.wr.end(0)
	if err != nil {
		if isNameErr(err) {
			return badName(f)
		}
		return dirFull(f.dst, f.size, err)
	}
	committed := false
	defer func() {
		if !committed {
			w.close()
			fsRemove(tmp)
			j.done.Add(-s.done.Swap(0))
		}
	}()

	var total int64
	var crc uint32
	put := func(buf []byte, n int) error {
		if j.stall.Load() {
			return errStallRetry
		}
		if !j.g.checkpoint(s.parked.Store) {
			return errCancelled
		}
		if j.opt.Verify {
			crc = crc32.Update(crc, crcTable, buf[:n])
		}
		if err := j.timedWrite(w, buf, n); err != nil {
			return fmt.Errorf("%w: %w", errWrite, err)
		}
		total += int64(n)
		s.done.Add(int64(n))
		j.done.Add(int64(n))
		return nil
	}
	if f.size > 0 {
		if j.opt.SameDisk || f.size <= int64(j.blockSize(f.size)) {
			err = j.alternate(r, f.size, &bufs[0], put)
		} else {
			err = j.overlap(r, f.size, bufs, put)
		}
		if err != nil {
			return err
		}
	}
	if total != f.size {
		return fmt.Errorf("Quelle hat sich während des Kopierens geändert (%d statt %d Bytes)", total, f.size)
	}
	j.wr.begin()
	err = w.finish(total, r)
	j.wr.end(0)
	if err != nil {
		return err
	}
	if j.opt.Verify {
		s.phase.Store("prüfe")
		got, err := j.checksum(tmp, f.size, direct, s, &bufs[0])
		if err != nil {
			return err
		}
		if got != crc {
			return errCheck
		}
	}
	j.wr.begin()
	err = replaceFile(tmp, f.dst)
	j.wr.end(0)
	if err != nil {
		if isNameErr(err) { // der vorübergehende Name ging, der richtige nicht
			return badName(f)
		}
		return err
	}
	committed = true
	copyAttributes(f.src, f.dst)
	if j.opt.Move {
		r.close()
		if err := fsRemove(f.src); err != nil {
			err = fmt.Errorf("kopiert, aber Quelle nicht löschbar: %w", err)
			j.fail(f.src, err)
			j.plan.result(f, stNew, err.Error())
		}
	}
	return nil
}

// alternate: ein Block lesen, ein Block schreiben (gleiche Platte, kleine Dateien).
func (j *job) alternate(r *ioFile, size int64, b *[]byte, put func([]byte, int) error) error {
	for off := int64(0); off < size; {
		buf, err := buffer(b, j.blockSize(size-off))
		if err != nil {
			return err
		}
		n, err := j.timedRead(r, buf)
		if err != nil {
			return fmt.Errorf("%w: %w", errRead, err)
		}
		if n == 0 {
			return nil
		}
		// Datei ist gewachsen: nur die eingeplante Länge übernehmen.
		n = int(min(int64(n), size-off))
		if err := put(buf, n); err != nil {
			return err
		}
		off += int64(n)
		if n < len(buf) {
			return nil
		}
	}
	return nil
}

// overlap: während ein Block geschrieben wird, wird der nächste schon gelesen.
func (j *job) overlap(r *ioFile, size int64, bufs *[3][]byte, put func([]byte, int) error) error {
	type chunk struct {
		i, n int
		err  error
	}
	free := make(chan int, len(bufs))
	for i := range bufs {
		free <- i
	}
	full := make(chan chunk, len(bufs))
	quit := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer close(full)
		for off := int64(0); off < size; {
			var i int
			select {
			case i = <-free:
			case <-quit:
				return
			}
			buf, err := buffer(&bufs[i], j.blockSize(size-off))
			if err != nil {
				full <- chunk{err: err}
				return
			}
			n, err := j.timedRead(r, buf)
			if err != nil {
				full <- chunk{err: fmt.Errorf("%w: %w", errRead, err)}
				return
			}
			if n == 0 {
				return
			}
			m := int(min(int64(n), size-off))
			full <- chunk{i: i, n: m}
			off += int64(m)
			if m < len(buf) {
				return
			}
		}
	}()
	// Puffer erst freigeben, wenn der Leser sicher fertig ist.
	defer func() { close(quit); <-ended }()
	for c := range full {
		if c.err != nil {
			return c.err
		}
		if err := put(bufs[c.i], c.n); err != nil {
			return err
		}
		free <- c.i
	}
	return nil
}

func (j *job) checksum(path string, size int64, direct bool, s *slot, b *[]byte) (uint32, error) {
	r, err := openRead(path, direct)
	if err != nil {
		return 0, err
	}
	defer r.close()
	var crc uint32
	for off := int64(0); off < size; {
		if !j.g.checkpoint(s.parked.Store) {
			return 0, errCancelled
		}
		buf, err := buffer(b, j.blockSize(size-off))
		if err != nil {
			return 0, err
		}
		n, err := r.readFull(buf)
		if err != nil {
			return 0, fmt.Errorf("Kopie nicht lesbar, %w: %w", errRead, err)
		}
		if n == 0 {
			break
		}
		crc = crc32.Update(crc, crcTable, buf[:n])
		off += int64(n)
	}
	return crc, nil
}

func (j *job) finishDirs() {
	j.dirStep.Store(2)
	for _, d := range j.plan.dirs {
		if err := j.ensureDir(d.dst); err != nil {
			j.failDir(d.dst, err)
		}
	}
	for i := len(j.plan.dirs) - 1; i >= 0; i-- { // innere zuerst
		j.dirAt.Store(int64(len(j.plan.dirs) - i))
		d := j.plan.dirs[i]
		if d.root {
			continue
		}
		fsChtimes(d.dst, d.mtime)
		copyAttributes(d.src, d.dst)
		if j.opt.Move {
			fsRemove(d.src) // gelingt nur, wenn leer – so gewollt
		}
	}
}

// ---- Überwachung: Einbruchschutz und Autopilot ----

func (j *job) supervise(stop chan struct{}) {
	t := time.NewTicker(j.tick)
	defer t.Stop()
	win := window{span: j.winSpan}
	strikes := 0
	var guardOff, lowSince time.Time
	var ap autopilot
	var move lastMove
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		now := time.Now()
		j.mu.Lock()
		paused, resting, restEnd, guard, stalling := j.paused, j.resting, j.restEnd, j.guardOn, j.stalling
		j.mu.Unlock()

		if resting {
			win.reset()
			ap.reset()
			lowSince = time.Time{}
			if restEnd.IsZero() {
				// Die Pause zählt erst, wenn die Platte wirklich Ruhe hat
				// (offene Zugriffe sind dann geschlossen).
				if j.wr.idle() {
					var d time.Duration
					if stalling {
						if j.spinFn != nil {
							if err := j.spinFn(); err != nil {
								j.event("Platte ließ sich nicht herunterfahren (%v) – lege nur eine Ruhe ein", err)
							} else {
								j.event("Platte heruntergefahren und wieder gestartet")
							}
						}
						d = j.stallRestDur
					} else {
						d = min(time.Duration(j.opt.RestSec)*j.restUnit<<(strikes-1), maxRest)
						j.event("Einbruch erkannt: Platte bekommt %.0f s Ruhe", d.Seconds())
					}
					j.mu.Lock()
					j.restEnd = now.Add(d)
					j.mu.Unlock()
				}
			} else if now.After(restEnd) {
				j.mu.Lock()
				j.resting = false
				wasStall := j.stalling
				j.stalling = false
				j.applyLimit()
				j.mu.Unlock()
				j.stall.Store(false)
				if wasStall {
					j.event("Weiter nach Hänger-Neustart")
				} else {
					j.event("Weiter nach Erholungspause")
				}
			}
			continue
		}
		if paused {
			win.reset()
			ap.reset()
			continue
		}

		r := j.wr.read()
		// Totenwächter: Kein Zugriff auf Quelle oder Ziel, und trotzdem geht nichts voran.
		// Das ist kein Problem der Platte, sondern ein blockierter Platz: freigeben.
		q := j.rd.read()
		if sum := r.bytes + r.ops + q.bytes + q.ops + j.filesOK.Load() + j.dirAt.Load(); move.at.IsZero() || sum != move.sum || !j.wr.idle() || !j.rd.idle() {
			move = lastMove{sum: sum, at: now}
		} else if now.Sub(move.at) >= j.kickAfter && j.dirStep.Load() == 0 {
			j.event("Seit %.0f s kein Zugriff: Kopie neu angestoßen", now.Sub(move.at).Seconds())
			dbg("Totenwächter: %s", j.g.kick())
			j.idle.Broadcast()
			move.at = now
		}
		win.add(r)
		d := win.delta()
		// Harter Hänger: Platte antwortet praktisch nicht mehr (Rate nahe 0).
		if j.opt.StallGuard && now.Sub(j.lastStall) >= j.stallGap {
			if d.busy >= j.busyMin && d.rate() < j.stallRate {
				if lowSince.IsZero() {
					lowSince = now
				}
				if now.Sub(lowSince) >= j.stallDetect {
					j.mu.Lock()
					j.resting, j.restEnd, j.stalling = true, time.Time{}, true
					j.restNo++
					j.stalls++
					j.workers = max(j.workers/2, 1) // erst Last senken, dann neu anstoßen
					j.applyLimit()
					j.mu.Unlock()
					j.stall.Store(true)
					j.lastStall = now
					lowSince = time.Time{}
					j.event("Hänger: Platte antwortet kaum – schließe Zugriffe und stoße neu an")
					continue
				}
			} else {
				lowSince = time.Time{}
			}
		}
		if guard && now.After(guardOff) && collapsed(d, j.busyMin, j.opt.GuardMB) {
			strikes++
			if strikes > maxStrikes {
				j.event("Pausen helfen nicht. Schutz 15 min aus. Platte (SMART) und Kabel prüfen!")
				guardOff = now.Add(15 * time.Minute)
				strikes = 0
				win.reset()
				continue
			}
			j.mu.Lock()
			j.resting, j.restEnd = true, time.Time{}
			j.restNo++
			if j.auto {
				j.workers = 1
			}
			j.applyLimit()
			j.mu.Unlock()
			ap.collapse(now)
			continue
		}
		if strikes > 0 && d.busy >= j.busyMin && d.rate() > 2*float64(j.opt.GuardMB)*(1<<20) {
			strikes = 0 // erholt
		}

		j.mu.Lock()
		auto, n, top := j.auto, j.workers, j.autoCap
		idle := j.nextFile >= len(j.plan.files)
		j.mu.Unlock()
		if !auto || idle {
			ap.reset()
			continue
		}
		if m := ap.step(now, j.autoSpan, j.done.Load(), j.filesOK.Load(), n, top); m != n {
			j.setWorkers(m)
		}
	}
}

// autopilot: probiert eine Stufe mehr oder weniger und behält sie nur, wenn
// der Durchsatz messbar steigt. Danach Ruhe, damit nicht ständig gewechselt wird.
type autopilot struct {
	from         time.Time
	bytes, files int64
	settle       bool // erste Messung nach einem Wechsel verwerfen
	trying       int  // +1/-1 während eines Versuchs
	dir          int
	base         float64
	hold         time.Duration
	until        time.Time
}

func (a *autopilot) reset() { a.from = time.Time{}; a.trying = 0 }
func (a *autopilot) collapse(now time.Time) {
	*a = autopilot{until: now.Add(10 * time.Minute)}
}

func (a *autopilot) step(now time.Time, span time.Duration, bytes, files int64, n, top int) int {
	mark := func() { a.from, a.bytes, a.files = now, bytes, files }
	if a.from.IsZero() {
		mark()
		return n
	}
	want := span
	if a.settle {
		want = span / 4
	}
	el := now.Sub(a.from)
	if el < want {
		return n
	}
	if a.settle {
		a.settle = false
		mark()
		return n
	}
	// Jede Datei zählt zusätzlich wie 1 MB, weil Anlegen und Kopfbewegung Zeit kosten.
	score := (float64(bytes-a.bytes) + float64(files-a.files)*(1<<20)) / el.Seconds()
	mark()
	if a.trying != 0 {
		t := a.trying
		a.trying = 0
		// Mehr muss sich klar lohnen; weniger genügt bei Gleichstand.
		need := 1.08
		if t < 0 {
			need = 0.98
		}
		if score >= a.base*need {
			a.hold = 0
			a.dir = t
			return n
		}
		a.dir = -t
		a.hold = min(max(a.hold*2, 4*span), 40*span)
		a.until = now.Add(a.hold)
		a.settle = true
		return n - t
	}
	if now.Before(a.until) || score <= 0 {
		return n
	}
	if a.dir == 0 {
		a.dir = 1
	}
	if n+a.dir > top || n+a.dir < 1 {
		a.dir = -a.dir
	}
	if n+a.dir > top || n+a.dir < 1 {
		return n
	}
	a.base, a.trying, a.settle = score, a.dir, true
	return n + a.dir
}
