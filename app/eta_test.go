package app

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ordner mit kleinen Fotos und Ordner mit großen Videos im Wechsel: Die Restzeit
// darf nicht springen und muss ungefähr stimmen.
func TestEtaMixed(t *testing.T) {
	for seed := range int64(6) {
		rnd := rand.New(rand.NewSource(seed))
		var sizes []float64
		for range 14 {
			if rnd.Intn(2) == 0 {
				for range 200 + rnd.Intn(400) {
					sizes = append(sizes, 3e4+rnd.Float64()*3e5)
				}
			} else {
				for range 5 + rnd.Intn(20) {
					sizes = append(sizes, 5e7+rnd.Float64()*2e8)
				}
			}
		}
		var total, all float64
		cost := func(b float64) float64 { return 0.06 + b/33e6 }
		for _, b := range sizes {
			total += b
			all += cost(b)
		}
		var e etaEst
		t0 := time.Now()
		i, into, done := 0, 0.0, 0.0
		prev, worst, off, n := 0.0, 0.0, 0.0, 0
		flips, text := 0, ""
		for s := 0.0; i < len(sizes); s += 0.5 {
			for i < len(sizes) && into+cost(sizes[i]) <= s {
				into += cost(sizes[i])
				done += sizes[i]
				i++
			}
			live := 0.0
			if i < len(sizes) {
				live = max(0, min((s-into-0.06)*33e6, sizes[i]))
			}
			e.add(t0.Add(time.Duration(s*1e9)), int64(done+live), i, int64(total-done-live), len(sizes)-i)
			if s > 60 && all-s > 20 {
				if prev > 0 && all-s > 1.5*etaExact { // danach wird absichtlich voll korrigiert
					worst = max(worst, math.Abs(e.shown-prev)/prev)
				}
				if prev = e.shown; e.text() != text {
					text = e.text()
					flips++
				}
				off += math.Abs(e.shown/(all-s) - 1)
				n++
			}
		}
		t.Logf("seed %d: %.0f s gesamt, größter Sprung %.1f %%, im Schnitt %.0f %% daneben, Anzeige wechselt alle %.0f s", seed, all, worst*100, off/float64(n)*100, float64(n)/2/float64(max(flips, 1)))
		if worst > 0.12 || off/float64(n) > 0.4 {
			t.Error("Restzeit springt oder stimmt nicht")
		}
	}
}

func TestEtaPause(t *testing.T) {
	var e etaEst
	t0 := time.Now()
	for s := range 40 {
		e.add(t0.Add(time.Duration(s)*time.Second), int64(s)*1e6, s, int64(140-s)*1e6, 140-s)
	}
	before := e.shown
	e.pause(5 * time.Minute)
	e.add(t0.Add(5*time.Minute+41*time.Second), 41e6, 41, 99e6, 99)
	if math.Abs(e.shown-before) > 10 || before < 100 || before > 180 {
		t.Error(before, e.shown)
	}
	for sec, want := range map[float64]string{0: "", 2: "noch ~2 s", 43.2: "noch ~43 s", 63: "noch ~1:00 min", 200: "noch ~3:30 min", 1000: "noch ~17 min", 5000: "noch ~1:25 h"} {
		e := etaEst{shown: sec}
		if sec > 0 {
			e.settle()
		}
		if got := e.text(); got != want {
			t.Error(sec, got, want)
		}
	}
}

// Die Zeiträume: 10 s, 30 s, 60 s, dann verdoppelt bis 5 Stunden. Bei gleichem
// Tempo stimmt die Restzeit überall, und der Verlauf bleibt klein.
func TestEtaWindows(t *testing.T) {
	var got []float64
	for w := etaFirst; ; w = etaNext(w) {
		if got = append(got, w); w == etaLast {
			break
		}
	}
	if want := []float64{10, 30, 60, 120, 240, 480, 960, 1920, 3840, 7680, 15360, 18000}; !slices.Equal(got, want) {
		t.Error(got)
	}
	var e etaEst
	t0 := time.Now()
	for s := 0; s < 12*3600; s++ {
		e.add(t0.Add(time.Duration(s)*time.Second), int64(s)*2e6, s, int64(50000-s)*2e6, 50000-s)
		if s > 120 {
			if w := e.win; w > float64(s) || 2*w < float64(s) && w != etaLast {
				t.Fatal("Zeitraum", w, "nach", s)
			}
			if left := float64(50000-s) * 1.1; math.Abs(e.shown/left-1) > 0.18 { // 15 % der Anzeige
				t.Fatal(s, e.shown, left)
			}
		}
	}
	if len(e.pts) > 500 {
		t.Error("zu viele Punkte:", len(e.pts))
	}
}

