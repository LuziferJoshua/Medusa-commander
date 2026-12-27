package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccess(t *testing.T) {
	l := func(ms ...float64) (d []time.Duration) {
		for i := range 24 {
			d = append(d, time.Duration(ms[i%len(ms)]*1e6))
		}
		return d
	}
	for _, c := range []struct {
		d    []time.Duration
		used bool
		kind string
		ok   bool
	}{
		{l(8, 12, 15, 9), true, "HDD", true},
		{l(0.1, 0.2, 0.15), true, "SSD", true},
		{l(0.2, 0.3, 40, 25), true, "SSD", true}, // SSD, auf der nebenher geschrieben wird
		{l(0.6, 1.1), true, "SSD", true},         // USB-Stick
		{l(2, 2.2), true, "", true},              // unklar
		{l(0.05), false, "SSD", false},           // leerer Platz beweist nichts ...
		{l(11), false, "HDD", true},              // ... außer er ist langsam
		{l(9)[:5], true, "HDD", false},
	} {
		ms, ok := accessOf(c.d, c.used)
		if ok != c.ok || ok && (diskMeas{ms: ms}).kind() != c.kind {
			t.Error(c, ms, ok)
		}
	}
	// Gemessen schlägt Größe und Namen, in beide Richtungen.
	setAccess("t-ssd", 0.2)
	setAccess("t-hdd", 11)
	if m := (diskInfo{key: "t-ssd", bytes: 4 << 40, bus: "SATA", rotating: true, model: "ST4000"}).media(); m != "SSD" {
		t.Error(m)
	}
	if m := (diskInfo{key: "t-hdd", bytes: 1 << 40, bus: "USB", model: "SSD-Gehäuse"}).media(); m != "HDD" {
		t.Error(m)
	}
	if (diskMeas{rate: 500 << 20}).kind() != "SSD" || (diskMeas{rate: 90 << 20}).kind() != "" {
		t.Error("Schreibtempo")
	}

}

// Echte Werte: Festplatte 255 / 0,91 MB/s, SATA-SSD 550 / 35,3 MB/s.
func TestRndAccess(t *testing.T) {
	for _, c := range []struct {
		seq, rnd float64
		wide     bool
		kind     string
		ok       bool
	}{{255e6, 0.91e6, true, "HDD", true}, {550e6, 35.3e6, true, "SSD", true}, {7000e6, 70e6, true, "SSD", true}, {35e6, 0.6e6, true, "HDD", true},
		{255e6, 60e6, false, "SSD", false}, {255e6, 0.9e6, false, "HDD", true}, {200e6, 0, true, "", false}} {
		p := profile{SeqRead: c.seq, RndRead: c.rnd, RndWide: c.wide}
		ms, ok := rndAccess(p)
		if ok != c.ok || (diskMeas{ms: ms}).kind() != c.kind {
			t.Error(c, ms, ok)
		}
	}
	if s := rndText(profile{SeqRead: 255e6, RndRead: 0.91e6}); s != "Lesen am Stück 255 MB/s, kreuz und quer 0,91 MB/s: Verhältnis 280 zu 1, 4,50 ms je Sprung" {
		t.Error(s)
	}
}

func TestRatio(t *testing.T) {
	for _, c := range []struct {
		ms, seq, rnd float64
		wide         bool
		want         string
	}{{0, 255e6, 0.91e6, true, "HDD"}, {0, 550e6, 35.3e6, true, "SSD"}, {2, 101e6, 1e6, true, "HDD"}, {2, 99e6, 1e6, true, ""}, {2, 99e6, 1.5e6, true, "SSD"},
		{6.8, 35e6, 0.6e6, true, "HDD"}, {0, 255e6, 60e6, false, ""}, {0, 0, 0, true, ""}} {
		k := fmt.Sprint("ratio", c)
		setAccess(k, c.ms)
		noteProfile(k, profile{SeqRead: c.seq, RndRead: c.rnd, RndWide: c.wide})
		if g := measOf(k).kind(); g != c.want {
			t.Error(c, g)
		}
	}
}

