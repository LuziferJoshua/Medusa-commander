package app

import (
	"fmt"
	"math"
	"time"
)

// Restzeit einer Handy-Kopie. Kleine Dateien kosten vor allem Zeit je Datei, große
// Zeit je Byte. Nur nach Bytes gerechnet springt die Restzeit deshalb bei jedem
// Wechsel zwischen Fotos und Videos. Aus dem bisherigen Verlauf wird bestimmt, wie
// lange ein Byte und wie lange eine Datei dauert. Wie schnell es insgesamt geht,
// sagt der gleitende Durchschnitt: erst über 10 s, dann 30 s, 60 s, 120 s und immer
// weiter verdoppelt bis 5 Stunden, immer an 6 Punkten in gleichem Abstand. Die
// Flanke abwärts richtet sich nur nach der Menge, die noch fehlt, nicht nach der
// Zeit: ab 100 MB 5 Minuten, gleichmäßig hinunter auf 30 s bei 10 MB (etaEnd).
// Angezeigt wird ein Wert, der mit der Uhr herunterzählt. Nachgestellt wird er erst,
// wenn er mehr als 15 % daneben liegt. In den letzten 5 Minuten gilt immer sofort
// das neu Gerechnete.

type etaPoint struct {
	t     float64 // Sekunden seit Beginn, ohne Pausen
	bytes float64
	files float64
}

// etaTold: Zur Zeit t stand da, dass es insgesamt sum Sekunden dauert.
type etaTold struct{ t, sum float64 }

type etaEst struct {
	start  time.Time
	paused time.Duration
	win    float64 // Zeitraum des gleitenden Durchschnitts in Sekunden
	pts    []etaPoint
	peak   float64 // höchstes Tempo über mehrere Sekunden, Bytes/s
	shown  float64 // angezeigte Restzeit in Sekunden, 0 = noch keine
	at     float64
	calc   float64 // wann zuletzt neu gerechnet wurde
	want   float64 // und was dabei herauskam
	pull   bool    // Anzeige wird gerade nachgestellt
	disp   int     // Sekunden, wie sie dastehen
	told   []etaTold
}

const (
	etaFirst = 10.0 // erster Zeitraum; vorher gibt es keine Restzeit
	etaLast  = 5 * 3600.0
	etaOff   = 0.15  // ab dieser Abweichung wird nachgestellt,
	etaNear  = 0.02  // bis sie so klein ist
	etaExact = 300.0 // letzte Sekunden, in denen immer voll korrigiert wird
	etaDots  = 6     // Messpunkte je Zeitraum
	etaStore = 30    // so fein wird der Verlauf aufgehoben: Abstand höchstens 1/30 des Alters
)

// etaEnd: so lang darf der Zeitraum höchstens noch sein, nach der Menge, die fehlt.
func etaEnd(leftBytes float64) float64 {
	const mb = 1 << 20
	if leftBytes > 100*mb {
		return etaLast
	}
	return 30 + 270*max(leftBytes-10*mb, 0)/(90*mb)
}

// etaNext: der nächste Zeitraum nach w.
func etaNext(w float64) float64 {
	if w == etaFirst {
		return 30
	}
	return min(2*w, etaLast)
}

// pause: Diese Zeit war das Handy weg, sie zählt beim Tempo nicht mit.
func (e *etaEst) pause(d time.Duration) { e.paused += d }

