package app

import "math"

// Eine Frauenstimme, berechnet wie im Hals: Die Stimmbänder liefern Luftstöße mit
// kleinen Unregelmäßigkeiten, Rachen und Mund filtern daraus den Klang.

// line: ein Verlauf aus Punkten {Zeit, Wert}, dazwischen weich.
type line [][2]float64

func (l line) at(t float64) float64 {
	if t <= l[0][0] {
		return l[0][1]
	}
	for k := 1; k < len(l); k++ {
		if a, b := l[k-1], l[k]; t < b[0] {
			x := (t - a[0]) / (b[0] - a[0])
			return a[1] + (b[1]-a[1])*x*x*(3-2*x)
		}
	}
	return l[len(l)-1][1]
}

type throat struct {
	pitch line // Hz
	loud  line // 0 bis 1
	growl line // Knurren, 0 bis 1
	open  line // Mund: 1 = weites „Ah“, 0 = dunkles „Oh“
	air   float64
	vib   float64
	alive float64 // wie unruhig die Stimme ist
}

// Resonanzen von Mund und Rachen: Frequenz und Breite, zu und offen.
var mouthDark, mouthOpen = [5][2]float64{{480, 80}, {880, 95}, {2550, 170}, {3500, 260}, {4600, 400}},
	[5][2]float64{{830, 95}, {1280, 110}, {2750, 170}, {3700, 260}, {4800, 400}}

// sing mischt die Stimme ein. tune verstimmt, late verzögert sie, damit mehrere
// Spuren wie eine große Stimme klingen.
func (s *synth) sing(v throat, tune, late, vol, pan float64) {
	const step = 32
	type res struct{ a, b, c, y1, y2 float64 }
	var f [5]res
	ph, odd := 0.0, false
	jit, shim, slow, last, dc := 1.0, 1.0, 0.0, 0.0, 0.0
	var sway, press, lips float64 // langsames Schwanken von Tonhöhe, Rauheit, Mund
	var f0, loud, growl float64
	end := v.loud[len(v.loud)-1][0]
	from := int(late * medusaRate)
	for i := from; i < min(len(s.l), int((late+end)*medusaRate)); i++ {
		t := float64(i)/medusaRate - late
		if (i-from)%step == 0 {
			slow += (s.rnd.Float64()*2 - 1 - slow) * 0.03 // unruhige Tonhöhe
			f0 = v.pitch.at(t) * tune * (1 + v.vib*math.Sin(2*math.Pi*5.2*t)*min(t*1.5, 1) + 0.05*slow)
			sway += (s.rnd.Float64()*2 - 1 - sway) * 0.008
			press += (s.rnd.Float64()*2 - 1 - press) * 0.012
			lips += (s.rnd.Float64()*2 - 1 - lips) * 0.008
			f0 *= 1 + v.alive*0.35*sway
			loud = v.loud.at(t) * (1 + v.alive*1.2*press)
			growl = max(0, min(1, v.growl.at(t)+v.alive*3*press))
			o := v.open.at(t) + v.alive*1.5*lips
			for k := range f {
				hz := mouthDark[k][0]*(1-o) + mouthOpen[k][0]*o
				if k == 0 && v.alive > 0 { // beim Schreien rückt der Mundraum mit der Tonhöhe hoch
					hz = max(hz, 1.55*f0)
				}
				bw := mouthDark[k][1]*(1-o) + mouthOpen[k][1]*o
				c := -math.Exp(-2 * math.Pi * bw / medusaRate)
				b := 2 * math.Exp(-math.Pi*bw/medusaRate) * math.Cos(2*math.Pi*hz/medusaRate)
				f[k].a, f[k].b, f[k].c = 1-b-c, b, c
			}
		}
		if ph += f0 * jit / medusaRate; ph >= 1 { // nächster Luftstoß, jeder etwas anders
			ph--
			odd = !odd
			jit = 1 + (s.rnd.Float64()*2-1)*(0.006+0.045*growl)
			shim = 1 + (s.rnd.Float64()*2-1)*(0.04+0.25*growl)
			if odd { // Knurren: jeder zweite ist schwächer
				shim *= 1 - 0.6*growl
			}
		}
		// Öffnen, dann schnell schließen: Das gibt der Stimme Druck.
		flow := 0.0
		const up, down = 0.42, 0.13
		switch {
		case ph < up:
			flow = 0.5 * (1 - math.Cos(math.Pi*ph/up))
		case ph < up+down:
			flow = math.Cos(math.Pi / 2 * (ph - up) / down)
		}
		x := (flow - last) * shim * medusaRate / f0 / 12
		last = flow
		x += (s.rnd.Float64()*2 - 1) * v.air * (0.25 + flow)
		x *= loud
		for k := range f {
			r := &f[k]
			y := r.a*x + r.b*r.y1 + r.c*r.y2
			r.y2, r.y1 = r.y1, y
			x = y
		}
		dc += (x - dc) * 0.004
		y := math.Tanh((x - dc) * (1.1 + 0.9*growl)) // die Kehle macht dicht
		s.add(i, y*vol, pan)
	}
}

// screamPCM: Zorn. Ein kurzes tiefes Knurren, dann reißt die Stimme hoch und bleibt
// oben, bis sie abbricht. Dieselbe Stimme klingt eine Oktave tiefer mit.
func screamPCM() []byte {
	v := throat{
		pitch: line{{0, 150}, {0.34, 178}, {0.52, 490}, {0.72, 560}, {1.1, 520}, {1.5, 565}, {1.95, 530}, {2.3, 575}, {2.6, 540}, {2.8, 500}},
		loud:  line{{0, 0}, {0.10, 0.6}, {0.34, 0.7}, {0.52, 1}, {1.2, 0.9}, {1.6, 1}, {2.35, 0.95}, {2.6, 0.6}, {2.85, 0}},
		growl: line{{0, 0.95}, {0.34, 0.8}, {0.6, 0.25}, {1.0, 0.5}, {1.5, 0.35}, {2.1, 0.65}, {2.8, 0.95}},
		open:  line{{0, 0.1}, {0.32, 0.35}, {0.55, 1}, {1.2, 0.75}, {1.7, 1.05}, {2.3, 0.85}, {2.8, 0.5}}, air: 0.16, vib: 0.016, alive: 1}
	s := newSynth(3.5, 1)
	s.sing(v, 1, 0, 0.75, 0.5) // eine Stimme vorn, die anderen nur als Schatten
	s.sing(v, 0.985, 0.017, 0.12, 0.1)
	s.sing(v, 1.012, 0.026, 0.12, 0.9)
	low := v
	low.vib = 0
	s.sing(low, 0.5, 0.008, 0.13, 0.5)
	s.gong(0.02, 55, 0.12)
	s.hiss(1.9, 2.5, 3.2, 5800, 4200, 0.07, 0.2, 0.8, 28)
	s.cut = 3.0 // der Nachhall danach stört nur
	return s.pcm(0.75, 0.9)
}
