package app

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"os"
	gopath "path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// „Geschwindigkeit: individuell ermitteln“ im letzten Fenster vor der Kopie. In
// einem Wegwerf-Ordner auf dem Ziellaufwerk wird mit Dateien vom Handy gemessen,
// auf demselben Weg wie beim Kopieren: erst große um 40 MB (volles Tempo), dann
// viele kleine von 1 bis 200 KB. Wie viele auf einmal, abwarten oder nicht, welche
// Pause dazwischen? Vom Handy wird nur gelesen.

type tuneSet struct {
	Files int  // Dateien gleichzeitig
	Wait  bool // Kopiervorgang abwarten (bei USB-Debugging immer von selbst)
	Delay int  // sonst: Pause in ms
}

type phoneTune struct {
	Small, Big tuneSet
	Date       string
}

const (
	tuneLo   = 1 << 10
	tuneHi   = 200 << 10
	tuneBig  = 40 << 20
	tuneSplt = 8 << 20 // ab dieser Größe gelten die Werte für große Dateien
	tuneTime = 4 * time.Second
	tuneTmp  = "~medusa-test-"
)

var tuneHang = 40 * time.Second // so lange darf ein Paket höchstens dauern

// Auswahl im Fenster „Wie soll kopiert werden?“
const (
	tuneOwn  = iota // meine Einstellung
	tuneUse         // früher gemessene Werte
	tuneTest        // jetzt messen
)

func (s tuneSet) text(adb bool) string {
	t := filesText(s.Files)
	switch {
	case adb && s.Delay == 0:
		return t + ", keine Pause"
	case s.Wait:
		return t + ", mit abwarten"
	case s.Delay == 0:
		return t + ", ohne abwarten"
	case adb:
		return t + fmt.Sprintf(", %d ms Pause", s.Delay)
	}
	return t + fmt.Sprintf(", ohne abwarten, %d ms", s.Delay)
}

// pace: Werte für das MTP-Skript. Größen kennt es vorher nicht, deshalb zählen
// Videos als große Dateien.
func (t *phoneTune) vars() string {
	c := func(s tuneSet) (string, int) {
		if s.Wait {
			return "$true", 0
		}
		return "$false", s.Delay
	}
	w, d := c(t.Small)
	vw, vd := c(t.Big)
	return fmt.Sprintf("$wait=%s; $delay=%d; $vwait=%s; $vdelay=%d; $vmax=%d\n", w, d, vw, vd, max(t.Big.Files, 1))
}

func tuneKey(path string) string {
	if adbIsPath(path) {
		return adbKey(adbSerial(path), adbUnixPath(path))
	}
	return phoneKey(mtpDeviceName(path))
}

func (c *config) tuneOwnSet(dev string) tuneSet {
	x := *c
	x.fixMtp()
	return tuneSet{Files: x.mtpFilesFor(dev), Wait: !x.NoMtpWait, Delay: x.MtpDelay}
}

// tuneRate: das Tempo einer Messung, in Dateien je Sekunde oder bei großen in Bytes.
func tuneRate(l phoneLevel, big bool) float64 {
	if big {
		return l.speed()
	}
	return l.rate()
}

// tuneFiles: die kleinste Zahl, die fast so schnell ist wie die beste. Ab der
// kleinsten Zahl mit Problemen zählt nichts mehr.
func tuneFiles(l []phoneLevel, big bool) (n int) {
	most, top := math.MaxInt, 0.0
	for _, x := range l {
		if !x.ok() {
			most = min(most, x.n)
		}
	}
	for _, x := range l {
		if x.n < most {
			top = max(top, tuneRate(x, big))
		}
	}
	for _, x := range l {
		if x.n < most && tuneRate(x, big) >= top*0.9 && (n == 0 || x.n < n) {
			n = x.n
		}
	}
	return n
}

// tuneLess: die nächstkleinere Zahl, die ohne Probleme lief. 0 = keine.
func tuneLess(l []phoneLevel, n int) (less int) {
	for _, x := range l {
		if x.ok() && x.n < n {
			less = max(less, x.n)
		}
	}
	return less
}

// tuneBad: so viele Messungen gingen schief.
func tuneBad(l []phoneLevel) (n int) {
	for _, x := range l {
		if !x.ok() {
			n++
		}
	}
	return n
}

const tuneBadMax = 2 // so oft darf es bei den Pausen hängen, dann mit weniger Dateien auf einmal

// tuneRest: So lange bekommt das Handy nach dem Neuverbinden Ruhe.
var tuneRest = 5 * time.Second

