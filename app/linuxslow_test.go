package app

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type lazyDisk struct {
	*bytes.Reader
	wait  time.Duration
	reads atomic.Int64
	fail  atomic.Int64
}

func (d *lazyDisk) ReadAt(p []byte, off int64) (int, error) {
	if d.fail.Add(-1) >= 0 {
		return 0, errors.New("USB-Aussetzer")
	}
	d.reads.Add(1)
	time.Sleep(d.wait)
	return d.Reader.ReadAt(p, off)
}

// Eine Partition, die unter Linux nicht sauber abgemeldet wurde, auf einer langsamen Platte.
func TestLinuxSlow(t *testing.T) {
	f, err := os.Open("testdata/linux/unsauber.img.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, _ := gzip.NewReader(f)
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	plugged := lxPlugged
	lxPlugged = func() string { return "7=x;." }
	lx.mu.Lock()
	lx.plugged, lx.at, lx.since = lxPlugged(), time.Now(), time.Now().Add(-time.Hour)
	lx.mu.Unlock()
	disks, letter, show, news := lxDisks, lxVolume, lxShow, atomic.Int64{}
	defer func() {
		lx.busy.Lock()
		lxDisks, lxVolume, lxShow = func() []lxDisk { return nil }, letter, show
		lx.busy.Unlock()
		lxPlug()
		lxDisks, lxPlugged = disks, plugged
		lx.news = nil
	}()
	d := &lazyDisk{Reader: bytes.NewReader(b), wait: 10 * time.Millisecond}
	lxShow = 50 * time.Millisecond
	lxDisks = func() []lxDisk {
		return []lxDisk{{number: 7, sig: "langsam", size: int64(len(b)), sector: 512, dev: lxAligned{d, 512}}}
	}
	lxVolume = func(root string) (int, int64, bool) { return 7, 1 << 20, root == `K:\` }
	lx.news = func() { news.Add(1) }
	d.fail.Store(1000) // läuft noch an
	if lxPlug(); len(lxParts()) != 0 || lx.again.IsZero() {
		t.Fatal("Lesefehler: kein neuer Versuch vorgesehen")
	}
	d.fail.Store(0)
	done := make(chan bool)
	go func() { lxPlug(); close(done) }()
	early := false
	for end := false; !end; {
		select {
		case <-done:
			end = true
		case <-time.After(5 * time.Millisecond):
			if l := lxDrives(true); len(l) == 1 && strings.Contains(l[0].label, "wird gelesen") {
				early = true
				if _, err := rdDir(l[0].root); err == nil || !strings.Contains(err.Error(), "wird noch eingelesen") {
					t.Error(err)
				}
			}
		}
	}
	l := lxDrives(true)
	if !early || len(l) != 1 || l[0].label != "Daten" || news.Load() < 2 {
		t.Fatal(early, l, news.Load())
	}
	if n := d.reads.Load(); n > 60 { // früher rund 200 Zugriffe zu je 64 KB
		t.Error("zu viele Zugriffe", n)
	}
	k := []driveInfo{{root: `K:\`, label: notFormatted}, {root: `L:\`, label: notFormatted}}
	if lxLetters(k); k[0].label != "Linux: Daten" || k[1].label != notFormatted {
		t.Error(k)
	}
	if es, err := rdDir(l[0].root + "Fotos"); err != nil || len(es) != 51 {
		t.Error(len(es), err)
	}
}
