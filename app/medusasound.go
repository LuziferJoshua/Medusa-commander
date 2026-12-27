package app

import (
	"encoding/binary"
	"math"
	"math/rand"
	"sync/atomic"
	"time"
)

// Die Medusa-Töne. Sie sind berechnet, es gibt keine Tondateien.
//
//	fertig        Schlangen zischeln von links nach rechts, ein tiefer Gong, dahinter
//	              ein dunkler Chor, zum Schluss rasselt noch eine Schwanzspitze
//	Problem       der Schrei der Medusa
//	Aufforderung  zwei Herzschläge und der Lockruf einer Sirene, kurz gezischt
//
//	Schlange      Rasseln und Zischen am Ende normaler Kopien
//
// Heimlich spielt sie auch ein Klick auf die Signatur rechts oben, reihum.

const (
	medusaRate = 44100
	medusaFast = 1.22 // so viel schneller laufen sie ab, wie ein Tonband: auch höher
)

const (
	toneDone = iota
	toneCall
	toneScream
	toneSnake
	tones
)

var (
	toneBusy atomic.Bool
	toneMute atomic.Bool  // Schalter im Menü
	toneNext atomic.Int32 // für den Klick auf die Signatur
	callAt   atomic.Int64 // letzte Aufforderung
)

const callEvery = time.Minute // so oft ruft sie, solange du gebraucht wirst

// medusaSound spielt einen Ton im Hintergrund. Läuft noch einer, passiert nichts.
func medusaSound(kind int) {
	if toneBusy.Swap(true) {
		return
	}
	go func() {
		defer toneBusy.Store(false)
		devLog("Medusa-Ton: %s", [tones]string{"fertig", "Aufforderung", "Problem", "Schlange"}[kind])
		if err := playPCM(medusaRate, medusaPCM(kind)); err != nil {
			devLog("Medusa-Ton: %v", err)
		}
	}()
}

// MedusaSound: Klick auf die Signatur.
func MedusaSound() { medusaSound(int(toneNext.Add(1)-1) % tones) }

// doneSound: eine Handy-Kopie ist zu Ende. missing: So viele Dateien fehlen.
func doneSound(err error, missing int) {
	switch {
	case toneMute.Load() || err == errCancelled:
	case err != nil || missing > 0:
		medusaSound(toneScream)
	default:
		medusaSound(toneDone)
	}
}

// callSound: need = Medusa wartet darauf, dass am Handy oder Kabel jemand etwas tut.
func callSound(need bool) {
	now := time.Now().UnixNano()
	if !need {
		callAt.Store(0)
	} else if last := callAt.Load(); now-last > int64(callEvery) && callAt.CompareAndSwap(last, now) && !toneMute.Load() {
		medusaSound(toneCall)
	}
}

// bump steigt von a bis b auf 1 und fällt bis c wieder auf 0.
func bump(t, a, b, c float64) float64 {
	switch {
	case t <= a || t >= c:
		return 0
	case t < b:
		return math.Sin((t - a) / (b - a) * math.Pi / 2)
	}
	return math.Pow(math.Cos((t-b)/(c-b)*math.Pi/2), 2)
}

type synth struct {
	cut  float64 // Sekunden, nach denen Schluss ist, 0 = nichts abschneiden
	tape bool    // zum Schluss um medusaFast schneller
	flow float64 // so viel schneller läuft alles ab, ohne dass es höher klingt
	l, r []float64
	rnd  *rand.Rand
}

func newSynth(sec, flow float64) *synth {
	n := int(medusaRate * sec / flow)
	return &synth{0, false, flow, make([]float64, n), make([]float64, n), rand.New(rand.NewSource(666))}
}

func (s *synth) add(i int, v, pan float64) { // pan: 0 links, 1 rechts
	s.l[i] += v * math.Cos(pan*math.Pi/2)
	s.r[i] += v * math.Sin(pan*math.Pi/2)
}

// at: der Wert zur Zeit t im Ablauf, time umgekehrt.
func (s *synth) at(t float64) int   { return int(t * medusaRate / s.flow) }
func (s *synth) time(i int) float64 { return float64(i) / medusaRate * s.flow }