func tuneCalm(stop func() bool, say func(string)) error {
	for t := time.Now(); time.Since(t) < tuneRest; time.Sleep(100 * time.Millisecond) {
		if stop() {
			return errCancelled
		}
		say(fmt.Sprintf("Handy wieder da, Test geht in %d s weiter", int((tuneRest-time.Since(t)).Seconds())+1))
	}
	return nil
}

// tuneClimb misst eine Stufe nach der anderen. Geht eine schief, kommt die nächst
// kleinere noch einmal dran, bis eine hält: Nach einem Absturz verträgt das Handy
// womöglich weniger als vorher. Die kleinste bekommt eine zweite Chance.
func tuneClimb(nums []int, try func(n int) (ok bool, err error)) error {
	for i := range nums {
		ok, err := try(nums[i])
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		for i--; i >= 0; i-- {
			if ok, err = try(nums[i]); ok || err != nil {
				return err
			}
		}
		_, err = try(nums[0])
		return err
	}
	return nil
}

// tunePut: Eine neue Messung ersetzt die alte derselben Stufe.
func tunePut(l []phoneLevel, x phoneLevel) []phoneLevel {
	for i := range l {
		if l[i].n == x.n && l[i].delay == x.delay {
			l[i] = x
			return l
		}
	}
	return append(l, x)
}

// tuneReplug: die Bitte, wenn Neustarts der Verbindung nicht mehr helfen.
func tuneReplug(state string) []string {
	return []string{
		fmt.Sprintf("⚠ ANGEHALTEN: %d Neustarts, aber keine Verbindung zum Handy", mtpHaltN),
		"",
		"► Bitte das Handy abziehen und wieder einstecken.",
		"► Danach entsperren und Fragen auf dem Handy bestätigen.",
		"",
		"Der Test geht dann von selbst weiter, mit weniger Dateien auf einmal.",
		"Klappt es nicht: andere USB-Buchse oder anderes Kabel nehmen.",
		"",
		"Handy: " + state,
	}
}

var tuneRetry = 15 * time.Second // so lange bekommt jeder Neustart der Verbindung

// adbBack verbindet neu und wartet, bis das Handy über USB-Debugging wieder
// antwortet. Nach mtpHaltN Versuchen bittet es, das Handy neu einzustecken; ask
// zeigt diese Bitte mit dem Zustand des Handys.
func adbBack(serial string, stop func() bool, say, ask func(string)) error {
	devLog("%s antwortet nicht, Verbindung wird neu aufgebaut", serial)
	t0, next, n := time.Now(), time.Time{}, 0
	gone := false // seit der Bitte abgezogen
	defer callSound(false)
	for {
		if stop() {
			return errCancelled
		}
		if adbIsOff() {
			return errAdbOff
		}
		alive := adbAlive(serial)
		now := time.Now()
		switch {
		case n > mtpHaltN: // angehalten
			callSound(true)
			if !alive {
				gone = true
				ask("ist nicht verbunden, warte auf das Einstecken")
			} else if gone { // neu eingesteckt: wieder von vorn zählen
				devLog("Handy ist wieder eingesteckt")
				n, gone, next = 0, false, now.Add(tuneRetry)
			} else {
				ask("ist noch angesteckt, bitte abziehen")
			}
		case adbG.resting(now) > 0:
			say(fmt.Sprintf("USB-Debugging macht Pause, weiter in %d s", int(adbG.resting(now).Seconds())+1))
			time.Sleep(500 * time.Millisecond)
			continue
		case now.After(next):
			if n++; n > mtpHaltN {
				devLog("Nach %d Neustarts angehalten, bitte Handy neu einstecken", mtpHaltN)
				continue
			}
			say(fmt.Sprintf("Handy antwortet nicht, Verbindung wird neu gestartet (%d. von %d Versuchen)", n, mtpHaltN))
			adbRunT(adbQuick, "-s", serial, "reconnect")
			next = time.Now().Add(tuneRetry)
			time.Sleep(time.Second)
		default:
			say(fmt.Sprintf("Handy antwortet nicht, %d. von %d Versuchen, nächster in %d s", n, mtpHaltN, int(next.Sub(now).Seconds())+1))
		}
		if out, err := adbRunT(adbQuick, "-s", serial, "shell", "echo", "da"); err == nil && strings.Contains(out, "da") {
			devLog("Handy wieder da nach %v", time.Since(t0).Round(time.Second))
			return nil
		}
		time.Sleep(time.Second)
	}
}

// tuneDelay: Abwarten oder eine Pause. Gewechselt wird nur, wenn es wirklich etwas
// bringt (10 %). Reihenfolge der Messungen: das Sicherste zuerst.
func tuneDelay(l []phoneLevel, s tuneSet, big bool) tuneSet {
	best := 0.0
	for _, x := range l {
		if r := tuneRate(x, big); x.ok() && r > best*1.1 {
			best, s.Wait, s.Delay = r, x.delay < 0, max(x.delay, 0)
		}
	}
	return s
}

