package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattn/go-runewidth"
	"medusa2/tcl"
)

const version = "2.0"
const credit = "powered by Lucifer Joshua — I Am!"

type app struct {
	power           *powerSet                  // Platten der Kopie, die gerade in busyLive läuft
	defNews         atomic.Pointer[string]     // Ergebnis des Nachsehens bei Defender, noch nicht gezeigt
	missWhat        string                     // was bei der letzten Handy-Kopie fehlt, für die Rückfrage
	defAsked        bool                       // vor dem Geschwindigkeitstest schon nach Defender gefragt
	tipAsked        map[string]bool            // seit dem Start schon nach der Dateiübertragung gefragt
	devSeen         atomic.Pointer[[2]devView] // für watchDeviceRefresh, siehe shareDev
	s               tcl.Screen
	w, h            int
	p               [2]*panel
	act             int
	cmd             lineEdit
	history         []string
	histPos         int
	cfg             config
	quit            bool
	infoPath        string
	infoDisk        diskInfo
	spacePath       string // dafür gelten die nächsten drei
	spaceAt         time.Time
	spaceFree       int64
	spaceAll        int64
	mtpFresh        map[string][]mtpEntry    // frisch gelesene Handy-Ordner, noch nicht angezeigt
	pendingPhones   []plug                   // neu erkannte Handys für den Selbsttest
	formDec         map[string]func(float64) // dasselbe mit Komma
	formNum         map[string]func(int)     // Felder in form, in die man Zahlen tippen kann
	hidden          bool                     // Ctrl+O
	mouseX          int
	mouseY          int
	zoomX           [2]int     // Größenregler unter den Symbolen, 0 = keiner
	docOf           string     // Dokument in der Voransicht
	docZ            float64    // so groß, 1 = normal
	docAt           [2]float64 // welcher Teil der Seite, 0 = oben links, 1 = unten rechts
	still           bool       // mit dem Rad geblättert oder gezoomt: keine Voransicht, bis sich die Maus bewegt
	mouseAt         time.Time  // wann der Zeiger zuletzt bewegt wurde
	kbMode          bool       // zuletzt mit den Pfeiltasten geblättert: Voransicht folgt dem Cursor
	keyAt           time.Time  // wann zuletzt geblättert wurde
	kbTimer         *time.Timer
	regions         []region     // Hilfetext-Flaechen der aktuellen Ausgabe
	keepOut         rect         // offenes Menü: Die Erklärung kommt daneben, nicht darüber
	psi             bool         // Strg+P schreibt im Eingabefeld ein Ψ
	check           *choiceCheck // Häkchen für das nächste Fenster (choose)
	tipShown        bool         // ob gerade eine Blase/Vorschau sichtbar ist
	hov1, hov2      *time.Timer
	hov0            *time.Timer
	run             runner    // Name, der gerade als Lauftext läuft
	drag            dragState // Linie oder Spaltenkopf wird gerade gezogen
	gripKind        int       // zuletzt angefasst (für Doppelklick = wieder normal)
	gripI, gripJ    int
	gripTime        time.Time
	formDraw        func(x, y, w int) // zeichnet in form eine lebende Zeile über den Feldern
	lastClick       time.Time
	lastClickK      int
	lastClickP      int
	prevButtons     tcl.ButtonMask
	netHosts        []netHost // gefundene Computer im Netzwerk
	netUser         string    // zuletzt benutzter Anmeldename
	queueOpen       bool      // Warteschlange in der Leiste aufgeklappt
	queueRow        int       // Zeile zum Auf-/Zuklappen (-1 = keine)
	queueX          int
	pinPath         string // fixierte Voransicht (groß gescrollt, liegt über der Maus)
	pinSide         int
	shown           string // gerade gezeigte Voransicht
	shownOf         string // die Datei dazu (am Handy eine andere als die geholte)
	shownSide       int
	sndBtn          [3]int    // Knopf „Ton“ darin (x, y, Breite)
	leaveAt         time.Time // Maus hat die Datei verlassen, siehe keepPreview
	leaving         bool
	leftFrom        [2]int
	rested          [2]int // hier stand die Maus, als die Voransicht aufging
	boxDist         int
	tiles           []Tile
	pinArm          bool      // gerade vergrößert: beim nächsten Zeichnen prüfen, ob fixiert wird
	prevBox         [4]int    // Rahmen der zuletzt gezeigten Voransicht (x, y, w, h)
	clickLock       time.Time // nach Doppelklick kurz keine Klicks annehmen
	fakeHover       bool
	drives          []driveInfo
	diskMu          sync.Mutex
	diskByRoot      map[string]diskInfo
	diskLooks       map[string]*diskLook // Platten, die noch nicht geantwortet haben
	lateDirs        chan lateDir         // beim Start zu langsame Ordner
	lateWait        [2]lateDir           // auf die Medusa noch wartet
	jobsMu          sync.Mutex
	jobs            []*task
	jobReports      []jobReport
	longWait        []longItem // zu lange Namen, bis alle Aufträge fertig sind
	jobWake         chan struct{}
	liveAt          time.Time // siehe live.go
	liveNext        time.Time
	liveDirs        []string // dorthin wird gerade vom Handy kopiert
	driveMu         sync.Mutex
	pendingDrives   []string
	pendingArchives []archiveHit // Geräte mit vorhandenem Archiv -> „aktualisieren?"
	devRefresh      bool         // Hintergrund: Geräteordner hat sich geändert -> auffrischen
	work            []string     // zuletzt bearbeitete Arbeitsverzeichnisse (max. 10)
	drvZone         [2][2]int    // Klickbereich des Laufwerke-Buttons je Spalte
	netZone         [2][2]int    // Klickbereich des Netzwerk-Buttons je Spalte
	histZone        [2][2]int    // Klickbereich des Verlauf-Buttons je Spalte (x0,x1)
}

// Run startet die Medusa-Oberfläche auf dem übergebenen Bildschirm (von der GUI).
var done atomicBool

func Done() bool { return done.get() }

// Stufe des 3D-Hintergrunds. Die Oberfläche stellt sie ein, der GPU-Teil (main)
// liest sie in jedem Bild über BgQuality.
const (
	BgFull  = iota // volle Animation
	BgLow          // gleiche Würmer, aber als grobe Polygone, weiterhin animiert
	BgStill        // Standbild: einmal in voller Qualität aufgenommen, dann steht alles
	bgCount
)

var (
	bgQuality int32
	bgNames   = [bgCount]string{"volle Animation", "wenig Details", "Standbild"}
)

// BgQuality: die eingestellte Stufe, bei voll ausgelastetem PC weniger (bgauto.go),
// Standbild, solange eine KI rechnet (bgai.go).
func BgQuality() int {
	if bgAIName() != "" {
		return BgStill
	}
	return int(max(atomic.LoadInt32(&bgQuality), atomic.LoadInt32(&bgAuto)))
}

// StillImagePath ist die gespeicherte Aufnahme für das Standbild. Damit läuft
// das 3D nach einem Neustart im Standbild gar nicht erst an.
func StillImagePath(face bool) string {
	return filepath.Join(appDir(), map[bool]string{false: "hintergrund.png", true: "hintergrund-gesicht.png"}[face])
}

// BgFace: Das Medusa-Gesicht schaut zwischen den Tentakeln hervor.
func BgFace() bool { return !bgNoFace.Load() }

var bgNoFace atomic.Bool

// FaceDepth: Stellung des Reglers „Gesicht“ vom letzten Mal.
func FaceDepth() float64 {
	b, err := os.ReadFile(faceFile())
	if v, e := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil && e == nil && v >= 0 && v <= 1 {
		return v
	}
	return 0.88
}

func SaveFaceDepth(v float64) {
	os.WriteFile(faceFile(), strconv.AppendFloat(nil, v, 'f', 3, 64), 0o644)
}

func faceFile() string { return filepath.Join(appDir(), "gesicht.txt") }

func (a *app) toggleFace() {
	a.cfg.NoFace = !a.cfg.NoFace
	bgNoFace.Store(a.cfg.NoFace)
	a.cfg.save()
}

// setBg stellt die Stufe um und merkt sie sich sofort (überlebt den Neustart).
// Menü, Einstellungen und Tasten gehen alle hier durch.
func (a *app) setBg(q int) {
	q = (q%bgCount + bgCount) % bgCount
	atomic.StoreInt32(&bgQuality, int32(q))
	if a.cfg.BgQuality != q {
		atomic.StoreInt32(&bgAuto, 0) // sofort sichtbar, auch unter Volllast
		atomic.StoreInt32(&bgWeak, 0) // neuer Versuch
		bgFresh.Store(true)
		bgHand.Store(bgAI.Load() != nil)
		a.cfg.BgQuality, a.cfg.BgWeak = q, 0
		a.cfg.save()
	}
}

func (a *app) cycleBg() { a.setBg(a.cfg.BgQuality + 1) }