// hiss: Rauschen durch einen Bandpass, dessen Höhe von f0 nach f1 wandert.
func (s *synth) hiss(a, b, c, f0, f1, vol, p0, p1, rattle float64) {
	var lo, band float64
	for i := s.at(a); i < min(s.at(c), len(s.l)); i++ {
		t := s.time(i)
		k := (t - a) / (c - a)
		f := 2 * math.Sin(math.Pi*(f0+(f1-f0)*k)/medusaRate)
		band += f * (s.rnd.Float64()*2 - 1 - lo - 0.55*band)
		lo += f * band
		e := bump(t, a, b, c)
		if rattle > 0 {
			e *= math.Pow(0.5+0.5*math.Sin(2*math.Pi*rattle*t/s.flow), 3)
		}
		s.add(i, band*e*vol, p0+(p1-p0)*k)
	}
}

// gong: krumme Obertöne über f, die hohen verklingen zuerst.
func (s *synth) gong(at, f, vol float64) {
	for k, p := range [][3]float64{{1, 1, 2.6}, {1.47, 0.55, 2.2}, {2.09, 0.6, 1.8}, {2.56, 0.35, 1.4}, {3.39, 0.3, 1.0}, {4.08, 0.22, 0.8}, {5.43, 0.16, 0.5}, {6.8, 0.1, 0.35}} {
		ph := s.rnd.Float64() * 2 * math.Pi
		for i := s.at(at); i < len(s.l); i++ {
			t := s.time(i) - at
			e := math.Exp(-t/p[2]*1.6) * (1 - math.Exp(-t*300))
			s.add(i, vol*p[1]*e*math.Sin(2*math.Pi*f*p[0]*t/s.flow+ph), 0.5+0.12*math.Sin(float64(k)*2+t*1.3))
		}
	}
}

// Wie der Mund den Klang formt: Frequenz, Stärke, Breite.
var mouthAah = [][3]float64{{650, 1, 110}, {1080, 0.5, 130}, {2650, 0.14, 220}}

// voice singt zwischen a und c. pitch: Tonhöhe zur Zeit t, rough: Rauigkeit 0 bis 1.
func (s *synth) voice(mouth [][3]float64, a, b, c, vol, pan float64, pitch, rough func(t float64) float64) {
	ph, amp := s.rnd.Float64()*7, make([]float64, 28)
	var drift float64
	for i := s.at(a); i < min(s.at(c), len(s.l)); i++ {
		t := s.time(i)
		f := pitch(t)
		if i%256 == 0 {
			for h := range amp {
				x, v := f*float64(h+1), 0.0
				if x < 9000 {
					v = 0.05
					for _, m := range mouth {
						d := (x - m[0]) / m[2]
						v += m[1] / (1 + d*d)
					}
				}
				amp[h] = v / math.Pow(float64(h+1), 0.6)
			}
		}
		g := 0.0
		if rough != nil {
			g = rough(t)
			drift += (s.rnd.Float64()*2 - 1 - drift) * 0.02 // die Stimme zittert unregelmäßig
		}
		ph += 2 * math.Pi * f * (1 + 0.25*g*drift) / medusaRate
		sum := 0.0
		for h, x := range amp {
			if x > 0 {
				sum += x * math.Sin(ph*float64(h+1))
			}
		}
		if g > 0 {
			sum *= 1 - 0.55*g*(0.5+0.5*math.Sin(2*math.Pi*68*t/s.flow+3*drift))
			sum = math.Tanh(sum * (1 + 1.5*g))
		}
		s.add(i, vol*bump(t, a, b, c)*sum, pan)
	}
}

// faster lässt x um medusaFast schneller laufen.
func faster(x []float64) []float64 {
	out := make([]float64, int(float64(len(x)-1)/medusaFast))
	for i := range out {
		k, f := math.Modf(float64(i) * medusaFast)
		out[i] = x[int(k)]*(1-f) + x[int(k)+1]*f
	}
	return out
}

