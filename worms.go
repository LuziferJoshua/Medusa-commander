package main

import (
	"math"
	"math/rand/v2"
	"sort"

	"github.com/hajimehoshi/ebiten/v2"
)

// Ein Wurm/eine Wurzel: Kopf kriecht, Körper folgt der Spur (wie in Medusa 1.0).
type worm struct {
	body          []vec3
	x, y, a       float64
	t, wave, bend float64
	speed, radius float64
	length        int
	carry         float64
	pale          bool
	col           [3]float64 // Grundfarbe (dunkle Herbsttöne)
	seedf         float64    // Zufallsversatz für organische, ungleichmäßige Glieder
}

// Schlammtöne: dunkles, matschiges Grau-Braun-Grün und Schwarz – erdig, murky.
var autumnCols = [][3]float64{
	{0.06, 0.06, 0.05}, // schlammig schwarz
	{0.09, 0.09, 0.08}, // tiefes Grau-schwarz
	{0.14, 0.13, 0.10}, // dunkler Schlamm
	{0.22, 0.21, 0.16}, // Schlammgrau-braun
	{0.18, 0.19, 0.16}, // grüngrauer Matsch
	{0.11, 0.14, 0.10}, // Moorgrün
	{0.27, 0.25, 0.19}, // heller Schlamm
	{0.20, 0.20, 0.21}, // nasses Grau
}

type vec3 struct{ x, y, z float64 }

type nest struct {
	w, h      float64
	worms     []*worm // vollständiger Pool (maximale Dichte)
	visible   int     // davon aktuell gezeichnet (Dichteregler)
	cross     int     // Querschnittspunkte pro Tube (runde Form)
	low       bool    // Stufe „wenig Details": Querschnitt, Längsteilung und Rinde je auf ein Drittel
	detail    float64 // Dichte der Ring-Glieder (Detail-Regler, 0..1)
	clock     float64 // Sekundenuhr für die peristaltische Gliederwelle
	speedMul  float64 // Tempo-Regler (0..) Multiplikator der Animationsgeschwindigkeit
	r         *rand.Rand
	agitation float64         // 0.3 = ruhig (Leerlauf), ~3 = unruhig (Arbeit/Reglerzug)
	whip      float64         // 0..1: Bei der Arbeit peitschen die Schwänze
	whipT     float64         // Takt dazu in Sekunden
	vbuf      []ebiten.Vertex // pro Frame wiederverwendet (keine Neu-Allokation)
	ibuf      []uint16
}

const jointGap = 8.0 // Pixelabstand der Gelenke (größer = billiger)

func newNest(w, h float64, quality int) *nest {
	n := &nest{w: w, h: h, r: rand.New(rand.NewPCG(1312, 77))}
	count := clampi(int(w*h/3200.0), 40, 440)
	_ = quality
	cols := int(math.Ceil(math.Sqrt(float64(count) * w / h)))
	if cols < 1 {
		cols = 1
	}
	rows := (count + cols - 1) / cols
	cw, ch := w/float64(cols), h/float64(rows)
	for i := 0; i < count; i++ {
		gx := float64(i%cols) + 0.5 + (n.r.Float64()-0.5)*1.4
		gy := float64(i/cols) + 0.5 + (n.r.Float64()-0.5)*1.4
		s := &worm{
			x: gx * cw, y: gy * ch,
			a: n.r.Float64() * 2 * math.Pi, t: n.r.Float64() * 100,
			wave: 0.20 + n.r.Float64()*0.16, bend: 0.13 + n.r.Float64()*0.13,
			speed: 12 + n.r.Float64()*24, radius: 13 + n.r.Float64()*16, // kräftige Wurzeln
			length: 40 + n.r.IntN(70), pale: i%6 == 0, // kürzer -> weniger "Äste"
			seedf: n.r.Float64() * 100,
			col:   autumnCols[n.r.IntN(len(autumnCols))],
		}
		if s.pale { // wenige dünne Schlingranken dazwischen
			s.radius = 4 + n.r.Float64()*4
			s.speed *= 1.3
			s.wave += 0.12
			s.bend += 0.08
			s.length = 60 + n.r.IntN(90)
			s.col = [3]float64{math.Min(1, s.col[0]*1.5+0.06), math.Min(1, s.col[1]*1.5+0.06), math.Min(1, s.col[2]*1.5+0.05)} // dünne Ranken heller
		}
		n.worms = append(n.worms, s)
		for k := 0; k < s.length; k++ {
			n.crawl(s)
		}
	}
	n.r.Shuffle(len(n.worms), func(i, j int) { n.worms[i], n.worms[j] = n.worms[j], n.worms[i] })
	n.visible = int(0.6 * float64(len(n.worms)))
	n.cross = 7    // runde, plastische Tuben
	n.detail = 0.5 // Standard-Unterteilung
	n.speedMul = 1
	return n
}

