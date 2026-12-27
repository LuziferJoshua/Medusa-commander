package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Am Schluss jeder Kopie vom Handy: Menge, Dauer, Durchschnitt, darunter die
// letzten Vorgänge desselben Geräts zum Vergleichen. Alle stehen auch in
// kopierzeiten.txt.

type copyRun struct {
	At    time.Time
	Bytes int64
	Files int
	Took  time.Duration // alles zusammen, samt Einlesen
	Prep  time.Duration // davon Einlesen und Vergleichen, bevor die Kopie begann
	How   string        // Weg und Einstellung
	Q75   float64       // 75-%-Wert des Tempos, 0 = nicht gemessen
}

// paceQ sammelt das Tempo alle paar Sekunden. Der 75-%-Wert sagt, was das Gerät
// schafft: Kurze Spitzen und Hänger verfälschen ihn nicht.
type paceQ struct {
	at  time.Time
	sum int64
	v   []float64
}

const paceEvery = 5 * time.Second

func (q *paceQ) add(now time.Time, sum int64) {
	d := now.Sub(q.at)
	if !q.at.IsZero() && d < paceEvery {
		return
	}
	if d < 3*paceEvery && sum >= q.sum { // sonst war eine Pause: neu ansetzen
		q.v = append(q.v, float64(sum-q.sum)/d.Seconds())
	}
	q.at, q.sum = now, sum
}

func (q *paceQ) q75() float64 {
	if len(q.v) < 4 {
		return 0
	}
	v := slices.Sorted(slices.Values(q.v))
	return v[(len(v)*3+3)/4-1]
}

// phoneSpeed: der 75-%-Wert der größten der letzten Kopien, 0 = noch keine.
func phoneSpeed(runs []copyRun) (v float64) {
	most := int64(0)
	for _, c := range runs {
		s := c.Q75
		if net := c.Took - c.Prep; s == 0 && net >= time.Second { // ältere Kopien: Schnitt ohne Einlesen
			s = float64(c.Bytes) / net.Seconds()
		}
		if s > 0 && c.Bytes > most {
			v, most = s, c.Bytes
		}
	}
	return v
}

const runKeep = 3 // so viele ältere zeigt die Meldung

func longDur(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return fmt.Sprintf("%d min %d s", s/60, s%60)
	}
	return fmt.Sprintf("%d h %d min %d s", s/3600, s/60%60, s%60)
}

func (c copyRun) speed() float64 {
	if c.Took < time.Second/2 {
		return 0
	}
	return float64(c.Bytes) / c.Took.Seconds()
}

func (c copyRun) text() string {
	s := fmt.Sprintf("%s (%s Dateien) in %s", human(c.Bytes), thousands(int64(c.Files)), longDur(c.Took))
	if v := c.speed(); v > 0 {
		s += fmt.Sprintf("\nDurchschnitt: %s (%s), %s Dateien je Minute", mbs(v), perHour(v), thousands(int64(float64(c.Files)/c.Took.Minutes()+0.5)))
	}
	if net := c.Took - c.Prep; c.Prep >= 2*time.Second && net >= time.Second {
		s += fmt.Sprintf("\nDavon Einlesen %s, reines Kopieren %s mit %s", longDur(c.Prep), longDur(net), mbs(float64(c.Bytes)/net.Seconds()))
	}
	return s + "\n" + c.How
}

// short: eine Zeile für den Vergleich.
func (c copyRun) short() string {
	s := c.At.Format("02.01. 15:04") + "  " + human(c.Bytes) + " in " + longDur(c.Took)
	if v := c.speed(); v > 0 {
		s += ", " + mbs(v)
	}
	return s + "\n   " + c.How
}

func setText(s tuneSet) string {
	if s.Files <= 1 {
		return "einzeln"
	}
	return fmt.Sprintf("%d auf einmal", s.Files)
}

// runDone hält den Vorgang fest und liefert den Text für die Meldung. ok: lief
// bis zum Ende. Abgebrochene werden gezeigt, zählen aber nicht zum Vergleich.
func (a *app) runDone(r *mtpRun, key, name string, tune *phoneTune, ok bool) string {
	if r.files == 0 || r.xfer <= 0 {
		return ""
	}
	how := "Standard (MTP)"
	if r.adb {
		how = "USB-Debugging"
	}
	if tune != nil {
		how += ", optimale Werte: kleine " + setText(tune.Small) + ", große " + setText(tune.Big)
	} else {
		how += ", " + setText(tuneSet{Files: r.batSize})
	}
	now := time.Now()
	c := copyRun{At: now, Bytes: r.xfer, Files: r.files, Took: now.Sub(r.start), How: how, Q75: r.q.q75()}
	if r.plan.at.After(r.start) {
		c.Prep = r.plan.at.Sub(r.start)
	}
	old := a.cfg.Runs[key]
	s := "\n\nKopiervorgang " + name + ":\n" + c.text()
	miss := ""
	if t := r.left.review(); ok && t != "" {
		miss = "\n" + strings.Replace(strings.Replace(t, ": ", ":\n", 1), ", nach 50", ",\nnach 50", 1)
		devLog("%s", t)
	}
	s += miss + r.cpu.text()
	if r.braked >= time.Second {
		s += "\nCPU-Bremse: insgesamt " + humanDur(r.braked) + " gewartet"
		devLog("CPU-Bremse: %v gewartet", r.braked.Round(time.Second))
	}
	for i := len(old) - 1; i >= 0; i-- {
		if i == len(old)-1 {
			s += "\n\nZum Vergleich, frühere Vorgänge mit diesem Gerät:"
		}
		s += "\n" + old[i].short()
	}
	end := ""
	if ok {
		m := map[string][]copyRun{}
		for k, v := range a.cfg.Runs {
			m[k] = v
		}
		l := append(append([]copyRun(nil), old...), c)
		m[key] = l[max(len(l)-runKeep, 0):]
		a.cfg.Runs = m
		a.cfg.save()
	} else {
		end = " (nicht bis zum Ende)"
	}
	if f, e := os.OpenFile(filepath.Join(appDir(), "kopierzeiten.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); e == nil {
		fmt.Fprint(f, strings.ReplaceAll(fmt.Sprintf("%s  %s%s\n%s\n\n", now.Format("02.01.2006 15:04"), name, end, c.text()+miss), "\n", "\r\n"))
		f.Close()
	}
	return s
}
