package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/mattn/go-runewidth"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// --- Kopieren vom MTP-Gerät mit Anzeige und USB-Wächter ---
//
// Anzeige: Gesamtmenge aus der Laufwerksinfo des Geräts (belegt/Kapazität),
// kopierte Menge und Tempo gemessen an den Dateien, die auf dem PC ankommen.
//
// USB-Wächter:
// A) Tempo-Richtwert nach 1 min; fällt die ECHTE Übertragung längerfristig auf
//    den eingestellten Verlust (25/50/75 %, Werkseinstellung 75 % Verlust, also
//    ≤25 % vom Richtwert) oder unter eine feste Geschwindigkeit, wird die USB-Verbindung zurückgesetzt und fortgesetzt
//    (Fertiges wird übersprungen). Der Richtwert bleibt über den Reset erhalten:
//    Ist dieselbe Datei danach noch einmal zu langsam, liegt es an der Datei.
// B) Kommen gar keine Daten mehr, wird geprüft, ob das Gerät noch da ist –
//    fehlt es, sauberer Abbruch (ausgesteckt), sonst Reset.
// C) Nach dem Reset wird der Datenmodus sichergestellt (Aufforderung + Merker,
//    der künftige Resets ohne Nachfrage durchlaufen lässt).

const (
	usbBaselineAfter = 60 * time.Second // erst danach den Richtwert festlegen
	usbMaxFile       = 2                // so viele Resets je Datei, dann liegt es an ihr
	usbSlowStart     = 2 << 20          // langsamer in der ersten Minute: einmal Neustart versuchen
	usbBigFile       = 4 << 20
	usbSmall         = 500 << 10       // Ohne Aggressiv: Solange Dateien darunter durchlaufen, zählt die Grenze nicht
	usbSmallAge      = 5 * time.Second // So eine Datei ist aber schnell da. Dauert sie länger, zählt sie doch.
)

var (
	usbStallFile   = 15 * time.Second  // mitten in einer Datei keine Daten mehr: 10 s warten, 5 s Countdown
	usbStallBatch  = 30 * time.Second  // Ordner am Stück: bis die erste Datei auftaucht
	usbStallBlind  = 180 * time.Second // vielleicht verrät das Gerät nur keinen Zwischenstand
	usbStallLong   = 20 * time.Minute  // Gerät verrät sicher keinen Zwischenstand: große Dateien brauchen Zeit
	usbStallFolder = 180 * time.Second // Ordner einlesen darf dauern
	usbStallCheck  = 15 * time.Second  // Größenvergleich einer vorhandenen Datei
)

const ioNoise = 64 << 10 // so viel muss der Kopierprozess mindestens geschrieben haben, damit es als Fortschritt zählt

const usbMaxIdle = 12 // so viele Neustarts hintereinander ohne eine neue Datei: abbrechen

// speedMon misst die ECHTE Übertragungsrate über alle Dateien hinweg.
// Übersprungene Dateien zählen NICHT als Einbruch – sonst würde z. B. eine
// Archiv-Aktualisierung (viele Skips) ständig fälschlich einen Reset auslösen.
type speedMon struct {
	bps      float64
	slow     float64 // sehr träger Mittelwert
	baseline float64
	loss     int           // so viel % Verlust lösen den Reset aus (0 = 75, <0 = nie)
	floor    float64       // > 0: stattdessen feste Grenze in Byte/s
	hold     time.Duration // so lange muss es zu langsam sein (0 = 15 s)

	// Aggressiv: Es zählt jede Datei, auch die kleinsten. Ohne ruht die Messung,
	// solange lauter kleine Dateien durchlaufen (smallFlow).
	hard     bool
	lowFor   time.Duration // schon so lange zu langsam
	more     time.Duration // von Hand verlängert, nur für diesen Countdown
	under    time.Duration // so lange kam kein Messwert mehr über die Grenze
	ran      time.Duration // so lange wurde bisher wirklich übertragen
	hardT    time.Time
	hardXfer int64
}

// rest: gerade nicht beurteilen, der Countdown beginnt von vorn.
func (m *speedMon) rest() { m.hardT, m.lowFor, m.under, m.more = time.Time{}, 0, 0, 0 }

// updateHard misst über alle Dateien hinweg. active = false: Medusa liest gerade
// einen Ordner oder Windows bereitet vor, dann ruht der Countdown (sonst käme
// nach einem Neustart sofort der nächste, bevor überhaupt etwas kopiert ist).
func (m *speedMon) updateHard(now time.Time, xfer int64, active bool) (low bool) {
	if m.hardT.IsZero() {
		m.hardT, m.hardXfer = now, xfer
		return false
	}
	dt := now.Sub(m.hardT)
	if dt < 400*time.Millisecond {
		return false
	}
	got := max(xfer-m.hardXfer, 0)
	m.hardT, m.hardXfer = now, xfer
	if !active && got == 0 {
		return false
	}
	inst := float64(got) / dt.Seconds()
	if m.ran == 0 {
		m.bps, m.slow = inst, inst
	}
	m.ran += dt
	m.bps += (inst - m.bps) * min(dt.Seconds()/4, 1) // über rund 4 s geglättet
	m.slow += (m.bps - m.slow) * min(dt.Seconds()/20, 1)
	if m.floor == 0 && m.ran >= usbBaselineAfter { // Richtwert: Anfangstempo, wächst mit
		m.baseline = max(m.baseline, m.slow)
	}
	l := m.limit()
	if m.under += dt; inst > l {
		m.under = 0
	}
	if l <= 0 || m.bps > l {
		m.lowFor, m.more = 0, 0
		return false
	}
	m.lowFor = max(m.lowFor+dt, m.under) // die Glättung soll den Countdown nicht verzögern
	return m.lowFor >= m.wait()+m.more
}

// limit: Darunter gilt das Tempo als zu langsam (0 = noch keine Grenze).
func (m *speedMon) limit() float64 {
	switch {
	case m.loss < 0:
		return 0
	case m.floor > 0:
		return m.floor
	}
	return m.factor() * m.baseline
}

func (m *speedMon) wait() time.Duration {
	if m.hold > 0 {
		return m.hold
	}
	return usbStallFile
}

func (m *speedMon) factor() float64 {
	switch {
	case m.loss == 0:
		return 0.25
	case m.loss < 0:
		return 0
	}
	return 1 - float64(m.loss)/100
}

// beatMon: Bei lauter kleinen Dateien sagt nicht das Tempo etwas aus, sondern
// wie viele je Sekunde fertig werden. Bricht das gegenüber dem Üblichen ein,
// hilft ein Neustart – auch ohne Aggressiv.
type beatMon struct {
	t          time.Time
	n          int
	rate, slow float64 // geglättet über rund 4 s und 20 s
	normal     float64 // übliche Zahl je Sekunde (0 = noch unbekannt)
	ran        time.Duration
	lowFor     time.Duration
	more       time.Duration // von Hand verlängert, nur für diesen Countdown
}

const (
	beatAfter = 20 * time.Second // erst danach steht fest, was üblich ist
	beatMin   = 2.0              // darunter schwankt es zu sehr, um etwas daraus zu schließen
)

func (b *beatMon) rest() { b.t, b.lowFor, b.more = time.Time{}, 0, 0 }

func (b *beatMon) limit(factor float64) float64 {
	if b.normal < beatMin {
		return 0
	}
	return b.normal * factor
}

// update liefert true, wenn es schon hold lang zu wenige Dateien sind. active =
// false: Es wird gerade ein Ordner gelesen.
func (b *beatMon) update(now time.Time, files int, active bool, factor float64, hold time.Duration) bool {
	if b.t.IsZero() {
		b.t, b.n = now, files
		return false
	}
	dt := now.Sub(b.t)
	if dt < 400*time.Millisecond {
		return false
	}
	got := max(files-b.n, 0)
	b.t, b.n = now, files
	if !active && got == 0 {
		return false
	}
	inst := float64(got) / dt.Seconds()
	if b.ran == 0 {
		b.rate, b.slow = inst, inst
	}
	b.ran += dt
	b.rate += (inst - b.rate) * min(dt.Seconds()/4, 1)
	b.slow += (b.rate - b.slow) * min(dt.Seconds()/20, 1)
	if b.ran >= beatAfter {
		b.normal = max(b.normal, b.slow)
	}
	if l := b.limit(factor); l <= 0 || b.rate > l {
		b.lowFor, b.more = 0, 0
		return false
	}
	b.lowFor += dt
	return b.lowFor >= hold+b.more
}

// Gründe, eine laufende Kopie anzuhalten.
const (
	trigNone = iota
	trigSlow
	trigStart
	trigStall
	trigManual
	trigGone
	trigRefuse // Windows-Meldung ließ sich nicht schließen
)

// folderScan: was beim Einlesen des laufenden Ordners erkannt wurde.
type folderScan struct {
	files, dirs int
	ready       bool // ganz eingelesen
	base        int  // Dateizähler, als dieser Ordner begann
	at          time.Time
}

// folderLine: der laufende Ordner und die wievielte Datei darin ("" = keiner).
func (r *mtpRun) folderLine() string {
	if r.folder == "" || r.adb || r.stage != "" {
		return ""
	}
	name := "Ordner:  „" + runewidth.Truncate(r.folder, 40, "~") + "“"
	n := r.files + r.packed + r.had - r.scan.base
	if r.cur != "" || r.check != "" {
		n++
	}
	switch {
	case !r.scan.ready:
		return name + " wird eingelesen"
	case n > 0 && r.scan.files > 0:
		return name + fmt.Sprintf(" – Datei %d", min(n, r.scan.files))
	}
	return name
}

// readLine: Beim Einlesen eines Ordners kommen keine Daten, das Handy arbeitet
// aber. Statt „antwortet nicht“ steht da, was schon erkannt ist.
func (r *mtpRun) readLine(now time.Time) string {
	count := func(n int, one, more string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, more)
	}
	s := fmt.Sprintf("► Lese ein: %s, %s – seit %d s", count(r.scan.dirs, "Ordner", "Ordner"), count(r.scan.files, "Datei", "Dateien"), max(int(now.Sub(r.scan.at).Seconds()), 0))
	if r.mon.loss >= 0 {
		s += ", Frist " + minText(r.stallDue())
	}
	return s
}

func minText(d time.Duration) string { return fmt.Sprintf("%d Min.", int(d.Minutes()+0.5)) }

func (r *mtpRun) reading() bool {
	return r.folder != "" && !r.scan.ready && !r.scan.at.IsZero() && r.cur == "" && r.check == ""
}

