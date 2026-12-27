package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Selbsttest: Wie viele Dateien gleichzeitig verträgt dieses Handy? Nach dem
// Anstecken fragt Medusa, ob er laufen soll. Kopiert werden ein paar Dutzend kleine
// Dateien in einen Wegwerf-Ordner, auf demselben Weg wie beim echten Kopieren.
// Stürzt die Verbindung dabei ab oder hängt sie, startet Medusa das Handy neu und
// macht mit der besten Zahl davor eine Gegenprobe.
// Ob das Ergebnis gilt, entscheidet immer der Benutzer.

type phoneTest struct {
	Files int     // ermittelte Zahl
	Use   bool    // übernommen (sonst gilt die eigene Einstellung)
	Rate  float64 // schnellstes Lesen (Bytes/s), 0 = älterer Test
	Date  string
}

const (
	phoneHang = 20 * time.Second // mindestens so lange keine neue Datei: Windows hängt
	phoneMax  = 4 * time.Minute  // ganzer Test
)

type phoneLevel struct {
	n, want, got int // Dateien gleichzeitig, davon soll und ist
	took         time.Duration
	hung         bool // hing oder die Verbindung stürzte ab
	bytes        int64
	delay        int // Pause in ms, -1 = Kopiervorgang abwarten
}

// phoneTestOpt: womit und was gemessen wird.
type phoneTestOpt struct {
	rest         bool // nach einem Hänger mit der nächsten Stufe weiter (Pausen)
	title        string
	dir          string // Wegwerf-Ordner hier anlegen, "" = Temp-Ordner von Windows
	lo, hi       int64  // Dateigröße
	need, scan   int    // so viele Dateien reichen; je Ordner höchstens so viele ansehen
	per, least   int    // Dateien je Messung (0 = nach Stufe); weniger als least: kein Test
	levels, dirs []string
}

var phoneTestStd = phoneTestOpt{title: "Selbsttest: ", lo: 1, hi: 4<<20 - 1, need: 60, scan: 400, least: 10,
	levels: []string{"1:0", "5:0", "10:0", "20:0", "40:0", "60:0"},
	dirs: []string{"DCIM/Camera", "DCIM/Screenshots", "Pictures/Screenshots", "DCIM/100ANDRO", "Pictures", "Download",
		"Android/media/com.whatsapp/WhatsApp/Media/WhatsApp Images", "WhatsApp/Media/WhatsApp Images", "Documents", "Music"}}

func (o phoneTestOpt) vars(levels []string) string {
	q := func(l []string) string {
		var s []string
		for _, x := range l {
			s = append(s, psQuote(x))
		}
		return "@(" + strings.Join(s, ",") + ")"
	}
	return fmt.Sprintf("$levels=%s\n$from=%s\n$lo=%d; $hi=%d; $need=%d; $scan=%d; $per=%d; $least=%d\n", q(levels), q(o.dirs), o.lo, o.hi, o.need, o.scan, o.per, o.least)
}

func (l phoneLevel) ok() bool { return !l.hung && l.want > 0 && l.got >= l.want && l.took > 0 }

func (l phoneLevel) rate() float64 {
	if l.took <= 0 {
		return 0
	}
	return float64(l.got) / l.took.Seconds()
}

// phoneBest: die kleinste Zahl, die fast so schnell ist wie die beste. Ab der
// ersten Stufe mit Problemen zählt nichts mehr.
func phoneBest(l []phoneLevel) (n int) {
	top := 0.0
	for _, x := range l {
		if !x.ok() {
			break
		}
		top = max(top, x.rate())
	}
	for _, x := range l {
		if !x.ok() {
			break
		}
		if x.rate() >= top*0.9 {
			return x.n
		}
	}
	return 0
}

// mtpFilesFor: so viele Dateien gleichzeitig bei diesem Handy.
func (c *config) mtpFilesFor(dev string) int {
	if t := c.MtpTest[dev]; t.Use && t.Files > 0 {
		return min(t.Files, mtpMaxFiles)
	}
	return min(max(c.MtpFiles, 1), mtpMaxFiles)
}