// Schluss: Das Tempo ändert sich erst kurz vor Ende. Die Restzeit muss sich mit
// dem kurzen Zeitraum schnell darauf einstellen, statt am langen zu hängen.
func TestEtaEnd(t *testing.T) {
	for _, known := range []bool{true, false} {
		var e etaEst
		t0 := time.Now()
		const all = 40000e6
		done, sec := 0.0, 0
		for ; all-done > 5e6; sec++ {
			lb := int64(all - done)
			if !known {
				lb = -1
			}
			e.add(t0.Add(time.Duration(sec)*time.Second), int64(done), int(done/1e6), lb, int((all-done)/1e6))
			if all-done > 200e6 {
				done += 10e6
			} else {
				done += 0.5e6 // plötzlich zwanzigmal langsamer
			}
		}
		if e.shown < 6 || e.shown > 16 { // richtig wären 10 s
			t.Error(known, sec, e.win, e.shown)
		}
	}
	for left, want := range map[float64]float64{1e12: etaLast, 101 << 20: etaLast, 100 << 20: 300, 55 << 20: 165, 10 << 20: 30, 1 << 20: 30} {
		if got := etaEnd(left); got != want {
			t.Error(left, got, want)
		}
	}
}

func TestEtaReview(t *testing.T) {
	var e etaEst
	now := time.Now()
	const n = 1200 // Sekunden, die zweite Hälfte halb so schnell
	b := 0.0
	for i := 0; i <= n*2; i++ {
		e.add(now.Add(time.Duration(i)*500*time.Millisecond), int64(b), int(b/1e6), int64(1.5*n/2*20e6-b), int((1.5*n/2*20e6-b)/1e6))
		if i < n {
			b += 10e6
		} else {
			b += 5e6
		}
	}
	s := e.review()
	t.Log(s)
	if !strings.Contains(s, "nach 10 % der Zeit −") || !strings.Contains(s, "nach 75 % der Zeit") {
		t.Error(s)
	}
	if (&etaEst{}).review() != "" {
		t.Error("leer")
	}
}

// Zahl und Einheit bleiben zusammen, egal wie lang die Zeile ist.
func TestWrapUnit(t *testing.T) {
	for n := range 45 {
		s := "Tempo:   " + strings.Repeat("x", n) + " 22,9 MB/s (80,5 GB/h)  ·  45,3 kleine Dateien/s  ·  noch ~6 min"
		l := wrapLines([]string{s}, mtpWidth)
		if all := strings.Join(l, "|"); !strings.Contains(all, "noch ~6 min") || !strings.Contains(all, "80,5 GB/h") || !strings.Contains(all, "45,3 kleine") {
			t.Error(all)
		}
		for _, x := range l {
			if len([]rune(x)) > mtpWidth {
				t.Error("zu lang:", x)
			}
		}
	}
	if l := wrapLines([]string{"Ein ganz normaler Satz ohne Punkte, aber mit 12345 Dateien und noch viel mehr Text dahinter"}, 50); len(l) != 3 {
		t.Error(l)
	}
}

// Bis 15 % Abweichung zählt die Anzeige nur herunter, darüber wird nachgestellt,
// und in den letzten 5 Minuten gilt immer sofort das neu Gerechnete.
func TestEtaThreshold(t *testing.T) {
	t0 := time.Now()
	run := func(rate, total, shown float64) (e etaEst, want float64) {
		for s := range 301 { // gleiches Tempo, danach steht die Anzeige daneben
			e.add(t0.Add(time.Duration(s)*time.Second), int64(float64(s)*rate), s, int64(total-float64(s)*rate), -1)
		}
		e.shown *= shown
		first := e.shown
		for s := 301; s <= 420; s++ {
			e.add(t0.Add(time.Duration(s)*time.Second), int64(float64(s)*rate), s, int64(total-float64(s)*rate), -1)
		}
		return e, first - 120
	}
	for _, off := range []float64{0.92, 1.08} { // kleine Abweichung: unverändert weiterzählen
		if e, want := run(10e6, 30000e6, off); math.Abs(e.shown-want) > 1 || e.pull {
			t.Error(off, e.shown, want)
		}
	}
	for _, off := range []float64{0.7, 1.4} { // große: nach zwei Minuten wieder richtig
		if e, _ := run(10e6, 30000e6, off); math.Abs(e.shown/(2580*1.1)-1) > 0.03 {
			t.Error(off, e.shown)
		}
	}
	for _, off := range []float64{0.92, 1.08} { // letzte 5 Minuten: auch kleine sofort weg
		if e, _ := run(10e6, 6000e6, off); math.Abs(e.shown/(180*(1+0.1*180/300))-1) > 0.01 {
			t.Error(off, e.shown)
		}
	}
}
