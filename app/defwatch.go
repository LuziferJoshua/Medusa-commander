package app

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Defender bei Handy-Kopien: Medusa und der Zielordner sind von der Prüfung
// ausgenommen (defhold.go). Daneben misst Medusa, wie viel Prozessor Defender, Medusa
// und adb.exe wirklich brauchen – nur daran sieht man, ob die Ausnahme wirkt.

// ---- Ausnahmen merken ----

// Stürzt Medusa während einer Kopie ab, stünden die Ausnahmen sonst für immer in
// Windows. Deshalb steht in dieser Datei, was gerade ausgenommen ist.
type defOpen struct {
	Paths, Procs []string
	Own          string // Medusa selbst, bleibt mit Absicht dauerhaft ausgenommen
}

var (
	defOpenMu  sync.Mutex
	defOpenNow defOpen
)

func defOpenFile() string { return filepath.Join(appDir(), "defender-offen.json") }

func defOpenSave() {
	if len(defOpenNow.Paths)+len(defOpenNow.Procs) == 0 && defOpenNow.Own == "" {
		os.Remove(defOpenFile())
		return
	}
	b, _ := json.Marshal(defOpenNow)
	os.WriteFile(defOpenFile(), b, 0o644)
}

func defOpenAdd(paths, procs []string) {
	defOpenMu.Lock()
	defer defOpenMu.Unlock()
	defOpenNow.Paths = append(defOpenNow.Paths, paths...)
	defOpenNow.Procs = append(defOpenNow.Procs, procs...)
	defOpenSave()
}

func defOpenDone(paths, procs []string) {
	defOpenMu.Lock()
	defer defOpenMu.Unlock()
	drop := func(l, x []string) []string {
		return slices.DeleteFunc(l, func(s string) bool { return slices.Contains(x, s) })
	}
	defOpenNow.Paths, defOpenNow.Procs = drop(defOpenNow.Paths, paths), drop(defOpenNow.Procs, procs)
	defOpenSave()
}

// defOwn: Medusas eigene dauerhafte Ausnahme, falls Medusa sie selbst eingetragen hat.
func defOwn() (exe string, ok bool) {
	defOpenMu.Lock()
	defer defOpenMu.Unlock()
	return defOpenNow.Own, defOpenNow.Own != ""
}

func defOwnSet(exe string) {
	defOpenMu.Lock()
	defer defOpenMu.Unlock()
	defOpenNow.Own = exe
	defOpenSave()
}

// defCleanup nimmt beim Start zurück, was nach einem Absturz stehen blieb.
func defCleanup(undo func(paths, procs []string) error) {
	b, err := os.ReadFile(defOpenFile())
	var o defOpen
	if err != nil || json.Unmarshal(b, &o) != nil {
		return
	}
	defOpenMu.Lock()
	defOpenNow.Own = o.Own
	defOpenMu.Unlock()
	if len(o.Paths)+len(o.Procs) == 0 {
		return
	}
	err = undo(o.Paths, o.Procs)
	devLog("Defender: übrig gebliebene Ausnahmen zurückgenommen: %v %v (%v)", o.Paths, o.Procs, err)
	if err == nil {
		defOpenDone(o.Paths, o.Procs)
	}
}

// ---- Ausnahme während einer Handy-Kopie ----

const (
	defOff   = iota // Beschleunigung ist nicht eingeschaltet
	defOn           // Zielordner ist ausgenommen
	defBlock        // Windows ließ es nicht zu
)

var defState atomic.Int32

// defenderOff nimmt den Zielordner aus der Prüfung, wenn das eingeschaltet ist. back
// gehört ans Ende der Kopie und darf mehrmals aufgerufen werden.
//
// Auf den Ordner kommt es an: Bei MTP schreibt Windows (PowerShell) die Dateien, beim
// USB-Debugging zum Teil adb.exe. Medusas eigene Ausnahme deckt das nicht ab.
func (a *app) defenderOff(dst ...string) (back func()) {
	defState.Store(defOff)
	if slowEdition || !a.cfg.Defender {
		return func() {}
	}
	defState.Store(defBlock)
	take := func() {
		ok, err := defHeld.take(dst)
		if ok {
			defState.Store(defOn)
		}
		if err != nil {
			devLog("Defender: %v nicht ausgenommen: %v", dst, err)
		}
	}
	if defHeld.has(dst) {
		take() // noch von der letzten Kopie ausgenommen
	} else {
		a.busy("Windows-Defender", func(_ func() bool, show func(string)) error {
			show("Zielordner wird für die Kopie von der Prüfung ausgenommen ...")
			take()
			return nil
		})
	}
	return sync.OnceFunc(defHeld.release)
}

