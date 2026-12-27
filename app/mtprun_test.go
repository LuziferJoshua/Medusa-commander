package app

import (
	"encoding/base64"
	"fmt"
	"github.com/mattn/go-runewidth"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Der USB-Wächter mit simulierter Uhr: rate(t) = Byte/s zur Sekunde t.
func simWatch(r *mtpRun, start time.Time, secs int, rate func(t int) int64) (trig, at int) {
	r.act, r.curAt = start, start
	r.line("F "+base64.StdEncoding.EncodeToString([]byte("/x/video.mp4")), 0)
	r.act, r.curAt = start, start
	var size int64
	for i := 0; i < secs*2; i++ {
		size += rate(i/2) / 2
		if tr := r.tick(start.Add(time.Duration(i)*500*time.Millisecond), size, 0); tr != trigNone {
			return tr, i / 2
		}
	}
	return trigNone, secs
}

func TestUsbWatch(t *testing.T) {
	const mb = 1 << 20
	t0 := time.Now()
	drop := func(at int, low int64) func(int) int64 {
		return func(s int) int64 {
			if s < at {
				return 24 * mb
			}
			return low
		}
	}
	r := newMtpRun("t", "d")
	if tr, at := simWatch(r, t0, 300, drop(100, 4*mb)); tr != trigSlow || at < 113 || at > 125 {
		t.Errorf("Einbruch auf 17 %%: %d bei %d s", tr, at)
	}
	// nach dem Reset weiter langsam: der alte Richtwert gilt noch
	base := r.mon.baseline
	r.begin()
	if tr, at := simWatch(r, t0, 300, drop(0, 4*mb)); tr != trigSlow || at > 40 || r.mon.baseline != base {
		t.Errorf("nach Reset: %d bei %d s", tr, at)
	}
	r.begin()
	r.byFile["/x/video.mp4"] = usbMaxFile // zweimal vergeblich: liegt an der Datei
	if tr, _ := simWatch(r, t0, 300, drop(0, 4*mb)); tr != trigNone {
		t.Errorf("langsame Datei löst weiter Resets aus: %d", tr)
	}
	if tr, at := simWatch(newMtpRun("t", "d"), t0, 300, drop(100, 12*mb)); tr != trigNone {
		t.Errorf("halbes Tempo darf keinen Reset auslösen (%d bei %d s)", tr, at)
	}
	if tr, at := simWatch(newMtpRun("t", "d"), t0, 300, drop(100, 0)); tr != trigStall || at < 188 || at > 192 {
		t.Errorf("Stillstand: %d bei %d s", tr, at)
	}
	// Gerät ohne Zwischenstand: einmal Neustart, danach in Ruhe zu Ende kopieren
	b := newMtpRun("t", "d")
	if tr, at := simWatch(b, t0, 100, drop(0, 0)); tr != trigStall || at < 89 || at > 91 {
		t.Errorf("ohne Messwerte, 1. Mal: %d bei %d s", tr, at)
	}
	b.byFile["/x/video.mp4"]++
	b.begin()
	if tr, at := simWatch(b, t0, 170, drop(0, 0)); tr != trigNone {
		t.Errorf("ohne Messwerte, 2. Mal: %d bei %d s", tr, at)
	}
	b.curAt = time.Now().Add(-170 * time.Second)
	b.line("D 900000000", 0)
	if !b.blind {
		t.Error("Gerät ohne Zwischenstand nicht erkannt")
	}
}

func TestSpeedText(t *testing.T) {
	t0 := time.Now()
	run := func(perFile int64, every int, live bool) string {
		r := newMtpRun("t", "d")
		var size int64
		for i := 0; i < 80; i++ { // 40 s, alle 0,5 s
			if live {
				r.cur = "x"
				size += perFile
				r.tick(t0.Add(time.Duration(i)*500*time.Millisecond), size, 0)
				continue
			}
			if i%every == 0 {
				r.xfer += perFile
				r.files++
			}
			r.tick(t0.Add(time.Duration(i)*500*time.Millisecond), -1, 0)
		}
		s, _ := r.speedText()
		return s
	}
	for _, c := range []struct{ got, want string }{
		{run(300, 1, false), "unter 1 KB/s  ·  2,0 kleine Dateien/s"},
		{run(20<<10, 1, false), "40,0 KB/s (141 MB/h)  ·  2,0 kleine Dateien/s"},
		{run(5<<20, 0, true), "10,0 MB/s (35,2 GB/h)"},
	} {
		if c.got != c.want {
			t.Errorf("%q statt %q", c.got, c.want)
		}
	}
}

// Erst eine große Datei mit 24 MB/s, dann 10 Minuten nur kleine Dateien (50 KB,
// alle 0,5 bis 8 s eine): Das darf keinen USB-Neustart auslösen.
func TestSmallFilesNoReset(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, every := range []int{1, 4, 16} {
		r := newMtpRun("t", "d")
		now := time.Now()
		if tr, _ := simWatch(r, now, 90, func(int) int64 { return 24 << 20 }); tr != trigNone || r.mon.baseline == 0 {
			t.Fatal("Richtwert fehlt")
		}
		r.line("D 2264924160", 0)
		now = now.Add(90 * time.Second)
		for i := 0; i < 1200; i++ {
			at := now.Add(time.Duration(i) * 500 * time.Millisecond)
			if i%every == 0 {
				if i > 0 {
					r.line("D 51200", 0)
				}
				r.line("F "+b64("/x/klein.jpg"), 0)
				r.act, r.curAt = at, at // simulierte Uhr
			}
			if tr := r.tick(at, -1, 0); tr != trigNone {
				t.Errorf("kleine Dateien (alle %d halbe s): Auslöser %d nach %d s", every, tr, i/2)
				break
			}
		}
	}
}

func TestSlowStart(t *testing.T) {
	const mb = 1 << 20
	t0 := time.Now()
	flat := func(v int64) func(int) int64 { return func(int) int64 { return v } }
	r := newMtpRun("t", "d")
	if tr, at := simWatch(r, t0, 300, flat(mb/4)); tr != trigStart || at < 58 || at > 70 {
		t.Errorf("langsamer Start: %d bei %d s", tr, at)
	}
	r.begin() // Neustart half: jetzt 20 MB/s, später Einbruch auf 2 MB/s
	if tr, at := simWatch(r, t0, 400, func(s int) int64 {
		if s < 200 {
			return 20 * mb
		}
		return 2 * mb
	}); tr != trigSlow || at < 213 || at > 240 {
		t.Errorf("Einbruch nach dem Neustart: %d bei %d s, Richtwert %.1f", tr, at, r.mon.baseline/mb)
	}
	r = newMtpRun("t", "d")
	simWatch(r, t0, 300, flat(mb/4))
	r.begin() // Neustart half nicht: kein zweiter Versuch
	if tr, at := simWatch(r, t0, 600, flat(mb/4)); tr != trigNone {
		t.Errorf("dauerhaft langsam: %d bei %d s", tr, at)
	}
	r = newMtpRun("t", "d") // erst 5, dann dauerhaft 25 MB/s, dann wieder 5: Einbruch erkannt
	if tr, at := simWatch(r, t0, 600, func(s int) int64 {
		if s > 90 && s < 300 {
			return 25 * mb
		}
		return 5 * mb
	}); tr != trigSlow || at < 313 || at > 345 {
		t.Errorf("Richtwert wächst nicht mit: %d bei %d s", tr, at)
	}
}

// Feste Grenze: 40 Mbit/s, 15 s. Höchstens vier Resets je Datei, dann läuft sie durch.
func TestSpeedLimit(t *testing.T) {
	const mb = 1 << 20
	c := config{MtpMode: mtpSpeed, MtpHold: 15, MtpResp: 90}
	r := newMtpRun("t", "d")
	r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
	t0 := time.Now()
	flat := func(v int64) func(int) int64 { return func(int) int64 { return v } }
	if tr, at := simWatch(r, t0, 300, flat(6*mb)); tr != trigNone {
		t.Errorf("schnell genug: %d bei %d s", tr, at)
	}
	for i := 0; i < 4; i++ {
		r.begin()
		if tr, at := simWatch(r, t0, 300, flat(2*mb)); tr != trigSlow || at < 15 || at > 22 {
			t.Errorf("zu langsam, %d. Mal: %d bei %d s", i+1, tr, at)
		}
	}
	r.begin()
	if tr, at := simWatch(r, t0, 500, flat(2*mb)); tr != trigNone {
		t.Errorf("nach vier vergeblichen Resets muss die Datei durchlaufen: %d bei %d s", tr, at)
	}
	r.restTill, r.slowBy = time.Time{}, map[string]int{}
	r.begin()
	simWatch(r, t0, 60, flat(9*mb))
	if r.slowRun != 0 {
		t.Error("wieder schnell, aber Zähler nicht zurückgesetzt")
	}
	c = config{UsbLoss: -1} // frühere Einstellung „aus“
	if loss, _, _ := c.mtpWatch(); loss != -1 || c.MtpMode != mtpOff {
		t.Error("„aus“ nicht übernommen")
	}
}

func TestUsbState(t *testing.T) {
	for _, c := range []struct {
		out       string
		on, known bool
	}{{"mtp,adb\r\n", true, true}, {"adb\n", false, true}, {"none,adb", false, true}, {"", false, false}, {"error: device offline", false, false}} {
		if on, known := parseUsbState(c.out, nil); on != c.on || known != c.known {
			t.Errorf("%q: %v %v", c.out, on, known)
		}
	}
}

func TestAvgSize(t *testing.T) {
	var w avgWin
	t0 := time.Now()
	for i := 0; i <= 120; i++ { // 60 s: erst 300 KB, dann 5 MB je Datei, zwei je Sekunde
		size := int64(300 << 10)
		if i > 60 {
			size = 5 << 20
		}
		files, bytes := 0, int64(0)
		if len(w.pts) > 0 {
			p := w.pts[len(w.pts)-1]
			files, bytes = p.files+1, p.bytes+size
		}
		w.add(t0.Add(time.Duration(i)*500*time.Millisecond), files, bytes)
		if avg, n := w.get(); i == 60 && (avg != 300<<10 || n != 60) || i == 120 && (avg != 5<<20 || n != 60) {
			t.Errorf("nach %d s: %d Byte, %d Dateien", i/2, avg, n)
		}
	}
	p := w.pts[len(w.pts)-1]
	w.add(t0.Add(100*time.Second), p.files, p.bytes)
	if _, n := w.get(); n != 0 {
		t.Errorf("40 s Pause: noch %d Dateien", n)
	}
	r := newMtpRun("t", "d") // erst eine kleine fertig, dann läuft ein Video 60 s
	r.line("F "+base64.StdEncoding.EncodeToString([]byte("/x/k.jpg")), 0)
	r.line("D 307200", 0)
	simWatch(r, time.Now(), 10, func(int) int64 { return 10 << 20 })
	if s := r.sizes.text(r.live); s != "Ø 300 KB  (letzte 30 s: 1 Datei)" {
		t.Error(s)
	}
	simWatch(r, time.Now().Add(10*time.Second), 60, func(int) int64 { return 10 << 20 })
	if s := r.sizes.text(r.live); s != "über 600 MB  (letzte 30 s: nur eine große Datei, läuft noch)" {
		t.Error(s)
	}
}

// Aggressiv: Die Grenze gilt auch für kleine Dateien, Ordner lesen zählt nicht.
func TestHard(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	small := func(r *mtpRun, size string, secs int) (tr, at int) { // zwei Dateien je Sekunde
		t0 := time.Now()
		for i := 0; i < secs*2; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			if r.cur != "" {
				r.line("D "+size, 0)
			}
			r.line("F "+b64("/x/k"+time.Duration(r.nlog).String()), 0)
			r.act, r.curAt = now, now
			if tr := r.tick(now, -1, 0); tr != trigNone {
				return tr, i / 2
			}
		}
		return trigNone, secs
	}
	c := config{MtpMode: mtpSpeed, MtpHard: true, MtpHold: 15, MtpResp: 90}
	fresh := func() *mtpRun {
		r := newMtpRun("t", "d")
		r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
		r.mon.hard = c.MtpHard
		return r
	}
	r := fresh()
	for i := 0; i < 10; i++ { // immer wieder, ohne Ruhepause
		if tr, at := small(r, "307200", 100); tr != trigSlow || at < 14 || at > 20 {
			t.Errorf("kleine Dateien, %d. Mal: %d bei %d s", i+1, tr, at)
		}
		r.begin()
	}
	if tr, at := small(fresh(), "4194304", 100); tr != trigNone {
		t.Errorf("8 MB/s reicht: %d bei %d s", tr, at)
	}
	r = fresh() // zwischen zwei Dateien (Ordner lesen): Schweigen zählt, jedes Mal mit mehr Geduld
	t0 := time.Now()
	r.line("O "+b64("DCIM"), 0)
	silent := func(alive int) int { // alive: alle so viele Sekunden ein Lebenszeichen
		r.act = t0
		for i := 0; i < 1000; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			if alive > 0 && i%(2*alive) == 0 {
				r.act, r.curAt = now, now
			}
			if i == 20 && alive == 0 && !strings.Contains(r.countLine(now), ", Frist 3 Min.") {
				t.Error("Anzeige:", r.countLine(now))
			}
			if tr := r.tick(now, -1, 0); tr != trigNone {
				return i / 2
			}
		}
		return -1
	}
	if s := silent(10); s != -1 {
		t.Errorf("Ordner lesen mit Lebenszeichen: Reset nach %d s", s)
	}
	r.resp = 20 * time.Second
	r.readMax = 3 * time.Minute
	for i, want := range []int{180, 180, 180} { // beim Einlesen gilt nur die eigene Zeit, nicht „Keine Antwort“
		if s := silent(0); s != want {
			t.Errorf("Schweigen, %d. Mal: Reset nach %d s, erwartet %d", i+1, s, want)
		}
		r.idle++
	}
	r = fresh() // schnell, dann plötzlich gar nichts mehr: Es zählt „keine Antwort“, nicht das Tempo
	r.resp = 20 * time.Second
	if tr, at := simWatch(r, t0, 100, func(s int) int64 {
		if s < 30 {
			return 20 << 20
		}
		return 0
	}); tr != trigStall || at < 48 || at > 52 {
		t.Errorf("plötzlich null: %d bei %d s", tr, at)
	}
	r = fresh() // dieselbe große Datei: nach vier Resets läuft sie durch
	n := 0
	for ; n < 10; n++ {
		if tr, _ := simWatch(r, t0, 100, func(int) int64 { return 1 << 20 }); tr != trigSlow {
			break
		}
		r.begin()
	}
	if n != 4 {
		t.Errorf("große Datei: %d Resets", n)
	}
	c = config{MtpHard: true, MtpHold: 15, MtpResp: 90} // nach Prozent: erst 10 MB/s, dann nur noch kleine Dateien
	r = fresh()
	simWatch(r, t0, 90, func(int) int64 { return 10 << 20 })
	r.line("D 943718400", 0)
	r.mon.hardT = time.Time{}
	if tr, at := small(r, "307200", 100); tr != trigSlow || at > 28 {
		t.Errorf("nach Prozent: %d bei %d s", tr, at)
	}
}

