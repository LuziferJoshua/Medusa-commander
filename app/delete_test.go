package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeleteChecked(t *testing.T) {
	deleteWait = 400 * time.Millisecond
	mk := func() (l []string) {
		d := t.TempDir()
		for _, n := range []string{"Audio", "Bilder", "Sonstiges"} {
			os.MkdirAll(filepath.Join(d, n, "2024"), 0o777)
			l = append(l, filepath.Join(d, n))
		}
		return l
	}
	all := func(l []string) error {
		for _, p := range l {
			os.RemoveAll(p)
		}
		return nil
	}
	p := mk()
	if g, err := deleteChecked(p, all); err != nil || len(g) != 3 {
		t.Error(g, err)
	}
	if g, err := deleteChecked(p, func([]string) error { t.Error("nichts mehr da"); return nil }); err != nil || len(g) != 3 {
		t.Error(g, err)
	}
	p = mk() // verschwindet erst kurz danach
	if _, err := deleteChecked(p, func(l []string) error { go func() { time.Sleep(150 * time.Millisecond); all(l) }(); return nil }); err != nil {
		t.Error(err)
	}
	for _, e := range []error{nil, errCancelled, errors.New("Code 0x20")} { // eins bleibt
		p = mk()
		g, err := deleteChecked(p, func(l []string) error { all(l[:2]); return e })
		if len(g) != 2 || err == nil || !strings.Contains(err.Error(), "2 von 3 gelöscht") || !strings.Contains(err.Error(), "Sonstiges") {
			t.Error(g, err)
		}
	}
	if g, err := deleteChecked(mk(), func([]string) error { return errCancelled }); err != errCancelled || len(g) != 0 {
		t.Error(g, err)
	}
}

func TestDeleteReady(t *testing.T) {
	a := &app{jobs: []*task{{dst: "/z/Handy"}}}
	for p, want := range map[string]bool{"/z/Handy": true, "/z/Handy/Audio": true, "/z": true, "/z/Handy2": false, "/y": false} {
		if a.jobUses([]string{p}) != want {
			t.Error(p, !want)
		}
	}
	a.jobs = nil
	idxPatchMu.Lock()
	go func() { time.Sleep(350 * time.Millisecond); idxPatchMu.Unlock() }()
	said, t0 := "", time.Now()
	if !a.deleteReady([]string{"/z"}, func() bool { return false }, func(s string) { said = s }) || time.Since(t0) < 300*time.Millisecond || !strings.Contains(said, "Bitte warten") {
		t.Error("nicht gewartet:", said)
	}
	if a.deleteReady([]string{"/z"}, func() bool { return time.Since(t0) > time.Second }, func(string) {}) { // Esc
		t.Error("trotz Abbruch")
	}
	idxPatchMu.Unlock()
}

func TestIdxReading(t *testing.T) {
	r := newIdxRun(driveInfo{root: "/z"}, true)
	idxMu.Lock()
	idxRuns["test"] = r
	idxMu.Unlock()
	defer func() { idxMu.Lock(); delete(idxRuns, "test"); idxMu.Unlock() }()
	r.busy, r.last = 1, "/z/Handy/Audio"
	if !idxReading([]string{"/z/Handy"}) || idxReading([]string{"/z/Musik"}) {
		t.Error("falsch erkannt")
	}
	if r.busy = 0; idxReading([]string{"/z/Handy"}) {
		t.Error("ruht doch")
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"IMG 1.jpg": "IMG 1.jpg", "Foto.": "Foto_", "Ordner ..": "Ordner_", "...": "_", " ": "_", "a?b:c.txt": "a_b_c.txt",
		"zwei\nZeilen.txt": "zwei_Zeilen.txt", "aux": "_aux", "Con.tar.gz": "_Con.tar.gz", "console.txt": "console.txt", ".nomedia": ".nomedia", "Grüße 🎉.jpg": "Grüße 🎉.jpg",
	} {
		if g := safeName(in); g != want || safeName(g) != g {
			t.Errorf("%q: %q, soll %q", in, g, want)
		}
	}
}

// Der Papierkorb scheitert an Namen mit Punkt am Ende, danach klappt es.
func TestDeleteBadNames(t *testing.T) {
	deleteWait = 100 * time.Millisecond
	d := t.TempDir()
	os.MkdirAll(lp(filepath.Join(d, "Audio", "tief", "WhatsApp.")), 0o777)
	os.WriteFile(lp(filepath.Join(d, "Audio", "tief", "WhatsApp.", "Lied.")), nil, 0o666)
	os.WriteFile(lp(filepath.Join(d, "Audio", "tief", "Lied_")), nil, 0o666)
	os.WriteFile(lp(filepath.Join(d, "Audio", "tief", "Lied.")), nil, 0o666)
	os.MkdirAll(lp(filepath.Join(d, "Sonstiges.")), 0o777)
	os.MkdirAll(lp(filepath.Join(d, "Bilder")), 0o777)
	l := []string{filepath.Join(d, "Audio"), filepath.Join(d, "Sonstiges."), filepath.Join(d, "Bilder")}
	bin := func(l []string) error { // wie Windows: alles mit so einem Namen bleibt
		for _, p := range l {
			bad := false
			filepath.WalkDir(lp(p), func(q string, e os.DirEntry, _ error) error { bad = bad || safeName(e.Name()) != e.Name(); return nil })
			if bad {
				return errors.New("Code 0x7C")
			}
			os.RemoveAll(lp(p))
		}
		return nil
	}
	if g, err := deleteChecked(l, bin); err != nil || len(g) != 3 || len(still(l)) != 0 {
		t.Error(g, err)
	}
	if es, _ := os.ReadDir(d); len(es) != 0 {
		t.Error(es)
	}
	os.MkdirAll(lp(filepath.Join(d, "Rest.")), 0o777) // geht auch danach nicht: nicht als gelöscht melden
	if g, err := deleteChecked([]string{filepath.Join(d, "Rest.")}, func([]string) error { return errors.New("Code 0x20") }); err == nil || len(g) != 0 || !strings.Contains(err.Error(), "Rest_") {
		t.Error(g, err)
	}
}