func tuneDelayName(d int) string {
	if d < 0 {
		return "abwarten"
	}
	return fmt.Sprintf("%d ms", d)
}

type tuneResult struct {
	adb                      bool
	big, bigD, small, smallD []phoneLevel
	tune                     phoneTune
	kick                     string // Ergebnis eines USB-Neustarts beim Messen
}

// gap: Zeit je Datei, in der nichts übertragen wird. full = volles Tempo.
func tuneGap(l phoneLevel, full float64) time.Duration {
	if l.got == 0 || full <= 0 {
		return 0
	}
	return time.Duration(max(0, l.took.Seconds()/float64(l.got)-float64(l.bytes)/float64(l.got)/full) * 1e9)
}

func (r tuneResult) lines() (out []string) {
	full := 0.0
	for _, x := range slices.Concat(r.big, r.bigD, r.small, r.smallD) {
		if x.ok() {
			full = max(full, x.speed())
		}
	}
	row := func(l phoneLevel, big bool) string {
		s := fmt.Sprintf(" %3d auf einmal  ", l.n)
		if l.hung {
			return s + "Handy antwortete nicht mehr, ausgelassen"
		}
		if !l.ok() {
			return s + fmt.Sprintf("Probleme (%d von %d da)", l.got, l.want)
		}
		if big {
			return s + fmt.Sprintf("%10s", mbs(l.speed()))
		}
		return s + fmt.Sprintf("%6s Dateien/s %10s   Leerlauf %s ms", comma1(l.rate()), mbs(l.speed()), comma1(tuneGap(l, full).Seconds()*1000))
	}
	pauses := func(l []phoneLevel, big bool) {
		if len(l) == 0 {
			return
		}
		out = append(out, fmt.Sprintf(" Pausen bei %d auf einmal:", l[0].n))
		var p []string
		for _, x := range l {
			v := "Probleme"
			if x.hung {
				v = "hing"
			}
			if x.ok() && big {
				v = mbs(x.speed())
			} else if x.ok() {
				v = comma1(x.rate()) + "/s"
			}
			p = append(p, tuneDelayName(x.delay)+" → "+v)
		}
		for part := range slices.Chunk(p, 3) {
			out = append(out, "   "+strings.Join(part, "   "))
		}
	}
	block := func(name, none string, l, d []phoneLevel, big bool) {
		if len(l) == 0 {
			out = append(out, name+":", " "+none, "")
			return
		}
		n, b := 0, int64(0)
		for _, x := range l {
			n, b = n+x.got, b+x.bytes
		}
		out = append(out, fmt.Sprintf("%s, Ø %s:", name, human(b/int64(max(n, 1)))))
		for _, x := range l {
			out = append(out, row(x, big))
		}
		pauses(d, big)
		out = append(out, "")
	}
	none := "nicht gemessen oder keine passenden gefunden, es gilt deine Einstellung"
	block("Kleine Dateien (1 bis 200 KB)", none, r.small, r.smallD, false)
	block("Große Dateien (um 40 MB)", none, r.big, r.bigD, true)
	if r.kick != "" {
		out = append(out, r.kick)
	}
	return append(out, "Optimal für kleine:  "+r.tune.Small.text(r.adb), "Optimal für große:   "+r.tune.Big.text(r.adb))
}