// Die Anzeige rechnet Größe mal Anzahl: 300 KB je Datei sind nur dann 300 KB/s,
// wenn wirklich eine Datei je Sekunde ankommt.
func TestSpeedSmall(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, c := range []struct {
		per  int // Dateien je halbe Sekunde
		want string
	}{{1, "600 KB/s"}, {5, "2,9 MB/s"}, {20, "11,7 MB/s"}} {
		r, t0, n := newMtpRun("t", "d"), time.Now(), 0
		b := newMtpRun("t", "d") // dasselbe in Portionen zu 60
		found := map[string]int64{}
		for i := 0; i < 120; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			for j := 0; j < c.per; j++ {
				n++
				p := "/x/k" + time.Duration(n).String()
				r.line("F "+b64(p), 0)
				r.line("D 307200", 0)
				if (n-1)%60 == 0 {
					if b.bat != nil {
						for q := range found {
							b.bat.fin["/x/"+q] = 307200
						}
						b.line("Z 1 1", 0)
					}
					b.line("B "+b64("/x"), 0)
					found = map[string]int64{}
				}
				found[batchName(p)] = 307200
			}
			r.tick(now, -1, 0)
			b.tick(now, b.batchApply(now, maps.Clone(found)), 0)
		}
		for name, x := range map[string]*mtpRun{"einzeln": r, "Portionen": b} {
			if s, small := x.speedText(); !strings.HasPrefix(s, c.want) || !small {
				t.Errorf("%s, %d Dateien/s: %s (erwartet %s)", name, c.per*2, s, c.want)
			}
		}
	}
}

