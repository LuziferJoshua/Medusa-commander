package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mattn/go-runewidth"
	"time"

	"medusa2/tcl"
)

// Ein Auftrag in der Warteschlange. Aufträge werden NACHEINANDER abgearbeitet,
// nie gleichzeitig – so behindern sie sich auf der Platte nicht.
type task struct {
	sorted      map[string]fileItem // „Dateien sortieren“: Zielpfad (klein) → was dorthin kommt
	verb, label string
	plan        *plan
	opt         options
	skipped     int
	dst         string
	src         []source
	j           *job // gesetzt, sobald der Auftrag läuft
	done        bool
	costKey     string    // Quelle und Ziel, für die Schätzung beim nächsten Mal
	avg         pace      // wirkliches Tempo
	proto       bool      // danach das vollständige Kopierprotokoll zeigen
	group       *fixGroup // aus der Liste „Zu lange Namen“
	sizes       avgWin    // Durchschnittsgröße der letzten 30 s
}

func (a *app) enqueue(t *task) {
	if t.dst != "" {
		a.recordWork(t.dst) // Zielordner als Arbeitsverzeichnis merken
	}
	if len(t.src) > 0 {
		a.recordWork(filepath.Dir(t.src[0].path)) // Quellordner merken
	}
	a.jobsMu.Lock()
	a.jobs = append(a.jobs, t)
	a.jobsMu.Unlock()
	select {
	case a.jobWake <- struct{}{}:
	default:
	}
}

// runQueue arbeitet die Warteschlange im Hintergrund ab, einen Auftrag nach dem
// anderen. Diese Routine zeichnet NICHTS und liest keine Tasten (das macht nur
// die Hauptschleife) – sie startet den Auftrag und sammelt den Bericht.
func (a *app) runQueue() {
	for {
		a.jobsMu.Lock()
		var t *task
		for _, x := range a.jobs {
			if !x.done && x.j == nil {
				t = x
				break
			}
		}
		a.jobsMu.Unlock()
		if t == nil {
			select {
			case <-a.jobWake:
			case <-time.After(time.Second):
			}
			continue
		}
		j := newJob(t.plan, t.opt)
		if t.opt.StallSpin {
			dst := t.dst
			j.spinFn = func() error { return spinDrive(dst) }
		}
		var restore func()
		if !slowEdition && a.cfg.Defender && defenderPresent() {
			var ps []string
			a.jobsMu.Lock()
			for _, x := range a.jobs { // gleich für alle wartenden Aufträge: nur einmal umschalten
				if x.done {
					continue
				}
				for _, s := range x.src {
					ps = append(ps, s.path)
				}
				if x.dst != "" {
					ps = append(ps, x.dst)
				}
			}
			a.jobsMu.Unlock()
			if _, err := defHeld.take(ps); err != nil {
				devLog("Defender: %v nicht ausgenommen: %v", ps, err)
			}
			restore = defHeld.release
		}
		a.jobsMu.Lock()
		t.j = j
		a.jobsMu.Unlock()
		stop := keepAwake()
		j.power = watchPower(sourcePaths(t.src), []string{t.dst}, j.event, j.finished)
		go j.run()
		tick := time.NewTicker(500 * time.Millisecond)
		for running := true; running; {
			select {
			case <-j.finished:
				running = false
			case now := <-tick.C:
				j.etaTick(now)
				j.moveTick(now)
				a.s.PostEvent(tcl.NewEventInterrupt(nil)) // Leiste im Hauptfenster auffrischen
			}
		}
		tick.Stop()
		stop()
		if restore != nil {
			restore()
		}
		var ch idxChange
		ch.ofPlan(t.plan, t.opt.Move)
		ch.apply()
		rep := buildReport(j, t.skipped, t.label)
		logCopy(rep)
		rep.task = t
		a.jobsMu.Lock()
		t.done = true
		out := a.jobs[:0]
		for _, x := range a.jobs {
			if !x.done {
				out = append(out, x)
			}
		}
		a.jobs = out
		if c, ok := j.cost(); ok && t.costKey != "" {
			rep.costKey, rep.cost = t.costKey, c
		}
		last := len(out) == 0
		show := true
		if g := t.group; g != nil {
			g.pending--
			if !rep.bad && !j.cancelled.Load() { // eine Meldung für alle zusammen
				g.files++
				g.bytes += t.plan.bytes
				rep, show = g.report()
			} else if !g.closed { // steht in der Liste
				show = false
			}
			last = last && g.closed
		}
		if show {
			a.jobReports = append(a.jobReports, rep)
		}
		a.jobsMu.Unlock()
		if last { // erst nach dem letzten wartenden Auftrag
			snakeSound(j.cancelled.Load())
		}
		a.s.PostEvent(tcl.NewEventInterrupt(nil))
	}
}

