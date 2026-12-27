package app

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Ob eine Platte mechanisch ist, wird gemessen: Der Kopf braucht für jeden Sprung
// etliche Millisekunden, eine SSD nur Bruchteile davon. Das Schreibtempo allein
// täuscht: Eine SSD am langsamen USB ist so schnell wie eine Festplatte, eine
// Festplatte mit leerem Cache kurz so schnell wie eine SSD. Nur sehr hohes
// Dauertempo ist eindeutig, und das Verhältnis von einfachem zu hartem Lesetest:
// über 100 zu 1 ist mechanisch. Größe und Modellname gelten bloß, bis gemessen ist.
// Langsam wird auch eine SSD, die gerade beschäftigt ist (Installation, Defender).
// Schnell wird eine Festplatte dagegen nie: Was einmal schnell sprang, ist eine SSD,
// egal wie lang die Zugriffe ein andermal dauerten.
const (
	accessHDD  = 3.0 // ab so vielen Millisekunden mechanisch
	accessSSD  = 1.5 // bis dahin sicher nicht
	rateSSD    = 400 << 20
	accessWait = 1500 * time.Millisecond
	ratioHDD   = 100.0 // Lesen am Stück zu kreuz und quer im Laufwerkstest: darüber mechanisch (Festplatte um 280, SATA-SSD um 16)
)

type diskMeas struct {
	ms    float64 // Zugriffszeit, 0 = nicht gemessen
	rate  float64 // Dauertempo beim Schreiben (Bytes/s)
	read  float64 // Lesen am Stück im Laufwerkstest (Bytes/s)
	ratio float64 // Lesen am Stück : kreuz und quer, 0 = unbekannt
	topR  float64 // höchste gemessene Leserate, 0 = nie getestet
	topW  float64 // höchste gemessene Schreibrate
	jump  float64 // ms je Sprung im Laufwerkstest, 0 = unbekannt
	fast  bool    // im Laufwerkstest so schnell gesprungen, wie es kein Schreib-Lese-Kopf kann
}

var (
	measMu sync.Mutex
	meas   = map[string]diskMeas{}
	unmeas = map[string]bool{} // in diesem Lauf nicht messbar
)

func measOf(key string) diskMeas {
	measMu.Lock()
	defer measMu.Unlock()
	return meas[key]
}

func setAccess(key string, ms float64) {
	measMu.Lock()
	m := meas[key]
	m.ms = ms
	meas[key] = m
	measMu.Unlock()
}

// measLoad übernimmt gespeicherte Messwerte.
func (c *config) measLoad() {
	measMu.Lock()
	defer measMu.Unlock()
	for k, ms := range c.Access {
		meas[k] = diskMeas{ms: ms}
	}
	for k, p := range c.Profiles {
		measProfile(k, p)
	}
}

// noteProfile: ein Laufwerkstest ist fertig.
func noteProfile(key string, p profile) {
	measMu.Lock()
	defer measMu.Unlock()
	measProfile(key, p)
}

func measProfile(key string, p profile) { // measMu gehalten
	m := meas[key]
	m.rate, m.read, m.ratio, m.fast = p.SustainRate, p.SeqRead, p.ratio(), p.jumps()
	m.topR, m.topW = max(p.ReadPeak, p.SeqRead), max(p.BurstRate, p.Rate, p.SingleRate)
	m.jump, _ = rndAccess(p)
	if m.fast && m.ms > m.jump { // damals war die Platte beschäftigt
		m.ms = m.jump
	}
	meas[key] = m
}

func accessAll() map[string]float64 {
	measMu.Lock()
	defer measMu.Unlock()
	out := map[string]float64{}
	for k, m := range meas {
		if m.ms > 0 {
			out[k] = m.ms
		}
	}
	return out
}

// kind: "HDD", "SSD" oder "" (nicht gemessen oder nicht eindeutig).
func (m diskMeas) kind() string {
	switch {
	case m.fast:
		return "SSD"
	case m.ratio > ratioHDD, m.ms >= accessHDD: // am alten USB kommt auch eine Festplatte nur auf 50:1, da zählt die Zeit
		return "HDD"
	case m.ms > 0 && m.ms <= accessSSD, m.rate >= rateSSD, m.ratio > 0:
		return "SSD"
	}
	return ""
}

