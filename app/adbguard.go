package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Schutz vor einem abstürzenden adb. adb.exe ist Googles Hilfsprogramm für
// USB-Debugging. Stürzt es ab, wurde es bisher alle paar Sekunden neu gestartet,
// mit immer neuer Windows-Meldung. Jetzt gilt:
//
//   - adb läuft nur, wenn ein Handy mit USB-Debugging angeschlossen ist.
//   - Zuerst kommt die bewährte Fassung 35.0.2, geprüft auf Beschädigung.
//   - Wird es mehrmals kurz hintereinander beendet, fährt Medusa es herunter,
//     wartet zwei Minuten und lädt es dann neu, abwechselnd mit der anderen
//     Fassung. Läuft bis dahin schon wieder ein Dienst, benutzt adb diesen.
//   - Helfen mehrere Pausen nicht, schaltet Medusa adb ab und sagt es einmal. Das normale Handy-Laufwerk braucht kein adb.

const (
	adbCrashMax  = 2
	adbCrashSpan = 5 * time.Minute
	adbRounds    = 2                // so viele Pausen je Fassung binnen einer Stunde, dann abschalten
	adbQuick     = 12 * time.Second // so lange darf eine kurze Frage an adb dauern
)

var errAdbOff = errors.New("USB-Debugging (ADB) ist abgeschaltet.\nDas normale Handy-Laufwerk (MTP) funktioniert auch ohne.")

// adbPauseFor: So lange ruht adb nach mehreren Abstürzen.
var adbPauseFor = func() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("MEDUSA_ADBPAUSE")); err == nil { // Tests
		return d
	}
	return 2 * time.Minute
}()

// adbPause: adb ruht gerade, noch so lange.
type adbPause struct{ left time.Duration }

func (e adbPause) Error() string {
	return fmt.Sprintf("USB-Debugging macht Pause, weiter in %d Sekunden.\nadb.exe wurde mehrmals kurz hintereinander beendet.", int(e.left.Seconds())+1)
}

type adbKit struct{ name, path string }

// adbSums: unveränderte Dateien der bewährten Fassung.
var adbSums = map[string]string{
	"adb.exe":          "0e606318957baac81b997ccd8ee4bcdff79964a9921da07c716aea3e8d856af7",
	"AdbWinApi.dll":    "db92f418f6c384faeebccadbc592fb339af3d51ecfec3ec04bd3572080247bae",
	"AdbWinUsbApi.dll": "3ba13420d47c60d958e0d5b333440f9895704879bb7c983b55f195717f621a3e",
}

// adbIntact: Sind alle Dateien der bewährten Fassung da und unbeschädigt?
func adbIntact(dir string, sums map[string]string) error {
	for name, want := range sums {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != want {
			return errors.New(name + " ist beschädigt oder verändert")
		}
	}
	return nil
}

var adbKits = sync.OnceValue(func() (kits []adbKit) {
	if b := os.Getenv("MEDUSA_ADBBIN"); b != "" { // Tests: mehrere mit „|“ getrennt
		for _, p := range strings.Split(b, "|") {
			kits = append(kits, adbKit{filepath.Base(p), p})
		}
		return kits
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		own := filepath.Join(dir, "adb35")
		if _, e := os.Stat(own); e == nil {
			if e := adbIntact(own, adbSums); e == nil {
				kits = append(kits, adbKit{"35.0.2", filepath.Join(own, "adb.exe")})
			} else {
				devLog("adb 35.0.2 wird nicht benutzt: %v", e)
			}
		}
		for _, c := range []string{filepath.Join("platform-tools", "adb.exe"), "adb.exe", filepath.Join("platform-tools", "adb"), "adb"} {
			if st, e := os.Stat(filepath.Join(dir, c)); e == nil && !st.IsDir() {
				kits = append(kits, adbKit{"zweite Fassung", filepath.Join(dir, c)})
				break
			}
		}
	}
	if len(kits) == 0 {
		kits = []adbKit{{"aus dem Suchpfad", "adb"}}
	}
	return kits
})

// adbEnv gilt für alle adb-Aufrufe: Medusa braucht nur USB. Die Suche nach
// Handys im WLAN und die neuen USB-Unterbauten bleiben aus.
func adbEnv() {
	for k, v := range map[string]string{"ADB_MDNS": "0", "ADB_LIBUSB": "0", "ADB_USB_LEGACY": "1"} {
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
}

type adbGuard struct {
	mu      sync.Mutex
	kit     int
	kits    int
	up      bool // der Dienst lief schon und wurde nicht von Medusa beendet
	mine    bool // Medusa hat ihn gestartet
	crashes []time.Time
	rounds  []time.Time // Pausen bisher
	until   time.Time   // Ende der Pause
	off     bool
	total   int // Abstürze seit dem Programmstart
}

func (g *adbGuard) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.total
}

