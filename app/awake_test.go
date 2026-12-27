package app

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// Die Lesungen kommen vor Ablauf der Zeiten und werden nur bei Bedarf dichter.
func TestAwakeKeep(t *testing.T) {
	defer awakeFake.Store(nil)
	run := func(mode int, sleeps time.Duration, wake time.Duration, busy, fail bool, dur time.Duration) (gaps []time.Duration, slow int) {
		synctest.Test(t, func(t *testing.T) {
			var last time.Time
			read := func(root string, n int) (time.Duration, bool) {
				now, took := time.Now(), 12*time.Millisecond
				if !last.IsZero() {
					gaps = append(gaps, now.Sub(last))
					if now.Sub(last) >= sleeps {
						took = wake
						slow++
					}
				}
				last = now
				return took, !fail
			}
			awakeFake.Store(&read)
			stop := make(chan struct{})
			go awakeKeep(awakeDisk{"X", mode}, stop, func() bool { return busy })
			time.Sleep(dur)
			close(stop)
			synctest.Wait()
		})
		return
	}
	for _, c := range []struct {
		name         string
		mode         int
		sleeps, wake time.Duration
		busy, fail   bool
		maxSlow      int
		last         time.Duration
	}{
		{"BarraCuda, Köpfe", awakeHeads, 2 * time.Minute, 800 * time.Millisecond, false, false, 0, 100 * time.Second},
		{"BarraCuda, Drehzahl", awakeSpin, 4 * time.Minute, 3 * time.Second, false, false, 0, 210 * time.Second},
		{"Drehzahl: geparkte Köpfe stören nicht", awakeSpin, 2 * time.Minute, 800 * time.Millisecond, false, false, 99, 210 * time.Second},
		{"parkt nach 8 Sekunden", awakeHeads, 8 * time.Second, 800 * time.Millisecond, false, false, 4, 6250 * time.Millisecond},
		{"gar nicht wach zu halten", awakeHeads, 0, 800 * time.Millisecond, false, false, 1e6, 5 * time.Second},
		{"beim Kopieren langsam", awakeHeads, 0, 2 * time.Second, true, false, 1e6, 100 * time.Second},
		{"nicht lesbar", awakeHeads, time.Hour, 0, false, true, 0, 10 * time.Minute},
	} {
		gaps, slow := run(c.mode, c.sleeps, c.wake, c.busy, c.fail, 2*time.Hour)
		if len(gaps) == 0 || slow > c.maxSlow || gaps[len(gaps)-1] != c.last {
			t.Errorf("%s: %d Lesungen, %d zu spät, letzter Abstand %v", c.name, len(gaps), slow, gaps[len(gaps)-1])
		}
	}
}

func TestAwakeFile(t *testing.T) {
	dir := t.TempDir() + string(filepath.Separator)
	os.WriteFile(dir+"klein.jpg", make([]byte, 100), 0o644)
	os.WriteFile(dir+"b.jpg", make([]byte, 100<<10), 0o644)
	idxMu.Lock()
	idxDrives[idxKey(dir)] = &driveIdx{Files: []idxFile{{Rel: "klein.jpg", Size: 100}, {Rel: "weg.jpg", Size: 1 << 20}, {Rel: "b.jpg", Size: 100 << 10}}}
	idxMu.Unlock()
	defer func() { idxMu.Lock(); delete(idxDrives, idxKey(dir)); idxMu.Unlock() }()
	for n := range 10 {
		if _, ok := awakeFile(dir, n); !ok {
			t.Error("nicht gelesen", n)
		}
	}
	if _, ok := awakeFile(dir+"anderswo", 0); ok {
		t.Error("ohne Index")
	}
	for i, c := range []struct {
		b    []byte
		want int
	}{{nil, -1}, {[]byte{0, 0}, -1}, {[]byte{1}, 0}, {[]byte{0, 0x28}, 11}} {
		if g := firstBit(c.b); g != c.want {
			t.Error(i, g)
		}
	}
}

func TestAwakeApply(t *testing.T) {
	dir := t.TempDir() // ohne Index wird nichts gelesen
	d := driveInfo{root: dir, kind: "Fest", total: 5}
	defer func() { awakeCfg.Store(nil); awakeApply(nil) }()
	a := &app{}
	running := func(l ...driveInfo) int {
		a.setAwake()
		awakeApply(l)
		awakeMu.Lock()
		defer awakeMu.Unlock()
		return len(awakeRun)
	}
	if running(d) != 0 {
		t.Error("ab Werk an")
	}
	a.cfg.DiskAwake = map[string]int{inspectDisk(dir).key: awakeHeads}
	if running(d) != 1 || running(d) != 1 {
		t.Error("eingeschaltet")
	}
	if running() != 0 {
		t.Error("abgezogen")
	}
	if d.kind = "Netz"; running(d) != 0 {
		t.Error("Netzlaufwerk")
	}
}

// Beim Kopieren vom Handy bleibt nur die Zielplatte wach, und nur so lange.
func TestAwakeCopying(t *testing.T) {
	defer awakeFake.Store(nil)
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		n := 0
		read := func(root string, _ int) (time.Duration, bool) {
			if root != volumeRoot(dir) {
				t.Error(root)
			}
			n++
			return time.Second, true
		}
		awakeFake.Store(&read)
		hdd := diskInfo{key: "awake-test-hdd", rotating: true, bus: "SATA"}
		ssd := diskInfo{key: "awake-test-ssd", bus: "SATA", model: "SSD"}
		run := func(d diskInfo, off bool) int {
			n = 0
			a := &app{diskByRoot: map[string]diskInfo{}}
			a.cfg.NoPhoneAwake = off
			a.driveDisk(volumeRoot(dir))
			for k := range a.diskByRoot {
				a.diskByRoot[k] = d
			}
			stop := a.awakeCopying(dir, filepath.Join(dir, "Bilder"), dir)
			time.Sleep(61 * time.Second)
			stop()
			stop()
			synctest.Wait()
			got := n
			time.Sleep(time.Hour)
			if n != got {
				t.Error("läuft nach der Kopie weiter")
			}
			return got
		}
		if g := run(hdd, false); g != 13 { // sofort und dann alle 5 Sekunden, je Platte einmal
			t.Error("mechanisch", g)
		}
		if g := run(ssd, false); g != 0 {
			t.Error("SSD", g)
		}
		if g := run(hdd, true); g != 0 {
			t.Error("abgeschaltet", g)
		}
	})
}