// mtpFilesSet: eigene Einstellung. Sie gilt dann für alle Handys.
func (c *config) mtpFilesSet(n int) {
	c.MtpFiles = n
	for k, t := range c.MtpTest {
		t.Use = false
		c.MtpTest[k] = t
	}
}

const psPhoneTest = `function Sub($g,$rel){ foreach($s in $rel.Split('/')){ $n=$null; foreach($i in $g.Items()){ if($i.Name -eq $s){ $n=$i.GetFolder; break } }; if($n -eq $null){ return $null }; $g=$n }; return $g }
$best=$null; $bn=[Collections.ArrayList]@()
foreach($st in @($f.Items())){
 if(-not $st.IsFolder){ continue }; $sf=$st.GetFolder
 foreach($rel in $from){
  $g=Sub $sf $rel; if($g -eq $null){ continue }
  Write-Output ("P " + (B64 $rel))
  $l=[Collections.ArrayList]@(); $seen=0
  foreach($c in $g.Items()){
   $seen++; if($seen -gt $scan -or $l.Count -ge 2*$need){ break }
   if($c.IsFolder -or $c.Name.Contains(';')){ continue }
   $z=[int64]$c.ExtendedProperty('System.Size'); if($z -ge $lo -and $z -le $hi){ [void]$l.Add($c) }
   if($seen % 20 -eq 0){ Write-Output ("P " + (B64 $rel)) }
  }
  if($l.Count -gt $bn.Count){ $best=$g; $bn=$l }
  if($bn.Count -ge $need){ break }
 }
 if($bn.Count -ge $need){ break }
}
if($bn.Count -lt $least){ Write-Output ("N " + $bn.Count); exit 0 }
$k=0
foreach($lv in $levels){
 $n=[int]$lv.Split(':')[0]; $dl=[int]$lv.Split(':')[1]; $wait=($dl -lt 0); $delay=[Math]::Max($dl,0)
 if($n -gt $bn.Count){ break }
 $cnt=[Math]::Min([Math]::Max($n,[Math]::Min($n*2,40)),$bn.Count); if($n -eq 1){ $cnt=10 }
 if($per){ $cnt=[Math]::Min([Math]::Max($n,$per),$bn.Count) }
 $cnt-=$cnt % $n
 $dir=Join-Path $tmp ([string]$n+'-'+$dl); [void][IO.Directory]::CreateDirectory($dir)
 $script:base=$n; $script:max=$n; $script:nospec=$false; $script:nobatch=$false; $script:badall=0
 Write-Output ("L " + $n + " " + $cnt + " " + (B64 $dir) + " " + $dl)
 for($i=0; $i -lt $cnt; $i+=$n){
  $pp=[Collections.ArrayList]@(); $nn=[Collections.ArrayList]@()
  for($j=0; $j -lt $n; $j++){ $c=$bn[$k % $bn.Count]; $k++; $p=Join-Path $dir $c.Name; if($n -eq 1){ CopyTree $c $p } else { [void]$pp.Add($p); [void]$nn.Add([string]$c.Name) } }
  if($n -gt 1){ CopyBatch $best $dir $pp ($nn -join ';') }
  if($script:nospec -or $script:nobatch){ break }
 }
 Write-Output ("Q " + $n)
 if($script:nospec -or $script:nobatch){ break }
}
`

// after: die Stufen nach der letzten, die gemessen wurde.
func (o phoneTestOpt) after(done []phoneLevel) []string {
	at := 0
	for i, s := range o.levels {
		for _, x := range done {
			if s == fmt.Sprintf("%d:%d", x.n, x.delay) {
				at = i + 1
			}
		}
	}
	return o.levels[at:]
}

