package app

import (
	"strings"
	"testing"
)

// Die Slow-Version bietet nirgends die Defender-Beschleunigung an.
func TestEdition(t *testing.T) {
	n := 0
	l := (&app{}).medusaItems()
	for _, i := range l {
		if strings.Contains(i.text, "Defender") {
			n++
		}
	}
	if slowEdition && n != 0 || !slowEdition && n != 2 || len(l) < 10 {
		t.Error(slowEdition, n, len(l))
	}
	if !slowEdition {
		return
	}
	defer func(b string) { build = b }(build)
	build = "27.12.2026 02:58"
	if !strings.HasSuffix(BuildStamp(), " Slow") {
		t.Error(BuildStamp())
	}
	a := &app{}
	a.cfg.Defender = true
	if !a.defenderAsk(true) || defenderPresent() {
		t.Error("fragt nach Defender")
	}
	if _, _, _, err := addExclusions([]string{"C:\\x"}, nil); err == nil {
		t.Error("Ausnahme möglich")
	}
	a.defenderSetup() // darf nichts öffnen
}