// pcm legt Hall darüber und liefert 16 Bit Stereo mit der Lautstärke vol.
func (s *synth) pcm(vol, hall float64) []byte {
	if s.tape {
		s.l, s.r = faster(s.l), faster(s.r)
	}
	n := len(s.l)
	for _, d := range [][2]float64{{0.0297, 0.30}, {0.0411, 0.26}, {0.0719, 0.24}, {0.1130, 0.20}, {0.1910, 0.16}} {
		k := int(d[0] * medusaRate)
		for i := k; i < n; i++ {
			l, r := s.l[i-k], s.r[i-k]
			s.l[i] += r * d[1] * hall
			s.r[i] += l * d[1] * hall
		}
	}
	peak := 1e-9
	for i := range n {
		peak = max(peak, math.Abs(s.l[i]), math.Abs(s.r[i]))
	}
	fadeOut := 0.35
	if s.cut > 0 {
		n, fadeOut = min(n, int(s.cut*medusaRate)), 0.06 // kurz genug, dass es wie ein Schnitt klingt, ohne Knacken
	}
	out := make([]byte, n*4)
	for i := range n {
		fade := min(1, float64(n-1-i)/(fadeOut*medusaRate))
		for c, v := range [2]float64{s.l[i], s.r[i]} {
			x := math.Tanh(v/peak*1.4) / math.Tanh(1.4) * vol * fade
			binary.LittleEndian.PutUint16(out[i*4+c*2:], uint16(int16(x*32767)))
		}
	}
	return out
}

func medusaPCM(kind int) []byte {
	sin := func(hz, t float64) float64 { return math.Sin(2 * math.Pi * hz * t) }
	switch kind {
	case toneScream:
		return screamPCM()
	case toneSnake:
		return snakePCM()
	case toneCall:
		s := newSynth(3.2, 0.75)
		s.tape = true
		for _, at := range []float64{0, 0.24} { // Herzschlag
			for i := s.at(at); i < s.at(at+0.3); i++ {
				t := s.time(i) - at
				s.add(i, 0.9*math.Exp(-t*14)*(1-math.Exp(-t*400))*math.Sin(2*math.Pi*(62*t/s.flow+4*(1-math.Exp(-t*30)))), 0.5)
			}
		}
		for k, d := range []float64{0.996, 1, 1.005} { // Sirene: d – a – b, das Letzte bleibt offen
			s.voice(mouthAah, 0.45, 0.9, 2.9, 0.16, 0.2+0.3*float64(k), func(t float64) float64 {
				f := 293.66
				f += (440 - f) / (1 + math.Exp(-(t-0.95)*28))
				f += (466.16 - 440) / (1 + math.Exp(-(t-1.55)*22))
				return f * d * (1 + 0.009*sin(5.4, t/s.flow))
			}, nil)
		}
		s.voice(mouthAah, 0.7, 1.4, 3.0, 0.10, 0.5, func(t float64) float64 { return 146.83 * (1 + 0.004*sin(4.7, t/s.flow)) }, nil)
		s.hiss(1.5, 1.9, 2.3, 5200, 7600, 0.09, 0.1, 0.9, 0)
		s.hiss(2.1, 2.4, 3.0, 6000, 5000, 0.07, 0.9, 0.3, 28)
		return s.pcm(0.7, 1)
	}
	s := newSynth(5.2, 2)
	s.tape = true
	s.hiss(0.00, 0.55, 1.30, 5200, 7400, 0.20, 0.05, 0.75, 0)
	s.hiss(0.35, 0.80, 1.45, 6800, 4300, 0.16, 0.95, 0.35, 0)
	s.hiss(0.70, 1.15, 1.60, 3600, 6200, 0.14, 0.50, 0.50, 34)
	s.hiss(3.60, 4.10, 5.10, 6400, 5000, 0.07, 0.70, 0.20, 26)
	s.gong(1.25, 73.42, 0.12)
	for v, note := range []float64{146.83, 220.00, 293.66, 349.23, 440.00} { // Chor in d-Moll
		for k, off := range []float64{0.994, 1.001, 1.007} {
			vib := 4.6 + 0.5*s.rnd.Float64()
			s.voice(mouthAah, 1.3, 2.7, 5.0, 0.045, 0.15+0.7*float64((v*3+k*2)%7)/6, func(t float64) float64 {
				// kommt einen Halbton von oben herein, das klingt unheimlich
				return note * off * (1 + 0.0595*math.Exp(-(t-1.3)*2.4)) * (1 + 0.005*sin(vib, t/s.flow))
			}, nil)
		}
	}
	return s.pcm(0.8, 1)
}

// snakeSound: Eine normale Kopie ist zu Ende.
func snakeSound(cancelled bool) {
	if !cancelled && !toneMute.Load() {
		medusaSound(toneSnake)
	}
}