// Ein echter kurzer Lauf über mehrere Testdateien.
func TestRnd4k(t *testing.T) {
	var stop atomic.Bool
	b, err := newBench(t.TempDir(), &stop, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer b.cleanup()
	files, err := b.readSet(128 << 20)
	if err != nil {
		t.Fatal(err)
	}
	if st, e := os.Stat(files[0]); e != nil || st.Size() != 8<<20 {
		t.Fatal(st, e)
	}
	for _, n := range []int{1, 4} {
		if r, e := b.rnd4k(n, files); e != nil || r <= 0 {
			t.Error(n, r, e)
		}
	}
}

// Ab mehr als 100 Ordnern auf einer mechanischen Platte, sonst nicht.
func TestByDirRule(t *testing.T) {
	c := defaultConfig()
	setAccess("r-hdd", 12)
	setAccess("r-ssd", 0.1)
	hdd, ssd := diskInfo{number: 1, key: "r-hdd", bus: "SATA"}, diskInfo{number: 2, key: "r-ssd", bus: "SATA"}
	for _, x := range []struct {
		a, b diskInfo
		n    int
		want bool
	}{{hdd, ssd, 101, true}, {ssd, hdd, 101, true}, {hdd, ssd, 100, false}, {ssd, diskInfo{number: 3, key: "x", bus: "NVMe"}, 5000, false}} {
		o, why := c.suggest(x.a, x.b, &plan{dirs: make([]dirItem, x.n)})
		if o.ByDir != x.want || o.DirsFirst != x.want || x.want && o.Workers != 1 {
			t.Error(x.n, x.a.key, x.b.key, o.ByDir, o.DirsFirst, o.Workers, why)
		}
	}
}

// Auch mit acht Dateien gleichzeitig nie zwei Ordner nebeneinander.
func TestByDir(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "z")
	for i := range 40 {
		d := filepath.Join(src, fmt.Sprintf("O%02d", i), "tief")
		os.MkdirAll(d, 0o755)
		for k := range 1 + i%7 {
			os.WriteFile(filepath.Join(d, fmt.Sprint(k)), make([]byte, 100+k), 0o644)
			os.WriteFile(filepath.Join(filepath.Dir(d), fmt.Sprint(k)), make([]byte, 50+k), 0o644)
		}
	}
	for _, by := range []bool{true, false} {
		var sc scanner
		p, err := sc.run([]source{{src, true}}, dst+fmt.Sprint(by))
		if err != nil {
			t.Fatal(err)
		}
		j := newJob(p, options{Workers: 8, AutoMax: 8, BlockMB: 1, ByDir: by, DirsFirst: by})
		mixed, most := 0, 0
		j.simulate = func(int) {
			j.mu.Lock()
			dirs, n := map[string]bool{}, 0
			for _, s := range j.slots {
				if s != nil {
					dirs[filepath.Dir(s.name)] = true
					n++
				}
			}
			most = max(most, n)
			if len(dirs) > 1 {
				mixed++
			}
			j.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
		j.run()
		if int(j.filesOK.Load()) != len(p.files) || len(j.errs) > 0 || by && mixed > 0 || !by && mixed == 0 || most < 3 {
			t.Error(by, j.filesOK.Load(), len(p.files), j.errs, "gemischt", mixed, "höchstens", most)
		}
	}
	// Abbruch mitten im Warten darf nicht hängen bleiben.
	var sc scanner
	p, _ := sc.run([]source{{src, true}}, dst+"c")
	j := newJob(p, options{Workers: 8, AutoMax: 8, BlockMB: 1, ByDir: true})
	j.simulate = func(int) { time.Sleep(5 * time.Millisecond) }
	go j.run()
	time.Sleep(60 * time.Millisecond)
	j.cancel()
	select {
	case <-j.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("hängt nach Abbruch")
	}
}

// Eine beschäftigte SSD (Installation, Defender) darf nie als mechanisch gelten,
// eine Festplatte weiterhin schon.
func TestBusySSD(t *testing.T) {
	for i, c := range []struct {
		ms, seq, rnd float64
		wide         bool
		want         string
	}{
		{6, 500e6, 26e6, true, "SSD"},    // so gemeldet: lange Zugriffe, aber 19 zu 1
		{6, 500e6, 26e6, false, "SSD"},   // dasselbe bei wenig freiem Platz
		{9, 550e6, 4e6, true, "SSD"},     // 137 zu 1, trotzdem viel zu schnell für einen Kopf
		{4, 270e6, 20e6, true, "SSD"},    // SSD am alten SATA-Anschluss
		{12, 255e6, 0.91e6, true, "HDD"}, // Festplatte
		{6, 255e6, 674e3, true, "HDD"},   // so gemeldet: Festplatte mit Q1 674 KB/s
		{0, 50e6, 674e3, true, ""},       // Festplatte, beim Lesen am Stück gestört: 74 zu 1 macht sie nicht zur SSD
		{12, 500e6, 0.9e6, true, "HDD"},  // Festplattenverbund
		{12, 255e6, 60e6, false, "HDD"},  // Cache der Festplatte hat geantwortet
		{6.8, 35e6, 0.6e6, true, "HDD"},  // Festplatte am alten USB
	} {
		// gespeicherte Werte vom alten Stand, wie nach dem Update beim Start geladen
		k := fmt.Sprint("busy", i)
		cfg := config{Access: map[string]float64{k: c.ms}, Profiles: map[string]profile{k: {SeqRead: c.seq, RndRead: c.rnd, RndWide: c.wide}}}
		cfg.measLoad()
		m := measOf(k)
		if m.kind() != c.want || c.want == "SSD" && m.ms > accessSSD {
			t.Error(c, m.kind(), m.ms)
		}
	}
	run := func(rot bool, vals ...float64) (float64, int) {
		n := 0
		ms, _ := calmAccess(diskInfo{rotating: rot}, func() (float64, bool) { n++; return vals[min(n, len(vals))-1], true }, 0)
		return ms, n
	}
	if ms, n := run(false, 7, 5, 0.2); ms != 0.2 || n != 3 {
		t.Error("beschäftigt", ms, n)
	}
	if ms, n := run(false, 11, 9, 12); ms != 9 || n != 4 {
		t.Error("Festplatte im Gehäuse", ms, n)
	}
	if _, n := run(true, 11); n != 1 {
		t.Error("Festplatte unnötig nachgemessen", n)
	}
	setAccess("busy-name", 8)
	if m := (diskInfo{key: "busy-name", bus: "SATA", model: "Samsung SSD 850 EVO 500GB"}).media(); m != "SSD" {
		t.Error(m)
	}
}

func TestDriveClass(t *testing.T) {
	for m, want := range map[string]string{
		"ST10000DM0004-1ZC101": "HDD", "ST8000DM004-2CX188": "HDD", "WDC WD40EZRZ-00GXCB0": "HDD", "WD80EFAX": "HDD", "TOSHIBA HDWD130": "HDD",
		"TOSHIBA DT01ACA300": "HDD", "HGST HUH728080ALE600": "HDD", "HUS726060ALE610": "HDD", "Hitachi HDS721010CLA332": "HDD",
		"WDC WDS500G2B0A-00SM50": "SSD", "WDS400T2B0A": "SSD", "Samsung SSD 870 QVO 4TB": "SSD", "CT4000MX500SSD1": "SSD", "TOSHIBA-TR200": "SSD",
		"TOSHIBA THNSNK256GVN8": "SSD", "TOSHIBA KSG60ZMV256G": "SSD", "ST480HM000": "SSD", "HGST HUSMM1640ASS204": "SSD",
	} {
		if g := (diskInfo{key: "klasse", model: m, bus: "SATA", bytes: 500 << 30}).media(); g != want {
			t.Error(m, g)
		}
		if g := (diskInfo{key: "klasse", model: m, bus: "SATA", bytes: 4 << 40}).media(); g != want && m[:2] != "TO" {
			t.Error("4 TB", m, g)
		}
	}
	// Das RAM-Disk-Ergebnis vom 27.12.: 4564 MB/s, 74820 Sprünge je Sekunde.
	ram := profile{SeqRead: 4564e6, RndRead: 74820 * 4096, RndWide: false}
	for bus, want := range map[string]string{"": ramDisk, "SATA": ramDisk, "NVMe": "SSD NVMe", "USB": "SSD NVMe"} {
		noteProfile("ram"+bus, ram)
		if d := (diskInfo{key: "ram" + bus, bus: bus, model: "Virtual Disk"}); d.media() != want {
			t.Error(bus, d.media())
		}
	}
	if s := seenAs(diskInfo{key: "ram", bus: ""}); s != "RAM-Disk, liegt im Arbeitsspeicher" {
		t.Error(s)
	}
	// Eine NVMe-SSD, die der Treiber anders nennt, ist schnell, springt aber langsamer.
	noteProfile("versteckt", profile{SeqRead: 5000e6, RndRead: 60e6, RndWide: true})
	if g := (diskInfo{key: "versteckt", model: "Pool"}).media(); g != "SSD" {
		t.Error(g)
	}
	// So gemeldet: Festplatte mit 250 MB/s beim Lesen und Schreiben, alles aus dem Cache.
	cached := profile{SeqRead: 250e6, Rate: 250e6, RndRead: 60e6, RndWide: true}
	noteProfile("cache", cached)
	setAccess("cache", 0.1)
	for _, d := range []diskInfo{{model: "ST10000DM0004-1ZC101", bus: "SATA"}, {model: "WDC WD80EFAX-68KNBN0", bus: "USB"}, {model: "Unbekannt", bus: "SATA", rotating: true, seek: true}} {
		d.key = "cache"
		if d.media() != "HDD" || !strings.HasPrefix(seenAs(d), "mechanische Platte (") {
			t.Error(d, d.media(), seenAs(d))
		}
	}
	if g := (diskInfo{key: "cache", model: "Samsung SSD 860", bus: "SATA", rotating: true}).media(); g != "SSD" {
		t.Error(g)
	}
	// Auch ein Cache-Programm im Arbeitsspeicher macht sie nicht zur RAM-Disk.
	noteProfile("cache", ram)
	if g := (diskInfo{key: "cache", model: "ST10000DM0004-1ZC101", bus: "SATA"}).media(); g != "HDD" {
		t.Error(g)
	}
	// Ein sauberer Test stellt eine falsche Zugriffszeit richtig, ohne Namen und Windows.
	setAccess("falsch", 0.1)
	noteProfile("falsch", profile{SeqRead: 250e6, RndRead: 0.9e6, RndWide: true})
	if g := measOf("falsch").kind(); g != "HDD" {
		t.Error(g)
	}
	// Fast leere Platte: immer dieselben Stellen. Volle Platte: überall.
	var near, far []int64
	for i := range int64(24) {
		near, far = append(near, i*4096+(i%3)<<30), append(far, i<<34)
	}
	if spread(near) || !spread(far) {
		t.Error("Streuung")
	}
}