// adbNamed: Geht es in dieser Meldung um adb.exe?
func adbNamed(text string) bool {
	t := strings.ToLower(text)
	return strings.Contains(t, "adb.exe") || strings.Contains(t, "android debug bridge")
}

var (
	adbG       adbGuard
	adbUserOff atomic.Bool // in den Einstellungen abgeschaltet
	adbCrashed = make(chan string, 1)
	adbMem     atomic.Value // so viel Speicher belegte adb.exe zuletzt
)

// resting: So lange ruht adb noch.
func (g *adbGuard) resting(now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return max(g.until.Sub(now), 0)
}

func (g *adbGuard) index() (int, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kit, g.off
}

// note wertet einen adb-Aufruf aus. why != "": Es war ein Absturz; pause: Ab jetzt
// ruht adb, danach ist die andere Fassung dran; off: Es bleibt aus.
func (g *adbGuard) note(now time.Time, kit int, errText string, code int, timeout bool) (why string, pause, off bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.off || kit != g.kit || now.Before(g.until) { // Nachzügler
		return "", false, false
	}
	t := strings.ToLower(errText)
	start := strings.Contains(t, "daemon not running") || strings.Contains(t, "daemon still not running")
	switch {
	case uint32(code) >= 0xC0000000 && code != -1:
		why = "adb.exe ist abgestürzt"
	case strings.Contains(t, "failed to start daemon") || strings.Contains(t, "cannot connect to daemon") || strings.Contains(t, "failed to check server version"):
		why = "der ADB-Dienst startet nicht"
	case timeout:
		why = "adb.exe antwortet nicht"
	case start && g.up:
		why = "der ADB-Dienst ist abgestürzt"
	}
	if start {
		g.mine = true
	}
	g.up = code == 0 && !timeout
	if why == "" {
		return "", false, false
	}
	g.total++
	g.crashes, g.up = append(g.crashes, now), false
	for len(g.crashes) > 0 && now.Sub(g.crashes[0]) > adbCrashSpan {
		g.crashes = g.crashes[1:]
	}
	if len(g.crashes) < adbCrashMax {
		return why, false, false
	}
	g.crashes, g.up = nil, false
	for len(g.rounds) > 0 && now.Sub(g.rounds[0]) > time.Hour {
		g.rounds = g.rounds[1:]
	}
	if len(g.rounds) >= adbRounds*max(g.kits, 1) {
		g.off = true
		return why, false, true
	}
	g.rounds, g.until = append(g.rounds, now), now.Add(adbPauseFor)
	g.kit = (g.kit + 1) % max(g.kits, 1)
	return why, true, false
}

// adbBin: die Fassung, die gerade gilt.
func adbBin() string {
	kits := adbKits()
	i, _ := adbG.index()
	return kits[min(i, len(kits)-1)].path
}

func adbIsOff() bool {
	_, off := adbG.index()
	return off || adbUserOff.Load()
}

func adbRun(args ...string) (string, error) { return adbRunT(120*time.Second, args...) }

// adbRunT ruft adb auf. Dauert es länger als limit, wird abgebrochen.
func adbRunT(limit time.Duration, args ...string) (string, error) {
	kits := adbKits()
	adbG.mu.Lock()
	adbG.kits = len(kits)
	adbG.mu.Unlock()
	kit, off := adbG.index()
	if off || adbUserOff.Load() {
		return "", errAdbOff
	}
	kill := len(args) == 1 && args[0] == "kill-server"
	if left := adbG.resting(time.Now()); left > 0 && !kill {
		return "", adbPause{left}
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, kits[kit].path, args...)
	hideCmd(cmd)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	done := make(chan struct{})
	defer close(done)
	go adbWatch(done)
	cmd.WaitDelay = 2 * time.Second // der ADB-Dienst darf die Ausgabe nicht offen halten
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	code := 0
	if err != nil {
		code = -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
	}
	if kill { // Der nächste Start ist kein Absturz.
		adbG.mu.Lock()
		adbG.up = false
		adbG.mu.Unlock()
		return out.String(), err
	}
	// Nur „devices“ fragt den Dienst selbst; alles andere kann auch am Handy hängen.
	timeout := ctx.Err() != nil && args[0] == "devices"
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return out.String(), err
	}
	adbNoted(kit, args[0], errs.String(), code, timeout)
	return out.String(), err
}