// phoneTestRun führt den Test aus. few: nicht genug Dateien zum Testen gefunden.
func (a *app) phoneTestRun(dev string, o phoneTestOpt) (levels []phoneLevel, few bool, err error) {
	guard := a.defenderOff(o.dir) // wie beim Kopieren, sonst misst der Test Defender
	defer guard()
	tmp, err := os.MkdirTemp(o.dir, "medusa-selbsttest-*")
	if err != nil {
		return nil, false, err
	}
	defer func() {
		for i := 0; i < 5 && os.RemoveAll(tmp) != nil; i++ {
			time.Sleep(300 * time.Millisecond)
		}
	}()
	set := a.cfg
	set.fixMtp()
	resp := time.Duration(set.MtpResp) * time.Second
	mtpCopying.Store(true)
	defer mtpCopying.Store(false)
	err = a.busyLive("⚠ Handy bitte entsperrt lassen und jetzt nicht im Explorer öffnen!", "   (dann gilt weiter deine Einstellung)", 78, 12, nil,
		func(stop func() bool, show func(string, []string)) error {
			var mu sync.Mutex
			state, act, t0 := "sucht passende Dateien auf dem Handy ...", time.Now(), time.Now()
			var cur *phoneLevel
			var from time.Time
			dir, seen := "", 0
			hung, late, pick := false, false, false
			view := func() {
				l := []string{"Wie viele Dateien gleichzeitig verträgt „" + dev + "“ ohne Probleme?", ""}
				for _, x := range levels {
					l = append(l, x.text())
				}
				if pick {
					l = append(l, usbPickLine)
				}
				show(o.title+dev, append(l, "► "+state))
			}
			halt := func() bool { // wird alle 200 ms gefragt
				mu.Lock()
				defer mu.Unlock()
				if dir != "" {
					if es, _ := os.ReadDir(lp(dir)); len(es) != seen {
						seen, act = len(es), time.Now()
					}
				}
				wait := max(phoneHang, resp/2)
				if cur == nil {
					wait = max(3*phoneHang, resp) // Ordner einlesen darf dauern
				}
				if o.dir != "" { // Tempo-Ermittlung: nicht minutenlang auf ein totes Handy warten
					wait = 3 * phoneHang
				}
				hung = hung || time.Since(act) > wait
				late = late || time.Since(t0) > phoneMax
				if cur != nil {
					state = fmt.Sprintf("%d gleichzeitig: %d von %d Dateien da", cur.n, seen, cur.want)
				}
				view()
				return hung || late || stop()
			}
			add := func(x phoneLevel) { // eine Gegenprobe ersetzt das frühere Ergebnis
				devLog("Selbsttest %s: %s", dev, x.text())
				for i := range levels {
					if levels[i].n == x.n && levels[i].delay == x.delay {
						if levels[i].ok() && !x.ok() {
							levels[i] = x
						}
						return
					}
				}
				levels = append(levels, x)
			}
			line := func(s string) {
				mu.Lock()
				defer mu.Unlock()
				f := strings.Fields(s)
				if len(f) < 2 {
					return
				}
				act = time.Now()
				n, _ := strconv.Atoi(f[1])
				switch f[0] {
				case "N":
					few = true
				case "L":
					if len(f) > 3 {
						cur = &phoneLevel{n: n}
						cur.want, _ = strconv.Atoi(f[2])
						if len(f) > 4 {
							cur.delay, _ = strconv.Atoi(f[4])
						}
						dir, seen, from = unB64(f[3]), 0, act
					}
				case "D", "T":
					if cur != nil {
						cur.got++
					}
				case "Q":
					if cur != nil {
						cur.took, cur.bytes = act.Sub(from), dirBytes(dir)
						add(*cur)
						cur, dir = nil, ""
					}
				}
			}
			again := false // der erste Versuch kam gar nicht bis zu einem Ergebnis
			// run testet diese Stufen. crash: es hing, oder die Verbindung war weg.
			run := func(nums []string) (crash bool, err error) {
				hung, late, cur, dir, act = false, false, nil, "", time.Now()
				sub, err := os.MkdirTemp(tmp, "")
				if err != nil {
					return false, err
				}
				script := "$tmp=" + psQuote(sub) + "\n" + o.vars(nums) + psHead() + psNavigate(dev, nil) + mtpCopyTreeFunc() + psPhoneTest
				err = a.streamCmdPid(halt, line, nil, psExe(), append(psArgs(), script)...)
				if stop() {
					return false, errCancelled
				}
				if late && !hung {
					cur, err = nil, nil // Zeit um: Fertiges zählt
					return false, nil
				}
				if cur == nil && !hung && err == nil && mtpDeviceAlive(dev) {
					return false, nil
				}
				if cur != nil {
					cur.hung, cur.took = true, time.Since(from)
					add(*cur)
					cur = nil
				} else if (few || len(levels) == 0) && !(o.dir != "" && !few && !again && (hung || !mtpDeviceAlive(dev))) {
					return false, err // kam gar nicht erst zum Kopieren
				}
				return true, nil
			}
			nums := o.levels
			for try := 0; try < max(4, len(o.levels)+2); try++ {
				crash, e := run(nums)
				if e != nil || !crash {
					return e
				}
				devLog("Selbsttest %s: Verbindung hängt oder ist abgestürzt, Handy wird neu gestartet", dev)
				r := newMtpRun("Selbsttest", dev)
				r.mon.loss = 75 // auch hier alle 30 s ein neuer Versuch, bis es wieder da ist
				if _, e = a.usbResetFlow(r, stop, func(s string) {
					if r.halt {
						show(o.title+dev, tuneReplug(s))
						return
					}
					state, pick = "Zu viel für das Handy. "+s, r.pick
					view()
				}); e != nil {
					return e
				}
				pick = false
				if o.dir != "" {
					if e = tuneCalm(stop, func(s string) { state = s; view() }); e != nil {
						return e
					}
				}
				if o.rest { // die nächste Pause ausprobieren
					if nums = o.after(levels); len(nums) == 0 || tuneBad(levels) >= tuneBadMax {
						return nil
					}
					state, t0 = "geht weiter ...", time.Now()
					view()
					continue
				}
				best := phoneBest(levels)
				if o.dir != "" { // Tempo-Ermittlung: genau eine Stufe tiefer, bis eine hält
					best = 0
					for _, x := range levels {
						if !x.ok() {
							break
						}
						best = x.n
					}
				}
				if best == 0 {
					if o.dir == "" || again {
						return nil
					}
					if nums = o.levels; len(levels) > 1 { // selbst die kleinste hält nicht mehr: nur die noch einmal
						nums = o.levels[:1]
					}
					again, levels, t0 = true, nil, time.Now()
					state = "noch ein Versuch ..."
					view()
					continue
				}
				state = "Handy wieder da, Gegenprobe ..."
				for _, x := range levels {
					if x.n == best && x.ok() {
						nums = []string{fmt.Sprintf("%d:%d", x.n, x.delay)}
						break
					}
				}
				t0 = time.Now()
				view()
			}
			return nil
		})
	return levels, few, err
}

