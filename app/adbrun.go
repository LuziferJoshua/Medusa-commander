package app

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	gopath "path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Kopieren über USB-Debugging (ADB). Die Dateiliste kommt in einem einzigen
// Befehl (Schritt 1), Medusa legt alle Ordner am Ziel an, danach holt adb die
// Dateien Ordner für Ordner (Schritt 2). Vorhandene, gleich große
// Dateien werden übersprungen – ein abgebrochener Vorgang lässt sich fortsetzen.

type adbJob struct {
	remote, local string
	dst           string              // Zielordner des ganzen Vorgangs
	home          func(string) string // Zielordner je Art
	media         *mediaPlan          // „Nur Medien“
	sort          *sorter             // „Dateien sortieren“
	tune          *phoneTune          // gemessene Werte, nil = meine Einstellung
}

// // Ordner oder Datei am Gerät -> Ziel auf dem PC

type adbFile struct {
	remote, local string
	size          int64
	mtime         time.Time // laut Handy
}

const (
	adbStall = 60 * time.Second // so lange keine Daten: Ist das Gerät noch da?
	adbLine  = 30000            // so lang darf ein Aufruf werden, Windows erlaubt 32767
	adbTries = 3                // so oft wird eine Datei angefordert, von der nichts kommt
)

// adbTree listet alle Dateien unter remote (Verknüpfungen werden nicht verfolgt,
// gesperrte Ordner stillschweigend ausgelassen).
func adbTree(serial, remote, local string) ([]adbFile, error) {
	dir := strings.TrimRight(remote, "/") + "/"
	out, err := adbRunT(20*time.Minute, "-s", serial, "shell", "ls -AlR "+shq(dir)+"; echo "+treeEnd)
	out, complete := strings.CutSuffix(strings.TrimSpace(out), treeEnd)
	if err != nil && strings.TrimSpace(out) == "" || complete && strings.TrimSpace(out) == "" {
		// Kein Ordner, sondern eine einzelne Datei?
		one, e := adbRun("-s", serial, "shell", "ls", "-Al", shq(remote))
		if f, ok := parseLsEntry(strings.TrimSpace(one)); e == nil && ok && !f.dir {
			return []adbFile{{remote, local, f.size, f.mtime}}, nil
		}
		return nil, fmt.Errorf("„%s“ lässt sich am Handy nicht lesen", remote)
	}
	if !complete { // Verbindung riss beim Lesen ab: nicht mit einer halben Liste arbeiten
		return nil, errTreeCut
	}
	return parseTree(out, dir, local), nil
}

const treeEnd = "@@ENDE@@"

// adbLook fragt das Handy nach einer Datei: Gibt es sie noch, wie groß ist sie
// jetzt? ok = es kam eine Antwort.
func adbLook(serial, remote string) (size int64, there, ok bool) {
	out, err := adbRunT(adbQuick, "-s", serial, "shell", "ls -Al "+shq(remote)+" 2>&1; echo "+treeEnd)
	out, ok = strings.CutSuffix(strings.TrimSpace(out), treeEnd)
	if err != nil || !ok {
		return 0, false, false
	}
	if e, good := parseLsEntry(strings.TrimSpace(out)); good && !e.dir {
		return e.size, true, true
	}
	return 0, !strings.Contains(out, "No such file"), true
}

var errTreeCut = errors.New("Die Dateiliste des Handys kam nicht vollständig an.\nKabel prüfen und noch einmal starten.")

func parseTree(out, dir, local string) []adbFile {
	var files []adbFile
	cur := dir
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(l, "/") && strings.HasSuffix(l, ":") {
			cur = gopath.Clean(strings.TrimSuffix(l, ":")) + "/"
			continue
		}
		if !strings.HasPrefix(l, "-") { // nur echte Dateien
			continue
		}
		e, ok := parseLsEntry(l)
		if !ok {
			continue
		}
		if dir == "/" && (strings.HasPrefix(cur, "/proc/") || strings.HasPrefix(cur, "/sys/") || strings.HasPrefix(cur, "/dev/")) {
			continue // keine echten Dateien, teils endlos
		}
		to := local
		for _, part := range strings.Split(strings.Trim(strings.TrimPrefix(cur, gopath.Clean(dir)), "/"), "/") {
			if part != "" {
				to = filepath.Join(to, safeName(part))
			}
		}
		files = append(files, adbFile{cur + e.name, filepath.Join(to, safeFile(e.name)), e.size, e.mtime})
	}
	return files
}