// jobDirs: alle Zielordner einer Handy-Kopie, mit denen zum Einsortieren.
func jobDirs[T any](jobs []T, of func(T) (string, *sorter)) (l []string) {
	for _, j := range jobs {
		dst, s := of(j)
		l = append(l, dst)
		if s != nil {
			l = append(l, s.dst, s.stage)
		}
	}
	return slices.DeleteFunc(l, func(s string) bool { return s == "" })
}

// defenderAsk warnt vor einer Handy-Kopie, wenn Defender dabei alles mitprüft.
// false = abgebrochen. inTest: vor dem Geschwindigkeitstest; die Kopie direkt
// danach fragt dann nicht noch einmal.
func (a *app) defenderAsk(inTest bool) bool {
	asked := a.defAsked
	a.defAsked = inTest
	if slowEdition || a.cfg.Defender || a.cfg.NoDefAsk || asked && !inTest || !defenderPresent() {
		return true
	}
	switch a.choose("⚠ Windows-Defender bremst",
		"Die Defender-Beschleunigung ist ausgeschaltet. Defender prüft dann jede\n"+
			"kopierte Datei mit. Das kostet viel Prozessorleistung, vor allem bei\n"+
			"vielen kleinen Dateien.\n\n"+
			"Eingeschaltet lässt Defender Medusa dauerhaft in Ruhe und den Zielordner,\n"+
			"solange kopiert wird. Downloads und Apps vom Handy prüft er dann nicht\n"+
			"beim Kopieren, sondern normalerweise erst beim Öffnen.\n\n"+
			"Bei fremden Dateien, denen du nicht vertraust: aus lassen.", false, "Einschalten", "Ohne weiter", "Nicht mehr fragen", "Abbrechen") {
	case 0:
		if !isAdmin() {
			a.defenderSetup() // bietet den Neustart als Administrator an
			return !a.quit
		}
		a.cfg.Defender, a.cfg.NoDefAsk = true, false
		a.cfg.save()
	case 1:
	case 2:
		a.cfg.NoDefAsk = true
		a.cfg.save()
	default:
		a.defAsked = false
		return false
	}
	return true
}

// ---- Prozessorlast ----

// cpuUse: Anteil am ganzen Prozessor in Prozent.
type cpuUse struct{ def, own, adb, all float64 }

// cpuRaw: verbrauchte Rechenzeit seit dem Start der Prozesse, all und idle für den PC.
type cpuRaw struct{ def, own, adb, all, idle time.Duration }

func (n cpuRaw) since(o cpuRaw) (u cpuUse, ok bool) {
	d := float64(n.all - o.all)
	if d <= 0 {
		return u, false
	}
	p := func(n, o time.Duration) float64 { return min(max(float64(n-o)/d*100, 0), 100) }
	return cpuUse{p(n.def, o.def), p(n.own, o.own), p(n.adb, o.adb), 100 - p(n.idle, o.idle)}, true
}

// cpuMeter misst während einer Kopie mit.
type cpuMeter struct {
	mu    sync.Mutex
	now   cpuUse
	sum   cpuUse
	peak  cpuUse
	n     int
	by    map[string]*defKind // Last von Defender je Dateiart und Dateigröße
	hot   time.Time           // letzter Eintrag im Protokoll über viel Last
	stop  chan struct{}
	ended sync.Once
}

const cpuEvery = 2 * time.Second

// defKind: Last von Defender, während Dateien dieser Art kamen.
type defKind struct {
	sum, peak float64
	n         int
}