// SetDetail steuert die Feinheit der Tuben (0 = grob/kerbig, 1 = glatt/dicht).
func (n *nest) SetDetail(frac float64) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n.detail = frac
}
func (n *nest) Detail() float64 { return n.detail }

// SetSpeed stellt die Animationsgeschwindigkeit ein (frac 0..1, exponentiell:
// ~0.2x ganz links, 1x in der Mitte, ~3x ganz rechts).
func (n *nest) SetSpeed(frac float64) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n.speedMul = 0.2 * math.Pow(15, frac)
}
func (n *nest) Speed() float64 { return math.Log(n.speedMul/0.2) / math.Log(15) }

// SetDensity blendet einen Bruchteil (0..1) des Wurm-Pools ein.
func (n *nest) SetDensity(frac float64) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	n.visible = int(frac * float64(len(n.worms)))
}
func (n *nest) Density() float64 {
	if len(n.worms) == 0 {
		return 0
	}
	return float64(n.visible) / float64(len(n.worms))
}

func (n *nest) crawl(s *worm) {
	s.t++
	wig := 0.6 + 0.5*n.agitation
	s.a += (math.Sin(s.t*s.wave)*s.bend + (n.r.Float64()-0.5)*0.10) * wig
	const m = 60.0
	if s.x < -m || s.y < -m || s.x > n.w+m || s.y > n.h+m {
		home := math.Atan2(n.h/2-s.y, n.w/2-s.x)
		s.a += math.Remainder(home-s.a, 2*math.Pi) * 0.12
	}
	s.x += math.Cos(s.a) * jointGap
	s.y += math.Sin(s.a) * jointGap
	s.body = append(s.body, vec3{s.x, s.y, math.Sin(s.t*0.045 + s.bend*300)})
	if len(s.body) > s.length {
		s.body = s.body[1:]
	}
}

func (n *nest) step(dt float64) {
	sp := n.speedMul
	if sp <= 0 {
		sp = 1
	}
	n.whipT += dt * math.Pow(sp, 0.35)      // der Regler wirkt gedämpft, sonst wird es ein Zeitlupen-Wedeln
	dt *= sp                                // Tempo-Regler
	n.clock += dt * (0.6 + 0.5*n.agitation) // Gliederwelle; bei Arbeit schneller
	for _, s := range n.worms[:n.vis()] {
		ag := n.agitation
		if ag <= 0 {
			ag = 0.35
		}
		s.carry += s.speed * ag * (0.7 + 0.3*math.Sin(s.t*0.06)) * dt / jointGap
		for ; s.carry >= 1; s.carry-- {
			n.crawl(s)
		}
	}
}