// adbBatches fasst Dateien zusammen, die adb mit einem Aufruf in denselben
// Ordner holen kann, höchstens most auf einmal (Einstellung „Dateien
// gleichzeitig“). Namen, die Windows nicht erlaubt, gehen einzeln.
func adbBatches(files []adbFile, most func(adbFile) int) [][]adbFile {
	var out [][]adbFile
	var cur []adbFile
	n := 0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur, n = nil, 0
	}
	for _, f := range files {
		plain := gopath.Base(f.remote) == filepath.Base(f.local)
		if len(cur) > 0 && (!plain || filepath.Dir(cur[0].local) != filepath.Dir(f.local) || n+len(f.remote) > adbLine || len(cur) >= most(f) || most(cur[0]) != most(f) || adbStoreOf(cur[0].remote) != adbStoreOf(f.remote)) {
			flush()
		}
		cur = append(cur, f)
		n += len(f.remote) + 3
		if !plain {
			flush()
		}
	}
	flush()
	return out
}

// adbLess: adb.exe ist bei n Dateien auf einmal abgestürzt. Bis hinunter zu zehn
// kostet das Halbieren kaum Tempo. Darunter geht es nur, wenn es sich häuft.
// 0 = die Zahl bleibt.
func adbLess(n int, since time.Duration, again bool) int {
	if n > 20 || n > 1 && again && since < 10*time.Minute {
		return max(n/2, 1)
	}
	return 0
}

// adbCrash: Der Absturz ist verkraftet, weiter mit weniger Dateien auf einmal.
func (a *app) adbCrash(r *mtpRun, key string, n int, tune *phoneTune) {
	less := adbLess(n, time.Since(r.broke), r.breaks > 0)
	r.set(func() { r.breaks, r.broke = r.breaks+1, time.Now() })
	devLog("adb.exe-Absturz Nr. %d bei %d Dateien auf einmal, nach %d Dateien und %v", r.breaks, n, r.files, time.Since(r.start).Round(time.Second))
	if less == 0 {
		return
	}
	r.set(func() { r.most = less })
	devLog("ab jetzt höchstens %d Dateien auf einmal", less)
	if t, ok := a.cfg.Tune[key]; ok && tune != nil && t.Small.Files > less { // auch beim nächsten Mal
		t.Small.Files = less
		m := maps.Clone(a.cfg.Tune)
		m[key] = t
		a.cfg.Tune = m
		a.cfg.save()
	}
}

// exitCode: unter Linux (Tests) zählt ein Signal als Absturz.
func exitCode(e *exec.ExitError) int {
	if c := e.ExitCode(); c != -1 {
		return c
	}
	return 0xC0000005
}

func adbAlive(serial string) bool {
	for _, s := range adbDeviceStates() {
		if s.serial == serial && s.state == "device" {
			return true
		}
	}
	return false
}

// adbCopy kopiert vom Handy auf den PC und zeigt Menge, Tempo und Restzeit.
func (a *app) adbCopy(title, serial string, whole bool, jobs []adbJob, after ...afterCopy) {
	if !a.defenderAsk(false) {
		return
	}
	a.copyLoop(title, jobs[0].sort, func() (int, string) { return a.adbCopyOnce(title, serial, whole, slices.Clone(jobs), after...) })
}

