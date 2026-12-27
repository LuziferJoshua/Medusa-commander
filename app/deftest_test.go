package app

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefRun(t *testing.T) {
	defTestTime, defTestRest = 600*time.Millisecond, 100*time.Millisecond
	dir := filepath.Join(t.TempDir(), "x")
	var r cpuRaw
	times := func() (cpuRaw, bool) {
		r.def, r.all = r.def+30*time.Second, r.all+100*time.Second
		return r, true
	}
	for _, c := range defCases {
		l, err := defRun(dir, c, times, func() bool { return false })
		if err != nil || !l.ok || l.files == 0 || l.avg != 30 || l.peak != 30 {
			t.Error(c.name, l, err)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Error("Testdateien liegen noch da")
		}
	}
	if _, err := defRun(dir, defCases[0], times, func() bool { return true }); err != errCancelled {
		t.Error(err)
	}
	b := defCases[7].make()
	if z, err := zip.NewReader(bytes.NewReader(b), int64(len(b))); err != nil || len(z.File) != 60 {
		t.Error("kein echtes Archiv", err)
	}
	if bytes.Equal(defCases[0].make(), defCases[0].make()) {
		t.Error("gleicher Inhalt: Den hätte Defender schon geprüft")
	}
}

func TestDefVerdict(t *testing.T) {
	row := func(n string, a, b float64) defRow {
		return defRow{n, defLoad{avg: a, peak: a + 10, ok: true}, defLoad{avg: b, peak: b, ok: true}}
	}
	for want, r := range map[string][]defRow{
		"Ausnahme wirkt": {row("Bilder", 20, 1), row("ZIP", 60, 2)}, "hilft kaum. Mit ihr noch am meisten: ZIP": {row("Bilder", 20, 15), row("ZIP", 60, 55)}, "kaum etwas zu tun": {row("ZIP", 1, 0)},
	} {
		if s := defVerdict(r, false); !strings.Contains(s, want) || !strings.Contains(s, "bei: ZIP") {
			t.Error(s)
		}
	}
	if s := defVerdict([]defRow{row("ZIP", 60, 55)}, true); !strings.Contains(s, "nicht übernommen") {
		t.Error(s)
	}
	for _, l := range defTable([]defRow{row("Bilder, klein (100 KB)", 100, 100), {name: "Videos"}}) {
		if len([]rune(l)) > 74 {
			t.Error("zu breit:", l)
		}
	}
}