// accessOf wertet einzelne Zugriffe aus. Das untere Viertel zählt: Arbeitet die
// Platte nebenher, sind die übrigen zu lang. used: Es wurde belegter Platz
// gelesen. Leeren Platz beantworten SMR-Platten und SSDs, ohne nachzusehen –
// dann beweist nur ein langsames Ergebnis etwas.
func accessOf(d []time.Duration, used bool) (ms float64, ok bool) {
	if len(d) < 8 {
		return 0, false
	}
	d = slices.Clone(d)
	slices.Sort(d)
	ms = max(float64(d[len(d)/4])/1e6, 0.01)
	return ms, used || ms >= accessHDD
}

// spread: Lagen die gelesenen Stellen (Bytes) weit genug auseinander? Auf einer fast
// leeren Platte trifft man sonst immer dieselben paar, und die beantwortet der Cache
// der Festplatte so schnell wie eine SSD.
func spread(at []int64) bool {
	zones := map[int64]bool{}
	for _, a := range at {
		zones[a>>26] = true // 64 MB
	}
	return len(zones) >= 16
}

// rndAccess: Zugriffszeit aus dem Laufwerkstest (4 KB kreuz und quer), falls sie
// sich nicht direkt messen ließ.
func rndAccess(p profile) (ms float64, ok bool) {
	if p.RndRead <= 0 {
		return 0, false
	}
	ms = 4096 / p.RndRead * 1000
	return ms, p.RndWide || ms >= accessHDD
}

// jumps: So schnell liest kreuz und quer nur eine SSD. Eine Festplatte schafft etwa
// 1 MB/s; am Stück kommt sie nicht an rateSSD heran.
func (p profile) jumps() bool {
	if p.RndRead <= 0 {
		return false
	}
	ms, _ := rndAccess(p)
	return p.RndWide && ms <= accessSSD || p.SeqRead >= rateSSD && ms < accessHDD
}

// calmAccess misst die Zugriffszeit. Sieht ein Laufwerk, das Windows nicht für
// mechanisch hält, dabei langsam aus, ist es vielleicht nur gerade beschäftigt:
// noch bis zu dreimal nachmessen, der beste Wert gilt.
func calmAccess(d diskInfo, measure func() (float64, bool), wait time.Duration) (float64, bool) {
	ms, ok := measure()
	for i := 0; i < 3 && ok && ms > accessSSD && !d.rotating; i++ {
		time.Sleep(wait)
		if m, o := measure(); o {
			ms = min(ms, m)
		}
	}
	return ms, ok
}

// ratio: Lesen am Stück zu Lesen kreuz und quer. Ein kleines Verhältnis zählt
// nur, wenn der Cache der Platte es nicht geschönt haben kann und die Sprünge kurz
// waren: Bei einer beschäftigten Festplatte bricht auch das Lesen am Stück ein.
func (p profile) ratio() float64 {
	if p.RndRead <= 0 || p.SeqRead <= 0 {
		return 0
	}
	ms, _ := rndAccess(p)
	if r := p.SeqRead / p.RndRead; r > ratioHDD || p.RndWide && ms < accessHDD {
		return r
	}
	return 0
}

func rndText(p profile) string {
	if p.RndRead <= 0 || p.SeqRead <= 0 {
		return ""
	}
	ms, _ := rndAccess(p)
	return strings.ReplaceAll(fmt.Sprintf("Lesen am Stück %.0f MB/s, kreuz und quer %.2f MB/s: Verhältnis %.0f zu 1, %.2f ms je Sprung", p.SeqRead/1e6, p.RndRead/1e6, p.SeqRead/p.RndRead, ms), ".", ",")
}

// ensureAccess misst die Laufwerke, von denen noch kein Wert da ist (je unter
// einer Sekunde, nur Lesen). true: Es gibt etwas Neues zu speichern.
func ensureAccess(paths ...string) (fresh bool) {
	for _, p := range paths {
		if lxIs(p) {
			continue
		}
		d := inspectDisk(p)
		measMu.Lock()
		skip := d.key == "" || unmeas[d.key] || d.bus == "NVMe" || meas[d.key].ms > 0
		unmeas[d.key] = true
		measMu.Unlock()
		if skip {
			continue
		}
		if ms, ok := calmAccess(d, func() (float64, bool) { return measureAccess(p) }, accessWait); ok {
			setAccess(d.key, ms)
			fresh = true
			dbg("Zugriffszeit %s: %.2f ms -> %s", p, ms, inspectDisk(p).media())
		} else {
			dbg("Zugriffszeit %s: nicht messbar, gilt als %s", p, d.media())
		}
	}
	return fresh
}

func accessText(key string) string {
	ms := measOf(key).ms
	if ms == 0 {
		return ""
	}
	return strings.Replace(fmt.Sprintf("Zugriff %.1f ms", max(ms, 0.1)), ".", ",", 1)
}