func Run(s tcl.Screen) {
	defer done.set()
	osInit()
	adbEnv()
	defer s.Fini()
	CrashStep("Einstellungen lesen")
	a := &app{s: s, cfg: loadConfig(), diskByRoot: map[string]diskInfo{}, jobWake: make(chan struct{}, 1)}
	thumbOff.Store(a.cfg.NoThumbDisk)
	adbUserOff.Store(a.cfg.NoAdb)
	adbPrioWant.Store(int32(a.cfg.adbPrio()))
	adbShowMtp.Store(a.cfg.AdbMtp)
	a.setBg(a.cfg.BgQuality)
	bgNoFace.Store(a.cfg.NoFace)
	bgAutoOff.Store(a.cfg.NoBgAuto)
	bgAIOff.Store(a.cfg.NoBgAI)
	if a.cfg.BgWeak = min(max(a.cfg.BgWeak, 0), BgStill); !a.cfg.NoBgAuto {
		atomic.StoreInt32(&bgAuto, int32(a.cfg.BgWeak))
		atomic.StoreInt32(&bgWeak, int32(a.cfg.BgWeak))
	}
	wd, _ := os.Getwd()
	for i := range a.p { // vor allem, was nebenher läuft
		a.p[i] = &panel{sort: "name", path: wd, disks: a.driveDiskSoon, facts: a.driveFacts}
	}
	instance = a
	a.work = a.cfg.Work
	go a.runQueue()
	a.setAwake()
	go a.watchDrives()
	go a.watchMtpDriver()
	go watchAdbPrio()
	go a.watchBgLoad()
	go watchBgAI()
	for n := range a.cfg.UsbTip {
		mtpNames = append(mtpNames, n)
	}
	go usbRepair(mtpNames) // nach einem abgebrochenen USB-Neustart ausgeschaltet geblieben?
	enableReadAll()        // als Administrator: auch Dateien ohne eigenes Leserecht lesen
	go restoreNetDrives()  // Netzlaufwerke auch im Administrator-Modus zeigen
	soundOff.Store(a.cfg.NoVideoSound)
	toneMute.Store(a.cfg.NoDoneSound)
	go vlcExe() // VLC in den Programmverzeichnissen suchen
	s.SetStyle(tcl.StyleDefault.Background(colBlack).Foreground(colText))
	s.EnableMouse(tcl.MouseButtonEvents | tcl.MouseMotionEvents)
	a.resize(nil)
	CrashStep("Frist")
	if !a.fristGate() {
		return
	}
	CrashStep("Index")
	a.startIndexer() // Laufwerke im Hintergrund vorab durchsuchen (abschaltbar)
	go a.watchDeviceRefresh()
	go a.watchLoading()
	for _, arg := range os.Args[1:] {
		if arg == "/defender" {
			a.cfg.Defender = true // nach Neustart als Administrator
		}
	}
	if slowEdition {
		a.cfg.Defender = false
	}
	go a.startDefender(a.cfg.Defender, a.cfg.DefenderSeen)
	if h := os.Getenv("MEDUSA_FAKEHOVER"); h != "" { // nur für Screenshots
		fmt.Sscanf(h, "%d,%d", &a.mouseX, &a.mouseY)
		a.mouseAt = time.Unix(0, 0)
		a.fakeHover = true
	}
	CrashStep("Ordner öffnen")
	driveSeen.onLate(a.queueDevRefresh)
	lx.mu.Lock()
	lx.news = a.queueDevRefresh
	lx.mu.Unlock()
	ready := a.startNote("Medusa öffnet die letzten Ordner …")
	a.startDirs([2]string{a.cfg.Left, a.cfg.Right}, wd)
	ready()
	CrashStep("Laufwerke")
	ready = a.startNote("Medusa sieht nach den Laufwerken …")
	a.drives = listDrives()
	a.startDisks(a.drives, startWait)
	ready()
	for i, p := range a.p {
		if p.path == computerPath {
			a.p[i].loadComputer(a.drives, "")
		}
	}
	for i, t := range []bool{a.cfg.TreeL, a.cfg.TreeR} {
		if t {
			a.p[i].toggleTree(a.drives)
		}
	}
	launchPath, orchestrate := launchArgs()
	if launchPath != "" {
		a.p[0].load(launchPath, "")
		a.act = 0
	}
	CrashStep("Starttest")
	a.crashNote()
	if a.cfg.Welcomed {
		if launchPath == "" { // beim Explorer-Start nicht erst testen
			a.startTest()
		}
	} else {
		a.welcome()
	}
	if orchestrate {
		a.organize()
	}
	// Ereignisgesteuert zeichnen: ein komplettes Neuzeichnen nur, wenn sich
	// wirklich etwas ändert. Kein Dauertakt -> flüssige Reaktion auch auf
	// langsamen Konsolen. Tooltips/Vorschau kommen über kurze Timer, die
	// laufende Warteschlange frischt sich selbst auf.
	CrashStep("fertig")
	needDraw := true
	for !a.quit {
		if r, ok := a.popReport(); ok {
			if r.costKey != "" {
				m := map[string]copyCost{r.costKey: r.cost}
				for k, v := range a.cfg.CopyCost {
					if k != r.costKey {
						m[k] = v
					}
				}
				a.cfg.CopyCost = m
				a.cfg.save()
			}
			proto := r.task != nil && r.task.proto
			if !proto || r.bad || r.task.j.cancelled.Load() || r.task.plan.empty.n > 0 { // sonst steht alles im Protokoll
				a.showReport(r)
			}
			for _, f := range r.badNames {
				a.longWait = append(a.longWait, longItem{f, r.task})
			}
			if proto {
				a.showCopyLog(r.task.copyLog(r.title), r.text)
			}
			a.reload() // Zielpanel zeigt die kopierten Dateien sofort
			needDraw = true
		}
		if l := a.longReady(); len(l) > 0 {
			a.fixNames(l)
			needDraw = true
		}
		if root, ok := a.popNewDrive(); ok {
			a.newDriveDialog(root)
			needDraw = true
		}
		if h, ok := a.popArchivePrompt(); ok { // Gerät mit vorhandenem Archiv angeschlossen
			a.archiveUpdateDialog(h)
			needDraw = true
		}
		if idxChanged.Swap(false) && (isLocalAgg(a.p[0].path) || isLocalAgg(a.p[1].path) || starsStale(a.p[0]) || starsStale(a.p[1])) {
			a.reload() // neuer Index: offene Sammelansicht auffrischen
			needDraw = true
		}
		if s, ok := popAdbHint(); ok { // Handy mit USB-Debugging angeschlossen, noch nicht zugelassen
			a.adbAllowDialog(s)
			needDraw = true
		}
		if p := a.defNews.Swap(nil); p != nil {
			a.showDefNews(*p)
			needDraw = true
		}
		if s, ok := popAdbCrash(); ok { // adb.exe stürzt ständig ab und ist jetzt aus
			a.adbCrashDialog(s)
			needDraw = true
		}
		if s, ok := popNoMtp(); ok { // Handy da, aber Dateiübertragung am Handy aus
			a.noMtpDialog(s)
			needDraw = true
		}
		if key, ok := a.popPhoneTest(); ok { // Handy angesteckt
			a.phonePlugged(key)
			needDraw = true
		}
		if a.applyLive(time.Now()) {
			needDraw = true
		}
		if a.applyMtpFresh() {
			needDraw = true
		}
		if a.popLateDir() {
			needDraw = true
		}
		if a.popDevRefresh() { // Geräteordner im Hintergrund aktualisiert
			a.reload()
			needDraw = true
		}
		if previewDirty.Swap(false) {
			needDraw = true
		}
		a.shareDev()
		menuOpen.Store(false)
		if needDraw {
			a.draw()
			needDraw = false
		}
		a.drawTip()
		a.drawImageHover()
		if !a.hidden {
			_, c := a.cmd.view(max(a.w-a.promptW()-1, 1))
			s.ShowCursor(a.promptW()+c, a.h-2)
		}
		a.s.Show()
		s.HideCursor()
		a.regions = a.regions[:0]
		// Erst auf ein Ereignis warten, dann den GANZEN Schub abarbeiten und
		// erst danach EINMAL neu zeichnen. So lösen die vielen Maus-Ereignisse
		// eines Klicks nicht Dutzende Neuaufbauten aus (Ursache der Verzögerung).
		ev := a.s.PollEvent()
		for ev != nil {
			if a.handleEvent(ev) {
				needDraw = true
			}
			if a.updateRun() {
				needDraw = true
			}
			if !a.s.HasPendingEvent() {
				break
			}
			ev = a.s.PollEvent()
		}
	}
	phonePv.clean()
	defHeld.flush()
	a.cfg.Left, a.cfg.Right = a.lastDir(0), a.lastDir(1)
	a.cfg.Work = a.work
	a.cfg.TreeL, a.cfg.TreeR = a.p[0].tree, a.p[1].tree
	a.cfg.save()
	thumbs.save()
	lxSync()
}

func (a *app) prompt() string {
	p := a.p[a.act].path
	if p == computerPath {
		p = "Computer"
	}
	return tail(p, max(a.w/2, 10)) + ">"
}
func (a *app) promptW() int { return runewidth.StringWidth(a.prompt()) }

var fkeys = []string{"Hilfe", "Medusa", "Ansehen", "Bearb", "Kopie", "Umben", "MkDir", "Lösch", "Menü", "Ende"}

// handleEvent verarbeitet ein Ereignis und meldet, ob neu gezeichnet werden muss.
func (a *app) handleEvent(ev tcl.Event) bool {
	switch e := ev.(type) {
	case *tcl.EventResize:
		a.resize(e)
		return true
	case *tcl.EventKey:
		if e.Key() == tcl.KeyEscape && a.pinPath != "" { // fixierte Voransicht schließen
			a.pinPath, a.still = "", true
			a.hidePreview()
			return true
		}
		switch e.Key() {
		case tcl.KeyUp, tcl.KeyDown, tcl.KeyPgUp, tcl.KeyPgDn, tcl.KeyHome, tcl.KeyEnd, tcl.KeyTab, tcl.KeyInsert:
			// Blättern: Voransicht folgt dem Cursor (nach kurzer Pause, damit beim
			// schnellen Durchscrollen nicht jede Datei geladen wird)
			a.kbMode, a.keyAt, a.pinPath = true, time.Now(), ""
			if a.kbTimer != nil {
				a.kbTimer.Stop()
			}
			a.kbTimer = time.AfterFunc(kbPreviewDelay+30*time.Millisecond, func() { a.s.PostEvent(tcl.NewEventInterrupt(nil)) })
		default:
			a.kbMode = false
		}
		a.key(e)
		return true
	case *tcl.EventMouse:
		x, y := e.Position()
		moved := x != a.mouseX || y != a.mouseY
		if moved {
			a.mouseX, a.mouseY, a.mouseAt, a.still = x, y, time.Now(), false
			a.kbMode = false // Maus bewegt: Voransicht folgt wieder der Maus
			a.armHover()
		}
		hadTip := a.tipShown
		held := a.drag.kind != 0
		a.mouse(e)
		kind, _, _ := a.gripAt(x, y)
		gripOn.Store(kind != 0 || a.drag.kind == dragSplit || a.drag.kind == dragLine)
		// Neu zeichnen nur bei Klick/Rad oder um eine sichtbare Blase zu entfernen.
		return e.Buttons() != 0 || hadTip || held
	case *tcl.EventInterrupt:
		return a.jobsActive() > 0
	}
	return false
}