func TestUsbMtpOf(t *testing.T) {
	nodes := []usbNode{
		{id: `USB\VID_2717&PID_FF48\AB12cd`, class: "USB", name: "USB-Verbundgerät"},
		{id: `USB\VID_2717&PID_FF48&MI_00\7&1&0&0000`, class: "WPD", name: "Redmi 9C", mtp: true, problem: 22},
		{id: `USB\VID_2717&PID_FF48&MI_01\7&1&0&0001`, class: "AndroidUsbDeviceClass", name: "ADB Interface"},
		{id: `USB\VID_04A9&PID_3218\5&2`, class: "WPD", name: "Kamera", mtp: true, problem: 22},
	}
	if l, seen := usbMtpOf(nodes, "ab12CD"); !seen || len(l) != 1 || l[0].name != "Redmi 9C" {
		t.Error("Redmi:", l, seen)
	}
	if l, _ := usbMtpOf(nodes, ""); len(l) != 2 {
		t.Error("alle:", l)
	}
	if l, seen := usbMtpOf(nodes[:1], "ab12cd"); !seen || len(l) != 0 {
		t.Error("ohne MTP:", l, seen)
	}
	if !usbIsMtp("", []string{`USB\MS_COMP_MTP`}) || !usbIsMtp("wpd", nil) || usbIsMtp("USB", []string{`USB\COMPOSITE`}) {
		t.Error("usbIsMtp")
	}
	f := t.TempDir() + "/usb"
	t.Setenv("MEDUSA_FAKEUSB", f)
	t.Setenv("HOME", t.TempDir())
	os.WriteFile(f, []byte("USB\\VID_2717&PID_FF48\\ab|USB|x|0\nUSB\\VID_2717&PID_FF48&MI_00\\7|WPD|Redmi 9C|22"), 0o644)
	usbRepair(nil)
	if len(mtpDevices()) != 0 {
		t.Error("fremdes Gerät eingeschaltet")
	}
	if usbRepair(nil, "ab"); len(mtpDevices()) != 1 {
		t.Error("Handy nicht eingeschaltet")
	}
}

func TestDropMirrors(t *testing.T) {
	var in []adbFile
	add := func(size int64, ps ...string) {
		for _, p := range ps {
			in = append(in, adbFile{p, p, size, time.Time{}})
		}
	}
	add(5, "/mnt/runtime/default/emulated/0/DCIM/a.jpg", "/mnt/runtime/write/emulated/0/DCIM/a.jpg", "/mnt/user/0/emulated/0/DCIM/a.jpg",
		"/mnt/pass_through/0/emulated/0/DCIM/a.jpg", "/data/media/0/DCIM/a.jpg", "/storage/emulated/0/DCIM/a.jpg", "/sdcard/DCIM/a.jpg", "/mnt/user/0/primary/DCIM/a.jpg")
	add(7, "/mnt/media_rw/12AB-34CD/b.mp4", "/storage/12AB-34CD/b.mp4")
	add(9, "/mnt/runtime/read/emulated/0/nur_hier.txt", "/mnt/runtime/write/emulated/0/nur_hier.txt")
	add(1, "/apex/com.android.art/x.so", "/apex/com.android.art@31/x.so")
	add(3, "/system/build.prop", "/vendor/build.prop", "/mnt/vendor/persist/c", "/storage/emulated/0/Kopie/DCIM/a.jpg", "/storage/emulated/10/DCIM/a.jpg")
	keep, n, bytes := dropMirrors(in)
	var got []string
	for _, f := range keep {
		got = append(got, f.remote)
	}
	want := "/storage/emulated/0/DCIM/a.jpg /storage/12AB-34CD/b.mp4 /mnt/runtime/read/emulated/0/nur_hier.txt /apex/com.android.art/x.so " +
		"/system/build.prop /vendor/build.prop /mnt/vendor/persist/c /storage/emulated/0/Kopie/DCIM/a.jpg /storage/emulated/10/DCIM/a.jpg"
	if s := strings.Join(got, " "); s != want || n != 10 || bytes != 7*5+7+9+1 {
		t.Errorf("%d doppelt, %d Byte\n%s", n, bytes, s)
	}
}

func TestDrvWatch(t *testing.T) {
	ok := usbNode{id: "USB\\A", class: "WPD", mtp: true}
	bad := usbNode{id: "USB\\B", class: "WPD", mtp: true, problem: 10}
	run := func(w *drvWatch, t0 time.Time, secs int, quiet, missing bool, nodes ...usbNode) (n int, end time.Time) {
		for s := 0; s <= secs; s += 2 {
			end = t0.Add(time.Duration(s) * time.Second)
			n += len(w.step(end, nodes, quiet, func() bool { return missing }))
		}
		return n, end.Add(2 * time.Second)
	}
	check := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d mal, erwartet %d", what, got, want)
		}
	}
	w := &drvWatch{}
	n, at := run(w, time.Now(), 60, false, false, ok)
	check("beim Start da und in Ordnung", n, 0)
	n, at = run(w, at, 30, false, false)
	check("abgezogen", n, 0)
	n, at = run(w, at, 60, false, false, ok)
	check("neu angesteckt", n, 1)
	n, at = run(w, at, 10, false, false) // verschwindet beim Einrichten kurz
	check("kurz weg", n, 0)
	n, at = run(w, at, 60, false, false, ok)
	check("nach dem Einrichten wieder da", n, 0)
	_, at = run(w, at, 30, true, false)
	n, at = run(w, at, 10, true, false, ok)
	check("während einer Kopie angesteckt", n, 0)
	n, _ = run(w, at, 60, false, false, ok)
	check("nach der Kopie", n, 0)
	n, _ = run(&drvWatch{}, time.Now(), 60, false, true, ok)
	check("beim Start da, Laufwerk fehlt", n, 1)
	n, _ = run(&drvWatch{}, time.Now(), 60, false, false, bad)
	check("beim Start da, Windows meldet Fehler", n, 1)
	n, _ = run(&drvWatch{}, time.Now(), 60, false, true, usbNode{id: "USB\\C", class: "USB"})
	check("kein Handy", n, 0)
}

func TestPerMin(t *testing.T) {
	for _, c := range []struct {
		every time.Duration
		want  string
	}{{100 * time.Millisecond, "600 Dateien je Minute (10,0 je Sekunde)"},
		{2 * time.Second, "30 Dateien je Minute (0,5 je Sekunde), im Schnitt 2,0 s je Datei"},
		{time.Hour, "0 Dateien je Minute"}} {
		r, t0 := newMtpRun("t", "d"), time.Now()
		for i := 0; i <= 300; i++ {
			r.files = int(time.Duration(i) * 500 * time.Millisecond / c.every)
			r.tick(t0.Add(time.Duration(i)*500*time.Millisecond), -1, 0)
			if i == 4 && r.pace.rateText() != "wird gemessen ..." {
				t.Error("zu früh:", r.pace.rateText())
			}
		}
		if s := r.pace.rateText(); s != c.want {
			t.Errorf("%v: %s", c.every, s)
		}
	}
}