func (l phoneLevel) text() string {
	s := fmt.Sprintf("%3d gleichzeitig:  ", l.n)
	if l.delay != 0 {
		s = fmt.Sprintf("%3d, %s:  ", l.n, tuneDelayName(l.delay))
	}
	switch {
	case l.hung:
		return s + "Verbindung stürzt ab – zu viel"
	case !l.ok():
		return s + fmt.Sprintf("Probleme, nur %d von %d Dateien kamen an", l.got, l.want)
	}
	return s + fmt.Sprintf("%s Dateien je Sekunde, %s, ohne Probleme", comma1(l.rate()), mbs(l.speed()))
}

// speed: Bytes/s.
func (l phoneLevel) speed() float64 { return float64(l.bytes) / l.took.Seconds() }

// phoneFastest: das schnellste Lesen aller Stufen ohne Probleme.
func phoneFastest(l []phoneLevel) (r float64) {
	for _, x := range l {
		if x.ok() {
			r = max(r, x.speed())
		}
	}
	return r
}

// dirBytes: Größe der Testdateien am PC.
func dirBytes(dir string) (n int64) {
	es, _ := os.ReadDir(lp(dir))
	for _, e := range es {
		if st, err := os.Stat(lp(filepath.Join(dir, e.Name()))); err == nil {
			n += st.Size()
		}
	}
	return n
}

