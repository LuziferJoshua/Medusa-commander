package app

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Wann die USB-Verbindung beim Kopieren vom Handy (MTP) neu gestartet wird.
const (
	mtpPercent = iota // Einbruch gegenüber dem Anfangstempo
	mtpSpeed          // feste Geschwindigkeit unterschritten
	mtpOff
)

const mtpMaxFiles = 300

var mtpModes = []string{"nach Prozent", "nach Geschwindigkeit", "aus"}

// fixMtp bringt die Werte in gültige Grenzen (0 = Werkseinstellung) und
// übernimmt das frühere „aus“ aus der Prozent-Einstellung.
func (c *config) fixMtp() {
	if c.UsbLoss < 0 {
		c.UsbLoss, c.MtpMode = 75, mtpOff
	}
	if c.UsbLoss != 25 && c.UsbLoss != 50 {
		c.UsbLoss = 75
	}
	if c.MtpMode < 0 || c.MtpMode > mtpOff {
		c.MtpMode = mtpPercent
	}
	if c.MtpKB <= 0 && c.MtpMbit > 0 { // frühere Einstellung in Mbit/s
		c.MtpKB = int(float64(c.MtpMbit)*1e6/8/1024 + 0.5)
	}
	if c.MtpKB <= 0 {
		c.MtpKB = 5 << 10
	}
	c.MtpKB = min(max(c.MtpKB, 10), 600<<10)
	if c.MtpResp <= 0 { // neu: zwei getrennte Zeiten, einmalig auf die Vorgabe
		c.MtpResp, c.MtpHold = 90, 60
	}
	if c.MtpHold <= 0 {
		c.MtpHold = 60
	}
	c.MtpHold = min(max(c.MtpHold, 5), 600)
	c.MtpResp = min(max(c.MtpResp, 10), 900)
	if c.MtpRead <= 0 {
		c.MtpRead = 5
	}
	c.MtpRead = min(c.MtpRead, 120)
	c.MtpFiles = min(max(c.MtpFiles, 1), mtpMaxFiles)
	c.MtpDelay = min(max(c.MtpDelay, 0), 50)
}

// mtpPace: Wie das Kopierskript zwischen zwei Aufträgen an Windows wartet.
func (c *config) mtpPace() string {
	if c.NoMtpWait {
		return fmt.Sprintf("$wait=$false; $delay=%d\n", min(max(c.MtpDelay, 0), 50))
	}
	return "$wait=$true; $delay=0\n"
}

// mtpWatch: Werte für den USB-Wächter.
func (c *config) mtpWatch() (loss int, floor float64, hold time.Duration) {
	c.fixMtp()
	hold = time.Duration(c.MtpHold) * time.Second
	switch c.MtpMode {
	case mtpOff:
		return -1, 0, hold
	case mtpSpeed:
		return c.UsbLoss, float64(c.MtpKB) * 1024, hold
	}
	return c.UsbLoss, 0, hold
}

func stepIn(steps []int, v, d int) int {
	if d > 0 {
		for _, s := range steps {
			if s > v {
				return s
			}
		}
		return max(v, steps[len(steps)-1]) // höher eingetippt: nicht verringern
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i] < v {
			return steps[i]
		}
	}
	return min(v, steps[0])
}

var (
	speedSteps = []int{50, 100, 150, 200, 300, 500, 750, 1 << 10, 1536, 2 << 10, 3 << 10, 4 << 10, 5 << 10, 6 << 10, 8 << 10, 10 << 10, 15 << 10, 20 << 10, 25 << 10, 30 << 10, 35 << 10} // KB/s
	fileSteps  = []int{1, 2, 3, 4, 5, 8, 10, 15, 20, 30, 40, 50, 60, 80, 100, 150, 200, 250, 300}
	holdSteps  = []int{5, 10, 15, 20, 30, 45, 60, 90, 120}
	readSteps  = []int{1, 2, 3, 5, 10, 15, 20, 30, 45, 60}
	delaySteps = []int{0, 1, 2, 3, 5, 10, 15, 20, 25, 30, 35, 40, 45, 50}
	respSteps  = []int{15, 30, 45, 60, 90, 120, 180, 240, 300}
)

