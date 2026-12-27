package app

import (
	"errors"
	"fmt"
	"os"
	gopath "path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Geschwindigkeitstest über USB-Debugging: erst große Dateien (reines Tempo), dann
// viele kleine, auf demselben Weg wie beim echten Kopieren. Vom Handy wird nur gelesen.

type adbTest struct {
	Big   float64 // Bytes/s bei großen Dateien, 0 = keine gefunden
	Small float64 // Bytes/s bei kleinen
	Files float64 // kleine Dateien je Sekunde
	Date  string
}

// best: das schnellste gemessene Tempo.
func (t adbTest) best() float64 { return max(t.Big, t.Small) }

func (t adbTest) short() string {
	var s []string
	if t.Big > 0 {
		s = append(s, mbs(t.Big))
	}
	if t.Files > 0 {
		s = append(s, comma1(t.Files)+" kleine Dateien/s")
	}
	return strings.Join(s, ", ")
}

const (
	adbTestBig   = 400 << 20        // so viel in großen Dateien
	adbTestSmall = 100              // so viele kleine Dateien
	adbTestTime  = 20 * time.Second // je Messung höchstens
	adbTestHang  = 20 * time.Second // so lange kommt nichts an: abbrechen
)

// adbTestPick wählt die Testdateien aus. Gleiche Namen und solche, die Windows
// nicht erlaubt, bleiben draußen: Alle landen in einem Ordner.
func adbTestPick(files []adbFile) (big, small []adbFile) {
	seen := map[string]bool{}
	var l []adbFile
	for _, f := range files {
		b := gopath.Base(f.remote)
		if k := strings.ToLower(b); f.size > 0 && safeName(b) == b && !seen[k] {
			seen[k] = true
			l = append(l, f)
		}
	}
	slices.SortStableFunc(l, func(x, y adbFile) int { return int(min(max(y.size-x.size, -1), 1)) })
	var sum int64
	for _, f := range l {
		if f.size < 8<<20 || sum >= adbTestBig {
			break
		}
		if f.size <= 2<<30 {
			big = append(big, f)
			sum += f.size
		}
	}
	for _, f := range l {
		if f.size < 4<<20 && len(small) < adbTestSmall {
			small = append(small, f)
		}
	}
	return big, small
}

func (a *app) adbTestRun(serial, name string) (t adbTest, text string, err error) {
	tmp, err := os.MkdirTemp("", "medusa-tempotest-*")
	if err != nil {
		return t, "", err
	}
	defer func() {
		for i := 0; i < 5 && os.RemoveAll(tmp) != nil; i++ {
			time.Sleep(300 * time.Millisecond)
		}
	}()
	adbCopying.Store(true)
	defer adbCopying.Store(false)
	title := "Geschwindigkeitstest: " + name
	err = a.busyLive("⚠ Handy bitte eingeschaltet lassen und nicht abziehen!", "", 78, 8, nil, func(stop func() bool, show func(string, []string)) error {
		var done []string
		say := func(s string) { show(title, append(slices.Clone(done), "► "+s)) }
		usb := usbLinkOf(serial)
		done = append(done, "USB-Verbindung:  "+usb.String())
		if usb.warn != "" {
			done = append(done, "⚠ "+usb.warn)
		}
		var files []adbFile
		for _, d := range []string{"DCIM", "Movies", "Pictures", "Download", "Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Images"} {
			if stop() {
				return errCancelled
			}
			say("sucht Testdateien am Handy: " + d)
			if fs, e := adbTree(serial, "/sdcard/"+d, tmp); e == nil {
				files = append(files, fs...)
			} else if !adbAlive(serial) {
				return errors.New("Das Handy antwortet nicht mehr.")
			}
			if b, s := adbTestPick(files); len(s) == adbTestSmall && sumSize(b) >= adbTestBig {
				break
			}
		}
		big, small := adbTestPick(files)
		if len(big) == 0 && len(small) < 10 {
			return errAdbFew
		}
		run := func(what string, fs []adbFile) (got int64, n int, took time.Duration, err error) {
			dir := filepath.Join(tmp, what)
			if err = os.MkdirAll(lp(dir), 0o777); err != nil {
				return
			}
			want := sumSize(fs)
			if free, _ := freeSpace(dir); free < want+256<<20 {
				return 0, 0, 0, errors.New("Auf dem Laufwerk mit dem Temp-Ordner ist zu wenig Platz frei.")
			}
			args := []string{"-s", serial, "pull", "-a"}
			for _, f := range fs {
				args = append(args, f.remote)
			}
			count := func() (sum int64, n int) {
				for _, f := range fs {
					st, e := os.Stat(lp(filepath.Join(dir, gopath.Base(f.remote))))
					if e != nil {
						continue
					}
					if sum += st.Size(); st.Size() == f.size {
						n++
					}
				}
				return sum, n
			}
			t0 := time.Now()
			act, hung, late := t0, false, false
			var why atomic.Value
			why.Store("")
			err = a.streamCmdPid(func() bool { // wird alle 200 ms gefragt
				now := time.Now()
				g, k := count()
				if g != got || k != n {
					got, n, act = g, k, now
				}
				hung = hung || now.Sub(act) > adbTestHang
				late = late || now.Sub(t0) > adbTestTime
				say(fmt.Sprintf("%s: %s von %s", what, human(g), human(want)))
				return stop() || hung || late
			}, func(l string) {
				if strings.Contains(l, "error") {
					why.Store(l)
				}
			}, nil, adbBin(), append(args, dir)...)
			took = time.Since(t0)
			got, n = count()
			switch {
			case stop():
				err = errCancelled
			case hung:
				err = errors.New("Vom Handy kam 20 Sekunden lang nichts mehr an.")
			case got > 0:
				err = nil // Zeit um oder einzelne Dateien gesperrt: Angekommenes zählt
			default:
				devLog("Tempotest: %v %v", err, why.Load())
				err = errors.New(strings.TrimSpace("Vom Handy kam nichts an.\n" + why.Load().(string)))
			}
			os.RemoveAll(lp(dir))
			return
		}
		if len(big) > 0 {
			got, _, took, e := run("Große Dateien", big)
			if e != nil {
				return e
			}
			t.Big = float64(got) / took.Seconds()
			done = append(done, fmt.Sprintf("Große Dateien:   %s  (%s in %s s)", mbs(t.Big), human(got), comma1(took.Seconds())))
		}
		if len(small) >= 10 {
			got, n, took, e := run("Kleine Dateien", small)
			if e != nil {
				return e
			}
			t.Small, t.Files = float64(got)/took.Seconds(), float64(n)/took.Seconds()
			done = append(done, fmt.Sprintf("Kleine Dateien:  %s  (%d Dateien, %s je Sekunde)", mbs(t.Small), n, comma1(t.Files)))
		}
		if t.Big > 0 {
			done = append(done, "", previewText(t.best()))
		}
		text = strings.Join(done, "\n")
		return nil
	})
	return t, text, err
}

var errAdbFew = errors.New("Am Handy waren nicht genug Dateien zum Testen zu finden\n(gesucht in Kamera, Filme, Bilder, Download, WhatsApp).")

func sumSize(fs []adbFile) (n int64) {
	for _, f := range fs {
		n += f.size
	}
	return n
}

func (a *app) adbTestShow(serial, name string) {
	title := "Geschwindigkeitstest: " + name
	last := a.lastTest(adbPrefix + serial)
	t, text, err := a.adbTestRun(serial, name)
	devLog("Tempotest %s: %v %+v", serial, err, t)
	if err == errCancelled {
		return
	}
	if err != nil {
		a.message(title, "Der Test ließ sich nicht durchführen.\n\n"+err.Error())
		return
	}
	t.Date = time.Now().Format("02.01.2006")
	if a.cfg.AdbTest == nil {
		a.cfg.AdbTest = map[string]adbTest{}
	}
	a.cfg.AdbTest[serial] = t
	a.cfg.save()
	if last != "" {
		text += "\n\nLetzter Test " + last
	}
	a.message(title, text)
}

// adbLabel: Name des Handys aus der Laufwerksliste, ohne am Handy nachzufragen.
func adbLabel(serial string) string {
	for _, d := range adbDevices() {
		if adbSerial(d.root) == serial {
			n, _, _ := strings.Cut(strings.TrimSuffix(d.label, " (ADB)"), " · ")
			return n
		}
	}
	return serial
}