// ownForm fragt nach den Werten für „meine Einstellung“. Es sind dieselben wie
// unter Medusa > MTP-Einstellungen.
func (a *app) ownForm(adb bool) bool {
	c := a.cfg
	c.fixMtp()
	for _, t := range c.MtpTest {
		if t.Use {
			c.MtpFiles = max(t.Files, 1)
		}
	}
	files := c.MtpFiles
	fs := []field{{"Dateien gleichzeitig", func() string { return filesText(c.MtpFiles) }, func(d int) { c.MtpFiles = stepIn(fileSteps, c.MtpFiles, d) },
		"So viele Dateien gibt Medusa auf einmal in Auftrag, 1 bis 300. Zahl eintippen oder Pfeile. 1 ist am sichersten, mehr ist bei vielen kleinen Dateien schneller."}}
	pause := func() string {
		if !c.NoMtpWait || c.MtpDelay == 0 {
			return "keine"
		}
		return fmt.Sprintf("%d ms", c.MtpDelay)
	}
	set := func(v int) {
		if c.MtpDelay = min(max(v, 0), 50); c.MtpDelay > 0 {
			c.NoMtpWait = true
		}
	}
	info := []string{"Deine Werte für das Kopieren vom Handy"}
	if adb {
		info = append(info, "Abgewartet wird bei USB-Debugging immer von selbst.")
	} else {
		fs = append(fs, field{"Auf nächste Datei warten", func() string {
			if c.NoMtpWait {
				return "nein"
			}
			return "ja"
		}, func(int) { c.NoMtpWait = !c.NoMtpWait }, "ja = Windows bekommt den nächsten Auftrag erst, wenn der vorige sicher erledigt ist. nein = etwas schneller.\n⚠ Bei nein kann sich Windows an schwachen Handys verschlucken und hängen bleiben."})
	}
	fs = append(fs, field{"Zeitliche Verzögerung", pause, func(d int) {
		if !c.NoMtpWait {
			c.MtpDelay = 0
		}
		set(stepIn(delaySteps, c.MtpDelay, d))
	}, "Pause zwischen zwei Dateien oder Portionen, 1 bis 50 ms. Sie gilt nur ohne Abwarten und schaltet es aus, bei MTP und bei USB-Debugging."})
	a.formNum = map[string]func(int){
		fs[0].label:         func(v int) { c.MtpFiles = min(max(v, 1), mtpMaxFiles) },
		fs[len(fs)-1].label: set,
	}
	ok := a.form("Meine Einstellung", info, fs, "weiter")
	a.formNum = nil
	if ok {
		c.fixMtp()
		a.cfg.NoMtpWait, a.cfg.MtpDelay = c.NoMtpWait, c.MtpDelay
		if c.MtpFiles != files || files != a.cfg.MtpFiles {
			a.cfg.mtpFilesSet(c.MtpFiles)
		}
		a.cfg.save()
	}
	return ok
}

// tuneForm: Was darf der Test ausprobieren? Die Wahl bleibt gemerkt.
func (a *app) tuneForm(adb bool) bool {
	off := maps.Clone(a.cfg.TuneSkip)
	if off == nil {
		off = map[string]bool{}
	}
	noKick := a.cfg.NoAdbKick
	sw := func(label, id, yes, no, help string) field {
		return field{label, func() string {
			if off[id] {
				return no
			}
			return yes
		}, func(int) { off[id] = !off[id] }, help}
	}
	fs := []field{
		sw("Kleine Dateien, 1–200 KB", "small", "testen", "nicht testen", "Viele kleine Dateien: Hier entscheidet die Zeit zwischen den Dateien."),
		sw("Große Dateien, um 40 MB", "big", "testen", "nicht testen", "Große Dateien: Hier entscheidet die Leitung."),
		sw("Mehrere Dateien auf einmal", "many", "testen, bis 300", "nein, immer nur 1", "testen = 1, 10, 50, 100, 200 und 300 auf einmal (große: 1 und 3). nein = immer eine nach der anderen."),
		sw("Zeitliche Verzögerung", "delay", "testen: 1, 2, 5, 10 ms", "nein, keine Pause", "Pause zwischen zwei Dateien oder Portionen. Gewählt wird sie nur, wenn es damit wirklich schneller geht."),
	}
	info := []string{"Was darf der Test ausprobieren?", "Umschalten mit Pfeil links/rechts, Leertaste oder Klick"}
	if adb {
		info = append(info, "", "Abgewartet wird bei USB-Debugging immer von selbst.")
		fs = append(fs, kickField(&noKick))
	} else {
		fs = append(fs, sw("Auf nächste Datei warten", "wait", "testen: mit und ohne", "ohne Abwarten", "Kopiervorgang abwarten: Windows bekommt den nächsten Auftrag erst, wenn der vorige sicher erledigt ist."))
	}
	for {
		if !a.form("Geschwindigkeit individuell ermitteln", info, fs, "Test starten") {
			return false
		}
		if !off["small"] || !off["big"] {
			break
		}
		a.message("Geschwindigkeit individuell ermitteln", "Bitte kleine oder große Dateien zum Testen auswählen.")
	}
	a.cfg.TuneSkip, a.cfg.NoAdbKick = off, noKick
	a.cfg.save()
	return true
}

// tuneSteps: die erlaubten Zahlen und Pausen (-1 = abwarten).
func (c *config) tuneSteps(adb, big bool) (nums, delays []int) {
	if c.TuneSkip["small"] && !big || c.TuneSkip["big"] && big {
		return nil, nil
	}
	nums = []int{1, 10, 50, 100, 200, 300}
	if big {
		nums = []int{1, 3}
	}
	if c.TuneSkip["many"] {
		nums = nums[:1]
	}
	if !adb && !c.TuneSkip["wait"] {
		delays = append(delays, -1)
	}
	delays = append(delays, 0)
	if !c.TuneSkip["delay"] && !big {
		delays = append(delays, 1, 2, 5, 10)
	}
	if len(delays) == 1 { // nichts zu vergleichen
		delays = nil
	}
	return nums, delays
}