// Keine Zeile im Kopierfenster darf abgeschnitten werden, der Countdown steht
// immer allein in einer Zeile.
func TestWatchFits(t *testing.T) {
	now := time.Now()
	seen := map[string]bool{}
	for i := 0; i < 1<<12; i++ {
		on := func(b int) bool { return i>>b&1 == 1 }
		r := newMtpRun("t", "d")
		r.usb = usbLinkName(2, 2)
		r.resets, r.files, r.had, r.hadBytes = 128, 123456, 123456, 40<<30
		r.failed, r.skip, r.spaceOK, r.used, r.cap, r.whole = make([]string, 120), make([]string, 12), true, 45<<30, 52<<30, true
		r.last = "00:41:14 (Tempo eingebrochen): NICHT möglich (Ausschalten abgelehnt), weiter nach 128 s"
		r.mon.hold, r.mon.bps, r.mon.baseline = 120*time.Second, 1010<<10, 24<<20
		if on(0) {
			r.mon.floor = 3.8 * (1 << 20)
		}
		r.mon.hard = on(1)
		if on(2) {
			r.mon.loss = -1
		}
		if on(3) {
			r.cur, r.curAt = "/x/VID_20240103_0001.mp4", now.Add(-200*time.Second)
			r.folder, r.scan = "WhatsApp Business Documents Sent", folderScan{files: 123456, dirs: 12345, ready: on(4), at: now.Add(-118 * time.Second)}
		}
		if on(4) {
			r.live, r.steps = 900<<20, 9
		}
		r.act, r.curAt = now, now
		if on(5) {
			r.act = now.Add(-118 * time.Second)
		}
		if on(6) {
			r.mon.lowFor = 9 * time.Second
		}
		if on(7) {
			r.mon.baseline = 0
		}
		r.blind = on(8)
		r.beat.normal, r.beat.rate = 120.4, 10.2
		if on(6) {
			r.beat.lowFor = 3 * time.Second
		}
		if on(9) {
			r.restTill = now.Add(9 * time.Minute)
		}
		if on(10) {
			r.bat = newMtpBatch("/x", []string{"/x/a", "/x/b"})
		}
		if on(11) {
			r.slowBy[r.cur] = 9
		}
		if s := r.countLine(now); runewidth.StringWidth(s) > mtpWidth {
			t.Fatalf("zu lang (%d): %s", runewidth.StringWidth(s), s)
		} else {
			seen[strings.Map(func(c rune) rune {
				if c >= '0' && c <= '9' {
					return '#'
				}
				return c
			}, s)] = true
		}
		_, l := r.view(now)
		if strings.HasPrefix(l[len(l)-1], liveButton) { // der Knopf hat seine eigene Stelle
			l = l[:len(l)-1]
		}
		if len(l) > mtpRows {
			t.Fatalf("%d Zeilen:\n%s", len(l), strings.Join(l, "\n"))
		}
		for _, s := range l {
			if runewidth.StringWidth(s) > mtpWidth {
				t.Fatalf("zu lang: %s", s)
			}
		}
	}
	for s := range seen {
		t.Log(s)
	}
	c := config{MtpMbit: 32} // alte Einstellung wird übernommen
	if c.fixMtp(); c.MtpKB != 3906 || mbs(float64(c.MtpKB)*1024) != "3,8 MB/s" {
		t.Error("Umrechnung:", c.MtpKB)
	}
	if c = (config{}); c.mtpText() != "Reset ab 75 % Verlust nach 60 s" || c.MtpResp != 90 || c.MtpKB != 5120 {
		t.Error(c.mtpText(), c.MtpKB)
	}
}

// Aggressiv wirkt bei kleinen Dateien in beiden Arten, ohne Aggressiv in keiner.
func TestHardBoth(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, mode := range []int{mtpPercent, mtpSpeed} {
		for _, hard := range []bool{false, true} {
			c := config{MtpMode: mode, MtpHard: hard, MtpHold: 15, MtpResp: 90}
			r := newMtpRun("t", "d")
			r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
			r.mon.hard, r.mon.baseline = c.MtpHard, 10<<20
			t0, at := time.Now(), -1
			for i := 0; i < 200 && at < 0; i++ {
				now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
				r.line("F "+b64("/x/"+time.Duration(i).String()), 0)
				r.line("D 100000", 0)
				r.line("F "+b64("/x/n"+time.Duration(i).String()), 0)
				r.act, r.curAt = now, now
				if r.tick(now, -1, 0) == trigSlow {
					at = i / 2
				}
			}
			if hard != (at >= 14 && at <= 18) || !hard && at != -1 {
				t.Errorf("Art %d, aggressiv %v: Neustart nach %d s", mode, hard, at)
			}
		}
	}
}

func TestPhoneBack(t *testing.T) {
	p := func(name, id string) mtpSeen {
		return mtpSeen{name, `::{20D04FE0}\\\?\usb#` + id + `#{6ac27878-a6fa-4155-ba85-f98f491d4f33}`}
	}
	if id := mtpPathID(p("x", "vid_2717&pid_ff40#abc").path); id != `USB\VID_2717&PID_FF40\ABC` {
		t.Error("Kennung:", id)
	}
	a, b := p("Test A", "vid_2717&pid_ff40#abc"), p("Test B", "vid_2717&pid_ff40#xyz")
	if !mtpMatch([]mtpSeen{a, b}, "Test A") || mtpNow("Test A") != "Test A" {
		t.Error("A nicht gefunden")
	}
	if mtpMatch(nil, "Test A") || mtpMatch([]mtpSeen{b}, "Test A") {
		t.Error("anderes Handy für A gehalten")
	}
	if mtpMatch([]mtpSeen{b, p("Test C", "vid_18d1&pid_4ee1#abc")}, "Test A") || mtpMatch([]mtpSeen{p("Test D", "vid_2717&pid_ff40#neu")}, "Test A") {
		t.Error("fremdes Handy für A gehalten")
	}
	if !mtpMatch([]mtpSeen{b, p("MTP-Gerät", "vid_2717&pid_ff48&mi_00#7&12ab&0&0000")}, "Test A") || mtpNow("Test A") != "MTP-Gerät" {
		t.Error("umbenanntes A nicht gefunden:", mtpNow("Test A"))
	}
	if s := mtpFixPath(mtpPrefix + `Test A\Speicher\DCIM`); s != mtpPrefix+`MTP-Gerät\Speicher\DCIM` {
		t.Error(s)
	}
	if !strings.Contains(psNavigate("Test A", nil), "$dn='MTP-Gerät'") {
		t.Error("Skript sucht den alten Namen")
	}
	if !mtpMatch([]mtpSeen{a, b}, "Test A") || mtpNow("Test A") != "Test A" {
		t.Error("alter Name gilt nicht wieder")
	}
	for _, in := range []string{`{"n":"R","p":"x"}`, `[{"n":"R","p":"x"}]`} {
		if l := parseSeen([]byte(in)); len(l) != 1 || l[0] != (mtpSeen{"R", "x"}) {
			t.Error(in, l)
		}
	}

	// Alle 30 s ein Neustart, abwechselnd einfach und mit frischem Treiber.
	run := func(alive bool, secs int) (out []string) {
		t0 := time.Now()
		w := backWatch{}
		for i := 0; i <= secs; i++ {
			if s := w.step(t0.Add(time.Duration(i)*time.Second), alive); s != backNone {
				out = append(out, fmt.Sprint(i, ":", s))
				w.due = t0.Add(time.Duration(i)*time.Second + mtpBackWait)
			}
		}
		return out
	}
	if s := fmt.Sprint(run(false, 155)); s != "[30:1 60:2 90:1 120:2 150:1]" {
		t.Error("weg:", s)
	}
	if s := fmt.Sprint(run(true, 300)); s != "[30:1 60:2 90:1]" {
		t.Error("gesperrt:", s)
	}

	nodes := []usbNode{{id: `USB\VID_0000&PID_0002\5&1`, name: "Unbekanntes USB-Gerät", problem: 43}, {id: `USB\VID_046D&PID_C52B\6&2`, name: "Maus"}}
	if n, ok := usbNodeOf(nodes, "Redmi 9C", `USB\VID_2717&PID_FF40\ABC`); !ok || n.problem != 43 {
		t.Error("unbekanntes Gerät nicht genommen")
	}
	if _, ok := usbNodeOf(nodes[1:], "Redmi 9C", `USB\VID_2717&PID_FF40\ABC`); ok {
		t.Error("falsches Gerät genommen")
	}
	nodes = append(nodes, usbNode{id: `USB\VID_2717&PID_FF48&MI_00\7&1`, name: "MTP", mtp: true})
	if n, ok := usbNodeOf(nodes, "Redmi 9C", `USB\VID_2717&PID_FF40\ABC`); !ok || n.name != "MTP" {
		t.Error("Handy mit neuer Kennung nicht gefunden")
	}

	// Handy ist da, liest aber nach dem Neustart nur ein: die eigene Zeit dafür gilt.
	r := newMtpRun("t", "d")
	r.resets, r.mon.hard, r.mon.floor, r.mon.hold, r.idle = 1, true, 1<<20, 15*time.Second, 4
	want := []int{90, 90, 180, 180}
	for i, w := range want {
		if r.begin(); r.stallAfter() != time.Duration(w)*time.Second {
			t.Errorf("Versuch %d: %v", i, r.stallAfter())
		}
		r.mute++
	}
	if r.line("O "+base64.StdEncoding.EncodeToString([]byte("/x")), 0); r.mute != 0 || r.stallAfter() != 5*time.Minute {
		t.Error("nach Lebenszeichen:", r.mute, r.stallAfter())
	}
}

