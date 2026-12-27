package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/mattn/go-runewidth"
)

type driveInfo struct {
	root, label, kind string
	free, total       int64
}

type diskInfo struct {
	number     int    // physische Plattennummer, -1 = unbekannt
	key        string // Schlüssel für das gespeicherte Profil
	model      string
	rotating   bool
	bus        string // NVMe, SATA, USB, SAS, ...
	conn       string // genauer: USB 2.0, USB 3.0, eSATA?, "" = nicht bekannt
	health     int    // -1 unbekannt, 0 gut, 1 Warnung, 2 kritisch
	healthNote string
	bytes      int64 // Größe des Laufwerks, also der Partition
	whole      int64 // Größe der ganzen Platte, auf der es liegt, 0 = unbekannt
	ram        bool  // liegt im Arbeitsspeicher
	seek       bool  // SATA, und Windows meldet: Die Platte nennt eine Drehzahl
}

const (
	healthUnknown = -1
	healthGood    = 0
	healthWarn    = 1
	healthCrit    = 2
)

func (d diskInfo) healthWord() string {
	switch d.health {
	case healthGood:
		return "gut"
	case healthWarn:
		return "Warnung"
	case healthCrit:
		return "KRITISCH"
	}
	return "unbekannt"
}

// media benennt die Bauart des Laufwerks.
// modelIsHDD erkennt mechanische Platten am Modellnamen (robust gegen falsche
// Rotations-Infos, z. B. durch alte USB-Treiberreste).
// modelIsSSD: Der Name verrät eine SSD. Auch Hersteller von Festplatten bauen welche, mit
// ähnlichen Namen.
func modelIsSSD(model string) bool {
	return ssdName.MatchString(strings.ToUpper(strings.TrimSpace(model)))
}

var ssdName = regexp.MustCompile(`SSD|NVME|^(WDC )?WDS\d|THNS|TRANSMEMORY|EXCERIA|TOSHIBA.(TR\d|Q300|Q SERIES|KSG|KHK|KXG|VT180|VX500)|^ST\d+(HM|FM|FN|FP)\d|^(HGST )?HUS[A-Z]`)

// hddName: vollständige Typnummern von Festplatten. Anders als modelIsHDD lässt das keinen
// Zweifel, auch wenn eine Messung schnell aussieht, weil ein Cache geantwortet hat.
var hddName = regexp.MustCompile(`^((HGST|HITACHI|WDC|TOSHIBA|SEAGATE)[ -])?(ST\d{3,}[A-Z]{2}\d|WD\d+[A-Z]{3}|H[DTU][SAH]\d|HDW[A-Z]|DT01|M[GQDN]\d\d)`)

func (d diskInfo) surelyHDD() bool {
	if modelIsSSD(d.model) || d.bus == "NVMe" {
		return false
	}
	return hddName.MatchString(strings.ToUpper(strings.TrimSpace(d.model))) || d.seek && measOf(d.key).read < rateSSD
}

func modelIsHDD(model string) bool {
	m := strings.ToUpper(strings.TrimSpace(model))
	if m == "" || modelIsSSD(m) {
		return false
	}
	digit := func(s string) bool { return len(s) > 0 && s[0] >= '0' && s[0] <= '9' }
	switch {
	case strings.HasPrefix(m, "ST") && digit(m[2:]): // Seagate-HDD (z. B. ST10000D)
		return true
	case strings.HasPrefix(m, "WDC WD") || (strings.HasPrefix(m, "WD") && digit(m[2:])):
		return true
	case strings.Contains(m, "TOSHIBA") || strings.HasPrefix(m, "MG") || strings.HasPrefix(m, "MD") || strings.HasPrefix(m, "DT01") || strings.HasPrefix(m, "HDW"):
		return true
	case strings.Contains(m, "HGST") || strings.Contains(m, "HITACHI") || strings.HasPrefix(m, "HUH") || strings.HasPrefix(m, "HUS") || strings.HasPrefix(m, "HUA"):
		return true
	}
	return false
}

