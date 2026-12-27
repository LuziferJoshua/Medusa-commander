package app

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNeed(t *testing.T) {
	p := &plan{files: []fileItem{{size: 100}, {size: 10, conflict: true, newer: true}, {size: 1, conflict: true, larger: true}}}
	for po, want := range map[policy][2]int64{policySkip: {1, 100}, policyDuplicate: {3, 111}, policyLarger: {2, 101}, policyNewer: {2, 110}, policyOverwrite: {3, 111}} {
		if n, b := p.need(po); int64(n) != want[0] || b != want[1] {
			t.Error(po, n, b, want)
		}
		q := &plan{files: append([]fileItem(nil), p.files...), bytes: 111}
		for i := range q.files {
			q.files[i].dst = filepath.Join(t.TempDir(), "x")
		}
		if q.apply(po); int64(len(q.files)) != want[0] || q.bytes != want[1] {
			t.Error("Anzeige und Kopie sind sich uneins", po, len(q.files), q.bytes)
		}
	}
}

// Gleiches zählt schon beim Einlesen nicht mehr mit.
func TestScanTodo(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	when := time.Now().Add(-time.Hour)
	put := func(d, n string, size int) {
		f := filepath.Join(d, n)
		os.WriteFile(f, make([]byte, size), 0o644)
		os.Chtimes(f, when, when)
	}
	put(src, "gleich", 1000)
	put(dst, "gleich", 1000)
	put(src, "anders", 50)
	put(dst, "anders", 40)
	put(src, "neu", 7)
	var sc scanner
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil || p.sameBytes != 1000 || p.identical != 1 || p.bytes != 57 || sc.todo.Load() != 57 || sc.foundSize.Load() != 1057 {
		t.Error(err, p.sameBytes, p.identical, p.bytes, sc.todo.Load(), sc.foundSize.Load())
	}
}

func TestJobEta(t *testing.T) {
	const mb = 1 << 20
	p := &plan{bytes: 60000 * mb, files: make([]fileItem, 1000)}
	j := newJob(p, options{Workers: 1})
	t0 := time.Now()
	j.etaTick(t0)
	if j.etaText() != "" {
		t.Error(j.etaText())
	}
	now := t0
	for i := 1; i <= 400; i++ { // 100 MB/s, dazwischen eine Pause von 50 s
		now = now.Add(500 * time.Millisecond)
		j.paused = i > 200 && i <= 300
		if !j.paused {
			j.done.Add(50 * mb)
			j.filesOK.Store(j.done.Load() / (60 * mb))
		}
		j.etaTick(now)
	}
	// 150 s kopiert = 15000 MB, 45000 MB fehlen = 450 s
	if s := j.eta.est.shown; math.Abs(s-450) > 70 || !strings.HasPrefix(j.etaText(), "noch ~") {
		t.Error(s, j.etaText())
	}
	c, ok := j.cost()
	if sec := c.Byte*60000*mb + c.File*1000; !ok || math.Abs(sec-600) > 30 {
		t.Error(c, ok, sec)
	}
	a, b := diskInfo{key: "A"}, diskInfo{key: "B"}
	cf := config{CopyCost: map[string]copyCost{copyCostKey(a, b): c}, Profiles: map[string]profile{"A": {SingleRate: 100 * mb}}}
	for _, x := range []struct{ got, want string }{
		{cf.copyGuess(a, b, 1000, 60000*mb), "etwa 10 min"},
		{cf.copyGuess(b, a, 1000, 60000*mb), "mindestens 10 min"},
		{cf.copyGuess(b, b, 1, 1), "kurz nachdem"},
		{cf.copyGuess(a, b, 0, 0), "nichts zu kopieren"},
		{roughDur(7384), "2:05 h"},
	} {
		if !strings.Contains(x.got, x.want) {
			t.Error(x)
		}
	}
	j.cancelled.Store(true)
	if _, ok := j.cost(); ok {
		t.Error("abgebrochene Kopie gemerkt")
	}
}