// tuneAsk misst, zeigt alle Werte und fragt, womit kopiert wird. ok = false: abgebrochen.
func (a *app) tuneAsk(path, dst string) (t *phoneTune, ok bool) {
	const title = "Geschwindigkeit individuell ermitteln"
	if !a.tuneForm(adbIsPath(path)) {
		return nil, false
	}
	if !adbIsPath(path) {
		a.usbStandardTip(mtpDeviceName(path))
	}
	os.MkdirAll(lp(dst), 0o777)
	if old, _ := filepath.Glob(filepath.Join(dst, tuneTmp+"*")); len(old) > 0 { // Rest eines abgebrochenen Tests
		for _, o := range old {
			os.RemoveAll(lp(o))
		}
	}
	if !a.defenderAsk(true) {
		return nil, false
	}
	guard := a.defenderOff(dst) // wie beim Kopieren, sonst misst der Test Defender
	defer guard()
	cpu := startCPU(nil)
	defer cpu.close()
	tmp, err := os.MkdirTemp(dst, tuneTmp+"*")
	var all []tuneStore // je Speicher eigene Werte
	name, how := "", "MTP"
	if err == nil {
		if free, _ := freeSpace(dst); free < 3<<30 {
			err = errors.New("Am Ziel sind weniger als 3 GB frei, zu wenig für den Test.")
		} else if adbIsPath(path) {
			name = adbModel(adbSerial(path))
			how = "USB-Debugging"
			for _, st := range tuneStores(adbSerial(path), adbUnixPath(path)) {
				x := tuneStore{st: st, key: adbKey(adbSerial(path), st.path)}
				if x.r, err = a.tuneAdb(adbSerial(path), name, tmp, st); err == errCancelled {
					break
				}
				if err != nil {
					devLog("Tempo-Ermittlung %s, %s: %v", name, st.name, err)
				}
				all = append(all, x)
			}
			if len(all) > 1 && err != errCancelled { // ein Speicher ohne Werte verdirbt die anderen nicht
				err = nil
			}
		} else {
			name = mtpDeviceName(path)
			x := tuneStore{key: tuneKey(path)}
			x.r, err = a.tuneMtp(name, tmp)
			all = append(all, x)
		}
		for i := 0; i < 5 && os.RemoveAll(lp(tmp)) != nil; i++ {
			time.Sleep(300 * time.Millisecond)
		}
	}
	cpu.close()
	guard()
	if err == errCancelled {
		return nil, false
	}
	ok = false
	for _, x := range all {
		ok = ok || x.r.any()
	}
	if err == nil && !ok {
		err = errAdbFew
	}
	if err != nil {
		devLog("Tempo-Ermittlung %s: %v", name, err)
		return nil, a.choose(title, "Der Test ließ sich nicht durchführen.\n\n"+err.Error()+"\n\nMit deiner Einstellung kopieren?", false, "Kopieren", "Abbrechen") == 0
	}
	text := tuneText(all) + strings.Replace(cpu.text(), "\n\n", "\n", 1)
	file := filepath.Join(appDir(), "tempo-test.txt")
	if f, e := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); e == nil {
		f.WriteString(strings.ReplaceAll(fmt.Sprintf("=== %s  %s, %s, Ziel %s\n%s\n\n", time.Now().Format("02.01.2006 15:04"), name, how, dst, text), "\n", "\r\n"))
		f.Close()
	}
	if a.cfg.Tune == nil {
		a.cfg.Tune = map[string]phoneTune{}
	}
	var first *phoneTune
	for i := range all {
		if x := &all[i]; x.r.any() {
			x.r.tune.Date = time.Now().Format("02.01.2006")
			a.cfg.Tune[x.key] = x.r.tune
			if first == nil {
				first = &x.r.tune
			}
		}
	}
	n := 1
	for ok := false; n == 1 && !ok; ok = n != 1 || a.ownForm(adbIsPath(path)) { // „Meine Einstellung“ fragt nach den Werten
		n = a.choose(name+", "+how, text+"\n\nLeerlauf = Zeit je Datei, in der nichts übertragen wird.\nGespeichert in tempo-test.txt. Womit kopieren?", false, "Optimale Werte", "Meine Einstellung", "Abbrechen")
	}
	if n < 2 { // „Abbrechen“ ändert nichts an der Vorauswahl
		a.cfg.TuneUse = n == 0
	}
	a.cfg.save()
	switch n {
	case 0:
		return first, true
	case 1:
		return nil, true
	}
	return nil, false
}

