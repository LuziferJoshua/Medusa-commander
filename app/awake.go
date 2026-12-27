package app

import (
	"fmt"
	"math/bits"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Mechanische Platten gehen in Ruhe von selbst in Sparstufen. Bei den BarraCuda-Modellen
// von Seagate parken nach 2 Minuten die Köpfe (Idle_b), nach 4 Minuten drehen auch die
// Scheiben langsamer (Idle_c). Wer das nicht möchte, lässt Medusa kurz vorher ein
// winziges Stück lesen, dann beginnt die Zeit von vorn. Einstellbar je Platte.
const (
	awakeOff   = iota // die Platte entscheidet selbst
	awakeSpin         // volle Drehzahl, die Köpfe dürfen parken
	awakeHeads        // auch die Köpfe bleiben draußen
	awakeModes
	awakeCopy = awakeModes // während einer Kopie vom Handy, nicht wählbar
)

var awakeText = [awakeModes]string{"Gerätestandard (empfohlen)", "Drehzahl halten", "Voll bereit"}

// awakeStep: gap = Abstand der Lesungen am Anfang. Dauert eine länger als slow, war die
// Platte schon eingeschlafen, sie hat also kürzere Zeiten: dann öfter, bis least.
var awakeStep = [awakeModes + 1]struct{ gap, least, slow time.Duration }{
	awakeSpin:  {210 * time.Second, 20 * time.Second, 1500 * time.Millisecond},
	awakeHeads: {100 * time.Second, 5 * time.Second, 300 * time.Millisecond},
	awakeCopy:  {gap: 5 * time.Second, least: 5 * time.Second},
}

type awakeDisk struct {
	root string
	mode int
}

var (
	awakeMu  sync.Mutex
	awakeRun = map[awakeDisk]chan struct{}{} // laufende Wachhalter
	awakeCfg atomic.Pointer[map[string]int]  // Kopie von config.DiskAwake
)

var awakeFake atomic.Pointer[func(string, int) (time.Duration, bool)] // nur für Tests

// awakeRead liest ein kleines Stück am Windows-Cache vorbei.
func awakeRead(root string, n int) (time.Duration, bool) {
	if f := awakeFake.Load(); f != nil {
		return (*f)(root, n)
	}
	if d, ok := awakeRaw(root, n); ok {
		return d, true
	}
	return awakeFile(root, n) // ohne Administratorrechte
}

// awakeKeep hält eine Platte wach, bis stop zu ist. busy: Es wird kopiert, dann sagt die
// Dauer nichts aus.
func awakeKeep(d awakeDisk, stop <-chan struct{}, busy func() bool) {
	s := awakeStep[d.mode]
	gap, bad := s.gap, 0
	for n := 0; ; n++ {
		took, ok := awakeRead(d.root, n)
		if bad++; ok {
			bad = 0
		}
		if ok && n > 0 && took > s.slow && !busy() && gap > s.least { // n == 0: durfte noch schlafen
			gap = max(gap/2, s.least)
			dbg("Wachhalten %s: %v für eine Lesung, war eingeschlafen. Jetzt alle %v", d.root, took.Round(time.Millisecond), gap)
		}
		wait := gap
		if bad >= 3 { // nicht lesbar: in Ruhe lassen, aber nicht ganz aufgeben
			wait = max(gap, 10*time.Minute)
		}
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
	}
}

// awakeApply startet und beendet die Wachhalter passend zur Einstellung. drives nur die
// angeschlossenen Laufwerke, sonst bleibt nach dem Abziehen einer übrig.
func awakeApply(drives []driveInfo) {
	want := map[awakeDisk]bool{}
	if c := awakeCfg.Load(); c != nil && len(*c) > 0 {
		for _, d := range drives {
			if awakeDrive(d) {
				if m := (*c)[inspectDisk(d.root).key]; m > awakeOff && m < awakeModes {
					want[awakeDisk{d.root, m}] = true
				}
			}
		}
	}
	awakeMu.Lock()
	defer awakeMu.Unlock()
	for d, stop := range awakeRun {
		if !want[d] {
			close(stop)
			delete(awakeRun, d)
		}
	}
	for d := range want {
		if awakeRun[d] == nil {
			stop := make(chan struct{})
			awakeRun[d] = stop
			go awakeKeep(d, stop, func() bool { return Active() > 0 || mtpCopying.Load() })
		}
	}
}

func awakeDrive(d driveInfo) bool {
	return (d.kind == "Fest" || d.kind == "Wechsel") && !lxIs(d.root) && d.total > 0
}

// setAwake übernimmt die Einstellung, ohne dass sich die Threads in die Quere kommen.
func (a *app) setAwake() {
	c := map[string]int{}
	for k, m := range a.cfg.DiskAwake {
		c[k] = m
	}
	awakeCfg.Store(&c)
}

// awakeFile liest den Anfang einer Mediendatei aus dem Index, jedes Mal einer anderen:
// Dieselbe käme aus dem Zwischenspeicher der Platte.
func awakeFile(root string, n int) (time.Duration, bool) {
	files := awakeFiles(root)
	if len(files) == 0 {
		return 0, false
	}
	buf, err := allocAligned(sectorAlign)
	if err != nil {
		return 0, false
	}
	defer freeAligned(buf)
	for try := range 5 { // inzwischen gelöscht oder verschoben: die nächste
		start := time.Now()
		f, err := openRead(root+files[(n*5+try)*7919%len(files)], true)
		if err != nil {
			continue
		}
		k, err := f.readFull(buf)
		f.close()
		if err == nil && k > 0 {
			return time.Since(start), true
		}
	}
	return 0, false
}

func awakeFiles(root string) (out []string) {
	idxMu.Lock()
	d := idxDrives[idxKey(root)]
	idxMu.Unlock()
	if d == nil {
		return nil
	}
	for _, f := range d.Files {
		if f.Size >= 64<<10 {
			if out = append(out, f.Rel); len(out) == 1000 {
				break
			}
		}
	}
	return out
}

// awakeCopying hält bei einer Kopie vom Handy die Zielplatten auf voller Fahrt, bis stop
// gerufen wird. Das Handy macht Pausen, beim Einlesen, nach einem Neustart der
// USB-Verbindung oder bei zähen Dateien, und Windows schreibt schubweise. Manche Platten
// parken dazwischen die Köpfe, die nächsten Daten müssen dann warten.
func (a *app) awakeCopying(dirs ...string) (stop func()) {
	done := make(chan struct{})
	seen := map[string]bool{}
	for _, dir := range dirs {
		root := volumeRoot(dir)
		if a.cfg.NoPhoneAwake || seen[root] || isDevicePath(dir) || lxIs(dir) || !isLocalDisk(root) {
			continue
		}
		seen[root] = true
		if a.driveDisk(root).media() == "HDD" {
			go awakeKeep(awakeDisk{root, awakeCopy}, done, func() bool { return true })
		}
	}
	a.liveDirs, a.liveNext = dirs, time.Now().Add(liveRead)
	return sync.OnceFunc(func() {
		a.liveDirs = nil
		close(done)
	})
}

// awakeMenu: „Festplatten im Leerlauf“ im Medusa-Menü.
func (a *app) awakeMenu() {
	type disk struct {
		name string
		keys []string // je Partition einer
		mode int
	}
	var disks []*disk
	at := map[string]*disk{}
	var info []string
	weak := false
	drives := listDrives()
	for _, d := range drives {
		if !awakeDrive(d) {
			continue
		}
		in := a.driveDisk(d.root)
		if in.key == "" || in.media() != "HDD" {
			continue
		}
		id := fmt.Sprint(in.number, in.model)
		if in.number < 0 {
			id = in.key
		}
		x := at[id]
		if x == nil {
			x = &disk{name: in.model}
			at[id] = x
			disks = append(disks, x)
		}
		x.keys = append(x.keys, in.key)
		x.mode = max(x.mode, a.cfg.DiskAwake[in.key])
		x.name = strings.TrimSuffix(d.root, `\`) + " " + x.name
		weak = weak || !isAdmin() && len(awakeFiles(d.root)) == 0
	}
	if len(disks) == 0 {
		a.message("Festplatten im Leerlauf", "Medusa findet keine mechanische Festplatte. SSDs brauchen das nicht.")
		return
	}
	info = append(info, "Viele Festplatten parken nach etwa 2 Minuten Ruhe die Köpfe und",
		"drehen nach etwa 4 Minuten langsamer. Medusa kann das verhindern,",
		"indem es kurz vorher ein winziges Stück liest. Geändert wird nichts.",
		"",
		"Nützlich, wenn du länger mit der Platte arbeitest: Videoschnitt,",
		"Spiele, viele Fotos, Freigaben im Netz. Dann gibt es keine Pause",
		"beim Aufwachen. Medusa kann dabei im Tray bleiben.",
		"",
		"Empfohlen, wenn ein lokales Sprachmodell (LLM) auf der Platte liegt:",
		"„Voll bereit“. Passt das Modell nicht in den Arbeitsspeicher, wird",
		"ständig nachgelesen. Auf einer SSD läuft es dann viel schneller.",
		"", "!Wach heißt: mehr Strom, Wärme und Laufzeit. Schneller lesen oder",
		"!schreiben kann die Platte dadurch nicht. Endet mit Medusa.")
	if weak {
		info = append(info, "!Klappt hier vielleicht nur, wenn Medusa als Administrator läuft.")
	}
	info = append(info, "")
	var fs []field
	for _, x := range disks {
		fs = append(fs, field{x.name, func() string { return awakeText[x.mode] },
			func(n int) { x.mode = (x.mode + n + awakeModes) % awakeModes },
			"Gerätestandard: Die Platte entscheidet selbst, wann sie spart.\nDrehzahl halten: Medusa liest alle 3½ Minuten. Die Scheiben bleiben auf voller Drehzahl, die Köpfe dürfen parken. Bei jeder Lesung kann man sie kurz hören.\nVoll bereit: Medusa liest etwa alle 1½ Minuten. Auch die Köpfe bleiben draußen, die Platte antwortet sofort.\nSchläft eine Platte früher ein, liest Medusa von selbst öfter."})
	}
	if !a.form("Festplatten im Leerlauf", info, fs, "SPEICHERN") {
		return
	}
	if a.cfg.DiskAwake == nil {
		a.cfg.DiskAwake = map[string]int{}
	}
	for _, x := range disks {
		for i, k := range x.keys {
			delete(a.cfg.DiskAwake, k)
			if i == 0 && x.mode != awakeOff { // eine Lesung je Platte genügt
				a.cfg.DiskAwake[k] = x.mode
			}
		}
	}
	a.cfg.save()
	a.setAwake()
	go awakeApply(drives)
}

// firstBit: der erste belegte Block in einer Belegungskarte, -1 = alles leer.
func firstBit(b []byte) int {
	for i, x := range b {
		if x != 0 {
			return i*8 + bits.TrailingZeros8(x)
		}
	}
	return -1
}