// adbNoted wertet einen Aufruf aus und handelt nach einem Absturz.
func adbNoted(kit int, what, errText string, code int, timeout bool) (crash bool) {
	kits := adbKits()
	why, next, gone := adbG.note(time.Now(), kit, errText, code, timeout)
	if why != "" {
		devLog("adb %s: %s (Code 0x%X, Aufruf %s): %.300s", kits[kit].name, why, uint32(code), what, strings.TrimSpace(errText))
		if m, _ := adbMem.Load().(string); m != "" {
			devLog("Speicher von adb.exe kurz vorher: %s", m)
		}
		go adbCrashLog()
		switch {
		case next:
			adbStop(kits[kit].path)
			i, _ := adbG.index()
			devLog("adb: mehrmals kurz hintereinander beendet, heruntergefahren, Pause %v, dann %s", adbPauseFor, kits[i].name)
			adbPauseShow()
		case gone:
			adbStop(kits[kit].path)
			devLog("adb: abgeschaltet")
			select {
			case adbCrashed <- why:
				wake()
			default:
			}
		}
	}
	return why != ""
}

// adbPauseShow zeigt die Pause unten rechts an und nimmt sie danach wieder weg.
func adbPauseShow() {
	wake()
	time.AfterFunc(adbPauseFor+200*time.Millisecond, wake)
}

func (a *app) drawAdbPause() {
	left := adbG.resting(time.Now())
	if left <= 0 || adbIsOff() || mtpSetup.Load() {
		return
	}
	t := " USB-Debugging macht Pause (adb.exe mehrmals beendet), weiter um " + time.Now().Add(left).Format("15:04:05") + " "
	y := int(stripY.Load())
	if y <= 0 {
		y = a.h - 1
	}
	a.solid(max(a.w-len([]rune(t)), 0), y-1, t, colBlack, colMark)
}

func adbStop(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "kill-server")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	cmd.Run()
}

// adbRest beendet den ADB-Dienst vor einer normalen Handy-Kopie: Er würde sonst
// dasselbe Handy alle Sekunde mit abfragen. Nur, wenn Medusa ihn gestartet hat.
func adbRest() {
	adbG.mu.Lock()
	mine := adbG.mine && adbG.up && !adbG.off
	if mine {
		adbG.up, adbG.mine = false, false
	}
	adbG.mu.Unlock()
	if mine {
		adbStop(adbBin())
	}
}

func popAdbCrash() (string, bool) {
	select {
	case s := <-adbCrashed:
		return s, true
	default:
		return "", false
	}
}

func (a *app) adbCrashDialog(why string) {
	if a.choose("USB-Debugging abgeschaltet", "Googles Hilfsprogramm für USB-Debugging (adb.exe) stürzt auf\n"+
		"diesem PC ständig ab: "+why+".\n"+
		"Auch Pausen von 2 Minuten haben nicht geholfen.\n\n"+
		"Medusa hat es deshalb abgeschaltet, die Meldungen hören auf.\n"+
		"Das normale Handy-Laufwerk (MTP) funktioniert weiter.\n\n"+
		"Wieder einschalten: Medusa neu starten.\n"+
		"Dauerhaft aus: Medusa › MTP-Einstellungen › USB-Debugging (ADB).", false, "OK", "Dauerhaft aus") == 1 {
		a.cfg.NoAdb = true
		a.cfg.save()
		adbUserOff.Store(true)
	}
	a.drives = listDrives()
}

// usbIsAdb: Diese Schnittstelle meldet jedes Handy mit eingeschaltetem
// USB-Debugging, gleich welcher Treiber installiert ist.
func usbIsAdb(compat []string) bool {
	for _, c := range compat {
		if c = strings.ToUpper(c); strings.Contains(c, "CLASS_FF&SUBCLASS_42&PROT_01") {
			return true
		}
	}
	return false
}

// adbWanted: Lohnt es sich, adb zu starten? Ist die Geräteliste nicht lesbar,
// lieber ja.
func adbWanted(nodes []usbNode) bool {
	for _, n := range nodes {
		if n.adb {
			return true
		}
	}
	return len(nodes) == 0
}
