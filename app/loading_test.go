package app

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"medusa2/tcl"
)

func TestLoadingNow(t *testing.T) {
	now := time.Now()
	old := now.Add(-10 * time.Second)
	a := &app{s: tcl.New(100, 30), w: 100, h: 30, diskLooks: map[string]*diskLook{`D:`: {at: old}, `E:`: {at: now}}}
	n := new(atomic.Int64)
	n.Store(340 << 20)
	r := newIdxRun(driveInfo{root: `F:\`}, true)
	r.dirs = 1234
	driveSeen.mu.Lock()
	asks := driveSeen.asks
	driveSeen.asks = map[string]*driveAsk{`D:\|x`: {at: old}, `G:\|x`: {at: old}, `H:\|x`: {at: now}}
	driveSeen.mu.Unlock()
	lx.mu.Lock()
	parts := lx.parts
	lx.parts = []*lxPart{{name: "Daten", read: n}, {name: "fertig"}}
	lx.mu.Unlock()
	idxMu.Lock()
	idxRuns[`F:`], idxRuns[`X:`], idxDrives[`X:`] = r, r, &driveIdx{}
	idxMu.Unlock()
	reset := func() {
		driveSeen.mu.Lock()
		driveSeen.asks = asks
		driveSeen.mu.Unlock()
		lx.mu.Lock()
		lx.parts = parts
		lx.mu.Unlock()
		idxMu.Lock()
		delete(idxRuns, `F:`)
		delete(idxRuns, `X:`)
		delete(idxDrives, `X:`)
		idxMu.Unlock()
		a.diskLooks = nil
	}
	defer reset()
	l := a.loadingNow(now)
	want := "Laufwerk D: (antwortet noch nicht) · Laufwerk G: (antwortet noch nicht) · Linux „Daten“ (340 MB gelesen) · ★ F: (1.234 Ordner durchsucht)"
	if got := strings.Join(l, " · "); got != want {
		t.Errorf("%s\nstatt %s", got, want)
	}
	defer loadText.Store(loadText.Load())
	for _, s := range []string{want, loadDone, ""} {
		loadText.Store(&s)
		a.ghost(0, 28, strings.Repeat(" ", 100), colText)
		a.drawLoading()
		a.s.Show()
		cells := make([]tcl.Cell, 3000)
		a.s.(*tcl.Grid).Snapshot(cells)
		row := ""
		for _, c := range cells[2800:2900] {
			row += string(c.Ru)
		}
		switch {
		case s == want && !strings.Contains(row, "Lädt noch: Laufwerk D:"), s == loadDone && !strings.Contains(row, "Alles geladen ✓"), s == "" && strings.TrimSpace(row) != "":
			t.Errorf("%q: %q", s, row)
		}
	}
	if reset(); len(a.loadingNow(now)) != 0 {
		t.Error(a.loadingNow(now))
	}
	lxScanAt.Store(old.UnixNano())
	defer lxScanAt.Store(0)
	if l := a.loadingNow(now); len(l) != 1 {
		t.Error(l)
	}
}

// Unten steht erst die Partition, darunter die ganze Platte.
func TestPartitionFoot(t *testing.T) {
	a := &app{drives: []driveInfo{{root: "/", total: 100 << 30, free: 1}, {root: "/mnt/efi/", total: 511 << 20, free: 506 << 20}}}
	p := &panel{path: "/mnt/efi/EFI", disk: diskInfo{bytes: 511 << 20, whole: 931 << 30, model: "WDC WD10EZEX", rotating: true}}
	if s := a.driveFoot(p); !strings.HasPrefix(s, "Partition /mnt/efi: 511 MB · 506 MB frei") {
		t.Error(s)
	}
	if s := diskFoot(p.disk); s != "Ganze Platte: 931 GB · HDD · WDC WD10EZEX" {
		t.Error(s)
	}
	p.disk = diskInfo{}
	if s := a.driveFoot(p); strings.Contains(s, "Partition") || diskFoot(p.disk) != "" {
		t.Error(s)
	}
}