// mtpRun ist der Stand eines Kopiervorgangs vom Gerät – Zahlen und Wächter.
type mtpRun struct {
	sort       *sorter // „Dateien sortieren“
	mu         sync.Mutex
	title, dev string
	usb        usbLink
	used, cap  int64
	spaceOK    bool
	adb        bool  // über USB-Debugging: Menge bekannt, kein USB-Wächter
	total      int64 // (nur ADB) Summe aller Dateien
	packed     int   // fertige Dateien im laufenden Paket oder Stapel
	packedSum  int64 // deren Bytes
	whole      bool  // ganzer Speicher: dann ist „belegt“ die Gesamtmenge

	want    []string  // angekündigte Dateien des nächsten Stapels
	bat     *mtpBatch // läuft gerade ein Ordner am Stück
	batSize int       // so viele Dateien gibt Medusa Windows auf einmal (Einstellung, 1 = einzeln)
	batMax  int       // nach einem Hänger verringert (0 = batSize)
	curBase int64     // live beim Beginn der laufenden Datei (nur im Stapel > 0)

	skip          []string // Dateien, die mehrmals hängen blieben: erst den Rest holen, dann noch einmal versuchen
	retried       bool
	slowRun       int            // Resets wegen Tempo hintereinander, ohne dass es schneller wurde
	slowBy        map[string]int // solche Resets je Datei
	restTill      time.Time      // bis dahin deswegen keinen weiteren
	full, fullNew []string       // fertig kopierte Ordner: beim Weitermachen nicht noch einmal lesen
	probed        bool           // langsamer Start schon geprüft
	lost          int            // wie oft das Gerät zwischendurch nicht antwortete
	nlog, elog    int            // Zahl der Protokollzeilen (begrenzt)
	steps         int            // wie oft die laufende Datei gewachsen ist
	curAt         time.Time      // seit wann sie läuft
	blindMax      time.Duration  // so lange kam bei einer großen Datei, die dann doch fertig wurde, kein Zwischenstand
	lastN         []int64        // Größe der letzten fertigen Dateien
	blind         bool           // Gerät verrät bei großen Dateien keinen Zwischenstand
	folder        string
	check         string            // vorhandene Datei, deren Größe gerade verglichen wird
	sum           int64             // MTP: Menge laut Fahrplan samt schon Vorhandenem, 0 = unbekannt
	sumCa         bool              // ... einige Größen sind geschätzt
	most          int               // USB-Debugging: nach einem Absturz höchstens so viele auf einmal, 0 = ohne Grenze
	breaks        int               // Abstürze von adb.exe in diesem Vorgang
	broke         time.Time         // der letzte
	alone         map[string]bool   // USB-Debugging: diese Dateien einzeln holen
	sizing, noSum bool              // Größen werden gerade gelesen; gar nicht erst versuchen
	noSize        bool              // Gerät gibt keine Dateigrößen heraus: nicht mehr fragen
	idle          int               // Neustarts seit der letzten fertigen Datei
	asking        bool              // fragt gerade nach der Größe einer leeren Datei
	refused       []string          // nicht kopierbar, in diesem Vorgang nicht noch einmal versuchen
	reason        map[string]string // warum
	passed        int               // so viele hintereinander übergangen
	dialog        string            // letzte Fehlermeldung von Windows
	list          string            // Textdatei mit den Problemdateien
	detour        string            // kurzer Pfad, an dem die laufende Datei zuerst ankommt
	cur           string            // Zielpfad der laufenden Datei ("" = keine)
	live          int64             // davon schon angekommen
	ioStart       int64

	done, shown int64 // erledigt (inkl. schon vorhandener); shown fällt nie zurück
	xfer        int64 // wirklich übertragen (über alle Neustarts)
	files, had  int
	hadBytes    int64
	unread      []string // Ordner, die sich nicht öffnen ließen
	phone       string   // womit das Handy laut Android belegt ist
	failed      []string
	final       map[string]bool // davon: Wiederholen hilft nicht, das Handy gibt sie nicht heraus
	vanished    int             // am Handy während der Kopie gelöscht oder umbenannt
	changed     int             // am Handy während der Kopie geändert, trotzdem vollständig kopiert
	scan        folderScan
	resp        time.Duration // so lange darf das Handy mitten in einer Datei schweigen (0 = 90 s)
	moreStall   time.Duration // Countdown „keine Antwort“ oder „Einlesen“ von Hand verlängert ...
	moreAct     time.Time     // ... gilt, bis das Handy sich wieder meldet
	moreBack    time.Duration // dasselbe beim Warten auf das Handy nach einem Neustart
	halt        bool          // angehalten: das Handy muss neu eingesteckt werden
	cpu         *cpuMeter     // Prozessorlast während der Kopie
	brake       cpuBrake
	braked      time.Duration            // so lange hat die CPU-Bremse gewartet
	pick        bool                     // nach dem Neustart: am Handy muss die Dateiübertragung gewählt werden
	noConn      int                      // Neustarts seit dem letzten Lebenszeichen
	manual      *atomic.Bool             // Taste R
	backing     bool                     // dort läuft gerade ein Countdown
	readMax     time.Duration            // und beim Einlesen von Ordnern (0 = 5 min)
	heard       bool                     // das Kopierskript hat sich seit dem (Neu-)Start gemeldet
	mute        int                      // Neustarts hintereinander, nach denen gar nichts kam
	drawn       time.Time                // zuletzt zwischen zwei adb-Aufrufen angezeigt
	step        string                   // USB-Debugging: „Schritt 2 von 2: Ordner ...“
	quiet       map[string]time.Duration // Ordner: so lange schwieg das Handy dort, bevor es weiterging
	rec         phoneRec                 // gelesene Ordner für das Handy-Verzeichnis
	nskip       int
	plan        copyPlan
	scanDir     string           // Zielpfad des Ordners, der gerade gelesen wird
	scanRoot    string           // der erste davon: den ganzen Speicher überspringt niemand
	skipDir     []string         // Ordner, die beim Einlesen hingen: erst alles andere
	planHung    string           // Name des Ordners, bei dem Schritt 1 hing
	link        adbSync          // direkter Weg über den ADB-Dienst
	tears       int              // so oft riss dabei die Verbindung ab
	dirs        map[string]bool  // Zielordner dieses Vorgangs, außer beim Sortieren
	known       map[string]int64 // in diesem Vorgang fertig (kopiert oder schon da): Größe

	start    time.Time
	act      time.Time // letztes Lebenszeichen
	recent   []recentSample
	slow     slowWatch // auffällig langsam? (slowcopy.go)
	slowNote string
	still    bool    // USB-Debugging: zuletzt kam gar nichts mehr
	plugs    plugLog // Neustarts wegen Tempo, nach denen das Handy nicht von selbst wiederkam
	slowOff  bool    // zu viele davon: langsam ist egal, neu gestartet wird erst bei Stillstand
	q        paceQ   // Tempo für die Laufwerksübersicht
	pace     avgWin  // Dateien je Minute (letzte Minute)
	sizes    avgWin  // Durchschnittsgröße der letzten 30 s (läuft über Neustarts weiter)
	est      speedEst
	left     etaEst
	mon      speedMon
	beat     beatMon

	resets int
	byFile map[string]int
	stage  string // läuft gerade ein Reset: was passiert
	last   string // Ergebnis des letzten Resets
}

func newMtpRun(title, dev string) *mtpRun {
	now := time.Now()
	r := &mtpRun{title: title, dev: dev, known: map[string]int64{}, byFile: map[string]int{}, final: map[string]bool{}, alone: map[string]bool{}, slowBy: map[string]int{}, batSize: 1, start: now, act: now}
	r.pace.span = time.Minute
	r.sizes.add(now, 0, 0)
	r.pace.add(now, 0, 0)
	return r
}

// begin: das Kopierskript startet (neu). Es geht alles noch einmal durch und
// überspringt Fertiges, darum zählt „erledigt“ wieder von vorn.
func (r *mtpRun) begin() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cur, r.live, r.stage, r.check = "", 0, "", ""
	r.heard, r.scan = false, folderScan{}
	r.fullNew = nil
	r.plan.reading, r.scanDir, r.scanRoot = false, "", ""
	r.rec.drop()
	r.bat, r.want, r.packed, r.packedSum, r.curBase = nil, nil, 0, 0, 0
	r.est, r.recent, r.unread = speedEst{}, nil, nil // gesperrte Ordner meldet der neue Durchgang
	r.mon = speedMon{baseline: r.mon.baseline, loss: r.mon.loss, floor: r.mon.floor, hold: r.mon.hold, hard: r.mon.hard}
	r.beat = beatMon{normal: r.beat.normal}
	r.act = time.Now()
}

func unB64(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return s
	}
	return string(b)
}