// nvme: Normal sagt Windows es selbst (Anschlussart NVMe). In einem USB-Gehäuse
// oder hinter einem RAID-Treiber sieht Windows nur USB oder RAID. Dann verrät es
// der Name oder das gemessene Tempo: SATA endet bei rund 560 MB/s.
func (d diskInfo) nvme() bool {
	if d.bus == "NVMe" {
		return true
	}
	m := measOf(d.key)
	if m.kind() == "HDD" {
		return false
	}
	return strings.Contains(strings.ToUpper(d.model), "NVME") || d.bus == "USB" && m.read > 650e6 ||
		d.bus == "RAID" && m.read > 2500e6 // darunter könnten es mehrere SATA-SSDs im Verbund sein
}

// ramSpeed: So schnell ist nur Arbeitsspeicher, auch wenn sich das Laufwerk bei Windows als
// gewöhnliche Platte meldet. SATA endet bei rund 560 MB/s, und eine NVMe-SSD, die ein
// Treiber versteckt, braucht für einen Sprung ein Mehrfaches.
func (d diskInfo) ramSpeed() bool {
	m := measOf(d.key)
	return d.bus != "NVMe" && d.bus != "USB" && d.bus != "RAID" && m.read > 1500e6 && m.jump > 0 && m.jump <= 0.025
}

// connText: womit das Laufwerk angeschlossen ist.
func (d diskInfo) connText() string {
	if d.bus == "NVMe" {
		return "PCIe"
	}
	return cmp.Or(d.conn, d.bus)
}

// kindTag: Bauart in Kurzform für die Laufwerkslisten.
func (d diskInfo) kindTag() string {
	s := d.media()
	if s == "Laufwerk" {
		return ""
	}
	if d.smr() {
		s += " SMR"
	}
	return s
}

// driveTag: was in den Listen neben dem Laufwerksnamen steht.
func driveTag(d driveInfo, disk func(string) diskInfo) string {
	switch d.kind {
	case "Fest":
		if disk != nil {
			if t := disk(d.root).kindTag(); t != "" {
				return t
			}
		}
	case "MTP", "ADB", "APPLE":
		return ""
	}
	return d.kind
}

// driveNames: Buchstabe, Name und Bauart in Spalten, etwa "F:\  Daten    HDD SMR".
func driveNames(drives []driveInfo, disk func(string) diskInfo) (out []string) {
	wide := 0
	for _, d := range drives {
		if driveTag(d, disk) != "" {
			wide = max(wide, min(runewidth.StringWidth(d.label), 20))
		}
	}
	for _, d := range drives {
		t := driveTag(d, disk)
		if t == "" {
			out = append(out, "")
			continue
		}
		root := d.root
		if lxIs(root) {
			root = "» "
		}
		out = append(out, root+"  "+fit(d.label, wide)+"   "+t)
	}
	return out
}

func (d diskInfo) media() string {
	switch {
	case d.ram:
		return ramDisk
	case d.surelyHDD():
		return "HDD"
	case d.ramSpeed():
		return ramDisk
	case d.nvme():
		return "SSD NVMe"
	case d.bus == "SATA" && !d.rotating && strings.Contains(strings.ToUpper(d.model), "SSD"):
		return "SSD" // heißt so, und Windows sieht es auch so: war beim Messen höchstens beschäftigt
	case measOf(d.key).kind() != "": // gemessen schlägt vermutet
		return measOf(d.key).kind()
	case d.rotating:
		return "HDD"
	case d.bytes >= 3<<40 && d.bus != "NVMe" && !modelIsSSD(d.model):
		return "HDD" // große SATA/USB-Platte: praktisch sicher mechanisch
	case modelIsHDD(d.model):
		return "HDD" // am Modellnamen erkannt (Seagate/WD/Toshiba/HGST)
	case d.model != "" || d.bus != "":
		return "SSD"
	}
	return "Laufwerk"
}

// Seagate-Modelle, die laut Hersteller mit SMR arbeiten. Die Liste ist nicht
// vollständig; USB-Gehäuse verdecken den Modellnamen oft.
var smrModels = []string{
	"ST2000DM008", "ST3000DM007", "ST4000DM004", "ST6000DM003", "ST8000DM004",
	"ST8000AS0002", "ST8000AS0022", "ST1000LM048", "ST2000LM015", "ST3000LM024",
	"ST4000LM024", "ST5000LM000",
}