// draw zeichnet alle sichtbaren Würmer als runde, feuchte Tuben (GPU-Dreiecke),
// tiefensortiert. Puffer werden wiederverwendet (keine Allokation pro Frame).
// draw malt von hinten nach vorn. face (oder nil) kommt dazwischen: Der Anteil back
// der Tentakel liegt dahinter.
func (n *nest) draw(screen *ebiten.Image, white *ebiten.Image, back float64, face func()) {
	vis := n.vis()
	if vis == 0 {
		if face != nil {
			face()
		}
		return
	}
	order := make([]int, vis)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return avgZ(n.worms[order[a]]) < avgZ(n.worms[order[b]]) })

	cr := n.cross
	if cr < 3 {
		cr = 3
	}
	n.vbuf = n.vbuf[:0]
	n.ibuf = n.ibuf[:0]
	op := &ebiten.DrawTrianglesOptions{}
	// Kantenglättung rechnet intern auf einem doppelt so großen Zwischenbild –
	// das ist der teuerste Teil. In der Stufe „wenig Details" bleibt sie aus.
	op.AntiAlias = !n.low
	// WICHTIG: Dreiecks-Indizes sind uint16 (max. 65536 Punkte pro Zeichenaufruf).
	// Bei vielen Würmern würde der Puffer überlaufen und falsche Punkte verbinden
	// (lange Spikes quer durchs Bild). Darum zeichnen wir in Blöcken und leeren
	// den Puffer rechtzeitig – ein Wurm bleibt immer weit unter dem Limit.
	const maxV = 44000
	flush := func() {
		if len(n.ibuf) > 0 {
			screen.DrawTriangles(n.vbuf, n.ibuf, white, op)
		}
		n.vbuf = n.vbuf[:0]
		n.ibuf = n.ibuf[:0]
	}
	// Detail steuert die Dichte der Quer-Ringkerben (Regenwurm-Segmente):
	// links wenige, grobe Kerben – rechts viele, feine, dichte Kerben.
	ringSpacing := 30.0 - n.detail*24.0 // 30 px (grob) .. 6 px (fein/dicht)
	sub := 2 + int(n.detail*7+0.5)      // mehr Stützpunkte bei hohem Detail -> schärfere Glieder
	if n.low {
		// Stufe „wenig Details": dieselben Würmer, Details auf ein Drittel
		// (66 % weniger). ⅓ der Querschnittstreifen (7 Punkte = 6 Streifen ->
		// 3 Punkte = 2 Streifen) und ⅓ der Rindenrillen ergeben ⅓ der Dreiecke.
		cr = max(3, (cr-1)/3+1)
		ringSpacing *= 3
	}
	at := int(math.Round(float64(vis) * back))
	for i, oi := range order {
		if face != nil && i == at {
			flush()
			face()
		}
		if len(n.vbuf) > maxV {
			flush()
		}
		ribbonWorm(n.worms[oi], cr, sub, ringSpacing, n.clock, n.detail, n.agitation, n.whip, n.whipT, &n.vbuf, &n.ibuf)
	}
	flush()
	if face != nil && at >= vis {
		face()
	}
}

func avgZ(s *worm) float64 {
	if len(s.body) == 0 {
		return 0
	}
	return s.body[len(s.body)/2].z
}

// catmull interpoliert weich zwischen b und c (mit Nachbarn a,d) bei u∈[0,1].
func catmull(a, b, c, d, u float64) float64 {
	u2 := u * u
	u3 := u2 * u
	return 0.5 * (2*b + (-a+c)*u + (2*a-5*b+4*c-d)*u2 + (-a+3*b-3*c+d)*u3)
}

// ribbonWorm baut die Tube. sub ist die Längsunterteilung (Detail): Die Spur wird
// per Catmull-Rom geglättet und in sub Schritte je Gelenk zerlegt – mehr sub =
// feinere, dichtere, kerbenfreie Tube.
func smoothstep(e0, e1, x float64) float64 {
	if e1 <= e0 {
		if x < e0 {
			return 0
		}
		return 1
	}
	t := (x - e0) / (e1 - e0)
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return t * t * (3 - 2*t)
}