// ---- USB-Debugging ----

// tunePick: kleine Dateien gemischt, große möglichst nah an 40 MB. Gleiche Namen
// bleiben draußen, alle landen in einem Ordner.
func tunePick(files []adbFile) (small, big []adbFile) {
	seen := map[string]bool{}
	for _, f := range files {
		b := gopath.Base(f.remote)
		if k := strings.ToLower(b); safeName(b) == b && !seen[k] {
			seen[k] = true
			switch {
			case f.size >= tuneLo && f.size <= tuneHi:
				small = append(small, f)
			case f.size >= 25<<20 && f.size <= 200<<20:
				big = append(big, f)
			}
		}
	}
	// Jeder Test nimmt andere Dateien: Die vom letzten Mal hätte das Handy noch im
	// Arbeitsspeicher, das ergäbe viel zu hohe Werte.
	rand.Shuffle(len(small), func(i, j int) { small[i], small[j] = small[j], small[i] })
	rand.Shuffle(len(big), func(i, j int) { big[i], big[j] = big[j], big[i] })
	off := func(f adbFile) int64 { return max(f.size-tuneBig, tuneBig-f.size) / (30 << 20) }
	slices.SortStableFunc(big, func(x, y adbFile) int { return int(min(max(off(x)-off(y), -1), 1)) })
	return small[:min(len(small), 8000)], big[:min(len(big), 12)]
}

// adbStoreOf: der Speicher, in dem unix liegt. Gemessen wird dort, wo auch kopiert wird.
func adbStoreOf(unix string) string {
	if k := strings.Fields(adbKey("x", unix)); len(k) == 3 {
		return "/storage/" + k[2]
	}
	return "/sdcard"
}

// tuneStore: Messung für einen Speicher des Handys.
type tuneStore struct {
	st  adbStorage
	key string
	r   tuneResult
}

func (r tuneResult) any() bool { return len(r.small) > 0 || len(r.big) > 0 }