// running liefert den gerade laufenden Auftrag (oder nil) und die Zahl wartender.
func (a *app) running() (*task, int) {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	var run *task
	waiting := 0
	for _, x := range a.jobs {
		if x.j != nil && !x.done {
			run = x
		} else if !x.done {
			waiting++
		}
	}
	return run, waiting
}

// popReport holt den nächsten fertigen Bericht zum Anzeigen.
func (a *app) popReport() (jobReport, bool) {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	if len(a.jobReports) == 0 {
		return jobReport{}, false
	}
	r := a.jobReports[0]
	a.jobReports = a.jobReports[1:]
	return r, true
}

func (a *app) jobsActive() int {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	return len(a.jobs)
}

// drawQueueStrip zeigt unten rechts die Aufträge übereinander: oben den
// laufenden, darunter die wartenden – sie starten der Reihe nach. Ab drei
// Aufträgen ist die Warteschlange zugeklappt und zeigt nur den zuletzt
// hinzugefügten; ein Klick darauf klappt sie auf bzw. zu.
func (a *app) drawQueueStrip() {
	a.queueRow = -1
	stripY.Store(0)
	a.jobsMu.Lock()
	jobs := append([]*task(nil), a.jobs...)
	running := make([]*job, len(jobs))
	for i, t := range jobs {
		running[i] = t.j
	}
	a.jobsMu.Unlock()
	if len(jobs) == 0 {
		return
	}
	most := max(a.h/2, 3)
	fold := -1 // Zeile zum Auf-/Zuklappen
	var lines []string
	for i, t := range jobs {
		j := running[i]
		if len(jobs) > 2 && j == nil && fold < 0 {
			fold = len(lines)
			last := jobs[len(jobs)-1]
			if !a.queueOpen {
				lines = append(lines, fmt.Sprintf("▸ Warteschlange (%d) · zuletzt: %s %s (%s)", len(jobs)-i, last.verb, last.label, human(last.plan.bytes)))
				break
			}
			lines = append(lines, fmt.Sprintf("▾ Warteschlange (%d)", len(jobs)-i))
		}
		if i == most-1 && len(jobs) > most {
			lines = append(lines, fmt.Sprintf("… und %d weitere warten", len(jobs)-i))
			break
		}
		if j == nil {
			lines = append(lines, fmt.Sprintf("%d. wartet  %s %s (%s)", i+1, t.verb, t.label, human(t.plan.bytes)))
			continue
		}
		p := 0.0
		if t.plan.bytes > 0 {
			p = float64(j.done.Load()) / float64(t.plan.bytes) * 100
		}
		now := time.Now()
		if len(t.sizes.pts) == 0 && now.Sub(j.start) < avgSpan {
			t.sizes.add(j.start, 0, 0)
		}
		t.avg.add(j, now)
		t.sizes.add(now, int(j.filesOK.Load()), j.bytesOK.Load())
		rate, size := t.avg.rate(), ""
		if avg, n := t.sizes.get(); n > 0 {
			size = "  Ø " + human(avg) + " je Datei"
		}
		left := j.etaText()
		if left != "" {
			left = "  " + left
		}
		if why := j.why(now); why != "" { // statt „0 B/s“ der Grund
			lines = append(lines, fmt.Sprintf("► %s %s %.0f%% von %s  %s", t.verb, t.label, p, human(t.plan.bytes), why))
			continue
		}
		lines = append(lines, fmt.Sprintf("► %s %s %.0f%% von %s%s  %s/s (%s)%s", t.verb, t.label, p, human(t.plan.bytes), left, human(int64(rate)), perHour(rate), size))
	}
	lines[len(lines)-1] += " ·Strg+W"
	w := 0
	for _, l := range lines {
		w = max(w, runewidth.StringWidth(l))
	}
	w = min(w, max(a.w-4, 10))
	a.queueX = a.w - w - 2
	stripX.Store(int32(a.queueX))
	stripY.Store(int32(a.h - 1 - len(lines)))
	for i, l := range lines {
		bg := colCursor
		if i == 0 && running[0] != nil {
			bg = colMark
		}
		if i == fold {
			a.queueRow = a.h - 1 - len(lines) + i
		}
		a.solid(a.w-w-2, a.h-1-len(lines)+i, " "+fit(l, w)+" ", colBlack, bg)
		if i != fold {
			a.tip(a.w-w-2, a.h-1-len(lines)+i, w+2, "Doppelklick zeigt den Auftrag mit allen Einzelheiten. Dort kann man ihn auch anhalten oder abbrechen.")
		}
	}
}