func (a *app) adbCopyOnce(title, serial string, whole bool, jobs []adbJob, after ...afterCopy) (missing int, list string) {
	adbCopying.Store(true)
	defer adbCopying.Store(false)
	extra := ""
	direct := a.cfg.NoMtpPlan // nicht erst alle Ordner anlegen und anzeigen
	step1, step2 := "Schritt 1 von 2: ", "Schritt 2 von 2: "
	if direct {
		step1, step2 = "", ""
	}
	dirs := jobDirs(jobs, func(j adbJob) (string, *sorter) { return j.dst, j.sort })
	guard := a.defenderOff(dirs...)
	defer guard()
	rest := a.awakeCopying(dirs...)
	defer rest()
	power := a.powerCopy(nil, dirs)
	defer power()
	r := newMtpRun(title, serial)
	r.cpu, r.brake.limit = startCPU(r.cpuAt), a.cfg.cpuMax()
	defer r.cpu.close()
	r.adb, r.whole, r.sort = true, whole, jobs[0].sort
	set := a.cfg
	set.fixMtp()
	defer r.link.close()
	r.batSize, r.resp = set.mtpFilesFor(adbModel(serial)), time.Duration(set.MtpResp)*time.Second
	most := func(adbFile) int { return r.batSize }
	pause := func(adbFile) time.Duration {
		if set.NoMtpWait { // sonst gilt „Kopiervorgang abwarten“, adb wartet von selbst
			return time.Duration(set.MtpDelay) * time.Millisecond
		}
		return 0
	}
	tune := jobs[0].tune
	tunes := map[string]*phoneTune{} // jeder Speicher hat seine eigenen Werte
	for _, j := range jobs {
		if tune = cmp.Or(tune, j.tune); j.tune != nil {
			tunes[adbKey(serial, j.remote)] = j.tune
		}
	}
	tuneOf := func(f adbFile) *phoneTune { return tunes[adbKey(serial, f.remote)] }
	if tune != nil {
		own, rest := most, pause
		pick := func(f adbFile) (tuneSet, bool) {
			t := tuneOf(f)
			if t == nil {
				return tuneSet{}, false
			}
			if f.size >= tuneSplt {
				return t.Big, true
			}
			return t.Small, true
		}
		most = func(f adbFile) int {
			if s, ok := pick(f); ok {
				return max(s.Files, 1)
			}
			return own(f)
		}
		pause = func(f adbFile) time.Duration {
			if s, ok := pick(f); ok {
				return time.Duration(s.Delay) * time.Millisecond
			}
			return rest(f)
		}
	}
	var denied []string
	twice, twiceBytes := 0, int64(0)
	var ch idxChange // für den Laufwerks-Index
	err := a.busyLive("⚠ Handy eingeschaltet lassen und nur abziehen, wenn Medusa darum bittet!", "", 78, mtpRows-3, nil,
		func(stop func() bool, show func(string, []string)) error {
			show(title, []string{step1 + "Dateiliste wird gelesen ..."})
			devLog("=== %s: %s (Medusa-Stand %s, Dateien gleichzeitig %d, Pause %v, gemessene Werte %+v)", title, serial, BuildStamp(), r.batSize, pause(adbFile{}), tune)
			r.usb = usbLinkOf(serial)
			if tot, free := adbStorageDF(serial, jobs[0].remote); tot > 0 {
				r.used, r.cap, r.spaceOK = tot-free, tot, true
			}
			var files []adbFile
			for _, j := range jobs {
				if stop() {
					return errCancelled
				}
				show(title, []string{step1 + "Dateiliste wird gelesen: " + j.remote, "", "Das Handy schickt sie am Stück, das kann etwas dauern."})
				fs, e := adbTree(serial, j.remote, j.local)
				for n := 0; e != nil && n < 5 && (errors.Is(e, errTreeCut) || !adbAlive(serial)); n++ {
					if w := a.adbWaitBack(r, serial, stop, show); w != nil {
						return w
					}
					fs, e = adbTree(serial, j.remote, j.local)
				}
				if e != nil {
					if errors.Is(e, errTreeCut) {
						return e
					}
					denied = append(denied, j.remote)
					continue
				}
				if j.media != nil {
					fs = j.media.filter(fs, j.remote, j.local, j.home)
				}
				files = append(files, fs...)
			}
			files, twice, twiceBytes = dropMirrors(files)
			devLog("%d Dateien, USB %s, %d doppelt eingeblendete weggelassen (%s)", len(files), r.usb, twice, human(twiceBytes))
			var todo []adbFile
			if r.sort != nil {
				if e := r.sort.begin(stop, func(s string) { show(title, []string{s}) }); e != nil {
					return e
				}
			}
			last := time.Now()
			for i, f := range files {
				if time.Since(last) > 200*time.Millisecond {
					if last = time.Now(); stop() {
						return errCancelled
					}
					show(title, []string{step1 + fmt.Sprintf("Was ist schon da? %s von %s Dateien verglichen", thousands(int64(i)), thousands(int64(len(files))))})
				}
				there := r.sort.has(f.local, f.size)
				if r.sort != nil && !there {
					var ok bool
					if f.local, there, ok = r.sort.aim(f.local, filepath.Base(f.local), f.size, f.mtime); !ok {
						continue
					}
				}
				r.total += f.size
				if r.sort == nil {
					st, e := os.Stat(lp(f.local))
					there = e == nil && st.Size() == f.size
				}
				if there {
					r.had++
					r.hadBytes += f.size
					r.done += f.size
					continue
				}
				if e := checkSize(&fileItem{dst: f.local, size: f.size}); e != nil { // sonst bräche alles ab
					r.total -= f.size
					r.refuse(f.remote, e.Error())
					continue
				}
				todo = append(todo, f)
				if kindOf(f.local) != 0 && r.sort == nil {
					ch.files(f.local)
				}
			}
			if tune != nil { // im Ordner erst die kleinen, dann die großen
				slices.SortStableFunc(todo, func(x, y adbFile) int { return most(y) - most(x) })
			}
			todo, dirs := byFolder(todo)
			if direct {
				devLog("Normales Kopieren: %d Dateien in %d Ordnern", len(todo), len(dirs))
			} else if e := adbPlan(title, r, todo, dirs, stop, show); e != nil {
				return e
			}
			r.act = time.Now()
			r.plan.total, r.plan.at, r.plan.base = r.had+len(todo), r.act, r.had
			less := func(f adbFile) int {
				if r.alone[f.remote] {
					return 1
				}
				n := most(f)
				if r.slow.one && f.size >= tuneSplt {
					n = 1
				}
				if r.most > 0 {
					return min(n, r.most)
				}
				return n
			}
			at, n, store := "", 0, ""
			slows := map[string]slowWatch{}
			for _, b := range adbBatches(todo, most) {
				key, tune := adbKey(serial, b[0].remote), tuneOf(b[0])
				if key != store { // anderer Speicher, anderes Tempo
					slows[store] = r.slow // nachgesehen wird je Speicher nur einmal
					store, r.slow = key, slows[key]
					r.slow.clear()
				}
				if d := filepath.Dir(b[0].local); d != at {
					at = d
					n++
				}
				r.set(func() {
					r.step = step2 + fmt.Sprintf("Ordner %s von %s – %s", thousands(int64(n)), thousands(int64(len(dirs))), tail(shortTo(jobs[0].dst, at), 36))
				})
				for q := adbBatches(b, less); len(q) > 0; {
					b, q = q[0], q[1:]
					if len(b) > less(b[0]) { // inzwischen gelten weniger auf einmal
						q = append(adbBatches(b, less), q...)
						continue
					}
					if r.slow.due {
						many := 1
						if b[0].size >= tuneSplt {
							many = less(b[0])
						}
						q = append([][]adbFile{b}, q...)
						if e := a.slowCheck(r, serial, todo, many, stop, show); e != nil {
							return e
						}
						continue
					}
					r.still = false
					breaks := adbG.count()
					from := time.Now()
					rest, e := a.adbPullBatch(r, serial, b, stop, show)
					if e != nil {
						return e
					}
					r.brakeFor(time.Since(from), stop, show)
					time.Sleep(pause(b[0]))
					if adbG.count() > breaks {
						a.adbCrash(r, key, len(b), tune)
					}
					if r.slow.trial != trialNone && r.slow.outcome > 0 {
						if e := a.slowTrialDone(r, serial, key, tune, stop, show); e != nil {
							return e
						}
					}
					if len(rest) == 0 {
						continue
					}
					if r.still && !a.cfg.NoAdbKick { // Stillstand: neu starten, dann den Rest holen
						if e := a.kickWait(r, serial, "Keine Daten mehr", stop, show); e != nil {
							return e
						}
					}
					if e := a.adbWaitBack(r, serial, stop, show); e != nil { // Verbindung weg: warten, Rest holen
						return e
					}
					q = append(adbBatches(rest, less), q...)
				}
			}
			if r.slow.due { // es war schon die letzte Datei
				a.slowCheck(r, serial, nil, 1, stop, show)
			}
			r.set(func() { r.step = "" })
			for _, f := range after {
				if t := f(stop, func(s string) { show(title, []string{s}) }); t != "" {
					extra += "\n\n" + t
				}
			}
			return nil
		})
	ch.apply()
	r.cpu.close()
	if r.slowNote != "" {
		extra += "\n\n⚠ " + r.slowNote + "."
	}
	extra += a.sortCopied(r) + a.emptyDirs(r, jobs[0].dst)
	guard() // vor der Abschlussmeldung: Die kann lange offen stehen
	rest()
	extra += power()
	took := a.runDone(r, jobsKey(serial, jobs), adbLabel(serial), tune, err == nil)
	a.reload()
	devLog("Ende: err=%v kopiert=%d Dateien %d Byte, vorhanden=%d, fehlgeschlagen=%d", err, r.files, r.xfer, r.had, len(r.failed))
	r.list = r.writeFailed(jobs[0].dst, title)
	if err != nil && err != errCancelled {
		doneSound(err, 0)
		a.message(title, "⚠ "+err.Error()+"\n\nBis dahin:"+strings.TrimPrefix(r.summary(false), "Fertig.")+took+extra)
		a.missWhat = ""
		return copyBroke, r.listPath(jobs[0].dst)
	}
	r.phone = phoneUse(serial)
	s := r.allHere(r.summary(err == errCancelled), err) + took
	if r.tears > 0 {
		s += fmt.Sprintf("\n\nDie Verbindung zum Handy riss %d-mal ab.\nMedusa hat jedes Mal weitergemacht.", r.tears)
	}
	if twice > 0 {
		s += fmt.Sprintf("\n\nWeggelassen: %d Dateien (%s), die Android unter\nmehreren Pfaden zeigt. Sie sind je einmal dabei.", twice, human(twiceBytes))
	}
	if len(denied) > 0 {
		s += "\n\nNicht lesbar (Android gibt das nicht frei):\n" + strings.Join(denied[:min(len(denied), 6)], "\n")
	}
	if err == nil && r.files == 0 && r.had == 0 && len(r.failed) == 0 {
		s = "Am Handy wurden keine lesbaren Dateien gefunden." + strings.TrimPrefix(s, "Fertig.")
	}
	doneSound(err, r.missing(err == errCancelled))
	a.message(title, s+extra)
	a.missWhat = r.misses()
	return r.missing(err == errCancelled), r.listPath(jobs[0].dst)
}

