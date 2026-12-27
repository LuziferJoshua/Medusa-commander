package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// parseProgress liest aus einer Fortschrittszeile "erledigt [echt-übertragen]"
// zwei Byte-Zahlen. Fehlt die zweite, ist sie gleich der ersten. Übersprungene
// Dateien erhöhen nur "erledigt" (Fortschritt), nicht "echt übertragen" (Tempo).
func parseProgress(s string) (done, xfer int64) {
	f := strings.Fields(s)
	if len(f) >= 1 {
		done, _ = strconv.ParseInt(f[0], 10, 64)
		xfer = done
	}
	if len(f) >= 2 {
		xfer, _ = strconv.ParseInt(f[1], 10, 64)
	}
	return
}

// speedEst schätzt das Tempo über einen gleitenden Durchschnitt aus bis zu 10
// Messpunkten. Die Zeiteinheit je Punkt verdoppelt sich mit der Laufzeit
// (10 Punkte in 10 s, dann 20 s, 40 s, … bis Stunden), damit die Schätzung bei
// langen Vorgängen ruhig bleibt. Restzeit = Rest/Tempo, plus 10 % Puffer.
type speedSample struct {
	t     time.Time
	bytes int64
}

type speedEst struct {
	start    time.Time
	interval time.Duration
	samples  []speedSample
}

func (s *speedEst) sample(copied int64) {
	now := time.Now()
	if s.start.IsZero() {
		s.start, s.interval = now, time.Second
	}
	for now.Sub(s.start) >= 10*s.interval { // Zeiteinheit je Punkt verdoppeln
		s.interval *= 2
	}
	if len(s.samples) == 0 || now.Sub(s.samples[len(s.samples)-1].t) >= s.interval {
		s.samples = append(s.samples, speedSample{now, copied})
		if len(s.samples) > 10 {
			s.samples = s.samples[len(s.samples)-10:]
		}
	}
}

// bps: Bytes pro Sekunde über das aktuelle Fenster.
func (s *speedEst) bps() float64 {
	if len(s.samples) < 2 {
		return 0
	}
	f, l := s.samples[0], s.samples[len(s.samples)-1]
	dt := l.t.Sub(f.t).Seconds()
	if dt <= 0 {
		return 0
	}
	return float64(l.bytes-f.bytes) / dt
}

// eta: geschätzte Restzeit für die noch offenen Bytes. Puffer von 10 %; am
// Anfang mit doppelter Zeit gerechnet, weil das Anfangstempo oft zu optimistisch
// ist. Der Aufschlag läuft in der ersten Minute gleichmäßig aus.
func (s *speedEst) eta(remaining int64) (time.Duration, bool) {
	bps := s.bps()
	if bps <= 0 || remaining <= 0 {
		return 0, false
	}
	factor := 1.1
	if !s.start.IsZero() { // gleitend, sonst halbiert sich die Restzeit auf einen Schlag
		factor *= 1 + max(0, 1-time.Since(s.start).Seconds()/60)
	}
	return time.Duration(float64(remaining)/bps*factor) * time.Second, true
}

func humanMB(b int64) string {
	if b < 0 {
		b = 0
	}
	return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
}

func humanDur(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	if s < 3600 {
		return fmt.Sprintf("%d:%02d min", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d h", s/3600, (s%3600)/60)
}

// progressLine formatiert „kopiert/gesamt · Tempo · noch Restzeit" (kurz genug,
// damit die Anzeige es nicht abschneidet).
func progressLine(copied, total int64, est *speedEst) string {
	var b strings.Builder
	if total > 0 {
		pct := int(float64(copied) / float64(total) * 100)
		fmt.Fprintf(&b, "%d%%  %s / %s", pct, humanMB(copied), humanMB(total))
		if rem := total - copied; rem > 0 {
			fmt.Fprintf(&b, " (noch %s)", humanMB(rem))
		}
	} else {
		b.WriteString(humanMB(copied))
	}
	if bps := est.bps(); bps > 0 {
		fmt.Fprintf(&b, "  ·  %.1f MB/s", bps/(1<<20))
	}
	if d, ok := est.eta(total - copied); ok {
		fmt.Fprintf(&b, "  ·  noch ~%s", humanDur(d))
	}
	return b.String()
}