const stripPane = -7 // Doppelklick auf die Leiste, siehe lastClickP

// stripAt: Zeile der Auftragsleiste unter der Maus.
func (a *app) stripAt(x, y int) (row int, ok bool) {
	top := int(stripY.Load())
	if len(a.openTasks()) == 0 || top <= 0 || y < top || y >= a.h-1 || x < int(stripX.Load()) {
		return 0, false
	}
	return y - top, true
}

// stripOpen: Die oberste Zeile ist der laufende Auftrag, sonst kommt die Warteschlange.
func (a *app) stripOpen(row int) {
	if l := a.openTasks(); row == 0 && len(l) > 0 {
		if j := a.jobOf(l[0]); j != nil {
			a.watch(j, l[0].verb)
			return
		}
	}
	a.queueView()
}

// queueView: die Warteschlange ansehen und steuern.
func (a *app) queueView() {
	sel := 0
	defer a.wake(250 * time.Millisecond)()
	for {
		jobs := a.openTasks()
		if len(jobs) == 0 {
			return
		}
		sel = clamp(sel, 0, len(jobs)-1)
		n := a.listLive("Warteschlange ("+fmt.Sprint(len(jobs))+")", "Enter = ansehen   Entf = abbrechen/entfernen   Esc = zurück", a.taskLines(jobs), sel,
			func(k *tcl.EventKey, s int) bool {
				if k.Key() == tcl.KeyDelete && s < len(jobs) {
					a.removeTask(jobs[s])
					return true
				}
				return false
			}, func() ([]string, bool) {
				if !slices.Equal(jobs, a.openTasks()) { // ein Auftrag ist fertig oder neu
					return nil, false
				}
				return a.taskLines(jobs), true
			})
		if n == -2 {
			continue
		}
		if n < 0 {
			return
		}
		if j := a.jobOf(jobs[n]); j != nil {
			a.watch(j, jobs[n].verb)
		} else {
			a.message("Warteschlange", "Dieser Auftrag wartet noch. Er startet, sobald der laufende fertig ist.")
		}
		sel = n
	}
}

// openTasks: alle Aufträge, die noch laufen oder warten. Ist die Kopie eines
// Auftrags schon durch, zählt er nicht mehr, auch wenn der Bericht noch entsteht.
func (a *app) openTasks() []*task {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	var out []*task
	for _, t := range a.jobs {
		if t.j != nil {
			select {
			case <-t.j.finished:
				continue
			default:
			}
		}
		out = append(out, t)
	}
	return out
}

func (a *app) jobOf(t *task) *job {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	return t.j
}

func (a *app) taskLines(jobs []*task) []string {
	items := make([]string, len(jobs))
	for i, t := range jobs {
		state := "wartet"
		if j := a.jobOf(t); j != nil {
			p := 0.0
			if t.plan.bytes > 0 {
				p = float64(j.done.Load()) / float64(t.plan.bytes) * 100
			}
			state = fmt.Sprintf("%5.1f%%  %s/s", p, human(int64(t.avg.rate())))
			if why := j.why(time.Now()); why != "" {
				state = fmt.Sprintf("%5.1f%%  %s", p, why)
			}
		}
		items[i] = fmt.Sprintf(" %-9s %-28s %s", t.verb, t.label, state)
	}
	return items
}

func (a *app) removeTask(t *task) {
	a.jobsMu.Lock()
	run := t.j
	if run == nil { // wartender Auftrag: einfach herausnehmen
		out := a.jobs[:0]
		for _, x := range a.jobs {
			if x != t {
				out = append(out, x)
			}
		}
		a.jobs = out
	}
	a.jobsMu.Unlock()
	if run != nil { // laufender Auftrag: nachfragen und abbrechen
		if a.choose("Abbrechen", "Den laufenden Auftrag \""+t.label+"\" abbrechen?", true, "Abbrechen", "Weiterlaufen") == 0 {
			run.cancel()
		}
	}
}

// logCopy hält jeden Auftrag mit Ergebnis fest (…\MedusaCommander\kopien-log.txt).
func logCopy(r jobReport) {
	p := filepath.Join(appDir(), "kopien-log.txt")
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		os.Remove(p)
	}
	if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "%s  %s\n    %s\n", time.Now().Format("02.01.2006 15:04:05"), r.title, strings.ReplaceAll(r.text, "\n", "\n    "))
		f.Close()
	}
}