// add nimmt den Stand auf. leftBytes, leftFiles: was noch fehlt, -1 = unbekannt.
func (e *etaEst) add(now time.Time, bytes int64, files int, leftBytes int64, leftFiles int) {
	if e.start.IsZero() {
		e.start, e.win = now, etaFirst
		e.pts = []etaPoint{{0, float64(bytes), float64(files)}}
		return
	}
	t := (now.Sub(e.start) - e.paused).Seconds()
	if t < e.pts[len(e.pts)-1].t+0.4 {
		return
	}
	e.pts = append(e.pts, etaPoint{t, float64(bytes), float64(files)})
	for i := len(e.pts) - 2; i >= 0; i-- {
		if d := t - e.pts[i].t; d >= 3 {
			e.peak = max(e.peak, (float64(bytes)-e.pts[i].bytes)/d)
			break
		}
	}
	for e.win < etaLast && t >= etaNext(e.win) {
		e.win = etaNext(e.win)
	}
	e.thin(t)
	if t < etaFirst {
		return
	}
	defer func() {
		if e.shown > 0 && (len(e.told) == 0 || t >= e.told[len(e.told)-1].t+1) {
			e.told = append(e.told, etaTold{t, t + e.shown})
		}
	}()
	want, end := e.guess(leftBytes, leftFiles)
	if end && e.want > 0 && t < e.calc+30 && e.want-(t-e.calc) > 60 {
		want = e.want - (t - e.calc)
	} else {
		e.calc, e.want = t, want
	}
	if want <= 0 {
		e.shown, e.disp = 0, 0
		return
	}
	// 10 % Puffer, der in den letzten 5 Minuten ausläuft; in der ersten Minute vorsichtiger.
	want *= (1 + 0.1*min(want/300, 1)) * (1 + max(0, 1-t/60))
	if e.shown <= 0 {
		e.shown, e.at = want, t
		e.settle()
		return
	}
	dt := t - e.at
	e.at = t
	e.shown = max(e.shown-dt, 0)
	if min(want, e.shown) <= etaExact {
		e.shown, e.pull = want, false
	} else {
		off := math.Abs(want-e.shown) / e.shown
		if e.pull = off > etaOff || e.pull && off > etaNear; e.pull {
			e.shown += (want - e.shown) * (1 - math.Exp(-dt/20)) // gleitet in etwa einer Minute hin
		}
	}
	e.settle()
}

// thin dünnt den Verlauf aus: je älter, desto gröber. Was älter ist als der
// längste Zeitraum, entfällt.
func (e *etaEst) thin(t float64) {
	n := 1
	for i := 1; i < len(e.pts); i++ {
		if i+1 < len(e.pts) && e.pts[i+1].t-e.pts[n-1].t < (t-e.pts[i+1].t)/etaStore {
			continue
		}
		e.pts[n] = e.pts[i]
		n++
	}
	e.pts = e.pts[:n]
	for len(e.pts) > 2 && e.pts[1].t < t-etaLast {
		e.pts = e.pts[1:]
	}
}

// settle: Die Zahl in der Anzeige wechselt erst, wenn die Restzeit deutlich
// woanders steht. Sonst springt sie zwischen zwei Werten hin und her.
func (e *etaEst) settle() {
	n := 1 // unter einer Minute zählt es sekundengenau
	switch {
	case e.shown >= 3570:
		n = 300
	case e.shown >= 570:
		n = 60
	case e.shown >= 60:
		n = 30
	}
	if e.disp == 0 || e.disp%n != 0 || math.Abs(e.shown-float64(e.disp)) >= 0.75*float64(n) {
		e.disp = max(int(e.shown/float64(n)+0.5)*n, 1)
	}
}

// dot: Stand zum Zeitpunkt t, zwischen zwei aufgehobenen Punkten gemittelt.
func (e *etaEst) dot(t float64) etaPoint {
	pts := e.pts
	for i := len(pts) - 1; i > 0; i-- {
		if p, q := pts[i-1], pts[i]; t >= p.t {
			k := min((t-p.t)/(q.t-p.t), 1)
			return etaPoint{t, p.bytes + k*(q.bytes-p.bytes), p.files + k*(q.files-p.files)}
		}
	}
	return pts[0]
}

