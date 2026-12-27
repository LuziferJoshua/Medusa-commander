package app

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
)

func TestCPUMeter(t *testing.T) {
	s := time.Second
	u, ok := cpuRaw{150 * s, 138 * s, 13 * s, 1100 * s, 104 * s}.since(cpuRaw{100 * s, 100 * s, 10 * s, 1000 * s, 100 * s})
	if !ok || u != (cpuUse{50, 38, 3, 96}) {
		t.Error(u)
	}
	if u, _ = (cpuRaw{def: s, all: 50 * s}).since(cpuRaw{def: 9 * s}); u.def != 0 { // Prozess neu gestartet
		t.Error(u)
	}
	if _, ok = (cpuRaw{}).since(cpuRaw{}); ok {
		t.Error("keine Zeit vergangen")
	}
	defer defState.Store(defOff)
	off := "prüft mit"
	if slowEdition { // dort gibt es nichts einzuschalten, also auch keine Warnung
		off = "PC 96 %"
	}
	for st, want := range map[int32][2]string{defOff: {"PC 96 %", off}, defOn: {"Ausnahme: eingeschaltet", "trotz Ausnahme"}, defBlock: {"abgelehnt", "abgelehnt"}} {
		defState.Store(st)
		for i, d := range []float64{2, 50} {
			m := &cpuMeter{}
			if m.lines() != nil || m.text() != "" {
				t.Error("ohne Messung")
			}
			for range 3 {
				m.add(cpuUse{d, 38, 3, 96})
			}
			if l := strings.Join(m.lines(), "\n"); !strings.Contains(l, want[i]) || !strings.HasPrefix(l, fmt.Sprintf("Auslastung: Windows-Defender %.0f %% · Medusa 38 %% · adb.exe 3 %% · PC 96 %%", d)) {
				t.Error(l)
			}
			for _, l := range m.lines() {
				if runewidth.StringWidth(l) > mtpWidth {
					t.Error("zu lang:", l)
				}
			}
			if !strings.Contains(m.text(), "ganzer PC 96 % (Spitze 96)") {
				t.Error(m.text())
			}
		}
	}
	var none *cpuMeter
	if none.close(); none.lines() != nil || none.text() != "" {
		t.Error("nil")
	}
}

func TestDefProbe(t *testing.T) {
	ms := time.Millisecond
	for want, p := range map[string]defProbe{
		"wirkt": {without: 1800 * ms, with: 100 * ms}, "wirkungslos": {without: 1800 * ms, with: 1500 * ms},
		"unklar": {without: 30 * ms}, "blockiert": {without: 1800 * ms, blocked: true}, "fehler": {err: errors.New("x")},
	} {
		if p.kind() != want || p.text() == "" {
			t.Error(want, p.kind())
		}
	}
}

// Nach einem Absturz nimmt der nächste Start stehen gebliebene Ausnahmen zurück.
func TestDefCleanup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	os.MkdirAll(appDir(), 0o777)
	defOpenAdd([]string{`F:\Redmi 9C`}, nil)
	defOpenAdd([]string{`D:\x`}, []string{"M.exe"})
	defOpenDone([]string{`D:\x`}, []string{"M.exe"})
	var got []string
	defCleanup(func(p, q []string) error { got = append(p, q...); return errors.New("geht nicht") })
	if !slices.Equal(got, []string{`F:\Redmi 9C`}) {
		t.Error(got)
	}
	if _, err := os.Stat(defOpenFile()); err != nil {
		t.Error("nach einem Fehler weiter merken")
	}
	defCleanup(func(p, q []string) error { return nil })
	if _, err := os.Stat(defOpenFile()); err == nil {
		t.Error("nicht aufgeräumt")
	}
	defOpenDone([]string{`F:\Redmi 9C`}, nil)
}

func TestDefKinds(t *testing.T) {
	k := cpuKinds(cpuAt{files: 10, bytes: 1 << 20}, cpuAt{`F:\\Redmi 9C\\App\\Spiel.apk`, 10, 90 << 20})
	if !slices.Equal(k, []string{"APK", "große"}) {
		t.Error(k)
	}
	if k = cpuKinds(cpuAt{}, cpuAt{"/z/IMG 1.jpg", 40, 4 << 20}); !slices.Equal(k, []string{"JPG", "kleine"}) {
		t.Error(k)
	}
	if k = cpuKinds(cpuAt{}, cpuAt{}); len(k) != 0 {
		t.Error(k)
	}
	m := &cpuMeter{}
	for range 3 {
		m.add(cpuUse{def: 70, all: 90})
		m.addKinds(cpuUse{def: 70}, []string{"APK", "große"}, `F:\\x.apk`)
		m.addKinds(cpuUse{def: 4}, []string{"JPG", "kleine"}, "")
	}
	m.addKinds(cpuUse{def: 99}, []string{"ZIP"}, "") // eine Messung zählt nicht
	if s := m.text(); !strings.Contains(s, "Dateiart: APK 70 %, JPG 4 %\n") || !strings.Contains(s, "unter 500 KB 4 %, darüber 70 %") {
		t.Error(s)
	}
}
