package app

import (
	"fmt"
	"slices"
	"time"
)

// Bremse beim Kopieren über USB-Debugging: Ist der Prozessor zu voll, macht Medusa
// zwischen den Paketen kleine Pausen und tastet sich so an die Grenze heran. Das
// ist zuschaltbar, die Vorgabe ist aus.

const (
	brakeStep = 0.15 // so viel mehr Pause je Messung, im Verhältnis zur Kopierzeit
	brakeMost = 1.0  // höchstens halbes Tempo
	brakeOwn  = 25   // Prozent: Brauchen Defender und adb.exe zusammen weniger, liegt es nicht am Kopieren
)

var cpuMaxSteps = []int{0, 85, 90, 95, 70, 80} // 0 = aus, beim Einschalten zuerst 85

func (c *config) cpuMax() int {
	if !slices.Contains(cpuMaxSteps, c.CPUMax) {
		return 0
	}
	return c.CPUMax
}

func (c *config) cpuMaxText() string {
	if c.cpuMax() == 0 {
		return "AUS – volles Tempo"
	}
	return fmt.Sprintf("AN – unter %d %% halten", c.cpuMax())
}

type cpuBrake struct {
	limit int     // Prozent, 0 = aus
	f     float64 // Pause im Verhältnis zur Kopierzeit
	seen  int     // so viele Messungen sind schon eingerechnet
}

// pause: so lange soll nach einem Paket gewartet werden, das took gedauert hat.
func (b *cpuBrake) pause(m *cpuMeter, took time.Duration) time.Duration {
	if m == nil || b.limit <= 0 {
		return 0
	}
	m.mu.Lock()
	u, n := m.now, m.n
	m.mu.Unlock()
	if n > b.seen { // jede Messung zählt einmal
		b.seen = n
		switch {
		case u.all > float64(b.limit) && u.def+u.adb >= brakeOwn:
			b.f = min(b.f+brakeStep, brakeMost)
		case u.all < float64(b.limit)-8 || u.def+u.adb < brakeOwn:
			if b.f -= brakeStep / 2; b.f < 0.01 {
				b.f = 0
			}
		}
	}
	return min(time.Duration(float64(took)*b.f), 5*time.Second)
}

func (b *cpuBrake) text() string {
	if b.f <= 0 {
		return ""
	}
	return fmt.Sprintf("⚠ CPU-Bremse (Grenze %d %%): Medusa kopiert etwa %.0f %% langsamer", b.limit, 100*b.f/(1+b.f))
}

// brakeFor wartet nach einem Paket, solange der Prozessor zu voll ist.
func (r *mtpRun) brakeFor(took time.Duration, stop func() bool, show func(string, []string)) {
	var d time.Duration
	r.set(func() {
		if d = r.brake.pause(r.cpu, took); d > 0 {
			r.braked += d
		}
	})
	if d <= 0 {
		return
	}
	for t := time.Now(); time.Since(t) < d && !stop(); {
		time.Sleep(min(50*time.Millisecond, max(d-time.Since(t), 0)))
		show(r.view(time.Now()))
	}
	r.set(func() { r.act = time.Now() })
}