// line verarbeitet eine Meldung des Kopierskripts (siehe mtpCopyTreeFunc).
// io: bisher vom Kopierprozess geschriebene Bytes (0 = unbekannt).
func (r *mtpRun) line(l string, io int64) {
	f := strings.Fields(l)
	if len(f) < 2 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := time.Since(r.act); r.cur == "" && r.check == "" && r.stage == "" && d > max(r.quiet[r.folder], 5*time.Second) {
		if r.quiet == nil {
			r.quiet = map[string]time.Duration{}
		}
		r.quiet[r.folder] = d
		devLog("Handy schwieg %v beim Lesen von %q", d.Round(time.Second), r.folder)
	}
	r.act = time.Now()
	r.heard, r.mute, r.noConn = true, 0, 0
	r.check, r.asking = "", false
	switch f[0] {
	case "C":
		r.check = unB64(f[1])
	case "Q":
		r.asking = f[1] == "1"
	case "L":
		r.made(unB64(f[1]))
	case "O":
		r.folder = unB64(f[1])
		r.scan = folderScan{at: r.act}
		if len(f) > 2 {
			if r.scanDir = unB64(f[2]); r.scanRoot == "" {
				r.scanRoot = r.scanDir
			}
			r.made(r.scanDir)
		}
	case "K": // Stand beim Einlesen: fertig, Dateien, Ordner, davon schon kopiert, Name
		if len(f) > 5 {
			r.folder = unB64(f[5])
			r.scan.files, _ = strconv.Atoi(f[2])
			r.scan.dirs, _ = strconv.Atoi(f[3])
			if had, _ := strconv.Atoi(f[4]); f[1] == "1" {
				r.scan.ready, r.scan.base = true, r.files+r.had-had
				r.plan.dirs++
				r.plan.files += r.scan.files - had
				devLog("Ordner %q eingelesen: %d Dateien, %d Ordner, %d davon schon kopiert", r.folder, r.scan.files, r.scan.dirs, had)
			}
		}
	case "F":
		if r.nlog++; r.nlog <= 40 {
			devLog("Datei %d beginnt: %s", r.nlog, unB64(f[1]))
		}
		r.cur, r.live, r.curBase, r.ioStart = unB64(f[1]), 0, 0, io
		r.detour = ""
		if len(f) > 2 {
			r.detour = unB64(f[2])
		}
		r.steps, r.curAt = 0, r.act
	case "D":
		n, _ := strconv.ParseInt(f[1], 10, 64)
		if d := r.act.Sub(r.curAt); r.nlog <= 40 || d > 20*time.Second {
			devLog("   fertig: %s in %v, %d Zwischenstände, Prozess schrieb %s", human(n), d.Round(100*time.Millisecond), r.steps, human(io-r.ioStart))
		}
		r.done += n
		r.xfer += n
		r.files++
		r.idle, r.lost, r.passed = 0, 0, 0
		if d := r.act.Sub(r.curAt); d > 10*time.Second && r.steps <= 1 && n >= usbBigFile {
			r.blindMax = max(r.blindMax, d)
			r.blind = true
			devLog("Gerät verrät keinen Zwischenstand (%s in %v ohne Messwerte fertig) – warte bei Dateien länger", human(n), d.Round(time.Second))
		}
		r.noteSize(n)
		r.known[r.cur] = n
		r.rec.size(r.sort.orig(r.cur), n)
		r.sort.done(r.cur, n)
		if n > 0 {
			r.rec.confirm()
		}
		r.cur, r.live = "", 0
		r.full, r.fullNew = append(r.full, r.fullNew...), nil
	case "S":
		n, _ := strconv.ParseInt(f[1], 10, 64)
		p := ""
		if len(f) > 2 {
			p = unB64(f[2])
		}
		if _, ok := r.known[p]; !ok || p == "" {
			r.had++
			r.hadBytes += n
			r.done += n
			r.known[p] = n
		}
		r.rec.size(r.sort.orig(p), n)
		r.sort.done(p, n)
	case "G": // gilt erst, wenn danach noch eine Datei ankommt: sonst war vielleicht nur die Verbindung weg
		p := unB64(f[1])
		if !slices.ContainsFunc(r.skip, func(s string) bool { return strings.HasPrefix(s, p) }) {
			r.fullNew = append(r.fullNew, p)
		}
	case "E":
		r.want = append(r.want, unB64(f[1]))
	case "B":
		r.bat, r.want = newMtpBatch(unB64(f[len(f)-1]), r.want), nil
		r.cur, r.live, r.curBase, r.ioStart = r.bat.first, 0, 0, io
		r.steps, r.curAt, r.packed, r.packedSum = 0, r.act, 0, 0
	case "T":
		if r.bat != nil && len(f) > 2 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			r.bat.fin[unB64(f[2])] = n
		}
	case "Z":
		if b := r.bat; b != nil {
			sum := r.batchDone(b.fin)
			devLog("Portion: %d von %d Dateien, %s in %v (Windows-Aufruf %s ms, Auswahl %s ms, Prozess schrieb %s): %s", len(b.fin), len(b.want), human(sum),
				r.act.Sub(b.start).Round(100*time.Millisecond), f[1], f[len(f)-1], human(io-r.ioStart), b.dir)
		}
	case "W":
		devLog("Portionen gehen hier nicht (Auswahl %s), Ordner %s", strings.Join(f[1:], " statt "), r.folder)
	case "U":
		r.sort.told(f)
	case "I":
		if len(f) > 3 && r.sort != nil {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			p, was := unB64(f[2]), unB64(f[3])
			if to, err := filepath.Rel(r.sort.dst, was); err == nil {
				r.sort.twin(r.sort.rel(p), to, n)
			}
			if _, ok := r.known[was]; !ok {
				r.had++
				r.hadBytes += n
				r.done += n
			}
			r.known[was] = n
			r.rec.size(r.sort.orig(was), n)
		}
	case "J":
		r.rec.add(f)
	case "H": // laut Verzeichnis liegt der Ordner schon ganz am Ziel
		if r.nskip++; r.nskip <= 40 && len(f) > 2 {
			devLog("Ordner %q nicht gelesen, alles schon am Ziel (%s Dateien)", unB64(f[2]), f[1])
		}
	case "Y": // Größen beim Fahrplan
		r.sizing = f[1] == "1"
		if len(f) > 3 {
			a, _ := strconv.ParseInt(f[2], 10, 64)
			b, _ := strconv.Atoi(f[3])
			if f[1] == "0" {
				r.plan.bytes, r.plan.blank = a, b
			} else {
				devLog("Größen vorab: zu langsam oder keine Antwort (%d Dateien in %d ms), Rest ohne", a, b)
			}
		}
	case "P": // alles gelesen, Ordner am Ziel angelegt, jetzt wird kopiert
		n := 0
		if len(f) > 2 {
			n, _ = strconv.Atoi(f[2])
		}
		r.sizing, r.sum = false, 0
		if len(f) > 4 && n > 0 {
			sum, _ := strconv.ParseInt(f[3], 10, 64)
			blank, _ := strconv.Atoi(f[4])
			r.noteSum(sum, n, blank)
		}
		r.plan.reading, r.plan.total, r.plan.at, r.plan.base = false, n+r.files+r.had, r.act, r.files+r.had
		devLog("Fahrplan fertig: %s Ordner mit %d Dateien zu kopieren, %d schon da (gelesen in %v)", f[1], n, r.had, r.act.Sub(r.plan.since).Round(time.Second))
	case "A": // nächster Ordner aus dem Fahrplan
		if len(f) > 2 {
			n, _ := strconv.Atoi(f[1])
			r.folder = unB64(f[2])
			r.scan = folderScan{at: r.act, ready: true, files: n, base: r.files + r.had}
			if len(f) > 3 {
				r.rec.last = unB64(f[3])
			}
		}
	case "V":
		r.refuse(unB64(f[1]), "am Handy nicht mehr da (Strg+R liest den Ordner neu ein)")
	case "N":
		if n := unB64(f[1]); !slices.Contains(r.unread, n) {
			r.unread = append(r.unread, n)
		}
	case "X":
		file, why := r.cur, r.dialog
		if file == "" {
			file = unB64(f[1])
		}
		if why == "" {
			why = "Windows konnte die Datei nicht kopieren, vermutlich geschützt"
		}
		r.dialog, r.idle = "", 0
		r.refuse(file, why)
		devLog("   nicht kopiert: %s (%s)", file, why)
		r.cur, r.live = "", 0
	default: // Fehlertext von PowerShell
		if r.elog++; r.elog <= 60 {
			devLog("PowerShell: %s", l)
		}
	}
}

// noteSum: Beim Fahrplan kamen die Größen von n Dateien zusammen, blank ohne
// Antwort. Fehlen nur wenige (Leseprobleme, über 4 GB), zählen sie mit dem Schnitt.
func (r *mtpRun) noteSum(sum int64, n, blank int) {
	if known := n - blank; sum > 0 && blank*20 <= n && known > 0 {
		r.sum, r.sumCa = sum+sum/int64(known)*int64(blank)+r.done, blank > 0
	}
	devLog("Größen vorab: %s in %d Dateien, %d ohne Angabe", human(sum), n-blank, blank)
}

// tick misst zweimal je Sekunde: size = Größe der laufenden Datei auf dem PC
// (-1 = noch nicht da), io = vom Kopierprozess geschriebene Bytes (0 = unbekannt).
func (r *mtpRun) tick(now time.Time, size, io int64) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != "" {
		n := max(size, 0)
		// Windows legt Dateien manchmal gleich in voller Größe an. Dann sagt der
		// Zähler des Kopierprozesses, wie viel wirklich schon geschrieben ist.
		// Ein paar Byte schreibt er aber auch so (Meldungen an Medusa, Telemetrie):
		// Das ist kein Lebenszeichen des Handys, sonst liefe der Countdown nie ab.
		if w := io - r.ioStart; io > 0 && w > 0 && (n == 0 || w < n) {
			if n = w; w-r.live < ioNoise {
				n = r.live
			}
		}
		if n > r.live {
			r.live, r.act = n, now
			r.steps++
		}
	}
	done, xfer := r.done+r.live, r.xfer+r.live
	r.shown = max(r.shown, done)
	if !r.plan.reading { // Schritt 1 überträgt nichts und zählt beim Tempo nicht
		r.est.sample(xfer)
		r.q.add(now, xfer)
		b, f := r.remain()
		r.left.add(now, xfer, r.files+r.packed, b, f)
	}
	r.recent = append(r.recent, recentSample{now, xfer, r.files + r.packed})
	r.sizes.add(now, r.files+r.packed, r.xfer+r.packedSum)
	r.pace.add(now, r.files+r.packed, 0)
	for len(r.recent) > 2 && now.Sub(r.recent[0].t) > 30*time.Second {
		r.recent = r.recent[1:]
	}
	if r.adb {
		return trigNone
	}
	// Seit ein paar Sekunden kommt gar nichts: Dann gibt es auch kein Tempo zu
	// messen. Der Tempo-Countdown ruht, es zählt nur „Keine Antwort“.
	silent := now.Sub(r.act) > usbSmallAge
	fewer := false // zu wenige kleine Dateien je Sekunde
	if silent {
		r.beat.t = time.Time{}
	} else if !r.mon.hard && r.smallFiles() && !r.fileSlow() && !now.Before(r.restTill) {
		fewer = r.beat.update(now, r.files+r.packed, r.cur != "", r.mon.factor(), r.mon.wait())
	} else {
		r.beat.rest()
	}
	busy := r.cur != "" && !(r.bat != nil && len(r.bat.have) == 0)
	if r.slowOff { // nur noch Stillstand zählt
		r.mon.rest()
		r.beat.rest()
		if now.Sub(r.act) > r.stallDue() {
			return trigStall
		}
		return trigNone
	}
	switch {
	case silent:
		r.mon.hardT = time.Time{}
	case r.fileSlow(), !fewer && !r.mon.hard && (now.Before(r.restTill) || r.smallFlow(now)):
		r.mon.rest() // genug Resets für diese Datei, Ruhepause oder lauter kleine Dateien
	case r.mon.hard:
		if r.mon.updateHard(now, xfer, busy) {
			r.slowBy[r.cur]++
			return trigSlow
		}
	case fewer, r.mon.updateHard(now, xfer, busy && r.steps > 1): // noch kein Zwischenstand: darum kümmert sich der Stillstand-Wächter
		most, _, rest := r.slowCap()
		if r.slowRun++; r.slowRun > most { // Resets helfen gerade nicht: in Ruhe weiterkopieren
			r.slowRun, r.restTill = most-1, now.Add(rest)
			r.mon.rest()
			r.beat = beatMon{} // dann ist das jetzt eben das Übliche
			devLog("%d Resets ohne Besserung, nächster Versuch frühestens in %v", most, rest)
			return trigNone
		}
		r.slowBy[r.cur]++
		return trigSlow
	case r.mon.ran > 8*time.Second && r.mon.lowFor == 0 && r.mon.limit() > 0 && busy:
		r.slowRun = 0 // schnell genug
	}
	if b := r.mon.baseline; b > 0 && !r.probed && r.mon.floor == 0 && !r.mon.hard {
		r.probed = true
		if b < usbSlowStart && r.mon.loss >= 0 { // schon der Anfang war langsam: ein Versuch, dann neu messen
			r.mon.baseline = 0
			return trigStart
		}
	}
	if now.Sub(r.act) > r.stallDue() {
		return trigStall
	}
	return trigNone
}

// smallFlow: Es laufen gerade lauter kleine Dateien (unter 500 KB) durch. Die
// sind von Natur aus langsam, darum zählt die Grenze dann nur mit Aggressiv.
// Hängt eine davon oder wird die laufende größer, gilt das nicht mehr.
func (r *mtpRun) smallFlow(now time.Time) bool {
	return r.smallFiles() && (r.cur == "" || now.Sub(r.curAt) <= usbSmallAge)
}

func (r *mtpRun) smallFiles() bool {
	if r.cur != "" && r.live-r.curBase > usbSmall {
		return false
	}
	small := 0
	for _, n := range r.lastN {
		if n < usbSmall {
			small++
		}
	}
	return small*2 >= len(r.lastN)
}

func (r *mtpRun) noteSize(n int64) {
	if r.lastN = append(r.lastN, n); len(r.lastN) > 8 {
		r.lastN = r.lastN[1:]
	}
}