func (a *app) draw() {
	a.tiles = nil
	defer func() { setTiles(a.tiles) }()
	a.tipShown = false
	for y := range a.h {
		a.ghost(0, y, strings.Repeat(" ", a.w), colText)
	}
	if a.w < 60 || a.h < 16 {
		a.solid(0, 0, "Fenster bitte größer ziehen", colWarn, colBlack)
		return
	}
	if a.p[0] == nil {
		return
	}
	if !a.hidden {
		a.drawPanel(0)
		a.drawPanel(1)
		a.drawLate()
	}
	if a.hidden {
		tileRest()
	} else if !a.p[0].thumbs && !a.p[1].thumbs {
		a.tileStock(a.p[a.act], true)
	}
	pw := a.promptW()
	a.ghost(0, a.h-2, a.prompt(), colText)
	s, _ := a.cmd.view(a.w - pw - 1)
	a.ghost(pw, a.h-2, s, colDir)
	a.drawQueueStrip()
	a.drawLoading()
	a.drawMtpSetup()
	a.drawAdbPause()
	a.drawKeys(fkeys)
}

var keyTips = []string{
	"Hilfe und Tastenübersicht (F1)",
	"Medusa-Menü: Autotest, Dauertest, Defender, Animation, Einstellungen (F2)",
	"Ansehen: Datei anzeigen; bei einem Ordner seine Größe berechnen (F3)",
	"Bearbeiten: Datei im Editor öffnen (F4)",
	"Kopieren in die andere Spalte, mit allen Platten-Einstellungen (F5)",
	"Umbenennen oder Verschieben in die andere Spalte (F6)",
	"Neuen Ordner anlegen (F7)",
	"Löschen in den Papierkorb (F8)",
	"Menüzeile öffnen (F9)",
	"Programm beenden (F10)",
}

// Signature ist die Signatur, die die Grafik rechts in der Kopfzeile zeigt –
// mit Farbverlauf von grün nach gold.
func Signature() (text string, from, to [3]uint8) {
	f, t := rgbOf(colTitle), rgbOf(colMark)
	return "✦ LUCIFER JOSHUA · I AM! ✦",
		[3]uint8{uint8(f[0]), uint8(f[1]), uint8(f[2])},
		[3]uint8{uint8(t[0]), uint8(t[1]), uint8(t[2])}
}

func (a *app) drawKeys(names []string) {
	cw := a.w / 10
	for i, n := range names {
		x := i * cw
		num := fmt.Sprint(i + 1)
		x2 := a.solid(x, a.h-1, num, colText, colBlack)
		a.solid(x2, a.h-1, fit(n, cw-len(num)-1), colBlack, colCursor)
		if i < len(keyTips) {
			a.tip(x, a.h-1, cw, keyTips[i])
		}
	}
}

func (a *app) reload() {
	defer a.startNote("Medusa liest die Ordner neu …")()
	a.drives = listDrives()
	here := map[string]bool{}
	for _, d := range a.drives {
		here[strings.ToUpper(filepath.VolumeName(d.root))] = true
	}
	a.diskMu.Lock()
	for k := range a.diskByRoot { // abgezogen: Unter dem Buchstaben kann gleich etwas anderes stecken
		if !here[strings.ToUpper(filepath.VolumeName(k))] {
			delete(a.diskByRoot, k)
		}
	}
	for k := range a.diskLooks {
		if !here[strings.ToUpper(filepath.VolumeName(k))] {
			delete(a.diskLooks, k)
		}
	}
	a.diskMu.Unlock()
	for _, p := range a.p {
		f := ""
		if e := p.current(); e != nil {
			f = e.name
			if p.path == computerPath {
				f = e.path
			}
		}
		path := p.path
		if mtpIsPath(path) {
			path = mtpFixPath(path)
		}
		moved := false
		for _, r := range adbRoute(path, mtpDevices(), adbDevices()) { // Standard-Route ausgeblendet: derselbe Ordner über USB-Debugging
			if moved = p.load(r, f) == nil; moved {
				break
			}
		}
		if moved {
			continue
		}
		if isDevicePath(path) { // Geräteordner frisch lesen (nach Kopieren/Löschen/extern)
			deviceInvalidate(path)
		}
		for {
			err := p.load(path, f)
			if _, rest := errors.AsType[adbPause](err); err == nil || rest { // USB-Debugging ruht: Ansicht stehen lassen
				break
			}
			// Ordner verschwunden: nach oben ausweichen
			up, ok := parentDir(path)
			if !ok {
				break
			}
			path = up
		}
	}
	a.infoPath, a.spacePath = "", "?"
}

func (a *app) enter(p *panel, path, focus string) {
	switch {
	case mtpIsPath(path), adbIsPath(path), idevIsPath(path): // schon absoluter Geräte-Pfad
	case mtpIsPath(p.path) && !filepath.IsAbs(path):
		path = mtpJoin(p.path, path)
	case adbIsPath(p.path) && !filepath.IsAbs(path):
		path = adbJoin(p.path, path)
	case idevIsPath(p.path) && !filepath.IsAbs(path):
		path = idevJoin(p.path, path)
	case !filepath.IsAbs(path):
		path = filepath.Join(p.path, path)
	}
	clean := path
	if !mtpIsPath(path) && !adbIsPath(path) && !idevIsPath(path) {
		clean = filepath.Clean(path)
	}
	if mtpIsPath(clean) && !mtpSimOn() { // ★-Ansicht: das Handy einmal durchsuchen
		if root, id := aggType(clean); id != "" {
			if _, _, ok := phoneAge(root); !ok && !a.phoneScan(root) {
				return
			}
		}
	}
	if !a.aggOpen(clean, false) { // Suche abgebrochen: bleiben, wo man ist
		return
	}
	old := *p
	p.cur = 0
	// Beim ERSTEN Öffnen eines Geräts (noch nicht gecacht) sofort einen Hinweis
	// zeigen, bevor die blockierende Abfrage läuft. Später lädt der Cache sofort
	// und frischt nur im Hintergrund – dann kein Splash.
	if (adbIsPath(clean) || mtpIsPath(clean) || idevIsPath(clean)) && !deviceCached(clean) {
		a.splash("Gerät wird geladen – bitte warten …")
	}
	ready := a.startNote("Liest " + tail(clean, 40) + " …")
	err := p.load(clean, focus)
	ready()
	if err != nil && a.netRetry(clean) { // Netzwerkpfad: es fehlte nur die Anmeldung
		err = p.load(clean, focus)
	}
	if err != nil {
		*p = old
		if !lxIs(clean) && !isDevicePath(clean) {
			if x := lxLetter(clean); x != nil {
				a.enter(p, x.root(), "")
				return
			}
		}
		if isUnknownFS(err) {
			err = fmt.Errorf("Windows kann %s nicht lesen: Es kennt das Dateisystem darauf nicht.\n\nVielleicht ist es eine Linux-Partition, oder das Laufwerk ist verschlüsselt.\nLinux-Partitionen zeigt Medusa als eigenes Laufwerk mit „»“ an, sobald sie\neingelesen sind. Bitte nicht formatieren, sonst sind die Dateien darauf weg!", filepath.VolumeName(clean))
		}
		a.fault(err)
	}
}

// plain schaltet Baum und Info aus.
func (a *app) plain(p *panel) {
	p.thumbs = false
	if p.info = false; p.tree {
		p.toggleTree(nil)
	}
}

func (a *app) up(p *panel) {
	if p.path == computerPath {
		return
	}
	if isLocalAgg(p.path) { // aus der Sammelansicht zurück zur Laufwerkswurzel
		a.enter(p, volumeRoot(p.path), "")
		return
	}
	if lxIsRoot(p.path) {
		p.loadComputer(a.drives, lxRoot(p.path))
		return
	}
	if up, ok := parentDir(p.path); ok {
		a.enter(p, up, filepath.Base(p.path))
		return
	}
	// Schon an der Laufwerkswurzel: eine Ebene höher ist die Computer-Ansicht.
	if filepath.VolumeName(p.path) != "" {
		focus := filepath.VolumeName(p.path) + string(filepath.Separator)
		p.loadComputer(a.drives, focus)
	}
}