func ribbonWorm(s *worm, cr, sub int, ringSpacing, clock, sharp, agit, whip, whipT float64, verts *[]ebiten.Vertex, idx *[]uint16) {
	bn := len(s.body)
	if bn < 3 {
		return
	}
	last := bn - 1
	if sub < 1 {
		sub = 1
	}
	if ringSpacing < 3 {
		ringSpacing = 3
	}
	bd := func(i int) vec3 {
		if i < 0 {
			i = 0
		}
		if i > last {
			i = last
		}
		return s.body[i]
	}
	radJoint := func(i int) float64 {
		f := float64(i) / float64(last)
		// Wurzel: spitz auslaufende Enden (Potenz -> feine Spitze).
		taper := math.Min(1, float64(last-i)*jointGap/(s.radius+1))
		tip := math.Pow(math.Min(1, f*2.6), 1.3) * math.Pow(math.Min(1, taper*1.4+0.12), 1.4)
		// Knorrig: unregelmäßige Verdickungen und Einschnürungen entlang der Wurzel.
		gnarl := 0.74 + 0.26*math.Sin(float64(i)*0.21+s.seedf) + 0.13*math.Sin(float64(i)*0.071+s.seedf*2.3)
		return math.Max(s.radius*tip*gnarl, 0.4)
	}

	// Geglättete, unterteilte Punkte mit Normale (aus der Spline-Richtung) und
	// Bogenlänge arc (für die Quer-Ringkerben).
	type node struct{ x, y, z, nx, ny, rad, arc float64 }
	nodes := make([]node, 0, last*sub+1)
	px, py := s.body[0].x, s.body[0].y
	arc := 0.0
	add := func(x, y, z, rad float64) {
		tx, ty := x-px, y-py
		l := math.Hypot(tx, ty)
		if l < 0.0001 {
			l = 1
		}
		arc += math.Hypot(x-px, y-py)
		nodes = append(nodes, node{x, y, z, -ty / l, tx / l, rad, arc})
		px, py = x, y
	}
	for i := 0; i < last; i++ {
		p0, p1, p2, p3 := bd(i-1), bd(i), bd(i+1), bd(i+2)
		r1, r2 := radJoint(i), radJoint(i+1)
		for t := 0; t < sub; t++ {
			u := float64(t) / float64(sub)
			add(catmull(p0.x, p1.x, p2.x, p3.x, u),
				catmull(p0.y, p1.y, p2.y, p3.y, u),
				catmull(p0.z, p1.z, p2.z, p3.z, u),
				r1+(r2-r1)*u)
		}
	}
	lp := s.body[last]
	add(lp.x, lp.y, lp.z, radJoint(last))
	if len(nodes) > 1 { // erste Normale aus der zweiten übernehmen (Startpunkt)
		nodes[0].nx, nodes[0].ny = nodes[1].nx, nodes[1].ny
	}

	// PEITSCHEN: wie ein Eidechsenschwanz, den die Eidechse abgeworfen hat. Die hintere
	// Hälfte biegt sich ab einem festen Punkt, zur Spitze hin immer stärker, in Schüben.
	// Gedreht werden die Teilstücke selbst, so bleibt die Länge erhalten.
	if whip > 0.01 && len(nodes) > 4 {
		// Schub: heftiges Schlagen, dann kurz nur Zucken; jeder Schwanz in seinem Takt
		burst := 0.30 + 0.70*smoothstep(-0.35, 0.45, math.Sin(whipT*(1.0+0.35*math.Sin(s.seedf))+s.seedf*1.9))
		ph := whipT*(18+4*math.Sin(s.seedf*3.1)) + s.seedf
		ph += 0.55 * math.Sin(ph) // schnell ausholen, kurz stehen: ein Schlag statt gleichmäßigem Pendeln
		side := 0.55 * math.Sin(whipT*2.3+s.seedf*2.7)
		anchor := int(float64(len(nodes)) * (0.50 + 0.12*math.Sin(s.seedf*5)))
		oldX, oldY := nodes[anchor].x, nodes[anchor].y
		for i := anchor - 1; i >= 0; i-- {
			dx, dy := nodes[i].x-oldX, nodes[i].y-oldY
			oldX, oldY = nodes[i].x, nodes[i].y
			u := float64(anchor-i) / float64(anchor)
			th := whip * burst * math.Pow(u, 1.2) * (1.25*math.Sin(u*5.2-ph) + side)
			sn, cs := math.Sincos(th)
			nodes[i].x = nodes[i+1].x + dx*cs - dy*sn
			nodes[i].y = nodes[i+1].y + dx*sn + dy*cs
		}
	}

	// SCHLÄNGELN: eine seitliche Welle wandert über den Körper (zeitabhängig),
	// zusätzlich zum Kriechen – so wellt sich der Wurm wie eine Schlange, statt
	// nur eine starre Kurve zu verschieben. Amplitude steigt mit der Unruhe.
	if len(nodes) > 2 {
		if agit < 0.35 {
			agit = 0.35
		}
		amp := math.Min(s.radius*0.75, 10) * (0.5 + 0.45*math.Min(agit, 2.6))
		if s.pale { // dünne Ranken peitschen stärker
			amp *= 2.1
		}
		const kWave = 2 * math.Pi / 95.0 // räumliche Wellenlänge (~95 px)
		const tWave = 2.3                // zeitliche Geschwindigkeit der Welle
		ph := s.seedf * 0.7
		for i := range nodes {
			taper := smoothstep(0, 46, nodes[i].arc) // am Kopf ruhig, dann voll
			off := amp * taper * math.Sin(nodes[i].arc*kWave-clock*tWave+ph)
			nodes[i].x += nodes[i].nx * off
			nodes[i].y += nodes[i].ny * off
		}
		for i := range nodes { // Normalen aus den verschobenen Punkten neu bestimmen
			var tx, ty float64
			switch {
			case i == 0:
				tx, ty = nodes[1].x-nodes[0].x, nodes[1].y-nodes[0].y
			case i == len(nodes)-1:
				tx, ty = nodes[i].x-nodes[i-1].x, nodes[i].y-nodes[i-1].y
			default:
				tx, ty = nodes[i+1].x-nodes[i-1].x, nodes[i+1].y-nodes[i-1].y
			}
			l := math.Hypot(tx, ty)
			if l < 0.0001 {
				l = 1
			}
			nodes[i].nx, nodes[i].ny = -ty/l, tx/l
		}
	}

	// seg: WURZEL-Rinde statt Regenwurm-Muskelringe. Die Rillen sind unregelmäßig
	// (bark-artig) und stehen fast still – nur ein Hauch Bewegung (Wurzeln pulsen
	// nicht). Schärfe/Detail steuert Tiefe und Dichte der Rinde.
	const waveSpeed = 0.12          // fast stehende Rillen (nur minimal lebendig)
	notchShade := 0.30 + 0.44*sharp // Rillen-Dunkelheit
	notchRad := 0.12 + 0.20*sharp   // Rillen-Einschnürung
	jw := 0.5 - 0.30*sharp          // halbe Rillenbreite
	phase := s.seedf                // Versatz pro Wurzel (keine gleichen Muster)
	seg := func(arc float64) (shade, radMod float64) {
		// Unregelmäßige Rindenrillen: stärkeres, mehrfrequentes Rauschen verzerrt
		// Abstand und Tiefe -> knorrige, ungleichmäßige Rinde statt gleicher Ringe.
		warp := 0.7*math.Sin(arc*0.034+phase) + 0.45*math.Sin(arc*0.015+phase*2.1) + 0.25*math.Sin(arc*0.09+phase*0.7)
		ph := arc/ringSpacing + warp - clock*waveSpeed
		f := ph - math.Floor(ph)          // 0..1 innerhalb einer Rille
		d := math.Min(f, 1-f) * 2         // 0 an der Rille, 1 im Wulst
		joint := 1 - smoothstep(0, jw, d) // 1 an der Rille, 0 im Wulst
		// Tiefe stark variieren -> manche Rillen tief, manche kaum (rindig).
		vary := 0.55 + 0.7*math.Abs(math.Sin(arc*0.019+phase*1.7))
		shade = 1 - notchShade*joint*vary
		radMod = 1.06 - (0.04+notchRad*vary)*joint
		return
	}
	cw := uint16(cr)
	for k := 0; k < len(nodes)-1; k++ {
		a, b := nodes[k], nodes[k+1]
		base := uint16(len(*verts))
		sa, ra := seg(a.arc)
		sb, rb := seg(b.arc)
		da := (0.5 + 0.5*(a.z*0.5+0.5)) * sa
		db := (0.5 + 0.5*(b.z*0.5+0.5)) * sb
		addRing(verts, vec3{a.x, a.y, a.z}, a.nx, a.ny, a.rad*ra, da, cr, s.col)
		addRing(verts, vec3{b.x, b.y, b.z}, b.nx, b.ny, b.rad*rb, db, cr, s.col)
		for j := 0; j < cr-1; j++ {
			i0 := base + uint16(j)
			i1 := base + uint16(j+1)
			i2 := base + cw + uint16(j)
			i3 := base + cw + uint16(j+1)
			*idx = append(*idx, i0, i1, i2, i1, i3, i2)
		}
	}
}