// unseen: Vom Zwischenstand der laufenden Datei ist nichts zu sehen, und das
// liegt wohl am Gerät: Es war schon bei einer fertigen Datei so, oder ein
// Neustart hat bei dieser Datei nichts geändert.
// batchDone verbucht fertige Dateien eines Stapels und beendet ihn (r.mu gehalten).
func (r *mtpRun) batchDone(fin map[string]int64) (sum int64) {
	for p, n := range fin {
		sum += n
		r.noteSize(n)
		r.known[p] = n
		r.rec.size(r.sort.orig(p), n)
		r.sort.done(p, n)
	}
	if sum > 0 {
		r.rec.confirm()
	}
	r.done += sum
	r.xfer += sum
	r.files += len(fin)
	if len(fin) > 0 {
		r.idle, r.lost, r.passed = 0, 0, 0
		r.full, r.fullNew = append(r.full, r.fullNew...), nil
	}
	r.bat, r.packed, r.packedSum = nil, 0, 0
	r.cur, r.live, r.curBase = "", 0, 0
	return sum
}

// slowCap: so viele Resets wegen Tempo hintereinander bzw. je Datei, danach so
// lange Ruhe. Nach jedem Reset beginnt die laufende Datei von vorn, ohne Grenze
// würde eine große nie fertig. Mit fester Geschwindigkeit („aggressiv“) mehr.
func (r *mtpRun) slowCap() (row, file int, rest time.Duration) {
	if r.mon.floor > 0 || r.mon.hard {
		return 6, 4, 2 * time.Minute
	}
	return 3, usbMaxFile, 10 * time.Minute
}

// fileSlow: Für diese Datei gab es genug Resets, sie läuft jetzt durch.
func (r *mtpRun) fileSlow() bool {
	_, most, _ := r.slowCap()
	return r.byFile[r.cur] >= usbMaxFile || r.slowBy[r.cur] >= most
}

func (r *mtpRun) unseen() bool { return r.steps <= 1 && (r.blind || r.byFile[r.cur] > 0) }

// between: Es läuft keine Datei, Medusa liest einen Ordner ein oder bereitet ihn
// vor. Dabei darf das Handy lange schweigen, dafür gilt eine eigene Zeit.
func (r *mtpRun) between() bool {
	return r.heard && r.folder != "" && r.cur == "" && r.bat == nil && r.check == ""
}

const sizeWait = time.Minute

func (r *mtpRun) readWait() time.Duration {
	if r.readMax <= 0 {
		return 5 * time.Minute
	}
	if r.retried { // zweiter Versuch für einen Ordner, der hing: mehr Geduld
		return 2 * r.readMax
	}
	return r.readMax
}

// silence: Einstellung „Keine Antwort“, mitten in einer Datei.
func (r *mtpRun) silence() time.Duration {
	if r.resp <= 0 {
		return 90 * time.Second
	}
	return r.resp
}

// stallDue: stallAfter samt der von Hand gegebenen Verlängerung.
func (r *mtpRun) stallDue() time.Duration {
	if r.moreAct.Equal(r.act) {
		return r.stallAfter() + r.moreStall
	}
	return r.stallAfter()
}

// counting liefert die Verlängerung des Countdowns, der gerade läuft (nil = keiner).
func (r *mtpRun) counting(now time.Time) *time.Duration {
	idle := now.Sub(r.act)
	switch {
	case r.adb || r.mon.loss < 0:
	case r.backing:
		return &r.moreBack
	case r.stage != "":
	case idle > usbSmallAge || r.cur == "" && idle > 3*time.Second:
		if !r.moreAct.Equal(r.act) {
			r.moreAct, r.moreStall = r.act, 0
		}
		return &r.moreStall
	case r.mon.lowFor > 0 && !r.fileSlow():
		return &r.mon.more
	case !r.mon.hard && r.beat.lowFor > 0:
		return &r.beat.more
	}
	return nil
}

// longer: Knopf „+ 1 Minute“. Gilt nur für den Countdown, der gerade läuft.
func (r *mtpRun) longer(now time.Time) {
	if d := r.counting(now); d != nil {
		*d += time.Minute
		devLog("Countdown von Hand verlängert, jetzt um %v", *d)
	}
}

func (r *mtpRun) stallAfter() time.Duration {
	switch {
	case !r.heard && r.resets > 0 && r.mon.loss >= 0:
		// Handy ist wieder da, aber das Kopierskript hat noch nichts gelesen. Hilft
		// ein Neustart zweimal nicht, länger warten.
		return min(r.silence()<<max(r.mute-1, 0), max(usbStallFolder, r.silence()))
	case r.bat != nil && len(r.bat.have) == 0:
		return max(usbStallBatch, r.silence()) // Windows bereitet den Stapel erst vor
	case r.bat != nil && r.blind:
		return max(usbStallBlind, r.silence())
	case r.cur != "" && r.steps <= 1 && r.blind:
		if r.retried || r.blindMax == 0 { // letzter Versuch für schwierige Dateien
			return usbStallLong
		}
		return min(max(3*r.blindMax, time.Minute), usbStallLong)
	case r.cur != "" && r.unseen():
		return max(usbStallBlind, r.silence())
	case r.cur != "": // Kommt gar nichts, gibt es kein Tempo: Es gilt „Keine Antwort“.
		return r.silence()
	case r.check != "":
		return usbStallCheck
	case r.sizing: // Größen vorab sind entbehrlich: nicht lange darauf warten
		return min(r.readWait(), sizeWait)
	case r.between():
		return r.readWait()
	case r.mon.loss >= 0: // einzelne Dateien ohne Ordner
		return r.silence()
	}
	return usbStallFolder
}

// recentSample: Stand zu einem Zeitpunkt (für das aktuelle Tempo).
type recentSample struct {
	t     time.Time
	bytes int64
	files int
}

// speedNow: aktuelles Tempo und fertige Dateien je Sekunde der letzten 6 s. Bei
// kleinen Dateien (mehrere fertig in dieser Zeit) über 30 s, sonst schwankt der
// Wert zwischen null und Spitzen.
func (r *mtpRun) speedNow() (bps, files float64) {
	if len(r.recent) < 2 {
		return 0, 0
	}
	last := r.recent[len(r.recent)-1]
	rate := func(span time.Duration) (float64, float64) {
		first := r.recent[0]
		for _, s := range r.recent {
			if last.t.Sub(s.t) <= span {
				first = s
				break
			}
		}
		dt := last.t.Sub(first.t).Seconds()
		if dt <= 0 {
			return 0, 0
		}
		return max(float64(last.bytes-first.bytes)/dt, 0), float64(last.files-first.files) / dt
	}
	bps, files = rate(6 * time.Second)
	if files > 0 {
		bps, files = rate(30 * time.Second)
	}
	return bps, files
}

// speedText: „5,7 MB/s (20,0 GB/h)“, bei kleinen Dateien mit Dateien je Sekunde.
func (r *mtpRun) speedText() (s string, small bool) {
	bps, files := r.speedNow()
	small = files >= 0.5 && bps/files < usbBigFile
	switch {
	case bps >= 1024:
		s = mbs(bps) + " (" + perHour(bps) + ")"
	case files > 0:
		s = "unter 1 KB/s"
	default:
		s = "0 KB/s"
	}
	if small {
		s += "  ·  " + strings.Replace(fmt.Sprintf("%.1f", files), ".", ",", 1) + " kleine Dateien/s"
	}
	return s, small
}

// mbs: Tempo je Sekunde, die Einheit (KB, MB, GB) passt sich an.
func mbs(bps float64) string { return human(int64(bps)) + "/s" }

const mtpRows = 17