func (d diskInfo) smr() bool {
	m := strings.ToUpper(d.model)
	for _, s := range smrModels {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

func (d diskInfo) describe() string {
	s := d.media()
	if c := d.connText(); c != "" {
		s += " · " + c
	}
	if d.model != "" {
		s += " · " + d.model
	}
	if d.smr() {
		s += " [SMR!]"
	}
	if t := accessText(d.key); t != "" {
		s += " · " + t
	}
	return s
}

func sameDisk(a, b diskInfo) bool {
	return a.number >= 0 && a.number == b.number || a.key == b.key
}

const (
	startTestNew = iota // Laufwerke ohne Testergebnis
	startTestAlways
	startTestOff
)

// profile: Ergebnis des Autotests je Laufwerk.
type profile struct {
	Workers        int     // große Dateien, empfohlen
	MaxWrite       int     // so viele Schreibvorgänge gehen, bevor es drastisch langsamer wird
	BurstWorkers   int     // beste Parallelität im Kurz-Burst (kleine Pakete)
	SustainWorkers int     // nachhaltige Parallelität für große Mengen
	BurstRate      float64 // Bytes/s bei Burst-Parallelität
	SingleRate     float64 // Bytes/s bei einem Strom (wie Explorer)
	SustainRate    float64 // nachhaltiges Tempo bei vollem Cache
	MaxRead        int     // dasselbe beim Lesen
	SeqRead        float64 // Lesen am Stück (Bytes/s)
	ReadPeak       float64 // höchste Leserate, auch mit mehreren gleichzeitig
	RndRead        float64 // Lesen kreuz und quer in 4-KB-Stücken (Bytes/s)
	RndWide        bool    // über so viel Daten, dass der Cache der Platte nicht reicht
	SmallWorkers   int     // kleine Dateien
	BlockMB        int
	Rate           float64 // gemessenes Tempo (Bytes/s) aus dem Schnelltest
	RestSec        int     // 0 = nicht gemessen
	CacheGB        float64 // geschriebene Menge bis zum Einbruch, 0 = kein Einbruch gemessen
	Tested         string
	Single         bool // Gerät immer nur mit 1 Datei gleichzeitig (Handy/USB/SD)
}

type config struct {
	Options      options
	Profiles     map[string]profile
	Access       map[string]float64 // gemessene Zugriffszeit je Laufwerk in ms
	AccessRev    int                // womit gemessen wurde, siehe accessRev
	StartTest    int                // Test beim Programmstart: siehe startTest*
	AutoCopy     bool               // Kopieren ohne Nachfrage-Fenster (Automatik)
	Welcomed     bool               // Erststart-Begrüßung schon gezeigt
	PreviewZoom  float64            // Größe der Bildvorschau (1 = normal)
	NoThumbDisk  bool               // keine Vorschaubilder auf der Platte ablegen
	DocZoom      float64            // Größe der Voransicht für Dokumente, 1 = normal
	TileZoom     int                // Größe der großen Symbole, 0 = normal, siehe tileSizes
	Left         string
	Work         []string // zuletzt bearbeitete Arbeitsverzeichnisse (max. 10)
	TreeL, TreeR bool
	CPUMax       int    // Handy-Kopien bremsen ab dieser CPU-Last, 0 = nie
	NoProto      bool   // nach der Kopie kein vollständiges Protokoll zeigen
	DelMode      int    // Löschen: delAskBin, delAskWipe, delWindows oder delWipe
	NoFace       bool   // kein Medusa-Gesicht hinter den Tentakeln
	NoDefAsk     bool   // vor Handy-Kopien nicht mehr vor Defender warnen
	DefenderSeen string // Ergebnis der letzten Defender-Prüfung beim Start
	Defender     bool   // Defender-Echtzeitprüfung während des Kopierens aussetzen
	Right        string
	Archives     map[string]string    // Gerätename -> Archivordner (für Auto-Aktualisierung)
	BgQuality    int                  // 3D-Hintergrund: BgFull, BgLow oder BgStill
	BgWeak       int                  // leichteste nötige Stufe für diesen PC (schwacher Rechner), 0 = alle gehen
	NoBgAuto     bool                 // Hintergrund bei voll ausgelastetem PC nicht verringern
	NoBgAI       bool                 // Hintergrund nicht anhalten, wenn eine KI rechnet
	UsbTip       map[string]bool      // Handys, bei denen Dateiübertragung als USB-Standard eingestellt ist
	UsbLoss      int                  // USB-Reset beim Handy-Kopieren ab so viel % Tempoverlust (25/50/75, 0 = 75)
	MtpMode      int                  // USB-Reset: 0 nach Prozent, 1 nach Geschwindigkeit, 2 aus
	MtpMbit      int                  // früher: Grenze in Mbit/s
	MtpKB        int                  // Grenze in KB/s (0 = 5 MB/s)
	NoMtpHint    bool                 // nicht mehr fragen, ob MTP am Handy eingeschaltet werden soll
	NoMtpDriver  bool                 // MTP-Treiber beim Anstecken nicht neu einrichten
	NoMtpWait    bool                 // MTP: nächsten Auftrag geben, ohne den vorigen streng abzuwarten
	MtpDelay     int                  // dann: Pause zwischen den Dateien in ms (0 = keine, höchstens 50)
	MtpHard      bool                 // aggressiv: Grenze gilt für jede Datei, auch kleine
	MtpHold      int                  // so viele Sekunden zu langsam oder eine Datei ohne Daten (0 = 60)
	MediaOff     map[string]bool      // „Nur Medien“: abgewählte Arten
	MediaSort    bool                 // „Nur Medien“: am Ziel nach Art und Jahr statt wie am Handy
	SortMonth    bool                 // ... darin noch Ordner je Monat
	NoSortCat    bool                 // ... nicht nach Medienkategorie (Kamera, WhatsApp, Screenshots ...)
	SortType     bool                 // ... gar nicht nach Datum, nur nach Art
	SortDay      bool                 // ... und darin je Tag, nur mit SortMonth
	AdbMtp       bool                 // bei USB-Debugging auch die Standard-Route (MTP) anzeigen
	AdbPrio      int                  // Priorität von adb.exe: 0 Echtzeit, 1 Hoch, 2 Normal
	NoAdbKick    bool                 // USB-Debugging: bei Tempoeinbruch die USB-Verbindung nicht neu starten
	NoAdb        bool                 // USB-Debugging (adb.exe) gar nicht benutzen
	MtpRead      int                  // so viele Minuten darf das Handy beim Einlesen eines Ordners schweigen (0 = 5)
	NoMtpPlan    bool                 // vom Handy: nicht erst alles einlesen, sondern im Wechsel lesen und kopieren
	PlanOff      map[string]bool      // Handys, bei denen das Einlesen am Stück hing: im Wechsel
	MtpResp      int                  // so viele Sekunden darf das Handy gar nicht antworten (0 = 90)
	MtpFiles     int                  // Kopieren vom Handy: so viele Dateien gleichzeitig an Windows geben (1–300, 0 = 1), auch bei USB-Debugging
	NoAudioPrev  bool                 // Audiodateien in der Voransicht nicht abspielen
	NoDoneSound  bool                 // keine Medusa-Töne bei Kopien
	NoVideoSound bool                 // Videos in der Voransicht ohne Ton
	Tune         map[string]phoneTune // je Handy gemessene beste Werte für kleine und große Dateien
	TuneSkip     map[string]bool      // was der Test nicht ausprobieren soll: many, wait, delay, small, big
	CopyCost     map[string]copyCost  // Zeit je Byte und Datei bei der letzten Kopie zwischen zwei Laufwerken
	Runs         map[string][]copyRun // die letzten Kopien je Handy, zum Vergleichen der Dauer
	TuneUse      bool                 // „Nur Medien“ kopiert mit diesen Werten
	MtpTest      map[string]phoneTest // Selbsttest je Handy: so viele Dateien gleichzeitig verträgt es
	AdbTest      map[string]adbTest   // Tempotest über USB-Debugging, je Seriennummer
	Split        int                  // Anteil des linken Fensters (von 100000), 0 = Mitte
	ColW         [2][5]int            // Spaltenbreiten je Fenster, 0 = Vorgabe
	ColOrder     [2][5]int            // Reihenfolge der Spalten je Fenster
	ColHide      [2][5]bool           // ausgeblendete Spalten je Fenster
	SquashNames  bool                 // zu lange Namen stauchen statt Lauftext
	SortSame     int                  // Sortieren: gleicher Name, anderer Inhalt (sameNumber ...)
	SortYear     bool                 // Reihenfolge der Vorlagen in SortLast ist die neue
	SortLast     sortChoice           // „Dateien sortieren“: letzte Auswahl
	SortOff      map[string]bool      // „Dateien sortieren“: abgewählte Arten, siehe sortOffNow
	RunTime      int                  // Lauftext: Zehntelsekunden je Schritt (0 = 1)
	RunHold      int                  // Lauftext: Halt am Anfang in Zehntelsekunden (0 = 8)
	RunStep      int                  // Lauftext: Schrittweite, Nummer in runSteps
	KeepMark     bool                 // Download-Markierung beim Öffnen NICHT entfernen
	NoPhoneAwake bool                 // Zielplatte beim Kopieren vom Handy nicht wach halten
	DiskAwake    map[string]int       // Festplatten im Leerlauf wach halten: awakeSpin oder awakeHeads
	AutoRights   bool                 // fehlende Leserechte ohne Nachfrage freischalten
	NetPaths     []netPath            // gemerkte Netzwerkpfade (ohne Kennwörter)
	NoIndex      bool                 // Laufwerke NICHT im Hintergrund vorab durchsuchen
}

func defaultConfig() config {
	return config{Options: options{Workers: 1, Auto: true, AutoMax: 4, BlockMB: 16, Guard: true, GuardMB: 15, RestSec: 30, StallGuard: true},
		Profiles: map[string]profile{}, PreviewZoom: 1, DocZoom: 1}
}

func appDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	d = filepath.Join(d, "MedusaCommander")
	os.MkdirAll(d, 0o755)
	return d
}

// readConfig liest Einstellungen, auch von anderen Ständen: Fehlende Zeilen behalten die
// Vorgabe, unbekannte zählen nicht, und passt eine nicht, bleiben alle übrigen erhalten.
// broken: Es ging etwas verloren.
func readConfig(b []byte) (c config, broken bool) {
	c = defaultConfig()
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &c); err != nil {
		broken = true
		if e := new(json.UnmarshalTypeError); !errors.As(err, &e) { // gar kein lesbarer Text
			c = defaultConfig()
		}
	}
	if c.Profiles == nil {
		c.Profiles = map[string]profile{}
	}
	o, std := &c.Options, defaultConfig().Options
	o.Move, o.SameDisk = false, false
	for _, v := range [][2]*int{{&o.Workers, &std.Workers}, {&o.AutoMax, &std.AutoMax}, {&o.BlockMB, &std.BlockMB}} {
		if *v[0] <= 0 {
			*v[0] = *v[1]
		}
	}
	if c.PreviewZoom <= 0 {
		c.PreviewZoom = 1
	}
	if c.DocZoom <= 0 || c.DocZoom > 1 {
		c.DocZoom = 1
	}
	if c.AccessRev < accessRev { // früher galt manche Festplatte wegen ihres Caches als SSD: neu messen
		for k, ms := range c.Access {
			if ms <= accessSSD {
				delete(c.Access, k)
			}
		}
		c.AccessRev = accessRev
	}
	return c, broken
}

