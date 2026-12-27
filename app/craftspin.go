package app

import (
	"image"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 3D-Modelle drehen sich in der großen Voransicht langsam um sich selbst. Steht der
// Hintergrund auf Standbild, ist Medusa nicht im Vordergrund oder das Modell zu groß,
// bleibt das ruhende Bild.

const (
	spinTurn = 20 * time.Second // eine Umdrehung
	spinPx   = 1000             // längere Kante
	spinStep = 40 * time.Millisecond
	spinSlow = 250 * time.Millisecond // so lange braucht ein Bild höchstens
	spinIdle = 200 * time.Millisecond
)

var spin struct {
	sync.Mutex
	path string // davon läuft gerade die Drehung
	img  *image.RGBA
	seq  int
	bad  string // lässt sich nicht drehen
}

func spinOK() bool { return BgQuality() != BgStill && Focused.Load() }

// spinStart lässt path drehen, solange die Voransicht offen ist. w und h sind die Maße des
// ruhenden Bilds, der Rahmen soll nicht springen.
func spinStart(path string, w, h int) {
	s := &spin
	s.Lock()
	defer s.Unlock()
	if s.path == path || s.bad == path || !spinOK() {
		return
	}
	s.path, s.img = path, nil
	go spinRun(path, w, h)
}

// SpinFrame: wie VideoFrame, 0 = dreht sich nicht.
func SpinFrame(path string, last int, use func(*image.RGBA)) int {
	s := &spin
	s.Lock()
	defer s.Unlock()
	if s.path != path || s.img == nil {
		return 0
	}
	if s.seq != last && use != nil {
		use(s.img)
	}
	return s.seq
}

func meshLoad(path string) (m *mesh, err error) {
	defer func() {
		if recover() != nil {
			m, err = nil, errDocBad
		}
	}()
	f, err := openAny(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := craftOpen(f, strings.ToLower(filepath.Ext(path)), 0)
	if err != nil {
		return nil, err
	}
	if m, err = src.mesh(); err == nil {
		err = m.clean()
	}
	return m, err
}

func spinRun(path string, w, h int) {
	s := &spin
	shown := func() bool {
		on, now, _, _, _, _ := PreviewState()
		s.Lock()
		defer s.Unlock()
		return on && now == path && s.path == path
	}
	end := func(bad bool) {
		s.Lock()
		defer s.Unlock()
		if bad {
			s.bad = path
		}
		if s.path == path {
			s.path, s.img = "", nil
		}
	}
	m, err := meshLoad(path)
	if err != nil {
		end(true)
		return
	}
	k := float64(spinPx) / float64(max(w, h, 1))
	cw, ch := max(int(float64(w)*k), 1), max(int(float64(h)*k), 1)
	k = 0.94 * min(float64(cw)/(2*m.r+1e-9), float64(ch)/(2*(m.z*0.866+m.r*0.5)+1e-9))
	cs := [2]*craftCanvas{newCraftCanvas(cw, ch, craftDark), newCraftCanvas(cw, ch, craftDark)}
	zbuf := make([]float32, cw*ch)
	ang, last := viewStart, time.Now()
	for n := 0; ; n ^= 1 {
		if !shown() {
			end(false)
			return
		}
		if !spinOK() { // hält an, wo es gerade ist
			time.Sleep(spinIdle)
			last = time.Now()
			continue
		}
		start := time.Now()
		ang += 2 * math.Pi * min(start.Sub(last), time.Second).Seconds() / spinTurn.Seconds()
		last = start
		c := cs[n]
		for i := 0; i < len(c.img.Pix); i += 4 {
			c.img.Pix[i], c.img.Pix[i+1], c.img.Pix[i+2] = craftDark.R, craftDark.G, craftDark.B
		}
		m.paint(c, zbuf, ang, k, float64(cw)/2, float64(ch)/2)
		took := time.Since(start)
		if took > spinSlow {
			end(true)
			return
		}
		s.Lock()
		if s.path == path {
			s.img = c.img
			s.seq++
		}
		s.Unlock()
		time.Sleep(max(spinStep-took, 2*took)) // höchstens ein Drittel eines Kerns
	}
}