// tuneText: alle Werte, bei mehreren Speichern jeder für sich.
func tuneText(all []tuneStore) string {
	var out []string
	for _, x := range all {
		if len(all) > 1 {
			out = append(out, "══ "+x.st.name+" ══")
		}
		out = append(append(out, x.r.lines()...), "")
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// tuneStores: Was wird gemessen? Im Stammverzeichnis jeder Speicher einzeln.
func tuneStores(serial, unix string) []adbStorage {
	if unix == "" || unix == "/" {
		return adbRoots(serial)
	}
	u := adbStoreOf(unix)
	return []adbStorage{{adbLocalName(u), u}}
}

// jobTune: die Werte für einen Speicher, wenn mehrere auf einmal kopiert werden.
// tune nil = überall „meine Einstellung“.
func (a *app) jobTune(serial, unix string, many bool, tune *phoneTune) *phoneTune {
	if tune == nil || !many {
		return tune
	}
	if t, ok := a.cfg.Tune[adbKey(serial, unix)]; ok {
		return &t
	}
	return nil // dieser Speicher ist nicht gemessen
}

func (a *app) tuneAdb(serial, name, tmp string, st adbStorage) (r tuneResult, err error) {
	r.adb = true
	own := a.cfg.tuneOwnSet(name)
	if own.Wait {
		own.Delay = 0
	}
	own.Wait = false
	r.tune.Small, r.tune.Big = own, own
	adbCopying.Store(true)
	defer adbCopying.Store(false)
	store := st.path
	title := "Geschwindigkeit ermitteln: " + name + ", " + st.name
	err = a.busyLive("⚠ Handy eingeschaltet lassen und nur abziehen, wenn Medusa darum bittet!", "", 78, 12, nil, func(stop func() bool, show func(string, []string)) error {
		var files, small, big []adbFile
		back := func() error {
			say := func(s string) {
				l := r.lines()
				show(title, append([]string{"► " + s, ""}, l[:min(max(len(l)-3, 0), 10)]...))
			}
			if e := adbBack(serial, stop, say, func(s string) { show(title, tuneReplug(s)) }); e != nil {
				return e
			}
			return tuneCalm(stop, say)
		}
		for _, d := range []string{"DCIM", "Android/media/com.whatsapp/WhatsApp/Media", "WhatsApp/Media", "Pictures", "Movies", "Music", "Download", "Documents", "Telegram"} {
			if stop() {
				return errCancelled
			}
			show(title, []string{"Passende Dateien werden gesucht: " + d, "", fmt.Sprintf("Bisher %d kleine und %d große", len(small), len(big))})
			fs, e := adbTree(serial, store+"/"+d, tmp)
			if e != nil && !adbAlive(serial) {
				if e = back(); e != nil {
					return e
				}
				fs, _ = adbTree(serial, store+"/"+d, tmp)
			}
			files = append(files, fs...)
			if small, big = tunePick(files); len(small) >= 4000 && len(big) >= 6 {
				break
			}
		}
		devLog("Tempo-Ermittlung %s%s: %d kleine, %d große Dateien", serial, store, len(small), len(big))
		at, kicked := map[bool]int{}, false
		var link adbSync // derselbe Weg wie beim Kopieren
		var came atomic.Int64
		defer link.close()
		// measure kopiert, bis die Zeit um ist. Jede Messung nimmt andere Dateien,
		// solange der Vorrat reicht: Schon gelesene hätte das Handy im Speicher.
		measure := func(pool []adbFile, isBig bool, n, delay int) (l phoneLevel, err error) {
			l.n, l.delay = n, delay
			dir, e := os.MkdirTemp(tmp, "")
			if e != nil {
				return l, e
			}
			defer os.RemoveAll(lp(dir))
			var fs []adbFile
			for range min(len(pool), max(3000, n)) {
				f := pool[at[isBig]%len(pool)]
				at[isBig]++
				f.local = filepath.Join(dir, gopath.Base(f.remote))
				fs = append(fs, f)
			}
			used := 0
			t0 := time.Now()
			for _, b := range adbBatches(fs, func(adbFile) int { return n }) {
				args := []string{"-s", serial, "pull", "-a"}
				for _, f := range b {
					args = append(args, f.remote)
				}
				if to := dir; len(b) == 1 {
					args = append(args, b[0].local)
				} else {
					args = append(args, to)
				}
				from := time.Now()
				seen := came.Load()
				halt := func() bool {
					if c := came.Load(); c != seen { // es geht voran
						seen, from = c, time.Now()
					}
					return stop() || time.Since(from) > tuneHang
				}
				direct, e := link.pull(serial, b, halt, &came, nil)
				for direct && e != nil && link.fail > 0 && !stop() { // kam gar nicht erst zustande
					time.Sleep(300 * time.Millisecond)
					direct, e = link.pull(serial, b, halt, &came, nil)
				}
				if !direct {
					e = a.streamCmdPid(halt, func(string) {}, nil, adbBin(), args...)
				}
				if stop() {
					return l, errCancelled
				}
				if x := (errDisk{}); errors.As(e, &x) {
					return l, fmt.Errorf("Das Ziel lässt sich nicht beschreiben:\n%w", x.error)
				}
				// Beim direkten Weg heißt jeder Fehler: Die Verbindung riss ab. Das zählt
				// auch dann, wenn das Handy gleich wieder da ist.
				l.hung = time.Since(from) > tuneHang || e != nil && (direct || !adbAlive(serial))
				if used += len(b); l.hung {
					devLog("Tempo-Ermittlung: %d auf einmal ging schief: %v", n, e)
				}
				time.Sleep(time.Duration(delay) * time.Millisecond)
				l.took = time.Since(t0)
				if l.hung || l.took > tuneTime {
					break
				}
			}
			at[isBig] += used - len(fs) // nur Verbrauchtes überspringen
			for _, f := range fs[:used] {
				l.want++
				if st, e := os.Stat(lp(f.local)); e == nil && st.Size() == f.size {
					l.got++
					l.bytes += f.size
				}
			}
			if !l.hung && l.got*10 >= l.want*9 { // einzelne gesperrte Dateien sind kein Problem
				l.want = l.got
			}
			devLog("Tempo-Ermittlung: %+v", l)
			return l, nil
		}
		run := func(pool []adbFile, isBig bool, nums, delays []int, set *tuneSet, rows, pauses *[]phoneLevel) error {
			step := func(n, d int, to *[]phoneLevel) (ok bool, err error) {
				l := slices.Clone(r.lines())
				what := "Kleine Dateien"
				if isBig {
					what = "Große Dateien"
				}
				l = append([]string{fmt.Sprintf("► %s: %d auf einmal, Pause %d ms", what, n, d), ""}, l[:max(len(l)-3, 0)]...)
				show(title, l[:min(len(l), 12)])
				x, e := measure(pool, isBig, n, d)
				if e == nil && isBig && x.ok() && x.speed() < slowRate && !kicked && !a.cfg.NoAdbKick {
					kicked = true // schon beim Messen eingebrochen: einmal neu starten und nachmessen
					show(title, []string{"► Nur " + mbs(x.speed()) + ", USB-Verbindung wird neu gestartet ..."})
					link.close()
					adbKick(serial)
					for t0 := time.Now(); time.Since(t0) < 20*time.Second && !adbAlive(serial) && !stop(); {
						time.Sleep(300 * time.Millisecond)
					}
					if !adbAlive(serial) {
						if e = back(); e != nil {
							return false, e
						}
					}
					var y phoneLevel
					if y, e = measure(pool, isBig, n, d); e == nil && y.ok() {
						devLog("Tempo-Ermittlung: USB-Neustart, vorher %s, jetzt %s", mbs(x.speed()), mbs(y.speed()))
						r.kick = "USB-Neustart beim Messen: vorher " + mbs(x.speed()) + ", danach " + mbs(y.speed())
						x = y
					}
				}
				if e == nil {
					*to = tunePut(*to, x)
					if x.hung {
						link.close()
						e = back()
					}
				}
				return x.ok(), e
			}
			for len(nums) > 0 && nums[len(nums)-1] > len(pool) {
				nums = nums[:len(nums)-1]
			}
			if e := tuneClimb(nums, func(n int) (bool, error) { return step(n, 0, rows) }); e != nil {
				return e
			}
			n := tuneFiles(*rows, isBig)
			if n == 0 {
				return nil
			}
			for len(delays) > 0 {
				*pauses = nil
				for _, d := range delays {
					if _, e := step(n, d, pauses); e != nil {
						return e
					}
					if tuneBad(*pauses) >= tuneBadMax {
						break
					}
				}
				less := tuneLess(*rows, n)
				if tuneBad(*pauses) < tuneBadMax || less == 0 {
					break
				}
				n = less
			}
			*set = tuneSet{Files: n}
			*set = tuneDelay(*pauses, *set, isBig)
			return nil
		}
		if nums, delays := a.cfg.tuneSteps(true, true); len(big) >= 2 && nums != nil {
			if e := run(big, true, nums, delays, &r.tune.Big, &r.big, &r.bigD); e != nil {
				return e
			}
		}
		if nums, delays := a.cfg.tuneSteps(true, false); len(small) >= 20 && nums != nil {
			return run(small, false, nums, delays, &r.tune.Small, &r.small, &r.smallD)
		}
		return nil
	})
	return r, err
}

// ---- MTP ----

func (a *app) tuneMtp(dev, tmp string) (r tuneResult, err error) {
	own := a.cfg.tuneOwnSet(dev)
	r.tune.Small, r.tune.Big = own, own
	defer func() {
		mtpForget(dev)
		a.applyMtpFresh()
	}()
	small := phoneTestOpt{title: "Kleine Dateien: ", dir: tmp, lo: tuneLo, hi: tuneHi, need: 300, scan: 3000, per: 40, least: 10,
		dirs: []string{"Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Images", "Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Stickers", "WhatsApp/Media/WhatsApp Images",
			"WhatsApp/Media/WhatsApp Stickers", "Pictures", "Download", "DCIM/Screenshots", "Pictures/Screenshots", "DCIM/Camera", "Documents"}}
	big := phoneTestOpt{title: "Große Dateien: ", dir: tmp, lo: 25 << 20, hi: 200 << 20, need: 6, scan: 1500, per: 3, least: 2,
		dirs: []string{"DCIM/Camera", "Movies", "Download", "Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Video", "DCIM/100ANDRO", "Pictures"}}
	run := func(o phoneTestOpt, isBig bool, set *tuneSet, rows, pauses *[]phoneLevel) error {
		nums, delays := a.cfg.tuneSteps(false, isBig)
		if nums == nil {
			return nil
		}
		for _, n := range nums {
			o.levels = append(o.levels, fmt.Sprintf("%d:0", n))
		}
		l, few, e := a.phoneTestRun(dev, o)
		if e == errCancelled || e != nil && len(l) == 0 && !few {
			return e
		}
		*rows = l
		n := tuneFiles(l, isBig)
		if n == 0 {
			return nil
		}
		*set = tuneSet{Files: n}
		if delays == nil {
			return nil
		}
		o.title, o.rest = o.title+"Pausen, ", true
		for {
			o.levels = nil
			for _, d := range delays {
				o.levels = append(o.levels, fmt.Sprintf("%d:%d", n, d))
			}
			if l, _, e = a.phoneTestRun(dev, o); e == errCancelled {
				return e
			}
			less := tuneLess(*rows, n)
			if tuneBad(l) < tuneBadMax || less == 0 {
				break
			}
			n = less // zu wacklig: mit weniger Dateien auf einmal
			set.Files = n
		}
		*pauses = l
		*set = tuneDelay(l, *set, isBig)
		return nil
	}
	if err = run(big, true, &r.tune.Big, &r.big, &r.bigD); err == nil {
		err = run(small, false, &r.tune.Small, &r.small, &r.smallD)
	}
	return r, err
}