// Aggressiv AUS: Nur solange ständig Dateien unter 500 KB durchlaufen, wird das
// Tempo ignoriert. Es muss sich aber immer etwas tun.
func TestSoftWatch(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	t0 := time.Now()
	fresh := func(mode int) *mtpRun {
		c := config{MtpMode: mode, MtpHold: 15, MtpResp: 90}
		r := newMtpRun("t", "d")
		r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
		r.mon.baseline = 24 << 20
		return r
	}
	// stream: Dateien der Größe size mit rate B/s, stuck = ab hier geht nichts mehr weiter
	stream := func(r *mtpRun, size, rate int64, secs, stuck int, trickle int64) (tr, at int) {
		var live int64
		n := 0
		start := func(now time.Time) {
			n++
			r.line("F "+b64(fmt.Sprint("/x/", n)), 0)
			r.act, r.curAt, live = now, now, 0
		}
		start(t0)
		for i := 0; i < secs*2; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			if i >= stuck*2 {
				live += trickle / 2
			} else if live += rate / 2; live >= size {
				r.line(fmt.Sprint("D ", size), 0)
				start(now)
			}
			if tr := r.tick(now, live, 0); tr != trigNone {
				return tr, i / 2
			}
		}
		return trigNone, secs
	}
	const never = 1 << 20
	for _, mode := range []int{mtpPercent, mtpSpeed} {
		if tr, at := stream(fresh(mode), 300<<10, 100<<10, 300, never, 0); tr != trigNone {
			t.Errorf("Art %d, ständig 300-KB-Dateien: %d bei %d s", mode, tr, at)
		}
		if tr, at := stream(fresh(mode), 2<<20, 1<<20, 300, never, 0); tr != trigSlow || at > 25 {
			t.Errorf("Art %d, 2-MB-Dateien mit 1 MB/s: %d bei %d s", mode, tr, at)
		}
		if tr, at := stream(fresh(mode), 20<<20, 30<<20, 300, never, 0); tr != trigNone {
			t.Errorf("Art %d, schnelle Dateien: %d bei %d s", mode, tr, at)
		}
		// Nach einigen kleinen Dateien bleibt es bei der nächsten hängen.
		if tr, at := stream(fresh(mode), 300<<10, 100<<10, 300, 21, 0); tr != trigStall || at < 109 || at > 113 {
			t.Errorf("Art %d, hängt ganz: %d bei %d s", mode, tr, at)
		}
		if tr, at := stream(fresh(mode), 300<<10, 100<<10, 300, 21, 3<<10); tr != trigSlow || at < 33 || at > 45 {
			t.Errorf("Art %d, tröpfelt nur noch: %d bei %d s", mode, tr, at)
		}
	}
	// Zwischen zwei Dateien kommt nichts mehr: eigene Zeit, unabhängig vom Tempo.
	r := fresh(mtpSpeed)
	r.resp = 30 * time.Second
	r.line("F "+b64("/x/7"), 0)
	r.line("D 300000", 0)
	r.act = t0
	if tr := r.tick(t0.Add(29*time.Second), -1, 0); tr != trigNone {
		t.Error("zu früh:", tr)
	}
	if tr := r.tick(t0.Add(31*time.Second), -1, 0); tr != trigStall {
		t.Error("hängt zwischen Dateien:", tr)
	}
	// Eine kleine Datei, die lange braucht, macht Medusa nicht mehr blind.
	r = fresh(mtpSpeed)
	r.line("F "+b64("/x/8"), 0)
	r.curAt = time.Now().Add(-12 * time.Second)
	r.line("D 300000", 0)
	if r.blind {
		t.Error("blind nach kleiner Datei")
	}
}

// Kleine Dateien: Die Zahl je Sekunde ist der Maßstab, auch ohne Aggressiv.
func TestBeat(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, mode := range []int{mtpPercent, mtpSpeed, mtpOff} {
		for _, c := range []struct {
			name     string
			per1, p2 float64 // Dateien je Sekunde vorher und ab Sekunde 60
			size     int64
			want     bool
		}{
			{"30 auf 2", 30, 2, 20 << 10, true},
			{"10 auf 1", 10, 1, 100 << 10, true},
			{"30 auf 15", 30, 15, 20 << 10, false},
			{"gleichmäßig 3", 3, 3, 100 << 10, false},
			{"immer 0,5", 0.5, 0.5, 20 << 10, false},
		} {
			cfg := config{MtpMode: mode, MtpHold: 15, MtpResp: 90}
			r := newMtpRun("t", "d")
			r.mon.loss, r.mon.floor, r.mon.hold = cfg.mtpWatch()
			t0, at, acc := time.Now(), -1, 0.0
			for i := 0; i < 400 && at < 0; i++ {
				now, rate := t0.Add(time.Duration(i)*500*time.Millisecond), c.per1
				if i >= 120 {
					rate = c.p2
				}
				for acc += rate / 2; acc >= 1; acc-- {
					if r.cur != "" {
						r.line(fmt.Sprint("D ", c.size), 0)
					}
					r.line("F "+b64(fmt.Sprint("/x/", i, acc)), 0)
					r.act, r.curAt = now, now
				}
				if tr := r.tick(now, -1, 0); tr != trigNone {
					at = i / 2
				}
			}
			if want := c.want && mode != mtpOff; want != (at >= 73 && at <= 88) || !want && at != -1 {
				t.Errorf("Art %d, %s: Neustart bei %d s, üblich %.1f", mode, c.name, at, r.beat.normal)
			}
		}
	}
}

func TestPhoneBest(t *testing.T) {
	l := func(n, want, got int, secs float64, hung bool) phoneLevel {
		return phoneLevel{n: n, want: want, got: got, took: time.Duration(secs * float64(time.Second)), hung: hung}
	}
	for _, c := range []struct {
		l    []phoneLevel
		want int
	}{
		{nil, 0},
		{[]phoneLevel{l(1, 10, 0, 20, true)}, 0},
		{[]phoneLevel{l(1, 10, 10, 3, false), l(5, 10, 10, 2.9, false), l(10, 20, 20, 6, false)}, 1}, // bringt nichts
		{[]phoneLevel{l(1, 10, 10, 3, false), l(5, 10, 10, 1, false), l(10, 20, 20, 1, false), l(20, 40, 40, 1.9, false), l(40, 40, 12, 30, true)}, 10},
		{[]phoneLevel{l(1, 10, 10, 3, false), l(5, 10, 7, 1, false), l(10, 20, 20, 1, false)}, 1}, // ab dem ersten Problem ist Schluss
	} {
		if n := phoneBest(c.l); n != c.want {
			t.Errorf("%v: %d statt %d", c.l, n, c.want)
		}
	}
	c := config{MtpFiles: 3, MtpTest: map[string]phoneTest{"A": {Files: 20, Use: true}, "B": {Files: 40}}}
	if c.mtpFilesFor("A") != 20 || c.mtpFilesFor("B") != 3 || c.mtpFilesFor("C") != 3 {
		t.Error("Zahl je Handy")
	}
	if c.mtpFilesSet(7); c.mtpFilesFor("A") != 7 || c.mtpFilesFor("B") != 7 {
		t.Error("eigene Einstellung gilt nicht")
	}
}

// Der Kopierprozess schreibt auch ohne Handy ein paar Byte: kein Lebenszeichen.
func TestNoise(t *testing.T) {
	for _, c := range []struct{ per, want int64 }{{200, trigStall}, {1 << 20, trigNone}} {
		cfg := config{MtpMode: mtpPercent, MtpHold: 15, MtpResp: 90}
		r := newMtpRun("t", "d")
		r.mon.loss, r.mon.floor, r.mon.hold = cfg.mtpWatch()
		t0 := time.Now()
		r.line("F "+base64.StdEncoding.EncodeToString([]byte("/x/8.jpg")), 1000)
		r.act, r.curAt = t0, t0
		got := trigNone
		for i := 1; i < 200 && got == trigNone; i++ {
			got = r.tick(t0.Add(time.Duration(i)*time.Second/2), 0, 1000+int64(i)*c.per)
		}
		if got != int(c.want) {
			t.Errorf("%d Byte je halbe s: %d", c.per, got)
		}
	}
}