// cpuAt: was gerade kopiert wird, und wie viel bisher ankam.
type cpuAt struct {
	file  string
	files int
	bytes int64
}

func (r *mtpRun) cpuAt() cpuAt {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cpuAt{r.cur, r.files + r.packed, r.shown}
}

// cpuKinds: Art und Größe der Dateien seit der letzten Messung.
func cpuKinds(was, now cpuAt) (l []string) {
	base := filepath.Base(strings.ReplaceAll(now.file, `\`, "/"))
	if e := strings.ToUpper(strings.TrimPrefix(filepath.Ext(base), ".")); e != "" && len(e) <= 6 {
		l = append(l, e)
	} else if now.file != "" {
		l = append(l, "ohne Endung")
	}
	switch n, b := now.files-was.files, now.bytes-was.bytes; {
	case n > 0 && b/int64(n) < 500<<10:
		l = append(l, "kleine")
	case b > 0:
		l = append(l, "große")
	}
	return l
}

func startCPU(at func() cpuAt) *cpuMeter {
	m := &cpuMeter{stop: make(chan struct{})}
	go func() {
		old, ok := cpuTimes()
		if !ok {
			return
		}
		t := time.NewTicker(cpuEvery)
		defer t.Stop()
		said := time.Now()
		var was cpuAt
		for {
			select {
			case <-m.stop:
				return
			case <-t.C:
				now, ok := cpuTimes()
				if !ok {
					continue
				}
				if u, ok := now.since(old); ok {
					m.add(u)
					if at != nil {
						is := at()
						m.addKinds(u, cpuKinds(was, is), is.file)
						was = is
					}
				}
				old = now
				if time.Since(said) > 30*time.Second { // zum Nachsehen: was lief, als es stockte
					said = time.Now()
					devLog("%s", strings.Join(m.lines(), " | "))
				}
			}
		}
	}()
	return m
}

func (m *cpuMeter) close() {
	if m != nil {
		m.ended.Do(func() { close(m.stop) })
	}
}

func (m *cpuMeter) add(u cpuUse) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = u
	m.n++
	m.sum = cpuUse{m.sum.def + u.def, m.sum.own + u.own, m.sum.adb + u.adb, m.sum.all + u.all}
	m.peak = cpuUse{max(m.peak.def, u.def), max(m.peak.own, u.own), max(m.peak.adb, u.adb), max(m.peak.all, u.all)}
}

func (m *cpuMeter) addKinds(u cpuUse, kinds []string, file string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.by == nil {
		m.by = map[string]*defKind{}
	}
	for _, k := range kinds {
		if m.by[k] == nil {
			m.by[k] = &defKind{}
		}
		d := m.by[k]
		d.sum, d.peak, d.n = d.sum+u.def, max(d.peak, u.def), d.n+1
	}
	if u.def >= 40 && time.Since(m.hot) > 10*time.Second {
		m.hot = time.Now()
		devLog("Defender %.0f %% (PC %.0f %%) bei %s, %v", u.def, u.all, filepath.Base(strings.ReplaceAll(file, `\`, "/")), kinds)
	}
}

// kindText: bei welchen Dateien Defender am meisten rechnet. Zwei Messungen sind
// das Mindeste für ein Urteil.
func (m *cpuMeter) kindText() string {
	var exts []string
	for k, d := range m.by {
		if d.n >= 2 && k != "kleine" && k != "große" {
			exts = append(exts, k)
		}
	}
	avg := func(k string) float64 { return m.by[k].sum / float64(m.by[k].n) }
	slices.SortFunc(exts, func(a, b string) int {
		if x, y := avg(a), avg(b); x != y {
			return map[bool]int{true: -1, false: 1}[x > y]
		}
		return strings.Compare(a, b)
	})
	s := ""
	if len(exts) > 0 {
		var l []string
		for _, k := range exts[:min(len(exts), 5)] {
			l = append(l, fmt.Sprintf("%s %.0f %%", k, avg(k)))
		}
		s = "\nDefender nach Dateiart: " + strings.Join(l, ", ")
	}
	if a, b := m.by["kleine"], m.by["große"]; a != nil && b != nil && a.n >= 2 && b.n >= 2 {
		s += fmt.Sprintf("\nDefender nach Größe: unter 500 KB %.0f %%, darüber %.0f %%", avg("kleine"), avg("große"))
	}
	return s
}

const defBusy = 15 // Prozent: so viel braucht Defender nur, wenn er mitprüft

// lines: die Zeilen im Kopierfenster, leer = noch nicht gemessen. Auslastung und
// Ausnahme stehen getrennt, sonst liest sich die Prozentzahl wie die Wirkung.
func (m *cpuMeter) lines() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n == 0 {
		return nil
	}
	u := m.now
	s := fmt.Sprintf("Auslastung: Windows-Defender %.0f %% · Medusa %.0f %%", u.def, u.own)
	if m.peak.adb >= 0.5 { // bei MTP ist adb.exe nicht beteiligt
		s += fmt.Sprintf(" · adb.exe %.0f %%", u.adb)
	}
	l := []string{s + fmt.Sprintf(" · PC %.0f %%", u.all)}
	switch busy := u.def >= defBusy; {
	case defState.Load() == defOn && busy:
		l = append(l, "⚠ Defender arbeitet trotz Ausnahme")
	case defState.Load() == defOn:
		l = append(l, "Defender-Ausnahme: eingeschaltet")
	case defState.Load() == defBlock:
		l = append(l, "⚠ Defender-Ausnahme: von Windows abgelehnt")
	case busy && !slowEdition:
		l = append(l, "⚠ Defender-Ausnahme: aus, Defender prüft mit")
	}
	return l
}

// text: der Schnitt für die Abschlussmeldung.
func (m *cpuMeter) text() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n < 3 {
		return ""
	}
	p := func(name string, sum, peak float64) string {
		return fmt.Sprintf("%s %.0f %% (Spitze %.0f)", name, sum/float64(m.n), peak)
	}
	s := "\n\nProzessorlast im Schnitt:\n" + p("Defender", m.sum.def, m.peak.def) + ", " + p("Medusa", m.sum.own, m.peak.own) + ",\n" +
		p("adb.exe", m.sum.adb, m.peak.adb) + ", " + p("ganzer PC", m.sum.all, m.peak.all) + m.kindText()
	devLog("%s", strings.Join(strings.Fields(s), " "))
	switch st := defState.Load(); {
	case st == defOn && m.sum.def/float64(m.n) >= defBusy:
		s += "\n⚠ Defender hat trotz Ausnahme viel gearbeitet."
	case st == defOn:
		s += "\n✔ Der Zielordner war von der Defender-Prüfung ausgenommen."
	case st == defBlock:
		s += "\n⚠ Windows ließ die Defender-Ausnahme nicht zu."
	}
	return s
}

// ---- Probe: Wirkt die Ausnahme? ----

type defProbe struct {
	without, with time.Duration // Rechenzeit von Defender für dieselbe Arbeit
	blocked       bool
	err           error
}

const (
	defProbeN    = 200
	defProbeSize = 64 << 10
)

func (p defProbe) works() bool { return p.err == nil && !p.blocked && p.with*2 <= p.without }

// clear: Defender war ohne Ausnahme beschäftigt genug für ein Urteil.
func (p defProbe) clear() bool { return p.err == nil && p.without >= 150*time.Millisecond }

func (p defProbe) text() string {
	if p.err != nil {
		return "⚠ Defender-Prüfung nicht möglich:\n" + p.err.Error()
	}
	t := fmt.Sprintf("Medusa hat %d kleine Dateien geschrieben und gelesen.\nRechenzeit von Defender dafür:\n\n  ohne Ausnahme:  %.2f s\n  mit Ausnahme:   %.2f s\n\n", defProbeN, p.without.Seconds(), p.with.Seconds())
	switch {
	case p.blocked:
		return t + "⚠ Windows hat die Ausnahme nicht übernommen. Meist blockiert sie der\nManipulationsschutz. Dann hilft nur ein Ausschluss von Hand in der\nWindows-Sicherheit."
	case !p.clear():
		return t + "Defender hatte kaum etwas zu tun, ein Vergleich ist so nicht möglich.\nOb die Ausnahme beim Kopieren wirkt, zeigt die Zeile im Kopierfenster."
	case p.works():
		return t + "✔ Die Ausnahme wirkt."
	}
	return t + "⚠ Die Ausnahme ist eingetragen, Defender arbeitet aber fast genauso viel."
}

// kind: kurz für den Vergleich mit der letzten Prüfung.
func (p defProbe) kind() string {
	switch {
	case p.err != nil:
		return "fehler"
	case p.blocked:
		return "blockiert"
	case !p.clear():
		return "unklar"
	case p.works():
		return "wirkt"
	}
	return "wirkungslos"
}

// probeDefender schreibt dieselbe Menge neuer Dateien einmal ohne und einmal mit
// Ausnahme und vergleicht, wie viel Defender dabei rechnet.
func probeDefender() (p defProbe) {
	defer defPause()() // der erste Durchgang braucht Defender
	root := filepath.Join(appDir(), "defender-probe")
	os.RemoveAll(root)
	defer os.RemoveAll(root)
	run := func(dir string) time.Duration {
		os.MkdirAll(dir, 0o777)
		a, ok := cpuTimes()
		if !ok {
			p.err = fmt.Errorf("Die Rechenzeit von Defender lässt sich nicht lesen.")
			return 0
		}
		b := make([]byte, defProbeSize)
		for i := range defProbeN {
			for k := range b {
				b[k] = byte(rand.Uint32())
			}
			f := filepath.Join(dir, fmt.Sprintf("probe %d.dat", i))
			if p.err = os.WriteFile(f, b, 0o644); p.err != nil {
				return 0
			}
			os.ReadFile(f)
		}
		time.Sleep(1500 * time.Millisecond) // Defender prüft auch danach noch
		z, _ := cpuTimes()
		return max(z.def-a.def, 0)
	}
	if p.without = run(filepath.Join(root, "ohne")); p.err != nil {
		return p
	}
	with := filepath.Join(root, "mit")
	os.MkdirAll(with, 0o777)
	undo, blocked, err := defTrial(with)
	if err != nil {
		p.err = err
		return p
	}
	defer undo()
	p.blocked = blocked
	time.Sleep(time.Second)
	p.with = run(with)
	devLog("Defender-Probe: ohne %v, mit %v, blockiert %v (%v)", p.without, p.with, p.blocked, p.err)
	return p
}

// startDefender räumt nach dem Start auf und sieht nach, ob Medusa noch ausgenommen
// ist. Gemessen oder umgeschaltet wird dabei nichts. Eine Meldung kommt nur, wenn
// Windows die Ausnahme neuerdings ablehnt.
func (a *app) startDefender(on bool, last string) {
	if !isAdmin() {
		return
	}
	defCleanup(removeExclusions)
	if slowEdition || !on {
		defLetGo(removeExclusions) // Einstellung ist aus: dann auch keine dauerhafte Ausnahme
		return
	}
	if !defenderPresent() {
		return
	}
	now := "wirkt"
	if ok, err := defEnsure(addExclusions); err != nil {
		devLog("Defender: Nachsehen beim Start ging nicht: %v", err)
		return
	} else if !ok {
		now = "blockiert"
	}
	if now != last {
		a.defNews.Store(&now)
		a.wakeUp()
	}
}

func (a *app) showDefNews(now string) {
	if slowEdition {
		return
	}
	a.cfg.DefenderSeen = now
	a.cfg.save()
	if now == "blockiert" {
		a.message("Windows-Defender", "⚠ Windows lässt die Ausnahme für Medusa nicht zu. Meist blockiert sie der\nManipulationsschutz. Dann hilft nur ein Ausschluss von Hand in der\nWindows-Sicherheit.")
	}
}

func (a *app) runDefProbe() (p defProbe) {
	if slowEdition {
		return
	}
	a.busy("Windows-Defender", func(_ func() bool, show func(string)) error {
		show("Es wird gemessen, ob die Ausnahme wirkt (etwa 10 Sekunden) ...")
		p = probeDefender()
		return nil
	})
	return p
}
