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

// Die Überwachung beim Kopieren, jede für sich und mit verkürzten Zeiten.

func watchJob(t *testing.T, files, size int, o options) *job {
	src, dst := t.TempDir(), t.TempDir()
	for i := range files {
		os.WriteFile(filepath.Join(src, fmt.Sprint("d", i)), make([]byte, size), 0o644)
	}
	var sc scanner
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	j := newJob(p, o)
	j.tick, j.winSpan, j.busyMin = 20*time.Millisecond, 400*time.Millisecond, 150*time.Millisecond
	j.restUnit, j.stallGap, j.stallRestDur, j.stallDetect = 10*time.Millisecond, 0, 50*time.Millisecond, 400*time.Millisecond
	j.autoSpan, j.kickAfter = 150*time.Millisecond, 300*time.Millisecond
	return j
}

func watchEnd(t *testing.T, j *job, files int) string {
	t.Helper()
	select {
	case <-j.finished:
	case <-time.After(30 * time.Second):
		j.cancel()
		t.Fatalf("hängt: %v", j.events)
	}
	if int(j.filesOK.Load()) != files || len(j.errs) > 0 {
		t.Errorf("%d von %d Dateien, %v", j.filesOK.Load(), files, j.errs)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return strings.Join(j.events, "\n")
}

// Tempo bricht ein: Der Schutz erkennt es und legt eine Ruhe ein, danach geht es
// weiter und alle Dateien kommen an.
func TestWatchCollapse(t *testing.T) {
	j := watchJob(t, 10, 8<<20, options{Workers: 1, BlockMB: 1, Guard: true, GuardMB: 15, RestSec: 5})
	var n atomic.Int32
	j.simulate = func(int) {
		if k := n.Add(1); k > 6 && k < 40 {
			time.Sleep(300 * time.Millisecond)
		}
	}
	go j.run()
	if e := watchEnd(t, j, 10); !strings.Contains(e, "Einbruch erkannt") || j.restNo == 0 {
		t.Error("kein Einbruch erkannt:", e)
	}
}

// Platte antwortet gar nicht mehr: Der Hänger-Wächter stößt neu an, danach kommen
// alle Dateien an.
func TestWatchStall(t *testing.T) {
	j := watchJob(t, 10, 8<<20, options{Workers: 1, BlockMB: 1, StallGuard: true, RestSec: 5})
	var n atomic.Int32
	j.simulate = func(int) {
		if k := n.Add(1); k == 6 || k == 20 {
			time.Sleep(1500 * time.Millisecond) // steht lange, ohne dass Bytes fließen
		}
	}
	go j.run()
	if e := watchEnd(t, j, 10); !strings.Contains(e, "Hänger: Platte antwortet kaum") || j.stalls == 0 {
		t.Error("kein Hänger erkannt:", e)
	}
}

// Ein Platz ist blockiert, niemand greift auf die Platten zu: Der Wächter gibt frei.
func TestWatchDead(t *testing.T) {
	j := watchJob(t, 3, 12<<20, options{Workers: 2, BlockMB: 1})
	j.simulate = func(int) { time.Sleep(10 * time.Millisecond) }
	if !j.g.acquire() { // so wie der alte Fehler: belegt und nie zurückgegeben
		t.Fatal()
	}
	go j.run()
	time.Sleep(60 * time.Millisecond)
	j.setWorkers(1)
	if e := watchEnd(t, j, 3); !strings.Contains(e, "Kopie neu angestoßen") {
		t.Error(e)
	}
}

// Eine Pause von Hand oder eine langsame Quelle ist kein Fall für den Wächter.
func TestWatchPause(t *testing.T) {
	j := watchJob(t, 3, 4<<20, options{Workers: 1, BlockMB: 1})
	j.simulate = func(int) { time.Sleep(20 * time.Millisecond) }
	go j.run()
	time.Sleep(50 * time.Millisecond)
	j.togglePause()
	time.Sleep(700 * time.Millisecond)
	j.togglePause()
	if e := watchEnd(t, j, 3); strings.Contains(e, "neu angestoßen") {
		t.Error(e)
	}
}

// Der Autopilot nimmt mehr Dateien, wenn es dadurch schneller wird.
func TestWatchAutopilot(t *testing.T) {
	j := watchJob(t, 200, 1<<20, options{Workers: 1, Auto: true, AutoMax: 4, BlockMB: 1})
	j.simulate = func(int) { time.Sleep(20 * time.Millisecond) }
	go j.run()
	most := 0
	for range 200 {
		time.Sleep(10 * time.Millisecond)
		j.mu.Lock()
		most = max(most, j.workers)
		j.mu.Unlock()
	}
	watchEnd(t, j, 200)
	if most < 3 {
		t.Errorf("höchstens %d Dateien gleichzeitig", most)
	}
}