// Zwei getrennte Zeiten: zu langsam 15 s, keine Antwort 90 s. Nach 7 Dateien
// liest das Handy 80 s lang den nächsten Ordner ein: kein Neustart.
func TestTwoTimers(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, hard := range []bool{false, true} {
		c := config{MtpMode: mtpSpeed, MtpHard: hard, MtpHold: 15, MtpResp: 90}
		c.fixMtp()
		r := newMtpRun("t", "d")
		r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
		r.mon.hard, r.resp = hard, time.Duration(c.MtpResp)*time.Second
		t0 := time.Now()
		for i := 0; i < 7; i++ {
			r.line("F "+b64(fmt.Sprint("/x/", i)), 0)
			r.line("D 300000", 0)
		}
		r.line("O "+b64("WhatsApp Images"), 0)
		r.act, r.scan.at = t0, t0
		at := -1
		for i := 0; i < 1400 && at < 0; i++ {
			now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
			if i == 100 && r.countLine(now) != "► Lese ein: 0 Ordner, 0 Dateien – seit 50 s, Frist 5 Min." {
				t.Error(r.countLine(now))
			}
			if i == 586 && !strings.HasPrefix(r.countLine(now), "⚠ NEUSTART IN 7 s: beim Einlesen") {
				t.Error(r.countLine(now))
			}
			if r.tick(now, -1, 0) != trigNone {
				at = i / 2
			}
		}
		if at != 300 {
			t.Errorf("aggressiv %v: Neustart nach %d s", hard, at)
		}
	}
}

func TestFolderLine(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	r := newMtpRun("t", "d")
	see := func(want, watch string) {
		t.Helper()
		if s := r.folderLine(); s != want {
			t.Errorf("%q statt %q", s, want)
		}
		if s := r.countLine(r.act); watch != "" && s != watch {
			t.Errorf("%q statt %q", s, watch)
		}
	}
	see("", "")
	n := b64("Camera")
	r.line("O "+n, 0)
	see("Ordner:  „Camera“ wird eingelesen", "► Lese ein: 0 Ordner, 0 Dateien – seit 0 s, Frist 5 Min.")
	r.line("K 0 1 1 0 "+n, 0)
	see("Ordner:  „Camera“ wird eingelesen", "► Lese ein: 1 Ordner, 1 Datei – seit 0 s, Frist 5 Min.")
	r.files = 7
	r.line("K 1 412 1 100 "+n, 0) // 100 davon vor einem Neustart schon kopiert
	r.line("F "+b64("/x/a"), 0)
	see("Ordner:  „Camera“ – Datei 101", "")
	r.line("D 5", 0)
	r.line("F "+b64("/x/b"), 0)
	see("Ordner:  „Camera“ – Datei 102", "")
	r.line("O "+b64("Leer"), 0)
	r.line("K 1 0 3 0 "+b64("Leer"), 0)
	see("Ordner:  „Leer“", "")
}

func TestTimerDefaults(t *testing.T) {
	c := config{MtpHold: 90} // alte Einstellung: einmalig auf 60 und 90
	if c.fixMtp(); c.MtpHold != 60 || c.MtpResp != 90 {
		t.Error(c.MtpHold, c.MtpResp)
	}
	if c.MtpRead != 5 {
		t.Error("Einlesen:", c.MtpRead)
	}
	c.MtpHold = 20 // danach gilt, was eingestellt ist
	if c.fixMtp(); c.MtpHold != 20 {
		t.Error(c.MtpHold)
	}
}

func TestFormHit(t *testing.T) {
	for _, v := range []string{"1", "60 Sekunden", "AN – bei Prozent und Geschwindigkeit"} {
		w := runewidth.StringWidth("< " + v + " >")
		if formHit(0, w) != -1 || formHit(w-1, w) != 1 || formHit(1, w) != -1 || formHit(w-2, w) != 1 || formHit(-5, w) != 0 || formHit(w+5, w) != 0 {
			t.Errorf("%q: links %d, rechts %d", v, formHit(0, w), formHit(w-1, w))
		}
	}
	// Erhöhen macht nie kleiner, Verringern nie größer.
	for _, steps := range [][]int{speedSteps, fileSteps, holdSteps, respSteps} {
		for v := 1; v < 1200; v++ {
			if up, down := stepIn(steps, v, 1), stepIn(steps, v, -1); up < v || down > v {
				t.Fatalf("%d: hoch %d, runter %d", v, up, down)
			}
		}
	}
}

// Tröpfelt es langsam, zählt das Tempo; kommt nichts, ruht dieser Countdown.
func TestSilentPausesSpeed(t *testing.T) {
	c := config{MtpMode: mtpSpeed, MtpHard: true, MtpHold: 60, MtpResp: 90}
	r := newMtpRun("t", "d")
	r.mon.loss, r.mon.floor, r.mon.hold = c.mtpWatch()
	r.mon.hard, r.resp = true, 90*time.Second
	t0 := time.Now()
	if tr, at := simWatch(r, t0, 300, func(s int) int64 {
		if s < 30 {
			return 100 << 10
		}
		return 0
	}); tr != trigStall || at < 118 || at > 121 {
		t.Errorf("Auslöser %d bei %d s", tr, at)
	}
	if s := r.countLine(t0.Add(60 * time.Second)); !strings.HasPrefix(s, "⚠ NEUSTART IN ") || !strings.Contains(s, "keine Daten seit") {
		t.Error(s)
	}
	r.begin()
	if tr, at := simWatch(r, t0, 300, func(int) int64 { return 100 << 10 }); tr != trigSlow || at < 58 || at > 62 {
		t.Errorf("langsam: Auslöser %d bei %d s", tr, at)
	}
}

func TestAdbGuard(t *testing.T) {
	t0 := time.Now()
	const start = "* daemon not running; starting now at tcp:5037\n* daemon started successfully\n"
	g := adbGuard{kits: 2}
	see := func(at int, kit int, text string, code int, timeout, crash, next, off bool) {
		t.Helper()
		why, n, o := g.note(t0.Add(time.Duration(at)*time.Second), kit, text, code, timeout)
		if (why != "") != crash || n != next || o != off {
			t.Errorf("bei %d s: %q %v %v", at, why, n, o)
		}
	}
	see(0, 0, start, 0, false, false, false, false) // erster Start ist normal
	see(6, 0, "", 0, false, false, false, false)
	see(12, 0, "error: device offline", 1, false, false, false, false) // Fehler am Handy ist kein Absturz
	see(14, 0, "", 0, false, false, false, false)
	see(18, 0, start, 0, false, true, false, false) // Dienst lief, ist weg: Absturz
	if g.resting(t0.Add(18*time.Second)) != 0 {
		t.Error("Pause schon nach dem ersten Absturz")
	}
	see(24, 0, "", int(int32(-0x3ffffffb)), false, true, true, false) // zweiter kurz danach: Pause
	if l := g.resting(t0.Add(34 * time.Second)); l != 110*time.Second || g.resting(t0.Add(144*time.Second)) != 0 {
		t.Error("Pause falsch:", l)
	}
	if g.kit != 1 {
		t.Fatal("andere Fassung nicht gewählt")
	}
	see(25, 0, "", int(uint32(0xC0000005)), false, false, false, false) // Nachzügler
	see(150, 1, "", 0, false, false, false, false)                      // läuft schon wieder von selbst: wird benutzt
	see(160, 1, "", -1, true, true, false, false)
	see(900, 1, "* cannot connect to daemon", 1, false, true, false, false) // lange her: zählt neu
	at := 905
	for range 3 { // Pausen 2 bis 4
		k, _ := g.index()
		see(at, k, "failed to start daemon", 1, false, true, true, false)
		at += 130
		k, _ = g.index()
		see(at, k, "failed to start daemon", 1, false, true, false, false)
		at += 5
	}
	k, _ := g.index()
	see(at, k, "failed to start daemon", 1, false, true, false, true)
	if _, off := g.index(); !off {
		t.Error("nicht abgeschaltet")
	}
	// adbRest beendet den Dienst selbst: Der nächste Start ist kein Absturz.
	g = adbGuard{kits: 1}
	see(0, 0, start, 0, false, false, false, false)
	g.up = false
	see(9, 0, start, 0, false, false, false, false)
}

