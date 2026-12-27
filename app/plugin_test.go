package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlugWatch(t *testing.T) {
	const adb, mtp, sn = adbPrefix + "R5CT", mtpPrefix + "A17", "R5CT"
	mid := `USB\VID_04E8&PID_6860&MI_00\6&1&0&0000`
	hub := usbNode{id: `USB\ROOT_HUB30\4&1`}
	node := func(id string) []usbNode { return []usbNode{hub, {id: id}} }
	par := `USB\VID_04E8&PID_6860\r5ct`
	now := time.Now()
	w := plugWatch{}
	n := map[string]int{}
	run := func(sec int, live map[string]string, nodes []usbNode, wait bool) {
		for i := 0; i < sec; i += 2 {
			now = now.Add(2 * time.Second)
			for _, k := range w.step(now, live, nodes, wait) {
				n[k]++
			}
		}
	}
	want := func(what, key string, c int) {
		t.Helper()
		if n[key] != c {
			t.Errorf("%s: %d-mal gefragt statt %d", what, n[key], c)
		}
	}
	on := map[string]string{adb: sn}
	run(4, on, node(par), false)
	want("noch zu früh", adb, 0)
	run(60, on, node(par), false)
	want("angesteckt", adb, 1)
	run(120, nil, node(par), false) // adb macht Pause, Handy steckt noch
	run(30, on, node(par), false)
	want("Pause", adb, 1)
	run(4, on, []usbNode{hub}, false) // abgezogen, die Liste hinkt noch nach
	run(20, on, node(par), false)
	want("wieder angesteckt", adb, 2)
	run(10, nil, nil, false) // USB nicht lesbar
	run(30, on, node(par), false)
	want("USB nicht lesbar", adb, 2)

	run(30, map[string]string{mtp: mid}, node(mid), true) // wartet auf die Freigabe
	want("Freigabe offen", mtp, 0)
	run(40, map[string]string{mtp: mid}, node(mid), true)
	want("Freigabe kam nie", mtp, 1)
	run(4, nil, []usbNode{hub}, false)
	mid2 := `USB\VID_04E8&PID_6860&MI_00\7&2&0&0000` // andere Buchse
	run(20, map[string]string{mtp: mid2}, node(mid2), false)
	want("andere Buchse", mtp, 2)

	w, n = plugWatch{}, map[string]int{} // ohne USB-Kennung zählt die Zeit
	x := map[string]string{mtp: ""}
	run(20, x, nil, false)
	run(10, nil, nil, false)
	run(20, x, nil, false)
	want("kurzer Aussetzer", mtp, 1)
	run(20, nil, nil, false)
	run(20, x, nil, false)
	want("lange weg", mtp, 2)
}

func TestPopPhoneTest(t *testing.T) {
	phoneAsked = map[string]bool{}
	a := &app{cfg: config{AdbTest: map[string]adbTest{"ALT": {Big: 38e6, Files: 90, Date: "26.12.2026"}}}}
	pop := func() string { k, _ := a.popPhoneTest(); return k }
	old, neu := adbPrefix+"ALT", adbPrefix+"NEU"
	a.pendingPhones = []plug{{old, false}, {old, true}, {neu, true}, {neu, true}, {neu, false}}
	adbCopying.Store(true)
	if pop() != "" {
		t.Error("während der Kopie gefragt")
	}
	adbCopying.Store(false)
	if x, y, z, e := pop(), pop(), pop(), pop(); x != old || y != neu || z != neu || e != "" {
		t.Error(x, y, z, e)
	}
	a.pendingDrives = []string{`E:\`}
	mtpCopying.Store(true)
	_, during := a.popNewDrive()
	mtpCopying.Store(false)
	if _, after := a.popNewDrive(); during || !after {
		t.Error("Laufwerk", during, after)
	}
}

func TestAdbTestPick(t *testing.T) {
	var fs []adbFile
	for i := range 300 {
		fs = append(fs, adbFile{remote: fmt.Sprintf("/sdcard/DCIM/b%d.jpg", i), size: 2 << 20})
	}
	for i := range 10 {
		fs = append(fs, adbFile{remote: fmt.Sprintf("/sdcard/DCIM/v%d.mp4", i), size: 150 << 20})
	}
	fs = append(fs, adbFile{remote: "/sdcard/x/V1.mp4", size: 900 << 20}, adbFile{remote: "/sdcard/x/a:b.mp4", size: 1 << 30},
		adbFile{remote: "/sdcard/x/film.mp4", size: 5 << 30}, adbFile{remote: "/sdcard/x/leer.jpg"})
	big, small := adbTestPick(fs)
	if len(big) != 3 || big[0].size != 150<<20 || len(small) != 100 || small[0].size == 0 {
		t.Error(len(big), len(small))
	}
	if b, s := adbTestPick(nil); b != nil || s != nil {
		t.Error("leer")
	}
}

func TestPhonePreview(t *testing.T) {
	a := &app{cfg: config{AdbTest: map[string]adbTest{"FIX": {Big: 180e6}, "LAHM": {Big: 38e6}}}}
	ok := func(s string) bool { return a.previewOK(adbPrefix + s + "/sdcard/a.jpg") }
	if !ok("FIX") || ok("LAHM") || ok("NIE") || a.previewOK(mtpPrefix+`FIX\a.jpg`) {
		t.Error("falsche Freigabe")
	}
	adbCopying.Store(true)
	if ok("FIX") {
		t.Error("Vorschau während der Kopie")
	}
	adbCopying.Store(false)

	var v phonePreview
	defer v.clean()
	pulls := make(chan string, 99)
	pull := func(path, local string, stop func() bool) error {
		pulls <- path
		for i := 0; path == "langsam.mp4"; i++ {
			if time.Sleep(5 * time.Millisecond); stop() {
				return errCancelled
			}
			if i > 400 {
				return errors.New("nicht abgebrochen")
			}
		}
		if path == "kaputt.jpg" {
			return errors.New("gesperrt")
		}
		return os.WriteFile(local, []byte("1234"), 0o666)
	}
	get := func(path string) (l, n string) {
		for range 200 {
			if l, n = v.file(path, 4, pull); l != "" || strings.Contains(n, "lesbar") {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		return
	}
	v.file("langsam.mp4", 4, pull)
	l, _ := get("a.jpg") // der Zeiger ist weitergewandert: abbrechen, neue holen
	if filepath.Base(l) != "a.jpg" {
		t.Error("a.jpg fehlt", l)
	}
	if _, n := get("kaputt.jpg"); n == "" {
		t.Error("kein Hinweis")
	}
	for len(pulls) > 0 {
		<-pulls
	}
	get("a.jpg")
	get("kaputt.jpg")
	if len(pulls) > 0 {
		t.Error("noch einmal geholt")
	}
	for i := range pvKeep + 3 {
		get(fmt.Sprint(i, ".jpg"))
	}
	if es, _ := os.ReadDir(v.dir); len(es) > pvKeep {
		t.Error(len(es), "Dateien liegen noch da")
	}
	if l, n := v.file("riesig.mp4", pvMax+1, pull); l != "" || !strings.Contains(n, "groß") {
		t.Error(l, n)
	}
	d := v.dir
	if v.clean(); d == "" {
		t.Error("kein Ordner")
	}
	if _, err := os.Stat(d); err == nil {
		t.Error("nicht aufgeräumt")
	}
}