func (a *app) key(k *tcl.EventKey) {
	p := a.p[a.act]
	_, w := a.panelX(a.act)
	page := a.rows() * p.cols(w)
	if p.thumbs {
		page = max(p.gcols*p.grows, 1)
	}
	alt, ctrl, shift := k.Modifiers()&tcl.ModAlt != 0, k.Modifiers()&tcl.ModCtrl != 0, k.Modifiers()&tcl.ModShift != 0
	empty := len(a.cmd.r) == 0
	last := len(p.entries) - 1
	move := func(d int) { p.cur = clamp(p.cur+d, 0, max(last, 0)) }
	defer func() { a.p[0].follow(); a.p[1].follow() }()
	a.hidden = a.hidden && k.Key() != tcl.KeyCtrlO && k.Key() != tcl.KeyTab

	switch key := k.Key(); {
	case alt && key == tcl.KeyF1:
		a.driveMenu(0)
	case alt && key == tcl.KeyF2:
		a.driveMenu(1)
	case alt && key == tcl.KeyF7:
		a.find()
	case ctrl && key >= tcl.KeyF3 && key <= tcl.KeyF7:
		p.setSort([]string{"name", "ext", "time", "size", "none"}[key-tcl.KeyF3])
		a.reload()
	case key == tcl.KeyF1 && !ctrl:
		a.help()
	case key == tcl.KeyF2 && !shift:
		a.medusaMenu()
	case key == tcl.KeyF3:
		a.viewOrEnter()
	case key == tcl.KeyF4 && shift:
		if n, ok := a.input("Neue Datei bearbeiten", "Dateiname:", ""); ok {
			a.fault(openWith(a.abs(n), true))
		}
	case key == tcl.KeyF4:
		if e := p.current(); e != nil && !e.dir {
			a.fault(openWith(p.full(*e), true))
		}
	case key == tcl.KeyF5:
		a.copyChosen(false)
	case key == tcl.KeyF6:
		a.copyChosen(true)
	case key == tcl.KeyF7:
		a.mkdir()
	case key == tcl.KeyF8:
		a.remove()
	case key == tcl.KeyF2 && shift || key == tcl.KeyF10 && shift:
		a.context(a.act, 0, bodyY+p.cur-p.top)
	case key == tcl.KeyF9:
		a.menu(a.act * 4)
	case key == tcl.KeyF10 && !shift:
		msg, danger := "Medusa Commander wirklich beenden?", false
		if n := a.jobsActive(); n > 0 {
			msg = fmt.Sprintf("%d Aufträge laufen noch oder warten. Beim Beenden werden sie abgebrochen.\n\nTrotzdem beenden?", n)
			danger = true
		}
		a.quit = a.choose("Medusa Commander", msg, danger, "Ja", "Nein") == 0
	case key == tcl.KeyCtrlO:
		a.hidden = !a.hidden
	case key == tcl.KeyTab || key == tcl.KeyBacktab:
		a.act = 1 - a.act
	case key == tcl.KeyCtrlA:
		p.markAll(true)
	case key == tcl.KeyCtrlU:
		a.p[0], a.p[1] = a.p[1], a.p[0]
	case key == tcl.KeyCtrlW:
		a.queueView()
	case key == tcl.KeyCtrlG:
		a.cycleBg()
	case key == tcl.KeyCtrlT:
		p.toggleTree(a.drives)
	case key == tcl.KeyCtrlP:
		p.thumbs = !p.thumbs
		if p.thumbs {
			a.plain(p)
			p.thumbs = true
		}
	case key == tcl.KeyCtrlR:
		a.reread()
	case key == tcl.KeyCtrlL:
		q := a.p[1-a.act]
		q.info = !q.info
	case key == tcl.KeyCtrlE:
		a.recall(-1)
	case key == tcl.KeyCtrlX:
		a.recall(1)
	case key == tcl.KeyCtrlJ || key == tcl.KeyEnter && ctrl:
		if e := p.current(); e != nil {
			n := e.name
			if strings.Contains(n, " ") {
				n = `"` + n + `"`
			}
			a.cmd.insert(n + " ")
		}
	case key == tcl.KeyEnter && !empty:
		a.execute()
	case key == tcl.KeyEnter:
		a.open()
	case ctrl && key == tcl.KeyPgUp:
		a.up(p)
	case ctrl && key == tcl.KeyPgDn:
		a.open()
	case key == tcl.KeyEscape:
		a.cmd.set("")
	case p.thumbs && key == tcl.KeyUp:
		move(-max(p.gcols, 1))
	case p.thumbs && key == tcl.KeyDown:
		move(max(p.gcols, 1))
	case p.thumbs && key == tcl.KeyLeft && empty:
		move(-1)
	case p.thumbs && key == tcl.KeyRight && empty:
		move(1)
	case shift && key == tcl.KeyUp:
		if e := p.current(); e != nil && !e.up && !e.quick {
			e.mark = true
		}
		move(-1)
	case shift && key == tcl.KeyDown:
		if e := p.current(); e != nil && !e.up && !e.quick {
			e.mark = true
		}
		move(1)
	case key == tcl.KeyUp:
		move(-1)
	case key == tcl.KeyDown:
		move(1)
	case p.tree && key == tcl.KeyLeft && empty:
		p.collapse()
	case p.tree && key == tcl.KeyRight && empty:
		p.expand()
	case key == tcl.KeyLeft && empty:
		if p.brief {
			move(-a.rows())
		} else {
			move(-page)
		}
	case key == tcl.KeyRight && empty:
		if p.brief {
			move(a.rows())
		} else {
			move(page)
		}
	case key == tcl.KeyPgUp:
		move(-page)
	case key == tcl.KeyPgDn:
		move(page)
	case key == tcl.KeyHome && empty:
		p.cur = 0
	case key == tcl.KeyEnd && empty:
		p.cur = max(last, 0)
	case key == tcl.KeyInsert || empty && key == tcl.KeyRune && k.Rune() == ' ':
		a.mark(p)
	case empty && !alt && key == tcl.KeyRune && strings.ContainsRune("+-*", k.Rune()):
		a.group(p, k.Rune())
	case alt && !ctrl && key == tcl.KeyRune:
		a.quickSearch(p, k.Rune())
	default:
		a.cmd.key(k)
	}
}

func (a *app) mark(p *panel) {
	if e := p.current(); e != nil && !e.up && !e.quick {
		e.mark = !e.mark
	}
	p.cur = min(p.cur+1, max(len(p.entries)-1, 0))
}

func (a *app) group(p *panel, r rune) {
	pat := "*"
	if r != '*' {
		var ok bool
		title := "Gruppe markieren"
		if r == '-' {
			title = "Markierung aufheben"
		}
		if pat, ok = a.input(title, "Muster (auch * für alles, Ordner eingeschlossen):", "*"); !ok {
			return
		}
	}
	for i := range p.entries {
		e := &p.entries[i]
		if e.up || e.quick || !match(pat, e.name) {
			continue
		}
		e.mark = r == '+' || r == '*' && !e.mark
	}
}

func match(pattern, name string) bool {
	if pattern == "*.*" {
		return true
	}
	ok, _ := filepath.Match(strings.ToLower(pattern), strings.ToLower(name))
	return ok
}

func (a *app) quickSearch(p *panel, r rune) {
	q := string(r)
	for {
		found := false
		for i, e := range p.entries {
			if strings.HasPrefix(strings.ToLower(e.name), strings.ToLower(q)) {
				p.cur, found = i, true
				break
			}
		}
		if !found && len(q) > 0 {
			rs := []rune(q)
			q = string(rs[:len(rs)-1])
		}
		a.draw()
		x, w := a.panelX(a.act)
		a.solid(x+2, a.h-3, fit(" Suchen: "+q+"_", min(w-4, 34)), colBlack, colTitle)
		k, ok := a.next().(*tcl.EventKey)
		if !ok {
			continue
		}
		switch k.Key() {
		case tcl.KeyRune:
			q += string(k.Rune())
		case tcl.KeyBackspace, tcl.KeyBackspace2:
			if rs := []rune(q); len(rs) > 0 {
				q = string(rs[:len(rs)-1])
			}
		case tcl.KeyEscape:
			return
		default:
			a.key(k)
			return
		}
	}
}

func (a *app) abs(n string) string {
	if filepath.IsAbs(n) {
		return filepath.Clean(n)
	}
	return filepath.Join(a.p[a.act].path, n)
}

func (a *app) open() {
	p := a.p[a.act]
	e := p.current()
	switch {
	case e == nil:
	case e.drive && e.path != "" && p.path == computerPath:
		a.enter(p, e.path, "")
	case e.quick && e.path == copyAllMarker: // „Ganzes Medium kopieren (alles)"
		a.copyWholeMedium()
	case e.quick && e.path == aggBandMark:
		a.bandMenu(p)
	case e.quick && e.path != "":
		a.enter(p, e.path, "")
	case p.tree && e.open:
		p.collapse()
	case p.tree:
		p.expand()
	case e.up:
		a.up(p)
	case e.dir:
		a.enter(p, e.name, "")
	case isDiscName(e.name) && !inImage(p.full(*e)) && (vmExt[strings.ToLower(filepath.Ext(e.name))] || discProbe(p.full(*e))):
		a.enter(p, p.full(*e), "") // CD-Image oder virtuelle Festplatte wie einen Ordner öffnen, oder sagen, warum nicht
	case inDisc(p.full(*e)):
		a.openFromDisc(p.full(*e))
	default:
		a.openFile(p.full(*e))
	}
}

// discProbe: ist die Datei wirklich ein CD-/DVD-Image? (.img ist z. B. auch
// bei Disketten- und Android-Abbildern üblich – die öffnen wie bisher.)
func discProbe(path string) bool {
	_, err := discGet(path)
	return err == nil
}

// openFromDisc öffnet eine Datei aus einem Image mit dem zuständigen
// Programm – über eine Zwischenkopie.
func (a *app) openFromDisc(path string) {
	var tmp string
	err := a.busy("Aus dem Image holen ...", func(stop func() bool, show func(string)) error {
		show(filepath.Base(path))
		var err error
		tmp, err = discTemp(path, 4<<30)
		return err
	})
	if err != nil {
		a.fault(err)
		return
	}
	a.openFile(tmp)
}

func (a *app) recall(d int) {
	if len(a.history) == 0 {
		return
	}
	a.histPos = clamp(a.histPos+d, 0, len(a.history))
	if a.histPos == len(a.history) {
		a.cmd.set("")
	} else {
		a.cmd.set(a.history[a.histPos])
	}
}