// byFolder ordnet die Dateien nach Zielordnern, in der Reihenfolge, in der diese
// zum ersten Mal vorkommen. dirs: die Zielordner.
func byFolder(files []adbFile) (out []adbFile, dirs []string) {
	at := map[string]int{}
	for _, f := range files {
		d := filepath.Dir(f.local)
		if _, ok := at[d]; !ok {
			at[d] = len(dirs)
			dirs = append(dirs, d)
		}
	}
	out = slices.Clone(files)
	slices.SortStableFunc(out, func(a, b adbFile) int { return at[filepath.Dir(a.local)] - at[filepath.Dir(b.local)] })
	return out, dirs
}

// adbPlan ist der sichtbare Teil von Schritt 1: Alle Ordner werden am Ziel
// angelegt, bevor die erste Datei kommt.
func adbPlan(title string, r *mtpRun, todo []adbFile, dirs []string, stop func() bool, show func(string, []string)) error {
	t0 := time.Now()
	var last time.Time
	lines := func(n int) []string {
		l := []string{"Schritt 1 von 2: Fahrplan",
			fmt.Sprintf("Zu kopieren:       %s Dateien, %s", thousands(int64(len(todo))), human(r.total-r.hadBytes)),
			fmt.Sprintf("Ordner angelegt:   %s von %s", thousands(int64(n)), thousands(int64(len(dirs))))}
		if r.had > 0 {
			l = append(l, fmt.Sprintf("Schon da:          %s Dateien, %s", thousands(int64(r.had)), human(r.hadBytes)))
		}
		return append(l, "", "Danach kopiert Medusa Ordner für Ordner.")
	}
	for i, d := range dirs {
		if stop() {
			return errCancelled
		}
		r.made(d)
		if e := os.MkdirAll(lp(d), 0o777); e != nil {
			return e
		}
		if time.Since(last) > 100*time.Millisecond {
			last = time.Now()
			show(title, lines(i+1))
		}
	}
	devLog("Fahrplan fertig: %d Ordner angelegt, %d Dateien zu kopieren, %d schon da", len(dirs), len(todo), r.had)
	if len(todo) > 20 { // so lange stehen lassen, dass man es lesen kann
		show(title, lines(len(dirs)))
		for time.Since(t0) < planShow {
			if stop() {
				return errCancelled
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}

var planShow = 4 * time.Second

// shortTo: der Pfad p ab dem Ziel dst.
func shortTo(dst, p string) string {
	if r, err := filepath.Rel(dst, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

// adbWaitBack wartet, bis das Handy über USB-Debugging wieder antwortet, und
// startet die Verbindung dabei neu.
func (a *app) adbWaitBack(r *mtpRun, serial string, stop func() bool, show func(string, []string)) error {
	if adbAlive(serial) {
		return nil
	}
	t0 := time.Now()
	say := func(halt bool) func(string) {
		return func(s string) {
			r.set(func() { r.stage, r.halt = s, halt })
			show(r.view(time.Now()))
		}
	}
	err := adbBack(serial, stop, say(false), say(true))
	r.set(func() { r.halt = false })
	if err != nil {
		return err
	}
	r.set(func() { r.stage, r.act = "", time.Now(); r.left.pause(time.Since(t0)) })
	return nil
}

// adbPullBatch holt Dateien eines Ordners und prüft danach jede einzeln. rest:
// was noch fehlt, weil die Verbindung abriss.
func (a *app) adbPullBatch(r *mtpRun, serial string, b []adbFile, stop func() bool, show func(string, []string)) (rest []adbFile, err error) {
	dir := filepath.Dir(b[0].local)
	r.set(func() { r.made(dir) })
	if e := os.MkdirAll(lp(dir), 0o777); e != nil {
		return nil, e
	}
	var size int64
	args := []string{"-s", serial, "pull", "-a"}
	for _, f := range b {
		size += f.size
		args = append(args, f.remote)
	}
	if len(b) == 1 {
		args = append(args, b[0].local)
	} else {
		args = append(args, dir)
	}
	r.set(func() { r.cur, r.live, r.ioStart = b[0].local, 0, 0 })
	var pid, came atomic.Int64
	var gone, stuck, cut, kick atomic.Bool // kick: Datei abbrechen, gleich folgt ein USB-Neustart
	quit, idle := make(chan struct{}), make(chan struct{})
	k := 0 // die Datei, die gerade ankommt
	go func() {
		defer close(idle)
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		var before int64
		var asked time.Time
		for {
			select {
			case <-quit:
				return
			case now := <-t.C:
				for k+1 < len(b) {
					if _, e := os.Stat(lp(b[k+1].local)); e != nil {
						break
					}
					before += b[k].size
					k++
				}
				got := came.Load()
				if p := int(pid.Load()); p != 0 {
					got = procWritten(p)
				}
				if st, e := os.Stat(lp(b[k].local)); e == nil {
					got = max(got, before+min(st.Size(), b[k].size))
				}
				r.set(func() { r.cur, r.packed, r.packedSum = b[k].local, k, before })
				r.tick(now, min(got, size), 0)
				if r.slow.tick(slowMark{now, r.xfer + min(got, size), time.Duration(r.link.rd.Load()), time.Duration(r.link.wr.Load())}, b[k].size) {
					if !cut.Swap(true) && r.slow.due {
						left := float64(before+b[k].size-got) / max(r.slow.rate, 1)
						kick.Store(!a.cfg.NoAdbKick && !r.slowOff && r.slow.busy <= 0.5 && left > slowLeft.Seconds())
						r.set(func() {
							r.slowNote = "Auffällig langsam (" + mbs(r.slow.rate) + "). Nach dieser Datei misst Medusa, woran es liegt"
						})
					}
				}
				r.mu.Lock()
				quiet := now.Sub(r.act)
				r.mu.Unlock()
				if wait := min(adbStall, r.resp); quiet > wait && now.Sub(asked) > wait {
					if asked = now; !adbAlive(serial) {
						gone.Store(true)
					}
				}
				if quiet > r.resp { // „Keine Antwort“: abbrechen und neu anfordern
					stuck.Store(true)
				}
				show(r.view(now))
			}
		}
	}()
	kit, _ := adbG.index()
	bin, crashes, errText := adbBin(), adbG.count(), ""
	halt := func() bool { return stop() || gone.Load() || stuck.Load() || kick.Load() }
	used, pullErr := r.link.pull(serial, b, halt, &came, &cut)
	short := errors.Is(pullErr, errCut)
	torn := used && pullErr != nil && !short && !halt()
	if !used {
		pullErr = a.streamCmdPid(halt, func(l string) {
			if strings.Contains(l, "error") {
				devLog("adb: %s", l)
			}
			if strings.Contains(l, "error") || strings.Contains(l, "daemon") {
				errText += l + "\n"
			}
		}, func(p int) { pid.Store(int64(p)) }, bin, args...)
	}
	close(quit)
	<-idle
	// Andere Größe als beim Einlesen, aber ohne Fehler angekommen: Die Datei hat sich
	// am Handy inzwischen geändert (Datenbanken von WhatsApp, laufende Downloads).
	b = slices.Clone(b)
	newer, partly := map[string]bool{}, map[string]bool{}
	if pullErr == nil && !halt() {
		for i, f := range b {
			st, e := os.Stat(lp(f.local))
			if e != nil || st.Size() == f.size {
				continue
			}
			now, there, ok := adbLook(serial, f.remote)
			devLog("Größe geändert: %s, eingelesen %d, angekommen %d, jetzt am Handy %d (%v %v)", f.remote, f.size, st.Size(), now, there, ok)
			switch {
			case ok && there && (st.Size() == now || st.Size() > f.size && st.Size() < now): // auch wenn sie seitdem weiter wuchs
				b[i].size, newer[f.remote] = st.Size(), true
			case ok && there:
				b[i].size = now
			}
			partly[f.remote] = !newer[f.remote]
			if d := b[i].size - f.size; d != 0 {
				r.set(func() { r.total += d })
			}
		}
	}
	var missing []adbFile
	r.set(func() {
		r.cur, r.live, r.packed, r.packedSum = "", 0, 0, 0
		for _, f := range b {
			if newer[f.remote] {
				r.changed++
			}
			st, e := os.Stat(lp(f.local))
			switch {
			case e == nil && st.Size() == f.size:
				r.sort.done(f.local, f.size)
				r.files++
				r.done += f.size
				r.xfer += f.size
			default:
				missing = append(missing, f)
			}
		}
		r.act = time.Now()
	})
	if now := time.Now(); now.Sub(r.drawn) > 400*time.Millisecond { // viele kurze Aufrufe: trotzdem anzeigen
		r.drawn = now
		r.set(func() { r.cur = b[len(b)-1].local })
		r.tick(now, 0, 0)
		show(r.view(now))
		r.set(func() { r.cur = "" })
	}
	// Angefangene Dateien nicht liegen lassen.
	for _, f := range missing {
		os.Remove(lp(f.local))
	}
	if stop() {
		return nil, errCancelled
	}
	if short || kick.Load() {
		return missing, nil
	}
	if ended := (*exec.ExitError)(nil); errors.As(pullErr, &ended) && !gone.Load() && !stuck.Load() {
		if c := exitCode(ended); uint32(c) >= 0xC0000000 && c != -1 {
			adbNoted(kit, "pull", errText, c, false)
		}
	}
	if e := (errDisk{}); errors.As(pullErr, &e) {
		return nil, fmt.Errorf("Das Ziel lässt sich nicht beschreiben:\n%w", e.error)
	}
	if e := (errAway{}); errors.As(pullErr, &e) { // keine Datei kann etwas dafür
		r.set(func() { r.stage = "Handy ist kurz weg, Verbindung kommt wieder" })
		for t0 := time.Now(); time.Since(t0) < time.Second && !stop(); time.Sleep(50 * time.Millisecond) {
			show(r.view(time.Now()))
		}
		r.set(func() { r.stage, r.act = "", time.Now() })
		return missing, nil
	}
	if torn {
		r.tears++
		devLog("Verbindung zum Handy riss ab (%d-mal bisher), %d von %d Dateien fehlen noch: %v", r.tears, len(missing), len(b), pullErr)
	}
	if len(missing) > 0 && (gone.Load() || !adbAlive(serial)) {
		return missing, nil
	}
	if len(missing) > 0 && torn { // das Handy ist gleich wieder da
		bad := missing[0].remote
		if r.byFile[bad]++; r.byFile[bad] >= adbTries {
			r.refuse(bad, fmt.Sprintf("dabei riss die Verbindung %d-mal ab", adbTries))
			missing = missing[1:]
		}
		return missing, nil
	}
	if len(missing) > 0 && !stuck.Load() {
		if adbG.count() > crashes && r.byFile[missing[0].remote] < adbTries { // abgestürzt: Die Dateien können nichts dafür
			if len(b) == 1 {
				r.byFile[missing[0].remote]++
			}
			return missing, nil
		}
		if len(b) > 1 { // Rest noch einmal einzeln, erst dann gilt er als nicht lesbar
			for _, f := range missing {
				r.alone[f.remote] = true
			}
			return missing, nil
		}
	}
	if stuck.Load() {
		bad := b[k].remote
		r.still = true
		r.byFile[bad]++
		devLog("%v lang keine Daten bei %s, Versuch %d", r.resp, bad, r.byFile[bad])
		if r.byFile[bad] >= adbTries {
			missing = slices.DeleteFunc(missing, func(f adbFile) bool { return f.remote == bad })
			r.refuse(bad, fmt.Sprintf("%d-mal kamen keine Daten vom Handy", adbTries))
		}
		return missing, nil
	}
	for i, f := range missing { // höchstens eine, geholt wurde sie allein
		_, there, ok := adbLook(serial, f.remote)
		if !ok && !adbAlive(serial) {
			return missing[i:], nil
		}
		switch {
		case ok && !there:
			devLog("Am Handy nicht mehr da: %s", f.remote)
			r.set(func() {
				r.vanished++
				r.total -= f.size
				r.plan.total--
			})
		case partly[f.remote]: // es kommt etwas, aber nicht alles: neu anfordern
			if r.byFile[f.remote]++; r.byFile[f.remote] < adbTries {
				rest = append(rest, f)
			} else {
				r.refuse(f.remote, fmt.Sprintf("kam %d-mal unvollständig an", adbTries))
			}
		default:
			r.refuse(f.remote, "Android gibt sie nicht frei, vermutlich geschützt")
			if ok {
				r.final[f.remote] = true
			}
		}
	}
	if len(missing) > 0 {
		devLog("%d Dateien nicht angekommen in %s (%v)", len(missing), dir, pullErr)
	}
	return rest, nil
}

// phoneUse: womit der Speicher des Handys belegt ist, laut Android selbst (geht
// nur mit USB-Debugging und genau einem angeschlossenen Handy). "" = unbekannt.
func phoneUse(serial string) string {
	if serial == "" {
		var ready []string
		for _, s := range adbDeviceStates() {
			if s.state == "device" {
				ready = append(ready, s.serial)
			}
		}
		if len(ready) != 1 {
			return ""
		}
		serial = ready[0]
	}
	out, err := adbRunT(adbQuick, "-s", serial, "shell", "dumpsys", "diskstats")
	if err != nil {
		return ""
	}
	devLog("diskstats: %.600s", out)
	return parseDiskstats(out)
}

func parseDiskstats(out string) string {
	names := []struct{ key, text string }{{"App Size", "Apps"}, {"App Data Size", "App-Daten"}, {"App Cache Size", "App-Zwischenspeicher"},
		{"System Size", "Android selbst"}, {"Photos Size", "Fotos"}, {"Videos Size", "Videos"}, {"Audio Size", "Musik"},
		{"Downloads Size", "Downloads"}, {"Other Size", "Sonstiges"}}
	vals := map[string]int64{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok {
			var n int64
			if _, err := fmt.Sscan(strings.TrimSpace(v), &n); err == nil {
				vals[k] = n
			}
		}
	}
	var parts []string
	for _, n := range names {
		if vals[n.key] > 50<<20 {
			parts = append(parts, n.text+" "+human(vals[n.key]))
		}
	}
	return strings.Join(parts, ", ")
}

// adbLocalName: Zielname eines Geräteordners („/sdcard“ -> „Interner Speicher“).
func adbLocalName(unix string) string {
	switch u := strings.TrimRight(unix, "/"); {
	case u == "":
		return "Stammverzeichnis"
	case u == "/sdcard":
		return "Interner Speicher"
	case strings.HasPrefix(u, "/storage/") && strings.Count(u, "/") == 2:
		return "SD-Karte " + safeName(u[len("/storage/"):])
	default:
		return safeName(gopath.Base(u))
	}
}

// --- Hinweis beim Anschließen: am Handy zulassen ---

// adbNoteWaiting merkt neu angeschlossene Handys vor, bei denen USB-Debugging an,
// dieser PC aber noch nicht zugelassen ist (je Anschließen ein Hinweis).
var adbAsked = map[string]bool{}
var adbHint = make(chan string, 4)

func adbNoteWaiting(waiting []string) {
	now := map[string]bool{}
	for _, s := range waiting {
		now[s] = true
		if !adbAsked[s] {
			adbAsked[s] = true
			select {
			case adbHint <- s:
				wake()
			default:
			}
		}
	}
	for s := range adbAsked {
		if !now[s] {
			delete(adbAsked, s)
		}
	}
}

func popAdbHint() (string, bool) {
	select {
	case s := <-adbHint:
		return s, true
	default:
		return "", false
	}
}

// adbAllowDialog wartet, bis das Handy freigegeben ist, und schließt sich dann
// von selbst.
func (a *app) adbAllowDialog(serial string) {
	allowed := false
	a.busyLive("Am Handy jetzt „USB-Debugging zulassen“ antippen!", " (später)", 74, 6, nil, func(stop func() bool, show func(string, []string)) error {
		for t0 := time.Now(); !stop(); {
			state := ""
			for _, s := range adbDeviceStates() {
				if s.serial == serial {
					state = s.state
				}
			}
			switch state {
			case "device":
				allowed = true
				show("Handy angeschlossen", []string{"", "✔ Freigegeben."})
				time.Sleep(900 * time.Millisecond)
				return nil
			case "":
				return nil // wieder abgezogen
			}
			l := []string{"USB-Debugging ist an, dieser PC ist aber noch nicht zugelassen.", "",
				"1. Handy entsperren", "2. Häkchen bei „Von diesem Computer immer zulassen“", "3. „Zulassen“ antippen"}
			if time.Since(t0) > 25*time.Second {
				l = append(l, "Keine Frage am Handy? Kabel kurz abziehen und wieder anstecken.")
			}
			show("Handy angeschlossen", l)
			time.Sleep(time.Second)
		}
		return nil
	})
	if allowed {
		adbMu.Lock()
		adbDevAt = time.Time{} // Geräteliste gleich neu lesen
		adbMu.Unlock()
		a.drives = listDrives()
	}
}
