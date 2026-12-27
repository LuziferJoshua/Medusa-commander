package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTuneChoice(t *testing.T) {
	l := func(n, delay int, perSec float64) phoneLevel {
		return phoneLevel{n: n, want: 100, got: 100, took: time.Duration(100 / perSec * 1e9), bytes: 1e7, delay: delay}
	}
	if n := tuneFiles([]phoneLevel{l(1, 0, 20), l(10, 0, 90), l(50, 0, 200), l(100, 0, 210), l(200, 0, 212)}, false); n != 50 {
		t.Error(n) // 200 bringt kaum mehr als 50
	}
	if n := tuneFiles([]phoneLevel{l(1, 0, 20), {n: 10, want: 9, got: 3, took: 1, hung: true}, l(50, 0, 900)}, false); n != 1 {
		t.Error(n)
	}
	for _, x := range []struct {
		l    []phoneLevel
		want tuneSet
	}{
		{[]phoneLevel{l(50, -1, 100), l(50, 0, 105), l(50, 5, 90)}, tuneSet{50, true, 0}},   // Abwarten kostet nichts: bleibt an
		{[]phoneLevel{l(50, -1, 100), l(50, 0, 140), l(50, 5, 145)}, tuneSet{50, false, 0}}, // ohne ist schneller, Pause bringt nichts
		{[]phoneLevel{l(50, 0, 100), l(50, 2, 160)}, tuneSet{50, false, 2}},                 // die Pause hilft wirklich
	} {
		if got := tuneDelay(x.l, tuneSet{Files: 50}, false); got != x.want {
			t.Error(got, x.want)
		}
	}
	c := config{}
	if n, d := c.tuneSteps(false, false); len(n) != 6 || !slices.Equal(d, []int{-1, 0, 1, 2, 5, 10}) {
		t.Error(n, d)
	}
	c.TuneSkip = map[string]bool{"wait": true, "delay": true, "many": true, "big": true}
	if n, d := c.tuneSteps(false, false); !slices.Equal(n, []int{1}) || d != nil {
		t.Error(n, d)
	}
	if n, _ := c.tuneSteps(true, true); n != nil {
		t.Error(n)
	}
	if v := (&phoneTune{Small: tuneSet{100, false, 5}, Big: tuneSet{1, true, 0}}).vars(); v != "$wait=$false; $delay=5; $vwait=$true; $vdelay=0; $vmax=1\n" {
		t.Error(v)
	}
}

// Gemessene Werte: kleine Dateien in großen Portionen, große nach ihrer eigenen Zahl.
func TestTuneBatches(t *testing.T) {
	var fs []adbFile
	for i := range 120 {
		size := int64(50 << 10)
		if i >= 100 {
			size = 40 << 20
		}
		n := fmt.Sprintf("%03d.x", i)
		fs = append(fs, adbFile{"/sdcard/" + n, filepath.Join("Z", n), size, time.Time{}})
	}
	b := adbBatches(fs, func(f adbFile) int {
		if f.size >= tuneSplt {
			return 1
		}
		return 100
	})
	if len(b) != 21 || len(b[0]) != 100 || len(b[1]) != 1 {
		t.Error(len(b), len(b[0]))
	}
	small, big := tunePick(append(fs, adbFile{"/sdcard/null.x", "", 0, time.Time{}}, adbFile{"/sdcard/riesig.x", "", 3 << 30, time.Time{}}, adbFile{"/sdcard/a/000.x", "", 5000, time.Time{}}))
	if len(small) != 100 || len(big) != 12 {
		t.Error(len(small), len(big))
	}
	// Auch mit langen Pfaden passt jeder Aufruf in eine Windows-Befehlszeile.
	fs = nil
	for i := range 900 {
		n := fmt.Sprintf("IMG-20240101-WA%04d.jpg", i)
		fs = append(fs, adbFile{"/sdcard/Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Images/Unterordner/" + n, filepath.Join("Z", n), 1, time.Time{}})
	}
	for _, x := range adbBatches(fs, func(adbFile) int { return 300 }) {
		sum := 0
		for _, f := range x {
			sum += len(f.remote) + 3
		}
		if sum > 31000 {
			t.Error(sum)
		}
	}
}