func (a *app) execute() {
	line := strings.TrimSpace(string(a.cmd.r))
	a.cmd.set("")
	if line == "" {
		return
	}
	a.history = append(a.history, line)
	a.histPos = len(a.history)
	p := a.p[a.act]
	low := strings.ToLower(line)
	if len(line) == 2 && line[1] == ':' {
		a.enter(p, line+`\`, "")
		return
	}
	if low == "exit" {
		a.quit = true
		return
	}
	if strings.HasPrefix(low, "cd ") || strings.HasPrefix(low, `cd\`) || strings.HasPrefix(low, "cd.") {
		t := strings.Trim(strings.TrimSpace(line[2:]), `"`)
		if strings.HasPrefix(strings.ToLower(t), "/d ") {
			t = strings.Trim(strings.TrimSpace(t[3:]), `"`)
		}
		if t == `\` {
			t = filepath.VolumeName(p.path) + `\`
		}
		a.enter(p, t, "")
		return
	}
	if err := a.s.Suspend(); err != nil {
		a.fault(err)
		return
	}
	fmt.Printf("%s>%s\n", p.path, line)
	c := shellCommand(line)
	c.Dir = p.path
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			fmt.Println(err)
		}
	}
	fmt.Print("\nWeiter mit Enter ... ")
	var b [1]byte
	for {
		if n, err := os.Stdin.Read(b[:]); n == 0 || err != nil || b[0] == '\n' {
			break
		}
	}
	a.s.Resume()
	a.s.Sync()
	a.reload()
}

// zoomPreview ändert die Größe der Bildvorschau und merkt sie dauerhaft.
func (a *app) zoomPreview(dir int) {
	if isDoc(a.shown) {
		a.docZoom(dir)
		return
	}
	z := a.cfg.PreviewZoom
	if z <= 0 {
		z = 1
	}
	z += float64(dir) * 0.2
	if z < 0.4 {
		z = 0.4
	}
	if z > 3 {
		z = 3
	}
	a.cfg.PreviewZoom = z
}

// armHover plant kurze Aufwach-Signale, damit nach dem Stehenbleiben der Maus
// die Verweil-Tipps und die Bildvorschau erscheinen – ohne Dauertakt.
func (a *app) armHover() {
	post := func() { a.s.PostEvent(tcl.NewEventInterrupt(nil)) }
	if a.hov1 != nil {
		a.hov1.Stop()
	}
	if a.hov2 != nil {
		a.hov2.Stop()
	}
	if a.hov0 != nil {
		a.hov0.Stop()
	}
	a.hov0 = time.AfterFunc(runRest+30*time.Millisecond, post)
	a.hov1 = time.AfterFunc(previewReady+60*time.Millisecond, post)
	a.hov2 = time.AfterFunc(1550*time.Millisecond, post)
}

func (a *app) mouse(m *tcl.EventMouse) {
	x, y := m.Position()
	cur := m.Buttons()
	prev := a.prevButtons
	// Radbits sind nicht dauerhaft; sie dürfen den Vorzustand nicht verfälschen.
	a.prevButtons = cur &^ (tcl.WheelUp | tcl.WheelDown | tcl.WheelLeft | tcl.WheelRight)
	if a.drag.kind != 0 { // Linie oder Spaltenkopf wird gezogen
		if cur&tcl.Button1 != 0 {
			a.dragMove(x)
		} else {
			a.dragEnd()
		}
		return
	}
	i := a.paneAt(x)
	p := a.p[i]
	hit := func() (int, bool) {
		k := a.indexAt(i, x, y)
		return k, k >= 0
	}
	// Mausrad: Ist gerade eine Voransicht zu sehen, ändert es deren Größe, sonst
	// blättert es; mit Strg zoomt es die großen Symbole. Hoch = größer: liegt sie danach über der Maus, wird
	// sie fixiert. Runter = kleiner und Fixierung lösen.
	media := func() bool {
		q, e := a.entryAt(x, y)
		if a.kbMode { // Voransicht folgt gerade dem Cursor
			q, e = a.p[a.act], a.p[a.act].current()
		}
		return a.shown != "" && e != nil && !e.dir && !e.up && !isAudio(e.name) && a.shownOf == q.full(*e)
	}
	over := a.inPrevBox(x, y) && stays(a.shown) // Maus auf der Voransicht selbst
	if cur&tcl.WheelUp != 0 {
		if a.pinPath != "" || over || media() {
			a.zoomPreview(1)
			if over && a.pinPath == "" {
				a.pinPath, a.pinSide = a.shown, a.shownSide
				return
			}
			a.pinArm = true
			return
		}
		a.wheelIdle(i, x, y, -1, m.Modifiers()&tcl.ModCtrl != 0)
		return
	}
	if cur&tcl.WheelDown != 0 {
		if a.pinPath != "" || over || media() {
			a.zoomPreview(-1)
			a.pinPath, a.pinArm = "", false
			return
		}
		a.wheelIdle(i, x, y, 1, m.Modifiers()&tcl.ModCtrl != 0)
		return
	}
	// Nur echte Druck-FLANKEN behandeln: ein Klick = ein Ereignis.
	// Halten, Ziehen und Loslassen lösen nichts aus.
	leftDown := cur&tcl.Button1 != 0 && prev&tcl.Button1 == 0
	rightDown := cur&tcl.ButtonSecondary != 0 && prev&tcl.ButtonSecondary == 0
	midDown := cur&tcl.ButtonMiddle != 0 && prev&tcl.ButtonMiddle == 0
	if !leftDown && !rightDown && !midDown {
		return
	}
	if leftDown && a.shown != "" && a.sndBtn[2] > 0 && y == a.sndBtn[1] && x >= a.sndBtn[0] && x < a.sndBtn[0]+a.sndBtn[2] {
		a.toggleSound()
		return
	}
	if a.inPrevBox(x, y) && stays(a.shown) { // Klick daneben schließt die Voransicht
		a.pinPath = ""
		a.hidePreview()
		a.mouseAt = time.Now()
		a.armHover()
		return
	}
	if time.Now().Before(a.clickLock) { // 1 s Klicksperre nach Doppelklick
		return
	}
	if rightDown {
		if y == bodyY-1 && a.columns(i) != nil {
			a.act = i
			a.colMenu(i, x, y+1)
			return
		}
		if y == 1 { // Laufwerksleiste
			for n, dx := range a.driveBar(i) {
				if x >= dx && x < dx+3 {
					a.contextDrive(i, a.drives[n], x, y+1)
				}
			}
			return
		}
		if k, ok := hit(); ok && !p.entries[k].up {
			a.act, p.cur = i, k
			a.context(i, x, y)
		} else if y >= bodyY && y < bodyY+a.rows() && !p.info {
			a.act = i
			a.contextEmpty(i, x, y) // ins Leere (oder auf „..“) geklickt
		}
		return
	}
	if leftDown && a.queueRow >= 0 && y == a.queueRow && x >= a.queueX { // Warteschlange auf-/zuklappen
		a.queueOpen = !a.queueOpen
		return
	}
	if row, ok := a.stripAt(x, y); ok { // Doppelklick auf die Leiste zeigt den Auftrag
		if leftDown {
			now := time.Now()
			dbl := a.lastClickP == stripPane && a.lastClickK == row && now.Sub(a.lastClick) < 800*time.Millisecond
			a.lastClick, a.lastClickK, a.lastClickP = now, row, stripPane
			if dbl {
				a.lastClickP = -9
				a.stripOpen(row)
			}
		}
		return
	}
	// Trennlinie oder Spaltenkopf angefasst (Kopf ohne Ziehen = sortieren)
	if leftDown && a.dragStart(x, y) {
		return
	}
	if y == a.h-1 { // Funktionstasten-Leiste
		if n := x / max(a.w/10, 1); n < 10 {
			a.key(tcl.NewEventKey(tcl.KeyF1+tcl.Key(n), 0, 0))
		}
		return
	}
	if y == 0 { // Kopfzeile: Verlauf-Button
		if z := a.histZone[i]; x >= z[0] && x < z[1] {
			a.act = i
			a.workHistory(i)
		} else if z := a.netZone[i]; x >= z[0] && x < z[1] {
			a.act = i
			a.network(i)
		} else if z := a.drvZone[i]; x >= z[0] && x < z[1] {
			a.toComputer(i)
		}
		return
	}
	if y == 1 { // Laufwerksleiste
		for n, dx := range a.driveBar(i) {
			if x >= dx && x < dx+3 {
				a.act = i
				a.enter(p, a.drives[n].root, "")
			}
		}
		return
	}
	k, ok := hit()
	if !ok {
		return
	}
	ctrl := m.Modifiers()&tcl.ModCtrl != 0
	shift := m.Modifiers()&tcl.ModShift != 0
	prevCur := p.cur
	a.act = i
	switch {
	case midDown:
		p.cur = k
		a.mark(p)
	case ctrl: // einzeln an/aus
		if e := &p.entries[k]; !e.up && !e.quick {
			e.mark = !e.mark
		}
		p.cur = k
	case shift: // Bereich markieren
		lo, hi := min(prevCur, k), max(prevCur, k)
		for j := lo; j <= hi; j++ {
			if !p.entries[j].up && !p.entries[j].quick {
				p.entries[j].mark = true
			}
		}
		p.cur = k
	default:
		now := time.Now()
		dbl := a.lastClickP == i && a.lastClickK == k && now.Sub(a.lastClick) < 800*time.Millisecond
		p.cur = k
		a.lastClick, a.lastClickK, a.lastClickP = now, k, i
		if dbl { // Doppelklick öffnet Datei, Ordner oder ".."
			a.open()
			a.clickLock = time.Now().Add(time.Second) // danach 1 s keine Klicks
		}
	}
}

func (a *app) driveMenu(i int) {
	drives := listDrives()
	items := make([]string, len(drives))
	sel := 0
	for n, d := range drives {
		size := ""
		if d.total > 0 {
			size = human(d.free) + " frei von " + human(d.total)
		}
		tag := cmp.Or(driveTag(d, a.driveDiskSoon), d.kind)
		if v := volOf(d.root); d.kind != "Netz" && v.fs != "" && v.fs != "NTFS" {
			tag += " " + v.title()
		}
		items[n] = fmt.Sprintf(" %-3s %s %-8s %s", shortRoot(d.root), fit(d.label, 18), tag, size)
		if isInside(a.p[i].path, d.root) || samePath(a.p[i].path, d.root) {
			sel = n
		}
	}
	jump := -1
	n := a.list([]string{"Laufwerk links", "Laufwerk rechts"}[i], "Buchstabe oder Enter = wechseln   F5 = ganzes Laufwerk kopieren", items, sel,
		func(k *tcl.EventKey, s int) bool {
			if k.Key() == tcl.KeyF5 {
				a.copyFlow([]source{{drives[s].root, true}}, a.p[1-i].path, false, false)
				return true
			}
			for n, d := range drives {
				if k.Key() == tcl.KeyRune && strings.EqualFold(string(k.Rune()), d.root[:1]) {
					jump = n
					return true
				}
			}
			return false
		})
	if jump >= 0 {
		n = jump
	}
	if n >= 0 {
		a.enter(a.p[i], drives[n].root, "")
	}
}

func (a *app) mkdir() {
	if p := a.p[a.act]; a.readOnly(p.path) {
		return
	}
	if isLocalAgg(a.p[a.act].path) {
		a.message("Ordner anlegen", "Das ist eine Sammelansicht (alle Dateien einer Art aus dem\nBenutzerordner). Hier kann kein Ordner angelegt werden.")
		return
	}
	if n, ok := a.input("Ordner anlegen", "Name des neuen Ordners:", ""); ok {
		if err := fsMkdirAll(a.abs(n)); err != nil {
			a.fault(err)
			return
		}
		a.recordWork(a.p[a.act].path)
		a.reload()
		a.p[a.act].focus(n)
	}
}

// toggleIndex schaltet den Hintergrund-Index an/aus (aus = gespeicherten Index löschen).
func (a *app) toggleIndex() {
	a.cfg.NoIndex = !a.cfg.NoIndex
	a.cfg.save()
	a.indexSetOff(a.cfg.NoIndex)
}

func (a *app) remove() {
	p := a.p[a.act]
	if a.readOnly(p.path) {
		return
	}
	es := p.chosen()
	if len(es) == 0 {
		return
	}
	what := `"` + es[0].name + `"`
	if len(es) > 1 {
		what = fmt.Sprintf("%d Einträge", len(es))
	}
	var paths []string
	var size int64
	for _, e := range es {
		paths = append(paths, p.full(e))
		if !e.dir {
			size += e.size
		}
	}
	wipe, ok := a.askDelete(what, paths, size)
	if !ok {
		return
	}
	del := recycle
	if wipe {
		del = wipeAll
	}
	a.recordWork(p.path)
	err := a.busy("Lösche ...", func(stop func() bool, show func(string)) error {
		show(what)
		if !a.deleteReady(paths, stop, show) {
			return errCancelled
		}
		show(what)
		gone, err := deleteChecked(paths, del)
		idxPatchMu.Unlock()
		indexGone(gone)
		if thumbs.forget(gone); len(gone) > 0 {
			tileForget()
		}
		return err
	})
	a.reload()
	a.fault(err)
}

func (a *app) compareDirs() {
	for i := range 2 {
		other := map[string]entry{}
		for _, e := range a.p[1-i].entries {
			other[strings.ToLower(e.name)] = e
		}
		for k := range a.p[i].entries {
			e := &a.p[i].entries[k]
			o, ok := other[strings.ToLower(e.name)]
			e.mark = !e.dir && (!ok || o.dir || e.mtime.Sub(o.mtime).Seconds() > 2 || e.size != o.size && !o.mtime.After(e.mtime))
		}
	}
}

func (a *app) find() {
	pat := "*.*"
	var minSz, maxSz int64
	var from, to time.Time
	root := a.p[a.act].path
	askSize := func(dst *int64, title string) func(int) {
		return func(int) {
			if v, ok := a.input(title, "z. B. 100 MB, 1,5 GB, 500 K (leer = egal):", ""); ok {
				*dst = parseSize(v)
			}
		}
	}
	askDate := func(dst *time.Time, title string) func(int) {
		return func(int) {
			if v, ok := a.input(title, "TT.MM.JJJJ (leer = egal):", ""); ok {
				*dst, _ = parseDate(v)
			}
		}
	}
	szText := func(n int64) string {
		if n == 0 {
			return "egal"
		}
		return human(n)
	}
	dtText := func(t time.Time) string {
		if t.IsZero() {
			return "egal"
		}
		return t.Format("02.01.2006")
	}
	fs := []field{
		{"Name / Muster", func() string { return pat }, func(int) {
			if v, ok := a.input("Datei suchen", "Name oder Muster (z. B. *.mkv, *rechnung*):", pat); ok {
				pat = v
			}
		}, "Dateiname oder Muster. * steht für beliebig viele Zeichen, ? für eines. Ohne * wird überall im Namen gesucht."},
		{"Mindestgröße", func() string { return szText(minSz) }, askSize(&minSz, "Mindestgröße"),
			"Nur Dateien, die mindestens so groß sind."},
		{"Höchstgröße", func() string { return szText(maxSz) }, askSize(&maxSz, "Höchstgröße"),
			"Nur Dateien, die höchstens so groß sind."},
		{"Geändert ab", func() string { return dtText(from) }, askDate(&from, "Geändert ab"),
			"Nur Dateien, die an oder nach diesem Datum geändert wurden."},
		{"Geändert bis", func() string { return dtText(to) }, askDate(&to, "Geändert bis"),
			"Nur Dateien, die an oder vor diesem Datum geändert wurden."},
	}
	if !a.form("Datei suchen", []string{"Sucht ab \"" + tail(root, 44) + "\" (mit Unterordnern)."}, fs, "suchen") {
		return
	}
	namePat := pat
	if namePat != "" && !strings.ContainsAny(namePat, "*?") {
		namePat = "*" + namePat + "*"
	}
	toEnd := to
	if !toEnd.IsZero() {
		toEnd = toEnd.Add(24 * time.Hour) // "bis" schließt den ganzen Tag ein
	}
	var hits []string
	err := a.busy("Suche ...", func(stop func() bool, show func(string)) error {
		return rdWalk(root, func(p string, d os.DirEntry, err error) error {
			if stop() {
				return errCancelled
			}
			if d != nil && d.IsDir() {
				show(p)
			}
			if err != nil || p == lp(root) || p == root || d.IsDir() {
				return nil
			}
			if namePat != "" && namePat != "*.*" && !match(namePat, d.Name()) {
				return nil
			}
			in, e := d.Info()
			if e != nil {
				return nil
			}
			if minSz > 0 && in.Size() < minSz {
				return nil
			}
			if maxSz > 0 && in.Size() > maxSz {
				return nil
			}
			if !from.IsZero() && in.ModTime().Before(from) {
				return nil
			}
			if !toEnd.IsZero() && !in.ModTime().Before(toEnd) {
				return nil
			}
			rel, _ := filepath.Rel(lp(root), p)
			hits = append(hits, fmt.Sprintf("%s\t%s\t%s", rel, human(in.Size()), in.ModTime().Format("02.01.06")))
			if len(hits) >= 8000 {
				return filepath.SkipAll
			}
			return nil
		})
	})
	if err != nil {
		a.fault(err)
	}
	if len(hits) == 0 {
		a.message("Datei suchen", "Nichts gefunden.")
		return
	}
	// Anzeige: Pfad links, Größe/Datum rechts
	items := make([]string, len(hits))
	rels := make([]string, len(hits))
	for i, h := range hits {
		parts := strings.SplitN(h, "\t", 3)
		rels[i] = parts[0]
		items[i] = fmt.Sprintf(" %s  %10s  %s", fit(parts[0], 54), parts[1], parts[2])
	}
	if n := a.list(fmt.Sprintf("%d Treffer", len(hits)), "Enter = hingehen", items, 0, nil); n >= 0 {
		full := filepath.Join(root, rels[n])
		a.enter(a.p[a.act], filepath.Dir(full), filepath.Base(full))
	}
}

// parseSize liest Größen wie "100 MB", "1,5 GB", "500k". 0 = nicht angegeben.
func parseSize(s string) int64 {
	s = strings.TrimSpace(strings.ToLower(strings.ReplaceAll(s, ",", ".")))
	if s == "" {
		return 0
	}
	mult := float64(1)
	units := []struct {
		u string
		m float64
	}{{"tb", 1 << 40}, {"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10},
		{"t", 1 << 40}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10}, {"b", 1}}
	for _, u := range units { // längere Einheiten zuerst, sonst fängt "b" schon "mb"
		if strings.HasSuffix(s, u.u) {
			mult = u.m
			s = strings.TrimSpace(strings.TrimSuffix(s, u.u))
			break
		}
	}
	var v float64
	fmt.Sscanf(s, "%g", &v)
	if v <= 0 {
		return 0
	}
	return int64(v * mult)
}

// parseDate liest TT.MM.JJJJ oder JJJJ-MM-TT.
func parseDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"02.01.2006", "2.1.2006", "2006-01-02", "02.01.06"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

type item struct {
	text, key string
	run       func()
}

func (a *app) press(k tcl.Key, m tcl.ModMask) func() {
	return func() { a.key(tcl.NewEventKey(k, 0, m)) }
}

// menus: die fünf Menüs der F9-Menüzeile wie im Original.
func (a *app) menus() (names []string, menus [][]item) {
	side := func(i int) []item {
		p := a.p[i]
		sort := func(s string) func() { return func() { p.setSort(s); a.reload() } }
		return []item{
			{"Voll (Name, Typ, Größe ...)", "", func() { a.plain(p); p.brief = false }},
			{"Große Symbole", "Strg+P", func() { a.plain(p); p.thumbs = true }},
			{"Kurz (nur Namen)", "", func() { a.plain(p); p.brief = true }},
			{"Verzeichnisbaum", "Strg+T", func() { p.toggleTree(a.drives) }},
			{"Info", "Strg+L", func() { p.info = !p.info }},
			{},
			{"Name", "Strg+F3", sort("name")}, {"Erweiterung", "Strg+F4", sort("ext")},
			{"Zeit", "Strg+F5", sort("time")}, {"Größe", "Strg+F6", sort("size")}, {"Unsortiert", "Strg+F7", sort("none")},
			{},
			{"Neu einlesen", "Strg+R", a.reread},
			{"Laufwerk ...", fmt.Sprintf("Alt+F%d", i+1), func() { a.driveMenu(i) }},
			{"Laufwerksübersicht", "", func() { a.toComputer(i) }},
			{"Arbeitsverlauf ...", "", func() { a.workHistory(i) }},
			{"Netzwerk: Computer suchen ...", "", func() { a.network(i) }},
		}
	}
	p := func() *panel { return a.p[a.act] }
	names = []string{"Links", "Dateien", "Befehle", "Medusa", "Rechts"}
	menus = [][]item{side(0), {
		{"Hilfe", "F1", a.help}, {"Ansehen", "F3", a.viewOrEnter}, {"Bearbeiten", "F4", a.press(tcl.KeyF4, 0)},
		{"Kopieren", "F5", func() { a.copyChosen(false) }}, {"Umbenennen/Verschieben", "F6", func() { a.copyChosen(true) }},
		{"Ordner anlegen", "F7", a.mkdir}, {"Löschen", "F8", a.remove},
		{"Umbenennen (ein Eintrag)", "", func() { a.renameEntry(p(), p().current()) }},
		{"Durchnummerieren ...", "", func() { a.numberFiles(p()) }},
		{"Attribute ändern ...", "", func() { a.attributes(p()) }},
		{"Senden an ...", "", func() { a.sendToMenu(p(), 4, 2) }},
		{"Eigenschaften", "", func() { a.properties(p()) }}, {},
		{markAllText, "Strg+A", func() { p().markAll(true) }}, {unmarkText, "", func() { p().markAll(false) }},
		{"Gruppe markieren", "+", func() { a.group(p(), '+') }}, {"Markierung aufheben", "-", func() { a.group(p(), '-') }},
		{"Markierung umkehren", "*", func() { a.group(p(), '*') }}, {}, {"Beenden", "F10", a.press(tcl.KeyF10, 0)},
	}, {
		{"Warteschlange", "Strg+W", a.queueView}, {"Datei suchen", "Alt+F7", a.find}, {"Ordner vergleichen (markieren)", "", a.compareDirs},
		{"Gerät komplett sichern (ADB/MTP) ...", "", a.backupDevice},
		{"Defektes Display: Handy-Status prüfen ...", "", a.rescueStatus},
		{"Defektes Gerät sichern (Anleitung) ...", "", a.showDeviceGuide},
		{"Windows-Defender: Status prüfen ...", "", a.defenderStatusView},
		{"Duplikate finden ...", "", a.dupeFind},
		{"Dateien sortieren ...", "", a.organize},
		{seriesMenu, "", func() { a.organizeKind(a.here(), onlySeries) }},
		{filmMenu, "", func() { a.organizeKind(a.here(), onlyFilms) }},
		{videoMenu, "", func() { a.organizeKind(a.here(), onlyVideos) }},
		{musicMenu, "", func() { a.organizeMusic(a.here()) }},
		{picMenu, "", func() { a.organizeKind(a.here(), onlyPics) }},
		{docMenu, "", func() { a.organizeKind(a.here(), onlyDocs) }},
		{"Geschwindigkeit hochrechnen ...", "", a.speedEstimate},
		{"Fenster tauschen", "Strg+U", a.press(tcl.KeyCtrlU, 0)}, {"Fenster aus/ein", "Strg+O", a.press(tcl.KeyCtrlO, 0)},
	}, a.medusaItems(), side(1)}
	menus[2] = forEdition(menus[2])
	return names, menus
}

func (a *app) menu(at int) {
	names, menus := a.menus()
	sel := 0
	prevBtn := tcl.Button1 | tcl.ButtonSecondary | tcl.ButtonMiddle // offnender Klick zählt nicht
	nameLo := make([]int, len(names))
	nameHi := make([]int, len(names))
	for {
		a.draw()
		a.solid(0, 0, strings.Repeat(" ", a.w), colBlack, colCursor)
		x, mx := 3, 0
		for i, n := range names {
			fg, bg := colBlack, colCursor
			if i == at {
				mx, fg, bg = x, colTitle, colBlack
			}
			nameLo[i] = x
			x = a.solid(x, 0, "  "+n+"  ", fg, bg)
			nameHi[i] = x
			a.tip(nameLo[i], 0, x-nameLo[i], menuHelp(n))
			x += 2
		}
		m := menus[at]
		w := 0
		for _, it := range m {
			w = max(w, runewidth.StringWidth(it.text+it.key)+8)
		}
		boxLeft := min(mx, a.w-w-3)
		boxH := len(m) + 2
		bx, by, iw := a.boxAt("", boxLeft, 1, w, boxH, colDlg)
		for i, it := range m {
			if it.run == nil {
				a.solid(bx, by+i, strings.Repeat("─", iw), colDlgFr, colDlg)
				continue
			}
			fg, bg := colDlgTx, colDlg
			if i == sel {
				fg, bg = colBlack, colTitle
			}
			a.solid(bx, by+i, fit(it.text, iw-runewidth.StringWidth(it.key))+it.key, fg, bg)
			a.tip(bx, by+i, iw, menuHelp(it.text))
		}
		a.keepOut = rect{boxLeft, 0, w, boxH + 1}
		switch e := a.next().(type) {
		case *tcl.EventKey:
			step := 0
			switch e.Key() {
			case tcl.KeyEscape, tcl.KeyF10, tcl.KeyF9:
				return
			case tcl.KeyLeft:
				at, sel = (at+len(menus)-1)%len(menus), 0
			case tcl.KeyRight, tcl.KeyTab:
				at, sel = (at+1)%len(menus), 0
			case tcl.KeyUp:
				step = len(m) - 1
			case tcl.KeyDown:
				step = 1
			case tcl.KeyEnter:
				m[sel].run()
				return
			}
			if step != 0 {
				for sel = (sel + step) % len(m); m[sel].run == nil; {
					sel = (sel + step) % len(m)
				}
			}
		case *tcl.EventMouse:
			btn := e.Buttons()
			press1 := btn&tcl.Button1 != 0 && prevBtn&tcl.Button1 == 0
			press2 := btn&tcl.ButtonSecondary != 0 && prevBtn&tcl.ButtonSecondary == 0
			prevBtn = btn
			mxp, myp := e.Position()
			switch {
			case press2: // Rechtsklick schließt
				return
			case press1 && myp == 0: // Klick in die Menüleiste
				hit := false
				for i := range names {
					if mxp >= nameLo[i] && mxp < nameHi[i] {
						at, sel, hit = i, 0, true
					}
				}
				if !hit { // in der Leiste, aber neben den Namen -> schließen
					return
				}
			case press1 && mxp >= boxLeft && mxp < boxLeft+w && myp >= 1 && myp < 1+boxH:
				if idx := myp - by; idx >= 0 && idx < len(m) && m[idx].run != nil {
					m[idx].run()
				}
				return // auch Klick auf Trenner/Rand schließt
			case press1: // Klick irgendwo außerhalb des Menüs
				return
			case btn == 0 && mxp >= boxLeft && mxp < boxLeft+w && myp >= by && myp < by+len(m) && m[myp-by].run != nil:
				sel = myp - by // Mauszeiger bewegt sich
			}
		}
	}
}

func (a *app) medusaItems() []item {
	return forEdition([]item{
		{"Autotest: Laufwerk kalibrieren", "", func() { a.runBench(false) }},
		{"Dauertest: Cache-Einbruch messen", "", func() { a.runBench(true) }},
		{"Vollständiger Test (Auto + Dauer): dieses oder alle Laufwerke ...", "", a.runBenchFull},
		{"Ganzes Laufwerk kopieren", "", func() { a.driveMenu(a.act) }},
		{"Kopier-Einstellungen", "", a.settings},
		{"Lauftext und Spalten: Tempo, Schrittweite ...", "", a.runSettings},
		{"MTP-Einstellungen (Handy): " + a.cfg.mtpText() + " ...", "", a.mtpSettings},
		{"Handy testen: Geschwindigkeit, Dateien gleichzeitig ...", "", a.phoneTestMenu},
		{"Handy-Laufwerk (MTP) fehlt? Suchen und reparieren ...", "", a.mtpFind},
		{"Töne: " + map[bool]string{false: "ein", true: "aus"}[a.cfg.NoDoneSound] + " (Kopie fertig, Problem, Aufforderung) – umschalten", "", func() {
			a.cfg.NoDoneSound = !a.cfg.NoDoneSound
			a.cfg.save()
			toneMute.Store(a.cfg.NoDoneSound)
			doneSound(nil, 0) // gleich zum Anhören
		}},
		{"Kopieren: " + map[bool]string{true: "Automatik (ohne Nachfrage)", false: "Nachfragen (Fenster erscheint)"}[a.cfg.AutoCopy] + " – umschalten", "", func() { a.cfg.AutoCopy = !a.cfg.AutoCopy; a.cfg.save() }},
		{"Beim Löschen: " + delModeText(a.cfg.DelMode) + " ...", "", a.delMenu},
		{"Hintergrund: " + a.bgText() + " – umschalten", "", a.cycleBg},
		{"Medusa-Gesicht im Hintergrund: " + map[bool]string{false: "an", true: "aus"}[a.cfg.NoFace] + " – umschalten", "", a.toggleFace},
		{"Vorschau für Audiodateien: " + map[bool]string{false: "an", true: "aus"}[a.cfg.NoAudioPrev] + " – umschalten", "", func() { a.cfg.NoAudioPrev = !a.cfg.NoAudioPrev; a.cfg.save() }},
		{"Vorschau-Speicher auf der Platte ...", "", a.thumbMenu},
		{"Videovorschau mit Ton: " + map[bool]string{false: "an", true: "aus"}[a.cfg.NoVideoSound] + " – umschalten", "", a.toggleSound},
		{"Laufwerke vorab durchsuchen (★ Bilder …): " + map[bool]string{false: "an", true: "aus"}[a.cfg.NoIndex] + " – umschalten", "", a.toggleIndex},
		{"Festplatten im Leerlauf: Drehzahl und Köpfe ...", "", a.awakeMenu},
		{"Windows-Defender beschleunigen ...", "", a.defenderSetup},
		{"Windows-Defender testen ...", "", a.defenderTest},
		{"Leserechte prüfen und freischalten ...", "", a.rightsCheck},
		{"Laufwerk anzeigen", "", a.showDisk},
		{lostMenu, "", a.lostParts},
		{"Duplikate finden (Datenquellen vergleichen) ...", "", a.dupeFind},
		{"Dateien sortieren ...", "", a.organize},
		{seriesMenu, "", func() { a.organizeKind(a.here(), onlySeries) }},
		{filmMenu, "", func() { a.organizeKind(a.here(), onlyFilms) }},
		{videoMenu, "", func() { a.organizeKind(a.here(), onlyVideos) }},
		{musicMenu, "", func() { a.organizeMusic(a.here()) }},
		{picMenu, "", func() { a.organizeKind(a.here(), onlyPics) }},
		{docMenu, "", func() { a.organizeKind(a.here(), onlyDocs) }},
		{"Geschwindigkeit hochrechnen (Explorer-Vergleich) ...", "", a.speedEstimate},
	})
}

func (a *app) medusaMenu() {
	its := a.medusaItems()
	var t []string
	for _, i := range its {
		t = append(t, " "+i.text+" ")
	}
	if n := a.list("Medusa", "Enter = ausführen", t, 0, nil); n >= 0 {
		its[n].run()
	}
}

func (a *app) showDisk() {
	d := a.driveDisk(a.p[a.act].path)
	power, perr := powerActive, errNoPower
	if _, busy, ok := diskOps(d.number); ok && !busy { // zuerst: Das Nächste weckt sie vielleicht
		power, perr = powerAsk(d)
	}
	d = inspectDisk(a.p[a.act].path)
	t := d.describe()
	if perr == nil {
		t += "\n\nGerade jetzt: " + power.String()
	}
	if d.smr() {
		t += "\n\nDiese Platte schreibt mit überlappenden Spuren (SMR). Ist ihr Zwischenspeicher voll, bricht sie ein. Am besten 1 Datei gleichzeitig und Schutz an."
	} else {
		t += "\n\nNicht in der Liste bekannter SMR-Platten. Das ist kein Beweis: Der Dauertest zeigt, ob sie einbricht."
	}
	if d.health != healthUnknown {
		t += "\n\nZustand (SMART): " + d.healthWord()
		if d.healthNote != "" {
			t += "\n" + d.healthNote
		}
		t += "\nGelesen beim Programmstart oder beim Anstecken, damit die Platte Ruhe hat."
	}
	a.message("Laufwerk", t)
}

// build setzt build.sh (deutsche Zeit) – derselbe Stand, den das Setup zeigt.
var build string

// forEdition nimmt in der Slow-Version die Defender-Punkte aus einem Menü.
func forEdition(l []item) []item {
	if !slowEdition {
		return l
	}
	return slices.DeleteFunc(l, func(i item) bool { return strings.HasPrefix(i.text, "Windows-Defender") })
}

// BuildStamp: wann diese Medusa gebaut wurde.
func BuildStamp() string {
	if build == "" {
		return "unbekannt"
	}
	if slowEdition {
		return build + " Slow"
	}
	return build
}

func (a *app) help() {
	a.message("Medusa Commander "+version+" · Stand "+BuildStamp(), strings.Join([]string{
		"Tab Fenster wechseln        Enter öffnen/starten",
		"Einfg/Leertaste markieren   + - * Gruppe   Strg+A alles markieren",
		"Alt+F1/Alt+F2 Laufwerk      Alt+Buchstabe schnell suchen",
		"F3 Ansehen  F4 Bearbeiten   F5 Kopieren  F6 Umben./Verschieben",
		"F7 Ordner   F8 Löschen      F9 Menü      F10 Ende",
		"Strg+T Verzeichnisbaum (Links/Rechts zu-/aufklappen)",
		"Strg+L Info  Strg+U tauschen  Strg+R neu  Strg+O Fenster aus",
		"Strg+E/Strg+X frühere Befehle   Alt+F7 Datei suchen",
		"Strg+W Warteschlange   Strg+G 3D-Hintergrund umschalten",
		"Netzlaufwerk: cd \\\\server\\freigabe in die Befehlszeile",
		"WÄHREND DES KOPIERENS",
		"+ / -          mehr / weniger Dateien gleichzeitig",
		"Links/Rechts   Blockgröße    Auf/Ab  Tempolimit",
		"A Autopilot    S Einbruchschutz    R Pause überspringen",
		"P Pause        M 3D-Hintergrund   Esc Abbrechen",
		"",
		"F2: Autotest, Dauertest und Einstellungen",
		"Medienvorschau: auf Laufwerken immer, am Handy (MTP und",
		"          USB-Debugging) ab 100 MB/s im Geschwindigkeitstest",
		"Spalten: Trennlinie ziehen = Breite, Kopf auf Kopf ziehen = tauschen,",
		"          Rechtsklick auf den Kopf = aus- und einblenden",
		"",
		credit,
	}, "\n"))
}

func shellCommand(line string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return windowsShell(line)
	}
	return exec.Command("sh", "-c", line)
}

// recordWork merkt sich ein Verzeichnis, in dem wirklich gearbeitet wurde
// (Kopieren/Verschieben/Löschen/Sortieren/Ordner anlegen) – vorne einsortiert,
// doppelte entfernt, höchstens 10. Reines Anschauen zählt nicht.
func (a *app) recordWork(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == computerPath {
		return
	}
	dir = filepath.Clean(dir)
	out := []string{dir}
	for _, d := range a.work {
		if !samePath(d, dir) {
			out = append(out, d)
		}
	}
	if len(out) > 10 {
		out = out[:10]
	}
	a.work = out
}

// workHistory öffnet den Arbeitsverlauf der Spalte i und springt zur Auswahl.
func (a *app) workHistory(i int) {
	if len(a.work) == 0 {
		a.message("Arbeitsverlauf", "Noch keine Arbeitsverzeichnisse.\n\nSobald du kopierst, verschiebst, löschst, sortierst oder Ordner anlegst, merkt sich Medusa die letzten 10 Ordner.")
		return
	}
	items := make([]string, len(a.work))
	for n, d := range a.work {
		items[n] = " " + fit(d, 60)
	}
	n := a.list([]string{"Arbeitsverlauf links", "Arbeitsverlauf rechts"}[i],
		"Enter/Klick = dorthin wechseln", items, 0, nil)
	if n >= 0 && n < len(a.work) {
		a.act = i
		a.enter(a.p[i], a.work[n], "")
	}
}

// ---- Brücke zur GPU-GUI ----

var instance *app

// Active meldet, wie viele Kopieraufträge laufen/warten (für die Animation).
func Active() int {
	n := int(atomic.LoadInt32(&busyCount)) // Geräte-Kopien u. Ä. zählen auch
	if instance != nil {
		n += instance.jobsActive()
	}
	return n
}

type atomicBool struct{ v int32 }

func (a *atomicBool) set()      { atomic.StoreInt32(&a.v, 1) }
func (a *atomicBool) get() bool { return atomic.LoadInt32(&a.v) == 1 }

// Quit beendet Medusa sauber (speichert zuletzt genutzte Laufwerke/Ordner).
func Quit() {
	if instance != nil {
		instance.quit = true
		if instance.s != nil {
			instance.s.PostEvent(tcl.NewEventInterrupt(nil))
		}
	}
}

// ExitNow speichert den Zustand und beendet den Prozess sofort (fürs Tray-Menü
// „Beenden": zuverlässig, auch wenn das Fenster versteckt und ebiten pausiert ist).
func ExitNow() {
	if instance != nil {
		if instance.devSeen.Load() != nil { // Start abgeschlossen, sonst stünde dort noch der Arbeitsordner
			instance.cfg.Left, instance.cfg.Right = instance.lastDir(0), instance.lastDir(1)
			instance.cfg.TreeL, instance.cfg.TreeR = instance.p[0].tree, instance.p[1].tree
		}
		instance.cfg.Work = instance.work
		instance.cfg.save()
	}
	thumbs.save()
	lxSync()
	CrashDone()
	os.Exit(0)
}
