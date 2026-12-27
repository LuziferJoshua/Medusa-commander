package app

import (
	"testing"
	"time"
)

func TestBgKeeper(t *testing.T) {
	var k bgKeeper
	now := time.Now()
	run := func(d time.Duration, load func(i int) float64, want int) int {
		for i := 0; i < int(d/bgEvery); i++ {
			now = now.Add(bgEvery)
			k.add(now, load(i), 10, want)
		}
		return k.auto
	}
	at := func(v float64) func(int) float64 { return func(int) float64 { return v } }
	step := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: Stufe %d statt %d", what, got, want)
		}
	}
	step("kurze Spitze", run(18*time.Second, at(100), BgFull), 0)
	step("danach Ruhe", run(20*time.Second, at(30), BgFull), 0)
	step("20 s voll, mit kleinen Zacken", run(38*time.Second, func(i int) float64 { return 100 - float64(i%3)*3 }, BgFull), BgLow)
	step("weiter voll", run(24*time.Second, at(100), BgFull), BgStill)
	step("bleibt voll", run(5*time.Minute, at(100), BgFull), BgStill)
	step("70 %: bleibt", run(5*time.Minute, at(70), BgFull), BgStill)
	k.clear(now)
	step("noch keine 30 s Luft", run(28*time.Second, at(55), BgFull), BgStill)
	step("unter 60 %: eine Stufe", run(4*time.Second, at(55), BgFull), BgLow)
	step("noch einmal", run(32*time.Second, at(55), BgFull), 0)
	step("wieder voll", run(44*time.Second, at(100), BgFull), BgStill)
	k.clear(now)
	step("unter 50 %: ganz rauf", run(32*time.Second, at(40), BgFull), 0)
	// Eingestellt ist schon wenig Details: nie darüber hinaus zurück.
	k = bgKeeper{}
	step("von wenig Details", run(22*time.Second, at(100), BgLow), BgStill)
	step("zurück", run(5*time.Minute, at(10), BgLow), 0)
	step("Standbild eingestellt", run(5*time.Minute, at(100), BgStill), 0)
}

// Schwacher Rechner: Der Hintergrund lastet ihn selbst aus. Kein endloses Auf und Ab.
func TestBgWeak(t *testing.T) {
	for _, c := range []struct {
		load [3]float64 // Last je Stufe
		own  float64
		want int
	}{{[3]float64{100, 99, 5}, 90, BgStill}, {[3]float64{100, 45, 5}, 70, BgLow}, {[3]float64{30, 20, 5}, 25, 0}, {[3]float64{100, 100, 5}, 10, 0}} {
		var k bgKeeper
		now, turns := time.Now(), 0
		for range int(20 * time.Minute / bgEvery) {
			now = now.Add(bgEvery)
			old := k.auto
			if k.add(now, c.load[k.auto], c.own, BgFull); k.auto != old {
				turns++
			}
		}
		if k.weak != c.want || c.own >= bgOwn && (k.auto != c.want || turns > 8) {
			t.Error(c, k.weak, k.auto, turns)
		}
	}
}