func TestTuneLines(t *testing.T) {
	r := tuneResult{adb: true, small: []phoneLevel{{n: 1, want: 10, got: 10, took: time.Second, bytes: 1e6}, {n: 10, want: 10, got: 3, took: time.Second, bytes: 1e6}},
		smallD: []phoneLevel{{n: 1, want: 10, got: 10, took: time.Second, bytes: 1e6}, {n: 1, want: 10, got: 10, took: time.Second, bytes: 1e6, delay: 5}}}
	s := strings.Join(r.lines(), "\n")
	for _, want := range []string{"10,0 Dateien/s", "Probleme (3 von 10 da)", "5 ms → 10,0/s", "nicht gemessen", "Optimal für kleine:"} {
		if !strings.Contains(s, want) {
			t.Error("fehlt:", want, "\n"+s)
		}
	}
}

func TestTuneLess(t *testing.T) {
	lv := func(n, got int) phoneLevel {
		return phoneLevel{n: n, want: 10, got: got, took: time.Second, bytes: int64(got) * int64(min(n, 50)), hung: got < 10}
	}
	rate := func(n, got int, r float64) phoneLevel {
		x := lv(n, got)
		x.took = time.Duration(float64(got) / r * float64(time.Second))
		return x
	}
	l := []phoneLevel{rate(1, 10, 11), rate(10, 10, 40), rate(50, 10, 52), rate(100, 3, 60), rate(75, 10, 60)}
	if n := tuneFiles(l, false); n != 75 {
		t.Error(n)
	}
	l[4] = rate(75, 2, 60)
	if n := tuneFiles(l, false); n != 50 || tuneLess(l, 50) != 10 || tuneLess(l, 1) != 0 || tuneBad(l) != 2 {
		t.Error(n)
	}
	if n := tuneFiles([]phoneLevel{rate(1, 1, 5)}, false); n != 0 {
		t.Error(n)
	}
	o := phoneTestOpt{levels: []string{"50:-1", "50:0", "50:1", "50:2"}}
	if g := o.after([]phoneLevel{{n: 50, delay: -1}, {n: 50, delay: 0}}); len(g) != 2 || g[0] != "50:1" {
		t.Error(g)
	}
	if g := o.after(nil); len(g) != 4 {
		t.Error(g)
	}
}

func TestTuneClimb(t *testing.T) {
	nums := []int{1, 10, 50, 100, 200, 300}
	for _, c := range []struct {
		most, later int // so viel geht, und so viel nach dem ersten Absturz
		want        string
		best        int
	}{
		{999, 999, "1 10 50 100 200 300", 300},
		{100, 100, "1 10 50 100 200 100", 100},
		{200, 10, "1 10 50 100 200 300 200 100 50 10", 10},
		{50, 0, "1 10 50 100 50 10 1 1", 0},
		{0, 0, "1 1", 0},
	} {
		var got []string
		var l []phoneLevel
		most := c.most
		tuneClimb(nums, func(n int) (bool, error) {
			got = append(got, strconv.Itoa(n))
			x := phoneLevel{n: n, want: 100, got: 100, took: time.Second / time.Duration(n), bytes: 1000}
			if n > most {
				x.got, x.hung, most = 5, true, c.later
			}
			l = tunePut(l, x)
			return x.ok(), nil
		})
		if s := strings.Join(got, " "); s != c.want || tuneFiles(l, false) != c.best {
			t.Error(s, tuneFiles(l, false))
		}
	}
	if e := tuneClimb(nums, func(n int) (bool, error) { return false, errCancelled }); e != errCancelled {
		t.Error(e)
	}
}