func addRing(verts *[]ebiten.Vertex, p vec3, nx, ny, rad, depth float64, cr int, col [3]float64) {
	for j := 0; j < cr; j++ {
		u := -1 + 2*float64(j)/float64(cr-1) // Querschnitt -1..1
		px := p.x + nx*rad*u
		py := p.y + ny*rad*u
		r, g, b := tubeColor(u, depth, col)
		*verts = append(*verts, ebiten.Vertex{DstX: float32(px), DstY: float32(py), SrcX: 1, SrcY: 1,
			ColorR: r, ColorG: g, ColorB: b, ColorA: 1})
	}
}

// tubeColor beleuchtet den Querschnitt wie einen feuchten Zylinder: dunkle Ränder,
// gewölbte Mitte, schmaler nasser Glanzstreifen zur Lichtseite (oben-links).
func tubeColor(u, depth float64, col [3]float64) (float32, float32, float32) {
	round := 1 - u*u // Wölbung: Mitte hell, Rand dunkel
	if round < 0 {
		round = 0
	}
	d := (u + 0.35) * 2.6
	hi := 1 - d*d // schmaler nasser Glanzstreifen links der Mitte
	if hi < 0 {
		hi = 0
	}
	b := depth
	// Schleimiger Nass-Look: die dunkle Schlammfarbe trägt einen kräftigen,
	// leicht grünlichen Glanz – wie von Schleim überzogen. spec = enger, heller
	// Glanzpunkt (nasser Schimmer), glint wird als blass-grüner Schleimfilm oben
	// aufgesetzt, damit die Würmer glänzend im Schleim wirken.
	spec := hi * hi * hi
	glint := (0.85*b*hi*hi + 0.5*b*spec)
	shade := func(base, tint float64) float32 {
		gloss := math.Min(1, base*2.3+0.14)
		v := 0.15*base + 1.0*b*round*base + 0.9*b*hi*gloss + glint*tint
		if v > 1 {
			v = 1
		}
		return float32(v)
	}
	// Glanzfilm leicht grünlich (Schleim): G am stärksten.
	return shade(col[0], 0.55), shade(col[1], 0.85), shade(col[2], 0.65)
}

func clampi(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (n *nest) vis() int {
	if n.visible > len(n.worms) {
		return len(n.worms)
	}
	if n.visible < 0 {
		return 0
	}
	return n.visible
}