func TestAdbRoute(t *testing.T) {
	defer adbShowMtp.Store(false)
	d := func(roots ...string) (out []driveInfo) {
		for _, r := range roots {
			out = append(out, driveInfo{root: r})
		}
		return out
	}
	names := func(l []driveInfo) (s string) {
		for _, x := range l {
			s += x.root + " "
		}
		return s
	}
	mtp := d(`mtp:\Redmi 9C\Interner Speicher`, `mtp:\Redmi 9C\SD-Karte`)
	adb := d("adb://ABC123/sdcard", "adb://ABC123/storage/1234-5678", "adb://ABC123/")
	if s := names(phoneDrives(mtp, adb)); s != names(adb) {
		t.Error("nicht ausgeblendet:", s)
	}
	if s := names(phoneDrives(mtp, d("adb://ABC123/"))); !strings.Contains(s, "mtp:") {
		t.Error("nicht freigegeben, trotzdem ausgeblendet:", s)
	}
	if s := names(phoneDrives(mtp, nil)); s != names(mtp) {
		t.Error("ohne Debugging ausgeblendet:", s)
	}
	for from, want := range map[string]string{`mtp:\Redmi 9C\Interner Speicher\DCIM\Camera`: "adb://ABC123/sdcard/DCIM/Camera", `mtp:\Redmi 9C\SD-Karte`: "adb://ABC123/storage/1234-5678", `mtp:\Redmi 9C`: "adb://ABC123/sdcard", `C:\x`: ""} {
		got := ""
		if l := adbRoute(from, mtp, adb); l != nil {
			got = l[0]
		}
		if got != want {
			t.Errorf("%s -> %q", from, got)
		}
	}
	adbShowMtp.Store(true)
	if s := names(phoneDrives(mtp, adb)); s != names(mtp)+names(adb) || adbRoute(mtp[0].root, mtp, adb) != nil {
		t.Error("„ja“ wirkt nicht:", s)
	}
	// Zwei Handys: nur das mit USB-Debugging verschwindet.
	nodes := []usbNode{{id: `USB\VID_2717&PID_FF48\ABC123`}, {id: `USB\VID_2717&PID_FF48&MI_00\6&1`, mtp: true}, {id: `USB\VID_04E8&PID_6860\ZZ9`, mtp: true}}
	ids := map[string]string{"Redmi 9C": `USB\VID_2717&PID_FF48&MI_00\6&1`, "Galaxy": `USB\VID_04E8&PID_6860\ZZ9`}
	hit := matchPhones([]string{"Redmi 9C", "Galaxy"}, []string{"ABC123"}, nodes, func(d string) string { return ids[d] })
	if len(hit) != 1 || hit["Redmi 9C"] != "ABC123" {
		t.Error(hit)
	}
	if hit = matchPhones([]string{"Galaxy"}, []string{"ABC123"}, nodes, func(d string) string { return ids[d] }); len(hit) != 0 {
		t.Error("fremdes Handy ausgeblendet", hit)
	}
}

func TestAdbWanted(t *testing.T) {
	if !usbIsAdb([]string{`USB\Class_ff&SubClass_42&Prot_01`, `USB\Class_ff`}) || usbIsAdb([]string{`USB\Class_ff&SubClass_ff&Prot_00`, `USB\Class_06&SubClass_01&Prot_01`}) {
		t.Error("Schnittstelle falsch erkannt")
	}
	if !adbWanted(nil) || adbWanted([]usbNode{{mtp: true}}) || !adbWanted([]usbNode{{mtp: true}, {adb: true}}) {
		t.Error("adb zur falschen Zeit")
	}
	d := t.TempDir()
	sum := map[string]string{"a": "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"}
	if adbIntact(d, sum) == nil {
		t.Error("fehlende Datei nicht bemerkt")
	}
	os.WriteFile(filepath.Join(d, "a"), []byte("hello"), 0o644)
	if e := adbIntact(d, sum); e != nil {
		t.Error(e)
	}
	os.WriteFile(filepath.Join(d, "a"), []byte("hellO"), 0o644)
	if adbIntact(d, sum) == nil {
		t.Error("Beschädigung nicht bemerkt")
	}
}

func TestMediaRules(t *testing.T) {
	in := func(l ...string) (f []adbFile) {
		for _, p := range l {
			f = append(f, adbFile{"/sdcard/" + p, filepath.Join("d", "Interner Speicher", filepath.FromSlash(p)), 1, time.Time{}})
		}
		return f
	}
	got := map[string]string{}
	for _, f := range newMediaPlan(nil).filter(in("DCIM/a.xyz", "DCIM/.thumbnails/1.jpg", "App/a.dat", "App/s.py", "App/k.Json", "App/b.3GPP", "App/c.pdf", "Download/d.PDF", "Android/data/com.spiel/x.jpg",
		"Android/data/org.telegram.messenger/y.bin", "Android/obb/z.jpg", "Android/media/com.whatsapp/WhatsApp/Databases/m.crypt14", "Android/media/com.whatsapp/WhatsApp/v.pdf", "WhatsApp/Media/x", "wurzel.heic", "wurzel.bin", "App/ohne",
		"Download/b.JPG", "Download/sub/v.mp4", "Download/l.mp3", "Download/t.docx", "Download/n.md", "Download/p.py", "Download/z.zip", "Download/z.r01", "Download/g.7z.002", "Download/app.apk", "Download/rest.xyz", "Download/ohne", "Download/k.vcf",
		"Download/Telegram/t.zip", "Download/Videos/w.mkv", "App/backup.rar", "Documents/alt.cab", "WhatsApp/w.zip", "Bluetooth/f.png"),
		"/sdcard", filepath.Join("d", "Interner Speicher"), func(k string) string { return filepath.Join("d", k) }) {
		got[strings.TrimPrefix(f.remote, "/sdcard/")] = filepath.ToSlash(f.local)
	}
	want := map[string]string{"App/c.pdf": "d/PDF-Dokumente/App/c.pdf", "Download/d.PDF": "d/PDF-Dokumente/Download/d.PDF",
		"Download/b.JPG": "d/Bilder/Download/b.JPG", "Download/sub/v.mp4": "d/Videos/Download/sub/v.mp4", "Download/l.mp3": "d/Audio/Download/l.mp3", "Download/t.docx": "d/Dokumente/Download/t.docx", "Download/n.md": "d/Dokumente/Download/n.md",
		"Download/p.py": "d/Programmieren & KI/Download/p.py", "Download/z.zip": "d/Archive/Download/z.zip", "Download/z.r01": "d/Archive/Download/z.r01", "Download/g.7z.002": "d/Archive/Download/g.7z.002", "Download/Videos/w.mkv": "d/Videos/Download/Videos/w.mkv",
		"App/backup.rar": "d/Archive/App/backup.rar", "Documents/alt.cab": "d/Archive/Documents/alt.cab", "Bluetooth/f.png": "d/Bilder/Bluetooth/f.png"}
	for _, p := range []string{"DCIM/a.xyz", "App/s.py", "App/k.Json", "App/b.3GPP", "Android/data/org.telegram.messenger/y.bin", "Android/media/com.whatsapp/WhatsApp/Databases/m.crypt14", "Android/media/com.whatsapp/WhatsApp/v.pdf", "WhatsApp/Media/x", "wurzel.heic", "Download/app.apk", "Download/rest.xyz", "Download/ohne", "Download/k.vcf", "Download/Telegram/t.zip", "WhatsApp/w.zip"} {
		want[p] = "d/Interner Speicher/" + p
	}
	if !maps.Equal(got, want) {
		t.Errorf("%v\nstatt %v", got, want)
	}
	n := 0
	for _, f := range newMediaPlan(map[string]bool{"chat": true, "pdf": true, "vid": true, "down": true}).filter(in("DCIM/a.jpg", "DCIM/a.xyz", "DCIM/a.mp4", "Download/x.apk", "Download/x.pdf", "Download/x.png", "WhatsApp/y.jpg",
		"Android/media/com.whatsapp/z.jpg", "Musik/k.xyz", "Documents/q.pdf"), "/sdcard", "d", func(k string) string { return k }) {
		if n++; !slices.Contains([]string{"/sdcard/DCIM/a.jpg", "/sdcard/Download/x.png", "/sdcard/Musik/k.xyz"}, f.remote) {
			t.Error("abgewählt, aber dabei:", f.remote)
		}
	}
	if n != 3 {
		t.Error(n, "Dateien")
	}
	if c := chatName("Android/media/com.whatsapp/WhatsApp Business/Media/a.pdf"); c != "WhatsApp Business" || chatName("Download/a.pdf") != "" {
		t.Error(c)
	}
}