// batchCrash: Beim echten Kopieren ging die Verbindung mitten in einer Portion
// verloren. Dann gibt Medusa ab jetzt nur noch halb so viele Dateien auf einmal
// und merkt sich das, wenn die Zahl aus dem Selbsttest stammt.
func (a *app) batchCrash(r *mtpRun) {
	if r.bat == nil || r.batSize < 2 {
		return
	}
	old := r.batSize
	r.set(func() { r.batSize /= 2 })
	devLog("Verbindung bei %d Dateien gleichzeitig verloren, ab jetzt höchstens %d", old, r.batSize)
	if t := a.cfg.MtpTest[r.dev]; t.Use && t.Files > r.batSize {
		t.Files = r.batSize
		a.cfg.MtpTest[r.dev] = t
		a.cfg.save()
	}
}

// ---- Auslösen ----

func (a *app) phoneTestMenu() {
	dev := ""
	for _, d := range adbDevices() { // mit USB-Debugging: dort das Tempo messen
		if s := adbSerial(d.root); adbIsStorage(d) && !adbShowMtp.Load() {
			a.adbTestShow(s, adbLabel(s))
			return
		}
	}
	for _, p := range []*panel{a.p[1-a.act], a.p[a.act]} {
		if mtpIsPath(p.path) {
			dev = mtpNow(mtpDeviceName(p.path))
		}
	}
	for _, d := range mtpDevices() {
		if dev == "" {
			dev = mtpDeviceName(d.root)
		}
	}
	if dev == "" {
		a.message("Selbsttest", "Kein Handy-Laufwerk da. Bitte Handy anstecken, entsperren und\n„Dateiübertragung“ wählen.")
		return
	}
	a.phoneTestAsk(dev)
}

func (a *app) phoneTestAsk(dev string) {
	title := "Selbsttest: " + dev
	a.usbStandardTip(dev)
	levels, few, err := a.phoneTestRun(dev, phoneTestStd)
	mtpForget(dev)
	a.applyMtpFresh()
	if err == errCancelled {
		return
	}
	best := phoneBest(levels)
	if best == 0 {
		devLog("Selbsttest %s ohne Ergebnis: %v, zu wenige Dateien: %v", dev, err, few)
		switch {
		case few:
			a.message(title, "Auf dem Handy waren nicht genug kleine Dateien zum Testen zu finden\n(gesucht in Kamera, Bilder, Download, WhatsApp).")
		default:
			a.message(title, "Der Test ließ sich nicht durchführen. Deine Einstellung bleibt:\n"+filesText(a.cfg.mtpFilesFor(dev))+".")
		}
		return
	}
	old := a.cfg.mtpFilesFor(dev)
	text := ""
	for _, l := range levels {
		text += l.text() + "\n"
	}
	text += fmt.Sprintf("\nAutomatisch ermittelt:  %s\nDeine Einstellung:      %s\n", filesText(best), filesText(old)) + previewText(phoneFastest(levels)) + "\n"
	t := phoneTest{Files: best, Use: a.cfg.MtpTest[dev].Use, Rate: phoneFastest(levels), Date: time.Now().Format("02.01.2006")}
	if best == old {
		a.message(title, text+"\nDeine Einstellung passt schon, es bleibt dabei.")
	} else {
		t.Use = a.choose(title, text+"\nErmittelte Einstellung übernehmen oder deine behalten?", false,
			fmt.Sprintf("Übernehmen (%d)", best), fmt.Sprintf("Meine behalten (%d)", old)) == 0
		if !t.Use {
			a.cfg.MtpFiles = old
		}
	}
	if a.cfg.MtpTest == nil {
		a.cfg.MtpTest = map[string]phoneTest{}
	}
	a.cfg.MtpTest[dev] = t
	a.cfg.save()
	devLog("Selbsttest %s: ermittelt %d, bisher %d, übernommen: %v", dev, best, old, t.Use)
}

func filesText(n int) string {
	if n <= 1 {
		return "1 Datei nach der anderen"
	}
	return fmt.Sprintf("%d Dateien gleichzeitig", n)
}

// phoneName: Name des Handys zu einem Laufwerk, das schon Speicher zeigt.
func phoneName(d driveInfo) string {
	if d.kind != "MTP" || len(mtpSegments(d.root)) == 0 || mtpSimOn() {
		return ""
	}
	return filepath.Clean(mtpDeviceName(d.root))
}