// guess: Restzeit in Sekunden nach dem jetzigen Stand, 0 = nicht bekannt.
// end: die letzten 10 MB, der Zeitraum ist wieder 30 s kurz.
func (e *etaEst) guess(leftBytes int64, leftFiles int) (sec float64, end bool) {
	perByte, perFile := 1.0, 0.0
	last := e.pts[len(e.pts)-1]
	size := float64(leftBytes)
	if leftBytes < 0 && last.files > 0 { // nur die Dateien sind gezählt: durchschnittliche Größe
		size = float64(leftFiles) * last.bytes / last.files
	}
	switch {
	case leftBytes < 0 && leftFiles < 0:
		return 0, false
	case leftBytes < 0: // nur die Dateien sind gezählt
		perByte, perFile, leftBytes = 0, 1, 0
	case leftFiles < 0:
		leftFiles = 0
	default:
		perByte, perFile = e.costs()
	}
	work := perByte*float64(leftBytes) + perFile*float64(leftFiles)
	left := func(win float64) float64 { // Tempo in gleich langen Abschnitten, davon der Durchschnitt
		sum, step := 0.0, win/etaDots
		for i := range etaDots {
			p, q := e.dot(last.t-win+float64(i)*step), e.dot(last.t-win+float64(i+1)*step)
			sum += (perByte*(q.bytes-p.bytes) + perFile*(q.files-p.files)) / step
		}
		if sum <= 0 {
			return 0
		}
		return work / (sum / etaDots)
	}
	sec = left(e.win)
	if w := etaEnd(size); w < e.win {
		if s := left(w); s > 0 {
			return s, w <= 30
		}
	}
	return sec, false
}

// costs: Sekunden je Byte und je Datei, die den bisherigen Verlauf am besten
// erklären (kleinste Quadrate, beide nie negativ).
func (e *etaEst) costs() (perByte, perFile float64) {
	if e.peak <= 0 {
		return 0, 1
	}
	var bb, bf, ff, bt, ft float64 // Bytes in Einheiten von peak: ein Wert b dauert mindestens b Sekunden
	for i := 1; i < len(e.pts); i++ {
		p, q := e.pts[i-1], e.pts[i]
		b, f, t := (q.bytes-p.bytes)/e.peak, q.files-p.files, q.t-p.t
		bb, bf, ff, bt, ft = bb+b*b, bf+b*f, ff+f*f, bt+b*t, ft+f*t
	}
	hold := 0.05*bb + 1e-9 // sind beide nicht zu unterscheiden, gilt das beste Tempo
	bb, bt = bb+hold, bt+hold
	x, y := bt/bb, 0.0
	if det := bb*ff - bf*bf; ff > 0 && det > 1e-9*bb*ff {
		x, y = (bt*ff-ft*bf)/det, (ft*bb-bt*bf)/det
	}
	if y < 0 {
		x, y = bt/bb, 0
	}
	if x < 0 {
		x, y = 0, ft/ff
	}
	return x / e.peak, y
}

// text: „noch ~12 min“, unter einer Minute „noch ~43 s“.
func (e *etaEst) text() string {
	switch n := e.disp; {
	case n <= 0:
		return ""
	case n < 60:
		return fmt.Sprintf("noch ~%d s", n)
	case n < 570:
		return fmt.Sprintf("noch ~%d:%02d min", n/60, n%60)
	case n < 3570:
		return fmt.Sprintf("noch ~%d min", n/60)
	default:
		return fmt.Sprintf("noch ~%d:%02d h", n/3600, n%3600/60)
	}
}

// review vergleicht die Vorhersagen mit der wirklichen Dauer: Abweichung in Prozent
// nach 10, 25, 50 und 75 % der Zeit. Plus = zu lang vorhergesagt.
func (e *etaEst) review() string {
	if len(e.pts) == 0 {
		return ""
	}
	end := e.pts[len(e.pts)-1].t
	if end < 60 { // zu kurz für ein Urteil
		return ""
	}
	s := ""
	for _, p := range []float64{10, 25, 50, 75} {
		for _, x := range e.told {
			if x.t >= end*p/100 {
				if x.t < end*p/100+max(end/50, 3) {
					s += fmt.Sprintf(", nach %.0f %% der Zeit %s %%", p, signed(100*(x.sum-end)/end))
				}
				break
			}
		}
	}
	if s == "" {
		return ""
	}
	return "Zeitvorhersage lag daneben: " + s[2:]
}

func signed(v float64) string {
	switch n := int(math.Round(v)); {
	case n > 0:
		return fmt.Sprintf("+%d", n)
	case n < 0:
		return fmt.Sprintf("−%d", -n)
	}
	return "±0"
}