func TestPhones(t *testing.T) {
	l := parsePhones("Row: 0 data2=2, data3=NULL, data1=+49170, display_name=Müller, Jörg\r\nRow: 1 data2=0, data3=Werkstatt, data1=040 9, display_name=NULL\nfoo\n", "Telefonbuch")
	if len(l) != 2 || l[0] != (phoneEntry{"Müller, Jörg", "+49170", "Mobil", "Telefonbuch"}) || l[1] != (phoneEntry{"", "040 9", "Werkstatt", "Telefonbuch"}) {
		t.Errorf("%+v", l)
	}
	if s := parsePhones("Row: 0 number=0800, name=Auskunft", "SIM-Karte"); len(s) != 1 || s[0].name != "Auskunft" || s[0].number != "0800" {
		t.Errorf("%+v", s)
	}
	v := parseVcf([]byte("BEGIN:VCARD\r\nVERSION:2.1\r\nN;CHARSET=UTF-8;ENCODING=QUOTED-PRINTABLE:M=C3=BCller;J=C3=\r\n=B6rg;;;\r\nTEL;CELL;PREF:0170 1\r\nTEL;WORK;FAX:030 2\r\nPHOTO;ENCODING=BASE64:AAAA\r\n BBBB\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\nVERSION:4.0\nFN:Oma\\, zu\n  Hause\nitem1.TEL;TYPE=home:tel:+4930\nEND:VCARD\nBEGIN:VCARD\nFN:J\xf6rg\nTEL:1\nEND:VCARD\n"))
	want := []phoneEntry{{"Jörg Müller", "0170 1", "Mobil", ""}, {"Jörg Müller", "030 2", "Fax", ""}, {"Oma, zu Hause", "+4930", "Privat", ""}, {"Jörg", "1", "Sonstige", ""}}
	if !slices.Equal(v, want) {
		t.Errorf("%+v", v)
	}
	if x := phoneTidy([]phoneEntry{{"B", "0049 170", "", ""}, {"a", "1", "", ""}, {"b", "+49-170", "", ""}}); len(x) != 2 || x[0].name != "a" {
		t.Errorf("%+v", x)
	}
}

// Kontaktdateien auch von Speichern holen, die nicht kopiert wurden.
func TestVcfOnPhone(t *testing.T) {
	all := []adbStorage{{"Interner Speicher", "/sdcard"}, {"SD-Karte 1A", "/storage/1A"}}
	var asked []string
	run := func(cmd string) (string, error) {
		asked = append(asked, cmd)
		switch {
		case strings.HasPrefix(cmd, "find '/storage/1A/'"):
			return "/storage/1A/Oma's.vcf\r\n/storage/1A/b/leer.vcf\nfind: x\n", nil
		case strings.Contains(cmd, "Oma"):
			return "BEGIN:VCARD\r\nFN:Oma\r\nTEL:030 1\r\nEND:VCARD\r\n", nil
		}
		return "", nil
	}
	l := vcfOnPhone(otherStorages(all, []string{"/sdcard"}), run, func() bool { return false })
	if len(l) != 1 || l[0] != (phoneEntry{"Oma", "030 1", "Sonstige", "Oma's.vcf"}) || len(asked) != 3 || asked[1] != `cat '/storage/1A/Oma'\''s.vcf' 2>/dev/null; true` {
		t.Errorf("%+v %q", l, asked)
	}
	if o := otherStorages(all, nil); len(o) != 2 {
		t.Error(o)
	}
}

func TestPick(t *testing.T) {
	a, b := &pickNode{path: "A/1"}, &pickNode{path: "A/2"}
	top := []*pickNode{{path: "A", open: true, kids: []*pickNode{a, b}}, {path: "B"}}
	paths := func() (s string) {
		for _, x := range pickChosen(top) {
			s += x.path + " "
		}
		return s
	}
	pickSet(top[0], true)
	if paths() != "A " || !b.on {
		t.Error(paths())
	}
	pickSet(a, false)
	pickTidy(top)
	if paths() != "A/2 " || !strings.Contains(top[0].line(), "[-]") || len(pickFlat(top)) != 4 {
		t.Error(paths(), top[0].line())
	}
}

func TestProblemList(t *testing.T) {
	if !isErrorBox("#32770", "Fehler beim Kopieren der Datei oder des Ordners", true, false) || !isErrorBox("#32770", "", true, false) || isErrorBox("#32770", "Wird kopiert ...", true, true) || isErrorBox("ConsoleWindowClass", "error", true, false) {
		t.Error("Meldung falsch erkannt")
	}
	d := t.TempDir()
	r := newMtpRun("t", "Handy")
	if r.writeFailed(d, "t") != "" {
		t.Error("Liste ohne Grund")
	}
	r.cur, r.dialog = filepath.Join(d, "a", "geheim.bin"), "Windows meldet: Fehler"
	r.line("X "+base64.StdEncoding.EncodeToString([]byte("geheim.bin")), 0)
	r.refuse(filepath.Join(d, "a", "geheim.bin"), "doppelt")
	r.byFile = map[string]int{filepath.Join(d, "ok.jpg"): 2}
	r.known[filepath.Join(d, "ok.jpg")] = 5
	n := r.writeFailed(d, "Nur Medien")
	b, _ := os.ReadFile(filepath.Join(d, n))
	if len(r.failed) != 1 || !strings.Contains(string(b), "NICHT KOPIERT (1)") || !strings.Contains(string(b), filepath.Join("a", "geheim.bin")) || !strings.Contains(string(b), "Windows meldet: Fehler") || !strings.Contains(string(b), "ok.jpg   (2 Abbrüche)") {
		t.Errorf("%v %s", r.failed, b)
	}
	if !r.mayPass("x.dat") || r.mayPass("x.JPG") || r.mayPass("") {
		t.Error("falsch übergangen")
	}
	if r.passed = 2; r.mayPass("x.dat") {
		t.Error("drittes Mal hintereinander: eher hängt das Handy")
	}
}

func TestRealSources(t *testing.T) {
	var in []source
	for _, p := range []string{`mtp:\H\I\DCIM`, `mtp:\H\I\★ Alle Videos`, `mtp:\H\I\DCIM\Camera`, `mtp:\H\I\DCIM`, `mtp:\H\I\DCIM2`, `mtp:\H\I\★ Alle PDFs`} {
		in = append(in, source{path: p})
	}
	got := ""
	for _, s := range realSources(in) {
		got += s.path + " "
	}
	if got != `mtp:\H\I\DCIM mtp:\H\I\DCIM2 ` {
		t.Error(got)
	}
	if !isVirtual("adb://A/sdcard/★ Alle Bilder") || isVirtual("adb://A/sdcard/DCIM") || isVirtual(`C:\★ Alle Bilder`) {
		t.Error("Sammelansicht falsch erkannt")
	}
}

func TestPace(t *testing.T) {
	c := config{}
	if s := c.mtpPace(); !strings.Contains(s, "$wait=$true") {
		t.Error("Abwarten ist nicht Standard:", s)
	}
	if c = (config{NoMtpWait: true, MtpDelay: 99}); c.mtpPace() != "$wait=$false; $delay=50\n" {
		t.Error(c.mtpPace())
	}
}

// Nach fünf Neustarts ohne Verbindung hält Medusa an, bis das Handy neu steckt.
func TestHaltLines(t *testing.T) {
	r := newMtpRun("t", "d")
	r.halt, r.stage, r.files, r.noConn = true, "ist nicht verbunden", 7, mtpHaltN
	_, l := r.view(time.Now())
	all := strings.Join(l, "\n")
	if len(l) > mtpRows || !strings.Contains(all, "abziehen und wieder einstecken") || !strings.Contains(all, "7 Dateien") {
		t.Error(len(l), all)
	}
	if r.line("O "+base64.StdEncoding.EncodeToString([]byte("/x")), 0); r.noConn != 0 {
		t.Error("Lebenszeichen zählt nicht:", r.noConn)
	}
}

// Eine laufende Abfrage muss zu Ende sein, bevor das Kopierskript startet.
func TestMtpDrain(t *testing.T) {
	var done atomic.Bool
	mtpMu.Lock()
	go func() { time.Sleep(300 * time.Millisecond); done.Store(true); mtpMu.Unlock() }()
	if mtpDrain(); !done.Load() {
		t.Error("nicht gewartet")
	}
}

// Ohne „Dateiübertragung“ als Standard bittet Medusa nach dem Neustart darum.
func TestPickLine(t *testing.T) {
	r := newMtpRun("t", "d")
	if _, l := r.view(time.Now()); slices.Contains(l, usbPickLine) {
		t.Error("ohne Anlass:", l)
	}
	r.pick, r.stage = true, "Handy noch nicht da – Kabel prüfen. Nächster Neustart in 20 s"
	if _, l := r.view(time.Now()); l[0] != usbPickLine || len(l) > mtpRows || runewidth.StringWidth(usbPickLine) > mtpWidth {
		t.Error(len(l), l)
	}
}