// view: Titel und Zeilen des Kopierfensters.
func (r *mtpRun) view(now time.Time) (string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	title := r.title
	if r.halt {
		return title, r.haltLines()
	}
	l := make([]string, 0, mtpRows)
	if r.pick {
		l = append(l, usbPickLine)
	}
	if r.usb.std != "" {
		title += " · " + r.usb.std
		l = append(l, "USB:     Gerät ist mit "+r.usb.std+" verbunden – maximal "+r.usb.max)
	} else {
		l = append(l, "USB:     Verbindungsart nicht lesbar")
	}

	if s := r.folderLine(); s != "" {
		l = append(l, s)
	}
	if r.step != "" && r.stage == "" {
		l = append(l, r.step)
	}
	switch {
	case r.bat != nil && len(r.bat.have) == 0:
		l = append(l, fmt.Sprintf("Datei:   die nächsten %d Dateien, Windows bereitet vor ...", len(r.bat.want)))
	case r.cur != "":
		s := filepath.Base(strings.ReplaceAll(r.cur, `\`, "/"))
		if d := int(now.Sub(r.curAt).Seconds()); r.live-r.curBase > 0 {
			if r.bat != nil && len(r.bat.newest) > 1 {
				s += fmt.Sprintf(" und %d weitere", len(r.bat.newest)-1)
			}
			s += "  (" + human(r.live-r.curBase) + ")"
		} else if d >= 3 && !r.curAt.IsZero() {
			s += fmt.Sprintf("  (seit %d s, noch keine Daten sichtbar)", d)
		}
		l = append(l, "Datei:   "+s)
	case r.check != "":
		l = append(l, "Schon da, vergleiche: "+filepath.Base(strings.ReplaceAll(r.check, `\`, "/")))
	case r.plan.reading && r.stage == "":
		l = append(l, fmt.Sprintf("Schritt 1 von 2: Fahrplan – %s Ordner gelesen, %s Dateien", thousands(int64(r.plan.dirs)), thousands(int64(r.plan.files)))+r.plan.size())
	case (r.folder != "" && !r.adb || r.step != "") && r.stage == "":
		l = append(l, "Datei:   –")
	case r.folder != "":
		l = append(l, "Ordner wird gelesen: "+r.folder)
	default:
		l = append(l, "Gerät wird gelesen ...")
	}

	total := int64(0)
	if r.whole && r.spaceOK && r.plan.total == 0 && !r.plan.reading {
		total = r.used
	}
	switch {
	case r.adb:
		total = r.total
	case r.sum > 0:
		total = max(r.sum, r.shown)
	}
	s := "Kopiert: " + human(r.shown)
	if total > 0 {
		ca := ""
		if !r.adb && r.sum > 0 && r.sumCa {
			ca = "etwa "
		}
		s += fmt.Sprintf(" von %s%s  (%d %%)", ca, human(total), min(int(float64(r.shown)/float64(total)*100), 100))
	}
	l = append(l, s)

	if r.spaceOK {
		s = fmt.Sprintf("Gerät:   %s belegt von %s", human(r.used), human(r.cap))
		if r.adb || r.sum > 0 {
			s += ", samt Apps und System"
		}
		l = append(l, s)
	} else {
		l = append(l, "Gerät:   gibt seine Belegung nicht heraus")
	}

	tempo, small := r.speedText()
	s = "Tempo:   " + tempo
	if b := r.est.bps(); b > 0 {
		if !small {
			s += "  ·  Schnitt " + mbs(b)
		}
	}
	if t := r.left.text(); t != "" {
		s += "  ·  " + t
	}
	l = append(l, s)
	if r.slowNote != "" {
		l = append(l, "⚠ "+r.slowNote)
	}

	s = fmt.Sprintf("Dateien: %d kopiert", r.files+r.packed) + r.planText()
	if r.had > 0 {
		s += fmt.Sprintf(", %d schon da (%s)", r.had, human(r.hadBytes))
	}
	if len(r.failed) > 0 {
		s += fmt.Sprintf(", %d fehlgeschlagen", len(r.failed))
	}
	if n := len(r.skip); n > 0 {
		s += fmt.Sprintf(", %d für später zurückgestellt", n)
	}
	if n := len(r.skipDir); n > 0 {
		s += fmt.Sprintf(", %d Ordner für später", n)
	}
	l = append(l, s, "Takt:    "+r.pace.rateText(), "Größe:   "+r.sizes.text(r.live-r.packedSum))
	if !r.adb || r.stage != "" {
		l = append(l, r.watchLines(now)...)
	} else if q := now.Sub(r.act); q > 10*time.Second {
		l = append(l, fmt.Sprintf("⚠ Keine Daten seit %d s", int(q.Seconds())))
	}

	l = append(l, r.cpu.lines()...)
	if s := r.brake.text(); s != "" {
		l = append(l, s)
	}
	if r.last != "" {
		l = append(l, "Letzter Reset "+r.last)
	}
	if r.usb.warn != "" {
		l = append(l, "⚠ "+r.usb.warn)
	}
	l = wrapLines(l, mtpWidth)
	if d := r.counting(now); d != nil {
		s := " + 1 Minute – Countdown verlängern (Taste +) "
		if *d > 0 {
			s = fmt.Sprintf(" + 1 Minute – Countdown verlängern (Taste +), bisher +%d ", int(d.Minutes()))
		}
		l = append(l, liveButton+s)
	}
	return title, l
}

// watchLines: erst die Einstellung, darunter – in einer eigenen Zeile, damit er
// nie abgeschnitten wird – der Countdown.
func (r *mtpRun) watchLines(now time.Time) []string {
	return []string{r.limitLine(), r.countLine(now)}
}

// limitLine: wann neu gestartet wird und wie oft das schon war.
func (r *mtpRun) limitLine() string {
	s, sec := "Reset:   ", int(r.mon.wait().Seconds())
	switch {
	case r.mon.loss < 0:
		return s + fmt.Sprintf("automatisch aus  ·  bisher %d", r.resets)
	case r.slowOff:
		s += "nur bei Stillstand"
	case r.mon.limit() > 0:
		s += fmt.Sprintf("unter %s %d s", mbs(r.mon.limit()), sec)
	default:
		s += fmt.Sprintf("ab %d %% Verlust %d s", 100-int(r.mon.factor()*100+0.5), sec)
	}
	s += fmt.Sprintf(" · Antwort %d s · Lesen %s", int(r.silence().Seconds()), minText(r.readWait()))
	if r.mon.hard {
		s += " · AGGRESSIV"
	}
	return s + fmt.Sprintf(" · bisher %d", r.resets)
}

// countLine: was der USB-Wächter gerade tut. Kurz halten: mtpWidth.
func (r *mtpRun) countLine(now time.Time) string {
	idle := now.Sub(r.act)
	off := r.mon.loss < 0
	warn := max(min(10*time.Second, r.mon.wait()-5*time.Second), 2*time.Second)
	count := func(left time.Duration, why string) string {
		return fmt.Sprintf("⚠ NEUSTART IN %d s: %s", max(int(left.Seconds()), 0), why)
	}
	secs := int(idle.Seconds())
	switch {
	case r.stage != "":
		return "► " + r.stage
	case r.bat != nil && len(r.bat.have) == 0:
		return fmt.Sprintf("Wächter: wartet auf die erste Datei, %d von höchstens %d s", secs, int(r.stallDue().Seconds()))
	case r.reading() && (off || r.stallDue()-idle > 30*time.Second):
		return r.readLine(now)
	case r.reading():
		return count(r.stallDue()-idle, fmt.Sprintf("beim Einlesen kommt nichts mehr, seit %d s", secs))
	case off && r.cur != "" && idle > warn:
		return fmt.Sprintf("⚠ Keine Daten seit %d s (Taste R = USB jetzt neu starten)", secs)
	case off:
		return "Wächter: aus (Taste R = USB von Hand neu starten)"
	case r.between() && idle > 3*time.Second && r.stallDue()-idle > 30*time.Second:
		return fmt.Sprintf("► Ordner wird vorbereitet – seit %d s, Frist %s", secs, minText(r.stallDue()))
	case r.cur == "" && idle > 3*time.Second && r.stallDue()-idle > 15*time.Second:
		return fmt.Sprintf("Wächter: Handy antwortet seit %d s nicht, Neustart erst in %d s", secs, int((r.stallDue() - idle).Seconds()))
	case r.cur == "" && idle > 3*time.Second:
		return count(r.stallDue()-idle, fmt.Sprintf("Handy antwortet nicht seit %d s", secs))
	case r.cur != "" && idle > usbSmallAge && !r.unseen():
		return count(r.stallDue()-idle, fmt.Sprintf("keine Daten seit %d s", secs))
	case r.slowOff:
		return "Wächter: langsames Tempo zählt nicht mehr, Neustart erst bei Stillstand"
	case r.cur != "" && r.mon.lowFor > 0 && !r.fileSlow():
		return count(r.mon.wait()+r.mon.more-r.mon.lowFor, "nur "+mbs(r.mon.bps))
	case !r.mon.hard && r.beat.lowFor > 0 && idle <= usbSmallAge:
		return count(r.mon.wait()+r.beat.more-r.beat.lowFor, fmt.Sprintf("nur %s Dateien/s statt %s", comma1(r.beat.rate), comma1(r.beat.normal)))
	case r.cur != "" && idle > warn && r.unseen():
		return fmt.Sprintf("Wächter: Handy zeigt hier keinen Zwischenstand (seit %d s)", int(now.Sub(r.curAt).Seconds()))
	case r.cur != "" && r.fileSlow():
		return "⚠ Trotz Reset langsam – liegt an dieser Datei, läuft weiter"
	case !r.mon.hard && now.Before(r.restTill):
		return fmt.Sprintf("⚠ %d Resets ohne Besserung – nächster frühestens in %s", r.slowRun+1, humanDur(r.restTill.Sub(now)))
	case !r.mon.hard && r.smallFlow(now) && r.beat.limit(r.mon.factor()) > 0:
		return fmt.Sprintf("Wächter: üblich %s kleine Dateien/s, Neustart unter %s/s", comma1(r.beat.normal), comma1(r.beat.limit(r.mon.factor())))
	case !r.mon.hard && r.smallFlow(now):
		return "Wächter: Dateien unter 500 KB – Tempo zählt nur mit Aggressiv (Taste A)"
	case r.mon.limit() > 0:
		return "Wächter: Tempo in Ordnung, kein Countdown"
	}
	return fmt.Sprintf("Wächter: misst das Anfangstempo, noch %d s", max(int((usbBaselineAfter-r.mon.ran).Seconds()), 0))
}

const mtpWidth = 74 // Breite im Kopierfenster

// wrapLines bricht zu lange Zeilen um, statt sie abzuschneiden: am liebsten am
// Punkt zwischen zwei Angaben, nie zwischen Zahl und Einheit („noch ~6“ / „min“).
func wrapLines(l []string, w int) (out []string) {
	for _, s := range l {
		first := ""
		if strings.HasPrefix(s, "⚠ ") || strings.HasPrefix(s, "► ") {
			first = string([]rune(s)[:2]) // Fortsetzung in derselben Farbe
		}
		for runewidth.StringWidth(s) > w {
			cut, dot, at := 0, 0, 0
			var last rune
			for i, c := range s {
				if at += runewidth.RuneWidth(c); at > w {
					break
				}
				if c == ' ' && i > 12 && !unicode.IsDigit(last) {
					cut = i
				}
				if c == '·' && last == ' ' && i > w/2 {
					dot = i
				}
				last = c
			}
			if dot > 0 {
				cut = dot
			}
			if cut == 0 {
				break // ein einziges langes Wort: das kürzt die Anzeige
			}
			out = append(out, strings.TrimRight(s[:cut], " ·"))
			s = first + strings.Repeat(" ", 9-len([]rune(first))) + strings.TrimLeft(s[cut:], " ·")
		}
		out = append(out, s)
	}
	return out
}

// dropPartial löscht die angefangene Datei – sie wird neu geholt und darf nicht
// als fertig durchgehen.
func (r *mtpRun) dropPartial() (name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.bat; b != nil {
		// Mitten im Stapel: was zuletzt auftauchte, ist womöglich unvollständig und
		// kommt weg. Alles davor ist fertig.
		r.batchApply(time.Now(), b.scan())
		fin := map[string]int64{}
		for n, size := range b.have {
			if slices.Contains(b.newest, n) || size == 0 {
				removeTry(b.want[n])
			} else {
				fin[b.want[n]] = size
			}
		}
		r.batchDone(fin)
		return ""
	}
	if name = r.cur; name != "" {
		if r.detour != "" {
			removeTry(r.detour)
			os.Remove(lp(filepath.Dir(r.detour))) // nur, wenn er leer ist
		} else {
			removeTry(name)
		}
	}
	r.detour = ""
	r.cur, r.live = "", 0
	return name
}

func (r *mtpRun) set(f func()) { r.mu.Lock(); f(); r.mu.Unlock() }

// mtpJob: ein Teil der Kopie (ein Eintrag oder ein Speicher) als Skript.
type mtpJob struct {
	name, script, dst string
	full              string // dieser Speicher wird ganz gelesen
	plan              bool   // erst alles einlesen, dann kopieren
	sort              *sorter
	tune              *phoneTune // gemessene Werte, nil = meine Einstellung
}

// afterCopy läuft nach einer vollständigen Kopie noch im selben Fenster und
// liefert Zeilen für die Abschlussmeldung.
type afterCopy func(stop func() bool, show func(string)) string

var mtpCopying atomic.Bool // währenddessen das Gerät nicht nebenher abfragen

// mtpCopyJobs führt die Kopie mit Anzeige und USB-Wächter aus, auf Wunsch mehrmals.
func (a *app) mtpCopyJobs(title, dev string, src []source, whole bool, jobs []mtpJob, after ...afterCopy) {
	if !a.defenderAsk(false) {
		return
	}
	a.copyLoop(title, jobs[0].sort, func() (int, string) { return a.mtpCopyOnce(title, dev, src, whole, slices.Clone(jobs), after...) })
}

func (a *app) mtpCopyOnce(title, dev string, src []source, whole bool, jobs []mtpJob, after ...afterCopy) (missing int, list string) {
	if a.cfg.MtpMode != mtpOff {
		a.usbStandardTip(dev)
	}
	dirs := jobDirs(jobs, func(j mtpJob) (string, *sorter) { return j.dst, j.sort })
	guard := a.defenderOff(dirs...)
	defer guard()
	rest := a.awakeCopying(dirs...)
	defer rest()
	power := a.powerCopy(nil, dirs)
	defer power()
	r := newMtpRun(title, dev)
	r.cpu = startCPU(r.cpuAt)
	defer r.cpu.close()
	r.whole = whole
	var manual atomic.Bool
	r.manual = &manual
	r.mon.loss, r.mon.floor, r.mon.hold = a.cfg.mtpWatch()
	r.batSize, r.mon.hard, r.resp = a.cfg.mtpFilesFor(dev), a.cfg.MtpHard, time.Duration(a.cfg.MtpResp)*time.Second
	r.readMax = time.Duration(a.cfg.MtpRead) * time.Minute
	if t := jobs[0].tune; t != nil {
		r.batSize = min(max(t.Small.Files, 1), mtpMaxFiles)
	}
	extra := ""
	r.sort = jobs[0].sort
	plan := !a.cfg.NoMtpPlan && !a.cfg.PlanOff[phoneKey(dev)]
	mtpCopying.Store(true)
	err := a.busyLive("⚠ Gerät jetzt NICHT im Explorer oder anderswo öffnen!", "   R = USB neu starten   V = Grenze ändern   A = Aggressiv", 78, mtpRows,
		func(c rune) {
			switch c {
			case 'r', 'R':
				manual.Store(true)
			case '+':
				r.set(func() { r.longer(time.Now()) })
			case 'a', 'A':
				a.cfg.fixMtp()
				a.cfg.MtpHard = !a.cfg.MtpHard
				if a.cfg.MtpHard && a.cfg.MtpMode == mtpOff {
					a.cfg.MtpMode = mtpSpeed
				}
				a.cfg.save()
				r.set(func() {
					r.slowOff, r.plugs = false, nil // von Hand geändert: gilt wieder
					r.mon.loss, r.mon.floor, r.mon.hold = a.cfg.mtpWatch()
					r.mon.hard = a.cfg.MtpHard
					r.mon.rest()
					r.beat.rest()
					r.restTill, r.slowRun, r.slowBy = time.Time{}, 0, map[string]int{}
				})
			case 'v', 'V':
				a.cfg.mtpNext()
				a.cfg.save()
				r.set(func() {
					r.slowOff, r.plugs = false, nil // von Hand geändert: gilt wieder
					r.mon.loss, r.mon.floor, r.mon.hold = a.cfg.mtpWatch()
					r.mon.rest()
					r.beat.rest()
					r.restTill, r.slowRun = time.Time{}, 0
				})
			}
		},
		func(stop func() bool, show func(string, []string)) error {
			show(title, []string{"Gerät wird gelesen ..."})
			adbRest()
			devLog("=== %s: %s (Medusa-Stand %s, %s, Dateien gleichzeitig %d)", title, dev, BuildStamp(), a.cfg.mtpText(), r.batSize)
			r.usb = usbLinkOf(mtpNow(dev))
			devLog("USB-Verbindung: %s %s", r.usb, r.usb.warn)
			r.used, r.cap, r.spaceOK = mtpSpaceOf(src)
			devLog("Belegung: lesbar=%v belegt=%d Kapazität=%d ganzer Speicher=%v", r.spaceOK, r.used, r.cap, whole)
			if r.sort != nil {
				show(title, []string{"Schon Einsortiertes wird gesucht ..."})
				if e := r.sort.begin(stop, func(s string) { show(title, []string{s}) }); e != nil {
					return e
				}
				r.sort.tell(r)
			}
			for _, j := range jobs {
				j.plan = plan
				e := a.mtpCopyResilient(r, j, &manual, stop, show)
				r.mu.Lock()
				if j.full != "" {
					phoneCommit(dev, &r.rec, e == nil, j.full)
				} else {
					phoneCommit(dev, &r.rec, e == nil)
				}
				r.mu.Unlock()
				if e != nil {
					return e
				}
			}
			for _, f := range after {
				if t := f(stop, func(s string) { show(title, []string{s}) }); t != "" {
					extra += "\n\n" + t
				}
			}
			return nil
		})
	mtpCopying.Store(false)
	r.cpu.close()
	if r.slowNote != "" {
		extra += "\n\n⚠ " + r.slowNote + "."
	}
	extra += a.sortCopied(r) + a.emptyDirs(r, jobs[0].dst)
	guard() // vor der Abschlussmeldung: Die kann lange offen stehen
	rest()
	extra += power()
	took := a.runDone(r, phoneKey(dev), mtpNow(dev), jobs[0].tune, err == nil)
	mtpForget(dev)
	a.applyMtpFresh()
	r.indexKnown()
	a.reload()
	devLog("Ende: err=%v kopiert=%d Dateien %d Byte, vorhanden=%d, fehlgeschlagen=%d, Resets=%d", err, r.files, r.xfer, r.had, len(r.failed), r.resets)
	r.list = r.writeFailed(jobs[0].dst, title)
	if err != nil && err != errCancelled {
		doneSound(err, 0)
		a.message(title, "⚠ "+err.Error()+"\n\nBis dahin:"+strings.TrimPrefix(r.summary(false), "Fertig.")+took+extra)
		a.missWhat = ""
		return copyBroke, r.listPath(jobs[0].dst)
	}
	if whole {
		r.phone = phoneUse("")
	}
	extra += a.planVerdict(r, dev, err)
	devLog("schon da: %d Byte, nicht lesbare Ordner: %v", r.hadBytes, r.unread)
	doneSound(err, r.missing(err == errCancelled))
	a.message(title, r.allHere(r.summary(err == errCancelled), err)+took+extra)
	a.missWhat = r.misses()
	return r.missing(err == errCancelled), r.listPath(jobs[0].dst)
}

func (r *mtpRun) summary(cancelled bool) string {
	s := "Fertig."
	if cancelled {
		s = "Abgebrochen. Erneut starten setzt fort (Fertiges wird übersprungen)."
	}
	if r.files == 0 || r.xfer == 0 { // sonst steht es unter „Kopiervorgang“, siehe runDone
		s += fmt.Sprintf("\n\n%d Dateien kopiert, Dauer %s", r.files, longDur(time.Since(r.start)))
	}
	if r.had > 0 {
		s += fmt.Sprintf("\n%d Dateien waren schon da (%s), zusammen jetzt %s auf dem PC", r.had, human(r.hadBytes), human(r.xfer+r.hadBytes))
	}
	if got := r.xfer + r.hadBytes; !cancelled && r.whole && r.spaceOK && r.used > got+got/10 {
		s += fmt.Sprintf("\n\nAm Handy sind %s belegt. Mitgezählt sind dort auch Apps, App-Daten und\nAndroid selbst, die das Handy nicht herausgibt.", human(r.used))
		if r.phone != "" {
			s += "\nLaut Handy: " + r.phone + "."
		}
	}
	if n := len(r.unread); n > 0 {
		s += fmt.Sprintf("\n\n⚠ %d Ordner ließen sich nicht öffnen: %s", n, strings.Join(r.unread[:min(n, 8)], ", "))
	}
	if r.resets > 0 {
		s += fmt.Sprintf("\n%d USB-Reset(s), der letzte %s", r.resets, r.last)
	}
	if r.breaks > 0 {
		s += fmt.Sprintf("\n\nadb.exe ist %d-mal abgestürzt, Medusa hat jedes Mal weitergemacht.", r.breaks)
		if r.most > 0 {
			s += fmt.Sprintf("\nJetzt höchstens %d Dateien auf einmal.", r.most)
		}
	}
	switch n := r.changed; {
	case n == 1:
		s += "\n\n1 Datei änderte sich während der Kopie. Sie ist mit ihrem neueren Stand dabei."
	case n > 1:
		s += fmt.Sprintf("\n\n%d Dateien änderten sich während der Kopie. Sie sind mit ihrem\nneueren Stand dabei.", n)
	}
	switch n := r.vanished; {
	case n == 1:
		s += "\n\n1 Datei wurde während der Kopie am Handy gelöscht oder umbenannt."
	case n > 1:
		s += fmt.Sprintf("\n\n%d Dateien wurden während der Kopie am Handy gelöscht oder umbenannt.", n)
	}
	if n := len(r.failed); n > 0 {
		s += fmt.Sprintf("\n\n%d Dateien ließen sich NICHT kopieren:\n", n) + strings.Join(r.failed[:min(n, 8)], "\n")
		if n > 8 {
			s += "\n..."
		}
	}
	if r.list != "" {
		s += "\n\nAlle Problemdateien stehen in „" + r.list + "“ im Zielordner."
	}
	return s
}

// mtpCopyResilient führt einen Teil der Kopie aus und überwacht Tempo und
// Verbindung. Bei Einbruch oder Stillstand: USB-Reset, dann weiter.
func (a *app) mtpCopyResilient(r *mtpRun, j mtpJob, manual *atomic.Bool, stop func() bool, show func(string, []string)) error {
	again := false // der Fahrplan beginnt noch einmal von vorn, ohne Größen
	for first := true; ; first = again {
		again = false
		r.begin()
		if first && j.plan {
			r.set(func() { r.plan = copyPlan{reading: true, since: time.Now()} })
		}
		var trigger atomic.Int32
		var pid atomic.Int64
		written := func() int64 { return procWritten(int(pid.Load())) }
		flag := filepath.Join(os.TempDir(), fmt.Sprintf("medusa-abgelehnt-%d", os.Getpid()))
		os.Remove(flag)
		quit, idle := make(chan struct{}), make(chan struct{})
		go func() { // Messen und Anzeigen, unabhängig vom Kopierskript
			defer close(idle)
			t := time.NewTicker(500 * time.Millisecond)
			defer t.Stop()
			var dlgAt, looked time.Time
			plugged, missing := false, 0
			for {
				select {
				case <-quit:
					return
				case now := <-t.C:
					size := int64(-1)
					r.mu.Lock()
					cur, bat := r.cur, r.bat
					if cur != "" && r.detour != "" { // langer Name: kommt erst an einem kurzen Ort an
						cur = r.detour
					}
					r.mu.Unlock()
					if bat != nil {
						found := bat.scan()
						r.mu.Lock()
						if r.bat == bat {
							size = r.batchApply(now, found)
						}
						r.mu.Unlock()
					} else if cur != "" {
						if st, err := os.Stat(lp(cur)); err == nil {
							size = st.Size()
						}
					}
					tr := r.tick(now, size, written())
					if tr == trigStall && r.mon.loss < 0 && !(bat != nil && size <= 0) { // automatischer Neustart aus: nur prüfen, ob es noch da ist
						if tr = trigNone; !mtpDeviceAlive(r.dev) {
							tr = trigGone
						}
						r.set(func() { r.act = time.Now() })
					}
					if now.Sub(looked) > 3*time.Second { // Abgezogen? Das weiß Windows, ohne das Handy zu fragen.
						looked = now
						if nodes := usbNodes(); len(nodes) > 0 {
							if _, ok := usbNodeOf(nodes, mtpNow(r.dev), mtpUsbID(r.dev)); ok {
								plugged, missing = true, 0
							} else if missing++; plugged && missing >= 2 && tr == trigNone {
								if plugged = mtpDeviceAlive(r.dev); !plugged {
									devLog("Handy ist nicht mehr am USB")
									tr = trigGone
								}
							}
						}
					}
					if h, text := copyDialog(int(pid.Load())); h != 0 { // Windows wartet auf einen Klick
						if dlgAt.IsZero() {
							dlgAt = now
							devLog("Windows-Meldung geschlossen: %s", text)
							r.set(func() { r.dialog = "Windows meldet: " + text })
							os.WriteFile(flag, nil, 0o644) // erst dem Skript sagen, dann schließen
						}
						closeDialog(h)
						if tr = trigNone; now.Sub(dlgAt) > 8*time.Second {
							tr = trigRefuse
						}
						r.set(func() { r.act = now })
					} else {
						dlgAt = time.Time{}
					}
					if manual.Swap(false) {
						tr = trigManual
					}
					if tr != trigNone {
						trigger.CompareAndSwap(trigNone, int32(tr))
						r.set(func() { r.stage = "USB wird neu gestartet ..." })
					}
					show(r.view(now))
				}
			}
		}()
		line := func(l string) {
			r.line(l, written())
			if strings.HasPrefix(l, "X ") && !mtpDeviceAlive(r.dev) {
				trigger.CompareAndSwap(trigNone, trigGone)
			}
		}
		script := a.cfg.mtpPace() + j.script
		if j.tune != nil {
			script = j.tune.vars() + j.script
		}
		if r.noSum {
			script = "$nosum=$true\n" + script
		}
		if r.noSize {
			script = "$nosize=$true\n" + script
		}
		batch := r.batSize
		if r.batMax > 0 {
			batch = min(batch, r.batMax)
		}
		script = fmt.Sprintf("$base=%d; $max=%d\n", r.batSize, batch) + script
		script = "$flag=" + psQuote(flag) + "\n" + psB64List("skip", slices.Concat(r.skip, r.refused, r.skipDir)) + script
		if now := mtpNow(r.dev); now != r.dev { // meldet sich seit einem Neustart anders
			script = "$mtpnow=" + psQuote(now) + "\n" + script
		}
		r.mu.Lock()
		dirs := phoneLists(r.dev, &r.rec)
		r.mu.Unlock()
		if dirs != "" {
			script = "$klist=" + psQuote(dirs) + "\n" + script
		}
		if first && j.plan {
			script = "$phase=1\n" + script
		}
		list := r.knownFile()
		if list != "" {
			script = "$known=" + psQuote(list) + "\n" + script
		}
		err := a.streamCmdPid(func() bool { return stop() || trigger.Load() != trigNone }, line,
			func(p int) { pid.Store(int64(p)) }, psExe(), append(psArgs(), script)...)
		close(quit)
		<-idle
		if list != "" {
			os.Remove(list)
		}
		if dirs != "" {
			os.Remove(dirs)
		}
		tr := trigger.Load()
		if stop() {
			r.dropPartial()
			return errCancelled
		}
		if tr == trigNone && err != nil {
			// Das Gerät antwortet nicht (mehr): warten, bis es wieder da ist, und den
			// Rest holen, statt „fertig“ zu melden oder abzubrechen.
			mtpInvalidate(mtpPrefix + r.dev)
			if r.lost++; r.lost <= 3 || !mtpDeviceAlive(r.dev) || !mtpDeviceHasData(r.dev) {
				devLog("Skript endete vorzeitig (%v), Gerät antwortet nicht", err)
				tr = trigGone
			}
		}
		if tr == trigNone {
			if err != nil {
				return fmt.Errorf("„%s“ ist auf dem Gerät nicht erreichbar.\nHandy entsperren und „Dateiübertragung (MTP)“ prüfen. (%v)", j.name, err)
			}
			if len(r.skip)+len(r.skipDir) > 0 && !r.retried { // zum Schluss die schwierigen Dateien, mit viel Geduld
				devLog("Zweiter Versuch für %d zurückgestellte Dateien und %d Ordner", len(r.skip), len(r.skipDir))
				r.set(func() {
					r.retried, r.blind, r.skip, r.skipDir, r.idle, r.byFile = true, true, nil, nil, 0, map[string]int{}
				})
				continue
			}
			r.set(func() {
				for _, f := range r.skip {
					r.refuse(f, "keine Daten vom Handy, auch nach mehreren Versuchen")
				}
				r.skip = nil
			})
			return nil
		}
		if tr == trigStall && r.sizing && !r.noSum && r.plan.reading && mtpDeviceAlive(r.dev) {
			devLog("Gerät antwortet nicht auf die Frage nach einer Größe (Ordner %q), Fahrplan ohne Größen", r.folder)
			r.set(func() { r.noSum, r.sizing = true, false })
			again = true
			continue
		}
		if tr == trigStall && r.check != "" && !r.noSize && mtpDeviceAlive(r.dev) {
			// Kein USB-Problem: Das Gerät beantwortet die Größenfrage nicht.
			devLog("Gerät antwortet nicht auf die Größenabfrage (%s) – frage ab jetzt nicht mehr", r.check)
			r.noSize = true
			continue
		}
		if tr == trigStall && r.asking && !r.noSize && mtpDeviceAlive(r.dev) {
			devLog("Gerät antwortet nicht auf die Größe einer leeren Datei – frage ab jetzt nicht mehr")
			r.dropPartial()
			r.set(func() { r.noSize, r.asking = true, false })
			continue
		}
		where := r.folder
		if tr == trigStall && r.reading() && r.scanDir != "" && r.scanDir != r.scanRoot {
			devLog("Ordner %q hing beim Einlesen (Fahrplan: %v), kommt ans Ende", where, r.plan.reading)
			r.set(func() {
				if r.plan.reading {
					r.planHung = where
				}
				r.skipDir = append(r.skipDir, r.scanDir)
			})
		}
		if b := r.bat; b != nil && tr == trigStall {
			a.batchCrash(r)
			r.dropPartial()
			none := len(b.have) == 0
			r.set(func() { // erst kleinere Portionen, dann Datei für Datei: so findet sich die Problemdatei
				if len(b.want) > 10 {
					r.batMax = 10
				} else {
					r.batMax = 1
				}
			})
			devLog("Portion blieb stehen (%d von %d da), ab jetzt höchstens %d auf einmal: %s", len(b.have), len(b.want), r.batMax, b.dir)
			mtpInvalidate(mtpPrefix + r.dev)
			if none && mtpDeviceAlive(r.dev) && mtpDeviceHasData(r.dev) { // Handy antwortet: kein USB-Neustart nötig
				continue
			}
		}
		if tr == trigGone {
			a.batchCrash(r)
		}
		batch1, live := r.bat != nil, r.live
		file := r.dropPartial()
		if !batch1 && file != "" && (tr == trigRefuse || tr == trigStall) {
			r.live = live
			pass := tr == trigRefuse || r.mayPass(file) && mtpDeviceAlive(r.dev) && mtpDeviceHasData(r.dev)
			r.live = 0
			if pass { // Handy antwortet, nur diese Datei nicht: übergehen statt neu starten
				r.set(func() {
					why := r.dialog
					if why == "" {
						why = "das Handy gibt sie nicht heraus, vermutlich geschützt"
					}
					r.dialog = ""
					r.passed++
					r.refuse(file, why)
				})
				devLog("Übergangen ohne USB-Neustart: %s", file)
				mtpInvalidate(mtpPrefix + r.dev)
				continue
			}
		}
		if tr == trigRefuse { // Meldung mitten in einer Portion: ab jetzt einzeln
			r.set(func() { r.batMax, r.dialog = 1, "" })
			continue
		}
		if tr == trigGone { // Verbindung weg: warten und weitermachen
			stage := func(s string) { r.set(func() { r.stage = s }); show(r.view(time.Now())) }
			stage("Verbindung zum Handy unterbrochen ...")
			if e := a.usbWaitBack(r, stop, stage, false); e != nil {
				return e
			}
			go r.readLink()
			continue
		}
		why := map[int32]string{trigSlow: "Tempo eingebrochen", trigStart: "langsamer Start", trigStall: "keine Daten mehr", trigManual: "von Hand"}[tr]
		if tr == trigStall && !r.heard && r.noConn >= mtpHaltN { // Neustarts helfen nicht mehr
			stage := func(s string) { r.set(func() { r.stage = s }); show(r.view(time.Now())) }
			if e := a.usbWaitBack(r, stop, stage, true); e != nil {
				return e
			}
			go r.readLink()
			continue
		}
		r.set(func() {
			r.resets++
			r.noConn++
			if tr == trigStall {
				r.byFile[file]++
				if r.heard || r.resets <= 1 {
					r.idle++
				} else {
					r.mute++
				}
			}
		})
		if r.idle > usbMaxIdle { // nie endlos im Kreis
			return fmt.Errorf("Abgebrochen: %d Neustarts hintereinander, ohne dass eine Datei fertig wurde.\nZuletzt im Ordner „%s“, Datei „%s“.\n\nAndere USB-Buchse oder anderes Kabel probieren. Erneut starten setzt fort.", r.idle, where, filepath.Base(file))
		}
		if file != "" && tr == trigStall && r.byFile[file] >= usbMaxFile {
			devLog("Zurückgestellt: %s", file)
			r.set(func() { r.skip = append(r.skip, file) })
		}
		devLog("Reset %d (%s) im Ordner %q bei %q, Tempo %s, Richtwert %s", r.resets, why, where, file, mbs(r.mon.bps), mbs(r.mon.baseline))
		stage := func(s string) { r.set(func() { r.stage = why + ": " + s }); show(r.view(time.Now())) }
		t0 := time.Now()
		show(r.view(t0))
		note, e := a.usbResetFlow(r, stop, stage)
		if e != nil {
			return e
		}
		if tr == trigSlow || tr == trigStart {
			r.slowBack(time.Since(t0))
		}
		res := fmt.Sprintf("%s (%s): %s nach %d s", t0.Format("15:04:05"), why, note, int(time.Since(t0).Seconds()))
		r.set(func() { r.last = res })
		devLog("Reset-Ergebnis: %s", res)
		go r.readLink()
	}
}

// usbResetFlow setzt die USB-Verbindung zurück und wartet, bis das Gerät wieder
// Daten liefert. note = Ergebnis in Kurzform. Fehler nur, wenn abgebrochen wurde.
func (a *app) usbResetFlow(r *mtpRun, stop func() bool, stage func(string)) (note string, err error) {
	stage("USB wird neu gestartet ...")
	note = "Gerät wieder da"
	t0 := time.Now()
	if e := usbReenumerate(mtpNow(r.dev)); e != nil {
		devLog("USB-Reset nicht möglich: %v", e)
		note = "NICHT möglich (" + firstLine(e.Error()) + "), weiter"
	}
	devLog("USB aus/ein: %v", time.Since(t0).Round(100*time.Millisecond))
	return note, a.usbWaitBack(r, stop, stage, false)
}

var errUsbNotFound = errors.New("Gerät nicht gefunden")

// usbPickLine: Aufforderung nach jedem USB-Neustart, wenn die Dateiübertragung am
// Handy nicht als Standard eingestellt ist.
const usbPickLine = "► Bitte jetzt am Handy „Dateiübertragung“ wählen (USB-Meldung antippen)"

// usbStandardTip fragt vor einer Kopie und vor den Tests, ob die Dateiübertragung
// als Standard eingestellt ist – nur dann kommt das Handy nach einem USB-Neustart
// ohne Zutun als Datenträger zurück. Nach einem Ja fragt es bei diesem Handy nicht
// mehr, nach einem Nein erst beim nächsten Programmstart wieder; bis dahin bittet
// Medusa bei jedem Neustart darum.
func (a *app) usbStandardTip(dev string) {
	if a.cfg.UsbTip[dev] || a.tipAsked[dev] {
		return
	}
	if a.tipAsked == nil {
		a.tipAsked = map[string]bool{}
	}
	a.tipAsked[dev] = true
	if a.choose("Dateiübertragung automatisch? "+dev,
		"Verbindet sich das Handy von selbst mit „Dateiübertragung“?\n"+
			"Nur dann geht es nach einem USB-Neustart ohne dich weiter. Bei „Nein“\n"+
			"bittet Medusa dich nach jedem Neustart, sie am Handy zu wählen.\n\n"+
			"So stellst du es einmal am Handy ein:\n"+
			"1. Einstellungen › System › Entwickleroptionen\n"+
			"2. „Standard-USB-Konfiguration“ antippen\n"+
			"3. „Dateiübertragung“ wählen\n"+
			"4. Displaysperre für die Dauer der Kopie ausschalten – gesperrte Handys\n"+
			"   geben nach einem Neustart der Verbindung keine Daten heraus.\n\n"+
			"Fehlen die Entwickleroptionen: Einstellungen › Über das Telefon,\n"+
			"dort siebenmal auf „Build-Nummer“ tippen.", false, "Ja, ist eingestellt", "Nein") == 0 {
		m := map[string]bool{dev: true}
		for k := range a.cfg.UsbTip {
			m[k] = true
		}
		a.cfg.UsbTip = m
		a.cfg.save()
	}
}

// usbLink: mit welchem USB-Standard das Gerät verbunden ist.
type usbLink struct{ std, max, warn string }

func (l usbLink) String() string {
	if l.std == "" {
		return "unbekannt"
	}
	return l.std + " (" + l.max + ")"
}

// ifaceID macht aus dem Pfad einer Geräteschnittstelle die Gerätekennung.
func ifaceID(p string) string {
	p = strings.TrimPrefix(p, `\\?\`)
	if i := strings.LastIndex(p, "#{"); i >= 0 {
		p = p[:i]
	}
	return strings.ReplaceAll(p, "#", `\`)
}

// usbLinkName übersetzt die Angaben des USB-Hubs. speed: 0 Low, 1 Full, 2 High,
// 3 Super; flags: Bit 0 läuft mit SuperSpeed, 1 kann SuperSpeed, 2 läuft mit
// SuperSpeed+, 3 kann SuperSpeed+.
func usbLinkName(speed byte, flags uint32) usbLink {
	switch {
	case flags&4 != 0:
		return usbLink{"USB 3.1", "10 Gbit/s", ""}
	case flags&1 != 0 || speed == 3:
		return usbLink{"USB 3.0", "5 Gbit/s", ""}
	case speed == 2 && flags&2 != 0:
		return usbLink{"USB 2.0", "480 Mbit/s", "Gerät könnte USB 3 – Kabel oder Anschluss bremst"}
	case speed == 2:
		return usbLink{"USB 2.0", "480 Mbit/s", ""}
	case speed == 1:
		return usbLink{"USB 1.1", "12 Mbit/s", "Nur USB 1.1! Kabel oder Anschluss prüfen (evtl. defekt)"}
	}
	return usbLink{"USB 1.0", "1,5 Mbit/s", "Nur USB 1.0! Kabel oder Anschluss prüfen (evtl. defekt)"}
}

// short: für die Laufwerksübersicht.
func (l usbLink) short() string { return l.std }

// mtpSpaceOf: Belegung und Kapazität der beteiligten Speicher – direkt aus der
// Laufwerksinfo, ohne Dateien zu zählen.
func mtpSpaceOf(src []source) (used, capB int64, ok bool) {
	seen := map[string]bool{}
	for _, s := range src {
		segs := mtpSegments(s.path)
		if len(segs) == 0 || seen[segs[0]] {
			continue
		}
		seen[segs[0]] = true
		u, c, o := mtpSpace(mtpPrefix + mtpDeviceName(s.path) + `\` + segs[0])
		if !o {
			return 0, 0, false
		}
		used += u
		capB += c
	}
	return used, capB, len(seen) > 0
}

// parseSpace wertet die Antwort der Laufwerksinfo aus: „R <Kapazität> <frei>“ in
// Byte oder, wenn das Gerät nur Text liefert, „T <gesamt>|<frei>“ („51,2 GB“).
func parseSpace(out string) (used, capB int64, ok bool) {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		var c, f int64
		if s, is := strings.CutPrefix(l, "R "); is {
			if n := strings.Fields(s); len(n) == 2 {
				c, _ = strconv.ParseInt(n[0], 10, 64)
				f, _ = strconv.ParseInt(n[1], 10, 64)
			}
		} else if s, is := strings.CutPrefix(l, "T "); is {
			a, b, _ := strings.Cut(s, "|")
			c, f = parseSizeText(a), parseSizeText(b)
		}
		if c > 0 && f >= 0 && f <= c && !(f == 0 && strings.HasPrefix(l, "T ")) {
			return c - f, c, true
		}
	}
	return 0, 0, false
}

func parseSizeText(s string) int64 {
	s = strings.TrimSpace(strings.NewReplacer("\u00a0", " ", "\u200e", "", "\u200f", "", ",", ".").Replace(s))
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i <= 0 {
		return 0
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0
	}
	switch u := strings.ToUpper(strings.TrimSpace(s[i:])); {
	case strings.HasPrefix(u, "T"):
		n *= 1 << 40
	case strings.HasPrefix(u, "G"):
		n *= 1 << 30
	case strings.HasPrefix(u, "M"):
		n *= 1 << 20
	case strings.HasPrefix(u, "K"):
		n *= 1 << 10
	}
	return int64(n)
}

var devLogMu sync.Mutex

// devLog: Protokoll der Geräte-Kopien (%APPDATA%\MedusaCommander\mtp-log.txt).
func devLog(format string, args ...any) {
	devLogMu.Lock()
	defer devLogMu.Unlock()
	p := filepath.Join(appDir(), "mtp-log.txt")
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		os.Remove(p)
	}
	if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, time.Now().Format("02.01. 15:04:05 ")+format+"\n", args...)
		f.Close()
	}
}

// indexKnown trägt die Ordner mit den kopierten Dateien im Laufwerks-Index nach.
func (r *mtpRun) indexKnown() {
	if r.sort != nil { // das Einsortieren trägt es nach
		return
	}
	var ch idxChange
	r.mu.Lock()
	for p := range r.known {
		if kindOf(p) != 0 {
			ch.files(p)
		}
	}
	r.mu.Unlock()
	ch.apply()
}

// copyPlan: Schritt 1 liest alle Ordner, Schritt 2 kopiert Ordner für Ordner.
type copyPlan struct {
	reading     bool
	since       time.Time
	dirs, files int   // bisher gelesen
	bytes       int64 // ihre Größe, soweit bekannt
	blank       int   // Dateien ohne Größe
	total       int   // Dateien insgesamt, samt der schon vorhandenen (0 = unbekannt)
	base        int   // davon erledigt, als das Kopieren begann
	at          time.Time
}

// size: „, 3,4 GB“ beim Einlesen, solange fast alle Größen bekannt sind.
func (p *copyPlan) size() string {
	if p.bytes == 0 || p.blank*20 > p.files {
		return ""
	}
	return ", " + human(p.bytes)
}

// planText: „ · 12 von 4.567 erledigt (12 %)“ nach der Zahl der Dateien.
func (r *mtpRun) planText() string {
	n := r.files + r.packed + r.had
	if r.plan.total == 0 || n > r.plan.total {
		return ""
	}
	return fmt.Sprintf("  ·  %s von %s erledigt (%d %%)", thousands(int64(n)), thousands(int64(r.plan.total)), n*100/r.plan.total)
}

// remain: was noch zu kopieren ist, -1 = nicht bekannt. Über MTP sind nur die
// Dateien gezählt und, wenn das Handy sie nennt, ihre Größen; die Belegung enthält auch Apps.
func (r *mtpRun) remain() (bytes int64, files int) {
	bytes, files = -1, -1
	if r.plan.total > 0 {
		files = max(r.plan.total-r.files-r.packed-r.had, 0)
	}
	switch {
	case r.adb && r.total > 0:
		bytes = max(r.total-r.shown, 0)
	case r.sum > 0 && files >= 0:
		if bytes = max(r.sum-r.shown, 0); bytes == 0 && files > 0 {
			bytes = -1 // die Schätzung lag daneben
		}
	case files < 0 && r.whole && r.spaceOK:
		bytes = max(r.used-r.shown, 0)
	}
	return bytes, files
}

// planVerdict: Schritt 1 hing an einem Ordner. Ließ er sich später doch lesen,
// lag es am Tempo: Dieses Handy bekommt künftig wieder Lesen und Kopieren im
// Wechsel. Sonst liegt es am Ordner.
func (a *app) planVerdict(r *mtpRun, dev string, err error) string {
	if r.planHung == "" || err != nil {
		return ""
	}
	if slices.Contains(r.unread, r.planHung) {
		devLog("Fahrplan hing am Ordner %q, auch allein nicht lesbar: liegt am Ordner", r.planHung)
		return "\n\nDer Ordner „" + r.planHung + "“ blieb zweimal beim Einlesen hängen. Es liegt an\ndiesem Ordner, nicht am Tempo. Alles andere ist kopiert."
	}
	devLog("Fahrplan hing am Ordner %q, später problemlos gelesen: liegt am Tempo, künftig im Wechsel", r.planHung)
	m := map[string]bool{phoneKey(dev): true}
	for k := range a.cfg.PlanOff {
		m[k] = true
	}
	a.cfg.PlanOff = m
	a.cfg.save()
	return "\n\nAlle Ordner am Stück einzulesen war diesem Handy zu viel (hing bei\n„" + r.planHung + "“, später ging es). Medusa liest und kopiert bei ihm\nab jetzt wieder abwechselnd. Ändern: Medusa › MTP-Einstellungen."
}

// haltLines: Medusa hat angehalten, bis das Handy neu eingesteckt ist.
func (r *mtpRun) haltLines() []string {
	return wrapLines([]string{
		"",
		fmt.Sprintf("⚠ ANGEHALTEN: %d USB-Neustarts, aber keine Verbindung zum Handy", mtpHaltN),
		"",
		"► Bitte das Handy abziehen und wieder einstecken.",
		"► Danach entsperren und, falls es fragt, „Dateiübertragung“ wählen.",
		"",
		"Medusa macht dann von selbst dort weiter, wo sie aufgehört hat.",
		"Klappt es nicht: andere USB-Buchse oder anderes Kabel nehmen.",
		"",
		"Handy:   " + r.stage,
		fmt.Sprintf("Bisher:  %d Dateien kopiert, %s", r.files+r.packed, human(r.shown)),
	}, mtpWidth)
}

// Note schreibt eine Zeile ins Protokoll (für das Hauptprogramm).
func Note(format string, args ...any) { devLog(format, args...) }