func lossStep(v, d int) int { return 25 * ((v/25-1+d+3)%3 + 1) }

// mtpNext: Taste V während der Kopie – nächste Grenze der gewählten Art.
func (c *config) mtpNext() {
	c.fixMtp()
	switch c.MtpMode {
	case mtpOff:
		c.MtpMode = mtpPercent
	case mtpSpeed:
		if c.MtpKB >= speedSteps[len(speedSteps)-1] {
			c.MtpKB = speedSteps[0]
		} else {
			c.MtpKB = stepIn(speedSteps, c.MtpKB, 1)
		}
	default:
		c.UsbLoss = lossStep(c.UsbLoss, 1)
	}
}

func (c *config) mtpText() string {
	c.fixMtp()
	hard := ""
	if c.MtpHard {
		hard = ", AGGRESSIV"
	}
	switch c.MtpMode {
	case mtpOff:
		return "Reset aus"
	case mtpSpeed:
		return fmt.Sprintf("Reset unter %s nach %d s", mbs(float64(c.MtpKB)*1024), c.MtpHold) + hard
	}
	return fmt.Sprintf("Reset ab %d %% Verlust nach %d s", c.UsbLoss, c.MtpHold) + hard
}

// mtpSettings: Medusa > MTP-Einstellungen.
func (a *app) mtpSettings() {
	c := a.cfg
	c.fixMtp()
	for _, t := range c.MtpTest { // übernommenes Ergebnis des Selbsttests anzeigen
		if t.Use {
			c.MtpFiles = max(t.Files, 1)
		}
	}
	files := c.MtpFiles
	idle := func(mode int, s string) string {
		if c.MtpMode != mode {
			return s + "  – nicht aktiv"
		}
		return s
	}
	fs := []field{
		{"MTP-Reset", func() string { return mtpModes[c.MtpMode] },
			func(d int) { c.MtpMode = (c.MtpMode + d + 3) % 3 },
			"Wann Medusa beim Kopieren vom Handy die USB-Verbindung neu startet: bei einem Einbruch gegenüber dem Tempo am Anfang, unter einer festen Geschwindigkeit, oder nie von selbst. Beim Kopieren geht es jederzeit mit der Taste R.\n⚠ Beim Neustart ist das Handy kurz weg. Andere Programme, die gerade auf das Handy zugreifen, verlieren die Verbindung."},
		{"  Prozent: Verlust ab", func() string { return idle(mtpPercent, fmt.Sprintf("%d %%", c.UsbLoss)) },
			func(d int) { c.UsbLoss, c.MtpMode = clamp(c.UsbLoss+25*d, 25, 75), mtpPercent },
			"So viel langsamer als in der ersten Minute muss es werden. 25 % reagiert empfindlich, 75 % nur bei starkem Einbruch."},
		{"  Geschwindigkeit: unter", func() string { return idle(mtpSpeed, mbs(float64(c.MtpKB)*1024)) },
			func(d int) { c.MtpKB, c.MtpMode = stepIn(speedSteps, c.MtpKB, d), mtpSpeed },
			"Pfeile oder Zahl in MB pro Sekunde eintippen, auch mit Komma: 0,5 ist ein halbes MB, also 512 KB. USB 2.0 schafft in der Praxis höchstens etwa 35 bis 40 MB/s. Solange ständig Dateien unter 500 KB durchlaufen, zählt die Grenze nur mit „Aggressiv“."},
		{"Zu langsam: Reset nach", func() string { return fmt.Sprintf("%d Sekunden", c.MtpHold) },
			func(d int) { c.MtpHold = stepIn(holdSteps, c.MtpHold, d) },
			"So lange darf das Tempo unter der Grenze liegen. Kommt gar nichts mehr vom Handy, gilt stattdessen „Keine Antwort“. Ist die Zeit um, startet Medusa die USB-Verbindung neu. Muss das Handy danach öfter als zweimal in 10 Minuten von Hand umgesteckt werden, zählt langsames Tempo bei dieser Kopie nicht mehr, nur noch Stillstand. Vorgabe: 60. Zahl eintippen oder Pfeile, mindestens 5 Sekunden."},
		{"Keine Antwort: Reset nach *", func() string { return fmt.Sprintf("%d Sekunden", c.MtpResp) },
			func(d int) { c.MtpResp = stepIn(respSteps, c.MtpResp, d) },
			"So lange darf mitten in einer Datei gar nichts mehr vom Handy kommen, bevor Medusa neu startet. Für das Einlesen von Ordnern gilt die eigene Zeit darunter. 90 Sekunden sind ein guter Wert. Bei USB-Debugging gilt das ebenso, die Datei wird danach neu geholt. Zahl eintippen oder Pfeile, mindestens 10 Sekunden."},
		{"Einlesen: Reset nach", func() string {
			if c.MtpRead == 1 {
				return "1 Minute"
			}
			return fmt.Sprintf("%d Minuten", c.MtpRead)
		}, func(d int) { c.MtpRead = stepIn(readSteps, c.MtpRead, d) },
			"Eigene Zeit nur für das Einlesen von Ordnern, etwa bei WhatsApp mit Tausenden Dateien. So lange darf das Handy dabei schweigen, bevor Medusa neu startet. Die beiden anderen Zeiten gelten hier nicht. Ziehst du das Handy ab, merkt Medusa das trotzdem sofort. Vorgabe: 5. Zahl eintippen oder Pfeile, 1 bis 120 Minuten."},
		{"Aggressiv", func() string {
			switch {
			case !c.MtpHard:
				return "AUS"
			case c.MtpMode == mtpOff:
				return "an  – wirkt nicht, MTP-Reset ist aus"
			}
			return "AN – bei Prozent und Geschwindigkeit"
		}, func(int) { c.MtpHard = !c.MtpHard },
			"Gilt für Prozent und Geschwindigkeit. AN = Die Grenze zählt immer, auch bei kleinen Dateien. AUS = Solange ständig Dateien unter 500 KB durchlaufen, zählt sie nicht. Bleibt eine hängen oder werden es viel weniger Dateien je Sekunde, startet Medusa trotzdem neu."},
		{"Dateien gleichzeitig *", func() string {
			if len(c.MtpTest) > 0 && c.MtpFiles == files && files != a.cfg.MtpFiles {
				return fmt.Sprintf("%d  – vom Selbsttest", files)
			}
			if c.MtpFiles <= 1 {
				return "1 (einzeln)"
			}
			return fmt.Sprint(c.MtpFiles)
		}, func(d int) { c.MtpFiles = stepIn(fileSteps, c.MtpFiles, d) },
			"So viele Dateien gibt Medusa auf einmal in Auftrag (1 bis 300). Standard: 1, eine nach der anderen, das ist am sichersten. Mehr ist bei vielen kleinen Dateien schneller. Bleibt Windows hängen, verringert Medusa die Zahl von selbst. Was dein Handy verträgt, ermittelt der Selbsttest (Menü Medusa). Zahl eintippen oder Pfeile."},
		{"Kopiervorgang abwarten *", func() string {
			if c.NoMtpWait {
				return "AUS"
			}
			return "AN"
		}, func(int) { c.NoMtpWait = !c.NoMtpWait },
			"AN = Windows bekommt den nächsten Auftrag erst, wenn der vorige sicher erledigt ist. So sammeln sich keine Aufträge an, und es wird nie aus Versehen gleichzeitig kopiert. AUS = etwas schneller bei vielen kleinen Dateien, dafür weniger sicher. Bei USB-Debugging wird immer abgewartet, AUS schaltet dort nur die Verzögerung frei.\n⚠ Bei AUS kann sich Windows an schwachen Handys verschlucken und hängen bleiben."},
		{"  Kopierverzögerung *", func() string {
			s := "keine"
			if c.MtpDelay > 0 {
				s = fmt.Sprintf("%d ms", c.MtpDelay)
			}
			if !c.NoMtpWait {
				s += "  – nicht aktiv"
			}
			return s
		}, func(d int) { c.MtpDelay, c.NoMtpWait = stepIn(delaySteps, c.MtpDelay, d), true },
			"So viele Millisekunden wartet Medusa zwischen zwei Dateien (oder zwei Portionen, wenn mehrere gleichzeitig eingestellt sind), 1 bis 50, 0 = keine. Gilt nur, wenn „Kopiervorgang abwarten“ AUS ist, und schaltet es beim Ändern aus. Zahl eintippen oder Pfeile."},
		{"Ordner vorher orchestrieren *", func() string {
			switch {
			case c.NoMtpPlan:
				return "Nein – normales Kopieren"
			case len(c.PlanOff) > 0:
				return fmt.Sprintf("Ja – bei %d Handy(s) im Wechsel", len(c.PlanOff))
			}
			return "Ja"
		}, func(int) { c.NoMtpPlan, c.PlanOff = !c.NoMtpPlan, nil },
			"Ja = Medusa liest erst alle Ordner, legt sie am Ziel an und kopiert dann Ordner für Ordner. Nein = jeden Ordner lesen und gleich kopieren. Hängt ein Handy beim Einlesen am Stück, wechselt Medusa bei ihm von selbst auf Nein. Zweimal umschalten hebt das wieder auf."},
		{"Zielplatte wach halten *", func() string {
			if c.NoPhoneAwake {
				return "Nein"
			}
			return "Ja – nur während der Kopie"
		}, func(int) { c.NoPhoneAwake = !c.NoPhoneAwake },
			"Ja = Solange vom Handy kopiert wird, liest Medusa alle 5 Sekunden ein winziges Stück von der Zielplatte. Macht das Handy eine Pause, parkt sie die Köpfe nicht und bleibt auf voller Drehzahl. Gilt nur für mechanische Festplatten, auch bei iPhones, und endet mit der Kopie. Mit „Festplatten im Leerlauf“ im Medusa-Menü hat das nichts zu tun. Nein = Die Platte entscheidet selbst."},
		{"Treiber beim Anstecken", func() string {
			if c.NoMtpDriver {
				return "nur wenn das Laufwerk fehlt"
			}
			return "neu einrichten"
		}, func(int) { c.NoMtpDriver = !c.NoMtpDriver },
			"neu einrichten = Steckst du ein Handy an, richtet Windows dessen MTP-Treiber einmal frisch ein, danach erscheint das Laufwerk. Das dauert ein paar Sekunden länger. Während einer Kopie passiert das nie. Auf dem Handy wird nichts gelöscht.\n⚠ Braucht Administratorrechte. Andere Handy-Programme erkennen das Gerät dabei kurz nicht."},
		{"USB-Debugging (ADB)", func() string {
			if c.NoAdb {
				return "AUS"
			}
			return "AN – wenn ein Handy es anbietet"
		}, func(int) { c.NoAdb = !c.NoAdb },
			"AN = Medusa startet Googles Hilfsprogramm adb.exe, sobald ein Handy mit USB-Debugging angeschlossen ist. AUS = adb.exe wird nie gestartet, es bleibt das normale Handy-Laufwerk. Stürzt adb.exe mehrfach ab, schaltet Medusa es von selbst ab.\n⚠ USB-Debugging erlaubt dem PC vollen Zugriff auf das Handy. Am Handy nur für den eigenen PC zustimmen und es nach dem Sichern wieder ausschalten."},
		{"  Priorität von adb.exe", c.adbPrioText, func(d int) { c.AdbPrio = (c.adbPrio() + d + 3) % 3 },
			"Wie wichtig Windows den ADB-Dienst nimmt. Vorgabe: Echtzeit. Das erlaubt Windows nur, wenn Medusa als Administrator läuft, sonst wird es von selbst Hoch. Medusa sieht alle 30 Sekunden nach und setzt die Priorität neu, wenn sie sich geändert hat.\n⚠ Echtzeit geht allem anderen vor, auch Maus und Tastatur. Ruckelt der PC beim Kopieren, nimm Hoch."},
		kickField(&c.NoAdbKick),
		{"  CPU-Last begrenzen", c.cpuMaxText, func(d int) {
			i := slices.Index(cpuMaxSteps, c.cpuMax()) + d + len(cpuMaxSteps)
			c.CPUMax = cpuMaxSteps[i%len(cpuMaxSteps)]
		},
			"AUS = immer volles Tempo (Vorgabe). AN = Ist der Prozessor beim Kopieren über USB-Debugging voller als eingestellt, macht Medusa kleine Pausen zwischen den Paketen, höchstens bis zum halben Tempo. Das greift nur, wenn Defender und adb.exe die Last verursachen. Hilft gegen Ruckeln."},
		{"  Standard-Verzeichnis-Route\n  im Debugging sichtbar", func() string {
			if c.AdbMtp {
				return "Ja"
			}
			return "Nein"
		}, func(int) { c.AdbMtp = !c.AdbMtp },
			"Nein = Ist ein Handy über USB-Debugging da, zeigt Medusa nur diese Laufwerke. Das normale Handy-Laufwerk (MTP) desselben Handys ist so lange ausgeblendet, denn beide Wege zugleich stören sich. Ja = beide anzeigen."},
	}
	a.formDec = map[string]func(float64){
		strings.TrimSpace(fs[2].label): func(v float64) { c.MtpKB, c.MtpMode = int(v*1024+0.5), mtpSpeed },
	}
	a.formNum = map[string]func(int){
		fs[3].label:                    func(v int) { c.MtpHold = v },
		fs[4].label:                    func(v int) { c.MtpResp = v },
		fs[5].label:                    func(v int) { c.MtpRead = max(v, 1) },
		fs[7].label:                    func(v int) { c.MtpFiles = min(v, mtpMaxFiles) },
		strings.TrimSpace(fs[9].label): func(v int) { c.MtpDelay, c.NoMtpWait = min(v, 50), true },
	}
	ok := a.form("MTP-Einstellungen", []string{"Kopieren vom Handy. Zeilen mit * gelten auch bei USB-Debugging."}, fs, "speichern")
	a.formNum, a.formDec = nil, nil
	if ok {
		c.fixMtp()
		a.cfg.UsbLoss, a.cfg.MtpMode, a.cfg.MtpKB, a.cfg.MtpHold, a.cfg.MtpResp, a.cfg.MtpHard, a.cfg.NoMtpDriver = c.UsbLoss, c.MtpMode, c.MtpKB, c.MtpHold, c.MtpResp, c.MtpHard, c.NoMtpDriver
		a.cfg.MtpRead, a.cfg.NoAdbKick = c.MtpRead, c.NoAdbKick
		a.cfg.NoPhoneAwake = c.NoPhoneAwake
		a.cfg.NoMtpPlan, a.cfg.PlanOff = c.NoMtpPlan, c.PlanOff
		a.cfg.NoMtpWait, a.cfg.MtpDelay = c.NoMtpWait, c.MtpDelay
		a.cfg.NoAdb, a.cfg.AdbMtp = c.NoAdb, c.AdbMtp
		adbUserOff.Store(c.NoAdb)
		a.cfg.AdbPrio, a.cfg.CPUMax = c.adbPrio(), c.CPUMax
		adbPrioWant.Store(int32(a.cfg.AdbPrio))
		go adbBoost()
		adbShowMtp.Store(c.AdbMtp)
		if c.MtpFiles != files {
			a.cfg.mtpFilesSet(c.MtpFiles)
		}
		a.cfg.save()
		a.reload()
	}
}