const accessRev = 1

func loadConfig() config {
	c := defaultConfig()
	if b, err := os.ReadFile(filepath.Join(appDir(), "config.json")); err == nil {
		var broken bool
		if c, broken = readConfig(b); broken {
			os.WriteFile(filepath.Join(appDir(), "config-beschaedigt.json"), b, 0o644)
		}
	}
	c.measLoad()
	return c
}

var cfgMu sync.Mutex

func (c config) save() {
	c.Access = accessAll()
	if b, err := json.MarshalIndent(c, "", "  "); err == nil {
		// Erst daneben schreiben, dann tauschen: Endet Medusa mittendrin, bleibt die alte Datei ganz.
		cfgMu.Lock()
		defer cfgMu.Unlock()
		p := filepath.Join(appDir(), "config.json")
		if os.WriteFile(p+".neu", b, 0o644) != nil || replaceFile(p+".neu", p) != nil {
			os.WriteFile(p, b, 0o644)
			os.Remove(p + ".neu")
		}
	}
}

// suggest legt die Startwerte für einen Kopierauftrag fest.
func (c config) suggest(src, dst diskInfo, p *plan) (options, []string) {
	o := c.Options
	var why []string
	if pr, ok := c.Profiles[dst.key]; ok {
		o.BlockMB = pr.BlockMB
		if !o.Auto {
			// von Hand eingestellte Anzahl nicht überschreiben
		} else if o.Workers = pr.Workers; len(p.files) > 0 && p.bytes/int64(len(p.files)) < 1<<20 {
			o.Workers = pr.SmallWorkers
		}
		if pr.RestSec > 0 {
			o.RestSec = pr.RestSec
		}
		if pr.MaxWrite > 0 {
			o.AutoMax = max(pr.MaxWrite, o.Workers)
		}
		why = append(why, "Ziel: Werte aus dem Autotest vom "+pr.Tested)

		// Paketgröße entscheidet: Mechanische/SMR-Platten vertragen hohe
		// Parallelität oft nur für einen kurzen Burst. Passt die gesamte Menge
		// in dieses Burst-Fenster, startet die Automatik mit mehr Parallelität
		// (klarer Vorteil gegenüber Explorer bei vielen kleinen Dateien);
		// sonst bleibt es schonend, um den Cache-Einbruch zu vermeiden.
		if o.Auto && pr.BurstWorkers > o.Workers {
			burstGB := pr.CacheGB
			if burstGB <= 0 {
				burstGB = 2 // ohne Dauertest konservativ
			}
			if float64(p.bytes) <= burstGB*(1<<30) {
				o.Workers = pr.BurstWorkers
				o.AutoMax = max(o.AutoMax, pr.BurstWorkers)
				why = append(why, fmt.Sprintf("Kleine Menge (≤ %.1f GB): Start mit %d gleichzeitig für den schnellen Burst", burstGB, o.Workers))
			} else {
				why = append(why, "Große Menge: schonende Parallelität, um den Cache-Einbruch zu vermeiden")
			}
		}
	}
	if pr, ok := c.Profiles[src.key]; ok && pr.MaxRead > 0 && o.Auto && pr.MaxRead < o.AutoMax {
		o.AutoMax = pr.MaxRead
		o.Workers = min(o.Workers, o.AutoMax)
		why = append(why, fmt.Sprintf("Quelle verträgt höchstens %d Lesevorgänge gleichzeitig", pr.MaxRead))
	}
	if pr, ok := c.Profiles[dst.key]; ok && pr.Single {
		o.Workers, o.AutoMax, o.Auto, o.Device = 1, 1, false, true
		why = append(why, "Zielgerät wie Handy/FTP: Ordner einzeln anlegen, Dateien einzeln, gepuffert")
	}
	if pr, ok := c.Profiles[src.key]; ok && pr.Single {
		o.Workers, o.AutoMax, o.Auto, o.Device = 1, 1, false, true
		why = append(why, "Quellgerät wie Handy/FTP: Dateien einzeln lesen, gepuffert")
	}
	if sameDisk(src, dst) {
		o.SameDisk, o.Workers, o.AutoMax, o.BlockMB = true, 1, 1, maxBlockMB
		why = append(why, "Quelle und Ziel auf derselben Platte: 1 Datei, große Blöcke")
	} else if dst.smr() && !o.Auto && o.Workers > 1 {
		why = append(why, "SMR-Platte erkannt: 1 Datei gleichzeitig wäre schonender")
	} else if dst.smr() {
		o.Workers, o.AutoMax, o.Guard = 1, min(o.AutoMax, 2), true
		why = append(why, "SMR-Platte erkannt: 1 Datei gleichzeitig, Schutz an")
	}
	if len(p.dirs) > byDirMin && !o.Device && (src.media() == "HDD" || dst.media() == "HDD") {
		o.DirsFirst, o.ByDir = true, true
		_, known := c.Profiles[dst.key]
		if _, ok := c.Profiles[src.key]; o.Auto && !known && !ok { // nie vermessen: eine mechanische Platte schafft meist nur eine
			o.Workers, o.AutoMax = 1, 1
			why = append(why, "Noch nicht getestet: 1 Datei gleichzeitig")
		}
		why = append(why, fmt.Sprintf("Mechanisch, %d Ordner: erst anlegen, dann einen nach dem anderen", len(p.dirs)))
	}
	return o, why
}
