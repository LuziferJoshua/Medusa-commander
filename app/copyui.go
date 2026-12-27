package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattn/go-runewidth"
	"medusa2/tcl"
)

// wake schickt regelmäßig ein Ereignis, damit Anzeigen weiterlaufen.
func (a *app) wake(every time.Duration) func() {
	every = min(every, 90*time.Millisecond)
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				a.s.PostEvent(tcl.NewEventInterrupt(nil))
			}
		}
	}()
	return func() { close(stop) }
}

// busy führt fn im Hintergrund aus und zeigt ein Fenster; Esc bricht ab.
// busyCount zählt laufende busy-Vorgänge (auch Geräte-Kopien), damit der
// Hintergrund dabei hektischer schlängelt (siehe Active()).
var busyCount int32

func (a *app) busy(title string, fn func(stop func() bool, show func(string)) error) error {
	return a.busyWarn(title, "", fn)
}

// busyWarn zeigt zusätzlich eine dauerhaft hell hervorgehobene Warnzeile.
func (a *app) busyWarn(title, warn string, fn func(stop func() bool, show func(string)) error) error {
	return a.busyLive(warn, "", 70, 1, nil, func(stop func() bool, show func(string, []string)) error {
		show(title, nil)
		return fn(stop, func(s string) { show(title, []string{tail(s, 65)}) })
	})
}

type liveText struct {
	title string
	lines []string
}

// liveButton: Eine Zeile, die so beginnt, erscheint als Knopf unter den anderen,
// immer an derselben Stelle. Anklicken wirkt wie die Taste +.
const liveButton = "\x01"

// busyLive: Fenster mit rows laufend aktualisierten Zeilen; auch der Titel darf
// sich ändern. key (darf nil sein) bekommt gedrückte Zeichen, Esc bricht ab.
func (a *app) busyLive(warn, hint string, width, rows int, key func(rune), fn func(stop func() bool, show func(title string, lines []string)) error) error {
	atomic.AddInt32(&busyCount, 1)
	defer atomic.AddInt32(&busyCount, -1)
	var cancel atomic.Bool
	var text atomic.Value
	text.Store(liveText{})
	done := make(chan error, 1)
	go func() {
		done <- fn(cancel.Load, func(t string, l []string) { text.Store(liveText{t, l}) })
	}()
	defer a.wake(150 * time.Millisecond)()
	prev := tcl.Button1 // der öffnende Klick zählt nicht
	h := rows + 5
	if warn != "" {
		h = rows + 7
	}
	was, since := "", time.Now()
	gap := 0
	if key != nil { // Platz für den Knopf
		gap = 1
		h++
	}
	for {
		select {
		case err := <-done:
			return err
		default:
		}
		a.applyMtpFresh()
		a.readLive(time.Now())
		a.draw()
		t := text.Load().(liveText)
		x, y, w := a.box(t.title, width, h, colDlg)
		by, bx := y+rows+1, x
		if t := a.power.show(); t != "" {
			a.solid(x, y, fit(t, w), colDim, colDlg)
		}
		if n := len(t.lines); n > 0 && strings.HasPrefix(t.lines[n-1], liveButton) {
			s := runewidth.Truncate(t.lines[n-1][len(liveButton):], w, "")
			t.lines = t.lines[:n-1]
			bx = a.solid(x, by, s, colBlack, colTitle)
		}
		for i := 0; i < rows && i < len(t.lines); i++ {
			fg := colDlgTx
			if strings.HasPrefix(t.lines[i], "⚠") || strings.HasPrefix(t.lines[i], "►") {
				fg = colMark
			}
			a.solid(x, y+1+i, fit(t.lines[i], w), fg, colDlg)
		}
		row := y + rows + 2 + gap
		if warn != "" {
			a.solid(x, row, fit(warn, w), colBlack, colMark)
			row += 2
		}
		if now := t.title + strings.Join(t.lines, "\n"); now != was {
			was, since = now, time.Now()
		}
		wait := ""
		if d := time.Since(since); d > 15*time.Second { // große Datei oder schlecht lesbare Stelle
			wait = fmt.Sprintf("   (seit %s an dieser Stelle)", fmtDur(d))
		}
		a.solid(x, row, fit("Esc = abbrechen"+hint+wait, w), colDim, colDlg)
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			if ev.Key() == tcl.KeyEscape {
				cancel.Store(true)
			} else if key != nil && ev.Key() == tcl.KeyRune {
				key(ev.Rune())
			}
		case *tcl.EventMouse:
			click := ev.Buttons()&tcl.Button1 != 0 && prev&tcl.Button1 == 0
			prev = ev.Buttons()
			if mx, my := ev.Position(); click && key != nil && my == by && mx >= x && mx < bx {
				key('+')
			}
		}
	}
}

func (a *app) copyChosen(move bool) {
	p, o := a.p[a.act], a.p[1-a.act]
	es := p.chosen()
	if e := p.current(); len(es) == 0 && e != nil && e.quick { // Verknüpfungen (★ und ») ganz oben
		switch {
		case e.path == copyAllMarker:
			a.copyWholeMedium()
			return
		case e.path == aggBandMark:
			a.message("Kopieren", "Bitte erst Dateien markieren (Taste * = alle).")
			return
		case strings.HasPrefix(e.name, "★"):
			a.message("Kopieren", "Bitte die Sammelansicht erst mit Enter öffnen.\nDort alles markieren (Taste *) und mit F5 kopieren.")
			return
		}
		es = []entry{*e}
	}
	if len(es) == 0 {
		if mtpBlank(p) {
			a.mtpWakePanel(p)
		}
		return
	}
	var src []source
	for _, e := range es {
		src = append(src, source{path: p.full(e), contents: p.tree && e.drive})
	}
	if move && src[0].contents {
		a.message("Verschieben", "Ein ganzes Laufwerk kann man nur kopieren.")
		return
	}
	if isLocalAgg(o.path) {
		a.message("Kopieren", "Das Ziel ist eine Sammelansicht (alle Dateien einer Art aus\ndem Benutzerordner). Bitte in der anderen Spalte einen echten Ordner öffnen.")
		return
	}
	a.copyFlow(src, o.path, move, true)
}

func onOff(b bool) string {
	if b {
		return "an"
	}
	return "aus"
}

func optionFields(o *options) []field {
	num := func(v *int, step, lo, hi int) func(int) {
		return func(d int) { *v = clamp(*v+d*step, lo, hi) }
	}
	flip := func(v *bool) func(int) { return func(int) { *v = !*v } }
	return []field{
		{"Anzahl regelt", func() string {
			if o.Auto {
				return "Autopilot"
			}
			return "ich selbst"
		}, flip(&o.Auto), "Autopilot: Medusa sucht selbst die beste Anzahl gleichzeitiger Dateien und regelt bei einem Einbruch herunter. \"Ich selbst\": die Anzahl bleibt fest auf deinem Wert."},
		{"Dateien gleichzeitig", func() string { return fmt.Sprint(o.Workers) }, num(&o.Workers, 1, 1, maxWorkers),
			"Wie viele Dateien gleichzeitig geschrieben werden. Mehr hilft bei vielen kleinen Dateien, aber bei SMR-Platten bricht der Cache früher ein. Für große Platten oft 1 am besten.\n⚠ Zu viele auf einmal bremsen mechanische Platten stark und lassen USB-Sticks manchmal abstürzen."},
		{"Autopilot höchstens", func() string { return fmt.Sprint(o.AutoMax) }, num(&o.AutoMax, 1, 1, maxWorkers),
			"Obergrenze, bis zu der der Autopilot hochgehen darf. Schützt die Platte vor zu vielen gleichzeitigen Zugriffen."},
		{"Blockgröße", func() string { return fmt.Sprintf("%d MB", o.BlockMB) }, func(d int) {
			if d > 0 {
				o.BlockMB = min(o.BlockMB*2, maxBlockMB)
			} else {
				o.BlockMB = max(o.BlockMB/2, 1)
			}
		}, "Wie viel am Stück gelesen und geschrieben wird. Große Blöcke bedeuten weniger Verwaltungsaufwand und sind bei großen Dateien meist schneller."},
		{"Einbruchschutz", func() string { return onOff(o.Guard) }, flip(&o.Guard),
			"Fällt die Schreibrate drastisch (SMR-Cache voll), legt Medusa automatisch eine Erholungspause ein, damit die Platte sich fängt.\n⚠ Aus: Große Platten können beim Kopieren minutenlang fast stehen bleiben."},
		{"  Einbruch unter", func() string { return fmt.Sprintf("%d MB/s", o.GuardMB) }, num(&o.GuardMB, 5, 5, 200),
			"Unter diesem Tempo gilt die Platte als eingebrochen. Richtwert: etwa ein Zehntel der normalen Schreibrate der Platte."},
		{"  erste Pause", func() string { return fmt.Sprintf("%d s", o.RestSec) }, num(&o.RestSec, 10, 10, 300),
			"Länge der ersten Erholungspause. Hilft sie nicht, verlängert Medusa die nächste automatisch."},
		{"Hänger-Wächter", func() string { return onOff(o.StallGuard) }, func(int) { o.StallGuard = !o.StallGuard },
			"Antwortet die Platte praktisch gar nicht mehr (verhangener Cache), schließt Medusa die Zugriffe, stößt den Vorgang neu an und gibt der Platte Ruhe – höchstens einmal pro Minute.\n⚠ Aus: Hängt die Platte, hängt auch die Kopie, bis sie von selbst wiederkommt."},
		{"  dabei Platte neu starten", func() string { return onOff(o.StallSpin) }, func(int) { o.StallSpin = !o.StallSpin },
			"Zusätzlich die Zielplatte übers Windows-Power-Management herunter- und wieder hochfahren. Braucht Administratorrechte und betrifft nie die Systemplatte.\n⚠ Andere Programme, die gerade auf diese Platte schreiben, bekommen dabei Fehler. Vorher dort nichts Ungespeichertes offen haben."},
		{"Reihenfolge", func() string {
			if o.TopDown {
				return "von oben nach unten"
			}
			return "tiefste Ordner zuerst"
		}, flip(&o.TopDown), "Tiefste Ordner zuerst: erst ganz in den ersten Ast hinein, dann zurück und in den nächsten (von unten nach oben). Oder klassisch von oben nach unten."},
		{"Erst alle Ordner anlegen", func() string { return onOff(o.DirsFirst) }, flip(&o.DirsFirst),
			"Erst die komplette Ordnerstruktur anlegen, dann die Dateien hineinkopieren. Bei mechanischen Platten und mehr als 100 Ordnern von selbst EIN."},
		{"Ordner einzeln abschließen", func() string { return onOff(o.ByDir) }, flip(&o.ByDir),
			"Der nächste Ordner beginnt erst, wenn aus dem vorigen alles kopiert ist. Schont den Schreib-Lese-Kopf mechanischer Platten. Bei ihnen ab mehr als 100 Ordnern von selbst EIN."},
		{"Tempolimit", func() string { return limitText(o.LimitMB) }, num(&o.LimitMB, 10, 0, 2000),
			"Bremst das Kopieren absichtlich auf höchstens dieses Tempo, damit der Rechner nebenher benutzbar bleibt. 0 = kein Limit."},
		{"Kopie prüfen (dauert länger)", func() string { return onOff(o.Verify) }, flip(&o.Verify),
			"Liest jede Kopie nach dem Schreiben noch einmal und vergleicht sie per Prüfsumme mit dem Original. Sicherer, aber etwa doppelt so lang."},
	}
}

func limitText(mb int) string {
	if mb == 0 {
		return "keins"
	}
	return fmt.Sprintf("%d MB/s", mb)
}

func (a *app) settings() {
	o, st := a.cfg.Options, a.cfg.StartTest
	rights, keep, noProto := a.cfg.AutoRights, a.cfg.KeepMark, a.cfg.NoProto
	fs := append(optionFields(&o), protoField(&noProto), field{"Laufwerkstest beim Start", func() string {
		return []string{"neue Laufwerke", "immer", "aus"}[st]
	}, func(d int) { st = (st + d + 3) % 3 },
		"Beim Programmstart die Laufwerke vermessen: nur neue (noch nicht getestete), immer, oder aus."},
		field{"3D-Hintergrund", func() string { return bgNames[a.cfg.BgQuality] },
			func(d int) { a.setBg(a.cfg.BgQuality + d) },
			"Volle Animation, wenig Details (gleiche Würmer als grobe Polygone, weniger Grafiklast) oder Standbild (einmal in voller Qualität aufgenommen, danach ruht die Grafikkarte). Wirkt sofort."},
		field{"Hintergrund bei Volllast", func() string { return map[bool]string{false: "verringern", true: "unverändert"}[a.cfg.NoBgAuto] },
			func(int) { a.cfg.NoBgAuto = !a.cfg.NoBgAuto; bgAutoOff.Store(a.cfg.NoBgAuto); a.cfg.save() },
			"Für den Notfall: Ist der Prozessor 20 Sekunden voll ausgelastet, geht der Hintergrund eine Stufe herunter, nach weiteren 20 Sekunden auf Standbild. Liegt er danach 30 Sekunden unter 60 %, geht es eine Stufe herauf, unter 50 % gleich ganz. Auf schwachen PCs, die schon der Hintergrund auslastet, merkt sich Medusa die passende Stufe. Umstellen des Hintergrunds von Hand hebt das auf."},
		field{"Hintergrund bei KI (LLM)", func() string { return map[bool]string{false: "Standbild", true: "unverändert"}[a.cfg.NoBgAI] },
			func(int) { a.cfg.NoBgAI = !a.cfg.NoBgAI; bgAIOff.Store(a.cfg.NoBgAI); a.cfg.save() },
			"Lädt ein KI-Programm auf diesem PC ein Sprachmodell, steht der Hintergrund still, damit die Grafikkarte frei ist. Bei Ollama reicht schon der Aufruf oder ein Sprung bei der Rechenzeit, bei allen Programmen ein Sprung um 1 GB Grafikspeicher (auch bei Spielen). Bei mehreren Grafikkarten zählt nur die, auf der Medusa läuft. Medusa erkennt Ollama, LM Studio, llama.cpp, KoboldCpp, llamafile, GPT4All, Jan, LocalAI, Docker Model Runner, ComfyUI und einige mehr. Oben links steht dann, für welches Programm. Rund 10 Sekunden nach dem Entladen läuft er weiter. Ollama behält ein Modell nach der letzten Antwort meist noch 5 Minuten im Speicher. Umstellen von Hand geht vor."},
		field{"Leserechte freischalten", func() string { return map[bool]string{true: "automatisch", false: "nachfragen"}[rights] },
			func(int) { rights = !rights },
			"Fehlt beim Öffnen einer Datei das Leserecht, kann Medusa es als Administrator eintragen – automatisch oder nach Rückfrage. Windows- und Programmordner bleiben unangetastet.\n⚠ Medusa nimmt eingetragene Rechte später nicht zurück."},
		field{"Download-Markierung", func() string { return map[bool]string{false: "beim Öffnen entfernen", true: "behalten"}[keep] },
			func(int) { keep = !keep },
			"Windows markiert Dateien aus dem Internet und warnt beim Öffnen. Medusa entfernt die Markierung vorher.\n⚠ Damit entfällt auch die Warnung vor unbekannten Programmen. Nur Downloads öffnen, denen du vertraust."})
	if a.form("Kopier-Einstellungen", []string{"Startwerte für neue Kopieraufträge"}, fs, "speichern") {
		a.cfg.Options, a.cfg.StartTest, a.cfg.AutoRights, a.cfg.KeepMark, a.cfg.NoProto = o, st, rights, keep, noProto
		a.cfg.save()
	}
}

func (a *app) copyFlow(src []source, target string, move, allowRename bool) {
	if a.maybeDeviceCopy(src, target, move) { // ADB-Sichern / Geräte abfangen
		return
	}
	verb := "Kopieren"
	if move {
		verb = "Umbenennen/Verschieben"
	}
	what := filepath.Base(src[0].path)
	if src[0].contents {
		what = "Inhalt von " + src[0].path
	} else if len(src) > 1 {
		what = fmt.Sprintf("%d Einträge", len(src))
	}
	in := target
	if !a.cfg.AutoCopy { // Automatik: ohne Nachfrage ins andere Fenster
		var ok bool
		if in, ok = a.input(verb, what+" nach:", target); !ok {
			return
		}
	}
	dst := a.abs(in)
	if discView(dst) && a.readOnly(dst) {
		return
	}
	if move && lxIs(src[0].path) && a.readOnly(src[0].path) {
		a.message(verb, "Dann wird nur kopiert, auf der Linux-Partition bleibt alles, wie es ist.")
		move, verb = false, "Kopieren"
	}
	single := len(src) == 1 && allowRename && move
	if single && !strings.HasSuffix(in, `\`) && !strings.HasSuffix(in, "/") {
		st, err := rdStat(dst)
		// Neuer Name statt vorhandenem Ordner: umbenennen. Eine reine Änderung
		// der Groß-/Kleinschreibung zeigt unter Windows auf die Quelle selbst.
		if err != nil || samePath(dst, src[0].path) {
			if _, e := rdStat(filepath.Dir(dst)); e == nil && sameVol(dst, src[0].path) {
				if err := fsRename(src[0].path, dst); err != nil {
					a.fault(err)
				} else {
					indexMoved(src[0].path, dst)
				}
				a.reload()
				a.p[a.act].focus(filepath.Base(dst))
				return
			}
		} else if !st.IsDir() {
			a.message(verb, "Eine Datei mit diesem Namen gibt es schon.")
			return
		}
	}
	if st, err := rdStat(dst); err == nil && !st.IsDir() {
		a.message(verb, "Das Ziel ist eine Datei, kein Ordner.")
		return
	}
	if move { // auf demselben Laufwerk genügt das Umhängen
		rest := src[:0:0]
		for _, s := range src {
			t := filepath.Join(dst, filepath.Base(s.path))
			if samePath(s.path, t) || isInside(t, s.path) {
				a.message(verb, "Quelle und Ziel überschneiden sich:\n"+s.path)
				return
			}
			_, err := rdLstat(t)
			if os.IsNotExist(err) && sameVol(s.path, dst) &&
				fsMkdirAll(dst) == nil && fsRename(s.path, t) == nil {
				indexMoved(s.path, t)
				continue
			}
			rest = append(rest, s)
		}
		if src = rest; len(src) == 0 {
			a.reload()
			return
		}
	}

	if fresh := false; a.busy("Laufwerke werden geprüft", func(func() bool, func(string)) error {
		fresh = ensureAccess(src[0].path, dst)
		return nil
	}) == nil && fresh {
		a.cfg.save()
	}
	from, to := inspectDisk(src[0].path), inspectDisk(dst)
	var sc scanner
	sc.p.keepSkips = !a.cfg.AutoCopy || !a.cfg.NoProto // bei Nachfrage lässt es sich noch einschalten
	sc.mech = from.media() == "HDD" || to.media() == "HDD"
	var p *plan
	err := a.busy("Lese Verzeichnisse ein", func(stop func() bool, show func(string)) error {
		end := make(chan struct{})
		defer close(end)
		go func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(100 * time.Millisecond):
					show(fmt.Sprintf("%s Dateien, %s – neu oder geändert: %s", thousands(sc.found.Load()), human(sc.foundSize.Load()), human(sc.todo.Load())))
					sc.cancel.Store(stop())
				}
			}
		}()
		var err error
		p, err = sc.run(src, dst)
		return err
	})
	if err != nil {
		a.fault(err)
		return
	}
	if p.empty.n > 0 && len(p.files)+len(p.dirs)+p.identical == 0 {
		a.choose(verb, strings.TrimSpace(p.empty.text()), true, "OK")
		a.reload()
		return
	}
	o, why := a.cfg.suggest(from, to, p)
	o.Move = move
	po := policySkip
	info := []string{
		"", "", // Menge und Dauer, hängen von der Auswahl für geänderte Dateien ab
		"Ziel: " + dst, "Platte: " + to.describe(),
	}
	amount := func() {
		n, b := p.need(po)
		info[0] = fmt.Sprintf("Wirklich zu kopieren: %s Dateien, %s", thousands(int64(n)), human(b))
		info[1] = a.cfg.copyGuess(from, to, n, b)
	}
	for _, w := range why {
		info = append(info, "!"+w)
	}
	if sc.saved > 0 {
		info = append(info, fmt.Sprintf("Fahrplan: %d Zielordner im Ganzen gelesen, %d Einzelabfragen gespart", sc.lists, sc.saved))
		dbg("Fahrplan: %d Zielordner gelesen, %d Einzelabfragen gespart", sc.lists, sc.saved)
	}
	if p.identical > 0 {
		info = append(info, fmt.Sprintf("%s identische Dateien (%s) werden übersprungen", thousands(int64(p.identical)), human(p.sameBytes)))
	}
	if n := p.empty.n; n > 0 {
		info = append(info, "!"+thousands(int64(n))+" leere Dateien (0 Byte) sind fehlerhaft und werden nicht kopiert")
		if n == 1 {
			info[len(info)-1] = "!1 leere Datei (0 Byte) ist fehlerhaft und wird nicht kopiert"
		}
	}
	if n := len(p.problems); n > 0 {
		info = append(info, fmt.Sprintf("!%d Hinweise beim Einlesen (stehen im Protokoll)", n))
	}
	info = append(info, p.volumeInfo(dst)...)
	noProto := a.cfg.NoProto
	fs := append(optionFields(&o), protoField(&noProto))
	if p.conflicts > 0 {
		info = append(info, fmt.Sprintf("!%d Dateien gibt es am Ziel schon, aber anders", p.conflicts))
		fs = append([]field{{"Vorhandene andere Dateien", func() string {
			return []string{"behalten", "behalten + Duplikat", "größere übernehmen", "neuere übernehmen", "überschreiben"}[po]
		}, func(d int) { po = policy((int(po) + d + 5) % 5); amount() },
			"Vorhandene, aber abweichende Dateien: behalten (bleibt, nichts kopiert) · behalten + Duplikat (Quelle als \" (1)\" daneben, Original bleibt) · größere übernehmen (nur wenn die Quelle GRÖSSER ist) · neuere übernehmen (nur wenn die Quelle NEUER ist) · überschreiben (immer). Gleiche Dateien (Größe + Zeit) werden ohnehin übersprungen.\n⚠ Bei überschreiben, größere und neuere übernehmen ist die alte Fassung am Ziel endgültig weg, sie kommt nicht in den Papierkorb."}}, fs...)
	}
	amount()
	if !a.cfg.AutoCopy { // Automatik: Options-Fenster überspringen
		if !a.form(verb, info, fs, "START") {
			a.reload()
			return
		}
	}
	if noProto != a.cfg.NoProto {
		a.cfg.NoProto = noProto
		a.cfg.save()
	}
	if noProto {
		p.keepSkips, p.skips = false, nil
	}
	skipped := p.apply(po)
	t := &task{verb: verb, label: shorten(what, 40), plan: p, opt: o, skipped: skipped, dst: dst, src: src, costKey: copyCostKey(from, to), proto: !noProto}
	a.enqueue(t)
	a.reload()
	// Nicht automatisch ins Kopierfenster springen: der Benutzer soll weiter
	// navigieren können. Strg+W zeigt die Warteschlange.
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "~"
}

// perHour stellt eine Rate (Bytes/s) als Menge pro Stunde dar – zum Abschätzen
// der Dauer.
func perHour(bytesPerSec float64) string {
	return human(int64(bytesPerSec*3600)) + "/h"
}

func bar(w int, part, whole int64) string {
	f := 1.0
	if whole > 0 {
		f = float64(part) / float64(whole)
	}
	n := clamp(int(f*float64(w)), 0, w)
	return strings.Repeat("█", n) + strings.Repeat("░", w-n)
}

func dur(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// watch ist der Kopierbildschirm. Alle Regler wirken sofort.
// watch zeigt einen laufenden Auftrag an. Esc/Tab legt ihn in den Hintergrund
// (er läuft weiter), die Steuertasten wirken sofort. Die Warteschlange besitzt
// den Auftrag (Start, Ende, Bericht).
func (a *app) watch(j *job, verb string) {
	defer a.wake(250 * time.Millisecond)()
	total := window{span: 5 * time.Second}
	var avg10 pace
	rd, wr := window{span: 5 * time.Second}, window{span: 5 * time.Second}
	var hist []float64
	lastHist, lastDone := time.Now(), j.done.Load() // was vor dem Öffnen kam, ist kein Tempo
	var sizes avgWin
	files := avgWin{span: time.Minute}
	if time.Since(j.start) < avgSpan { // von Anfang an dabei
		sizes.add(j.start, 0, 0)
		files.add(j.start, 0, 0)
	}
	asking := false
	for {
		select {
		case <-j.finished:
			return
		default:
		}
		now, done := time.Now(), j.done.Load()
		if len(total.pts) == 0 || now.Sub(total.pts[len(total.pts)-1].at) >= 200*time.Millisecond {
			r := reading{bytes: done, at: now, busy: now.Sub(j.start)}
			total.add(r)
			avg10.add(j, now)
			rd.add(j.rd.read())
			wr.add(j.wr.read())
			sizes.add(now, int(j.filesOK.Load()), j.bytesOK.Load())
			files.add(now, int(j.filesOK.Load()), 0)
		}
		if el := now.Sub(lastHist); el >= time.Second {
			hist = append(hist, max(float64(done-lastDone), 0)/el.Seconds())
			lastHist, lastDone = now, done
			if len(hist) > 400 {
				hist = hist[1:]
			}
		}
		a.drawJob(j, verb, total.delta().rate(), avg10.rate(), rd.delta().rate(), wr.delta().rate(), hist, sizes.text(j.biggestLive())+"   "+files.rateText(), asking)

		k, ok := a.next().(*tcl.EventKey)
		if !ok {
			continue
		}
		if asking {
			if k.Key() == tcl.KeyEnter || strings.ContainsRune("jJyY", k.Rune()) && k.Key() == tcl.KeyRune {
				j.cancel()
			}
			asking = false
			continue
		}
		switch k.Key() {
		case tcl.KeyEscape, tcl.KeyTab:
			return // in den Hintergrund, Auftrag läuft weiter
		case tcl.KeyF10, tcl.KeyDelete:
			asking = !j.cancelled.Load() // Abbruch nur auf Nachfrage
		case tcl.KeyLeft:
			j.scaleBlock(false)
		case tcl.KeyRight:
			j.scaleBlock(true)
		case tcl.KeyUp:
			j.changeLimit(10)
		case tcl.KeyDown:
			j.changeLimit(-10)
		case tcl.KeyRune:
			switch k.Rune() {
			case '+':
				j.userWorkers(1)
			case '-':
				j.userWorkers(-1)
			case 'a', 'A':
				j.toggleAuto()
			case 'p', 'P', ' ':
				j.togglePause()
			case 's', 'S':
				j.toggleGuard()
			case 'm', 'M':
				a.cycleBg()
			case 'r', 'R':
				j.skipRest()
			}
		}
	}
}

func (a *app) drawJob(j *job, verb string, rate, avg10, rd, wr float64, hist []float64, sizes string, asking bool) {
	j.mu.Lock()
	workers, auto, block, limit, guard := j.workers, j.auto, j.blockMB, j.limitMB, j.guardOn
	paused, resting, restEnd, restNo := j.paused, j.resting, j.restEnd, j.restNo
	slots := j.slots
	nerr, lastErr := len(j.errs), ""
	if nerr > 0 {
		lastErr = strings.ReplaceAll(j.errs[nerr-1], "\n", " ")
	}
	last := ""
	if n := len(j.events); n > 0 {
		last = j.events[n-1]
	}
	j.mu.Unlock()

	for y := range a.h {
		a.ghost(0, y, strings.Repeat(" ", a.w), colText)
	}
	w, h := a.w, a.h
	a.ghost(0, 0, "╔"+strings.Repeat("═", w-2)+"╗", colFrame)
	for y := 1; y < h-2; y++ {
		a.ghost(0, y, "║", colFrame)
		a.ghost(w-1, y, "║", colFrame)
	}
	a.ghost(0, h-2, "╚"+strings.Repeat("═", w-2)+"╝", colFrame)
	a.ghost(3, 0, " "+verb+" ", colTitle)
	x, iw := 3, w-6
	if t := j.power.show(); t != "" { // rechts oben, neben der Fehlerzahl
		right := w - 3
		if nerr > 0 {
			right -= len(fmt.Sprintf(" %d Fehler ", nerr)) + 1
		}
		left := 3 + runewidth.StringWidth(verb) + 3
		t = runewidth.Truncate(" "+t+" ", max(right-left, 0), "~")
		a.ghost(right-runewidth.StringWidth(t), 0, t, colMark)
	}

	done, all := j.done.Load(), j.plan.bytes
	pct := 100.0
	if all > 0 {
		pct = float64(done) / float64(all) * 100
	}
	a.ghost(x, 1, fmt.Sprintf("%s von %s   %d von %d Dateien   %.1f %%", human(done), human(all), j.filesOK.Load(), len(j.plan.files), pct), colDir)
	a.ghost(x, 2, bar(iw, done, all), colCursor)
	el := time.Since(j.start)
	eta, now := cmp.Or(j.etaText(), "Restzeit gleich"), time.Now()
	if j.still(now) != "" { // sonst zählt sie immer weiter hoch
		eta = "Restzeit offen, solange nichts vorangeht"
	}
	still := j.still(now)
	a.ghost(x, 3, fmt.Sprintf("Jetzt %s/s%s   Quelle liest %s/s   Ziel schreibt %s/s", human(int64(rate)), still, human(int64(rd)), human(int64(wr))), colText)
	a.ghost(x, 4, fmt.Sprintf("Schnitt (10 s): %s/s (%s)   Zeit %s   %s", human(int64(avg10)), perHour(avg10), dur(el), eta), colText)
	a.ghost(x, 5, "Dateigröße: "+sizes, colText)

	mode := "von Hand"
	if auto {
		mode = "Autopilot"
	}
	a.ghost(x, 6, fmt.Sprintf("Gleichzeitig: %d (%s)   Block: %d MB   Limit: %s   Schutz: %s   Pausen: %d", workers, mode, block, limitText(limit), onOff(guard), restNo), colMark)
	state, sc := "", colTitle
	switch {
	case asking:
		state, sc = "Wirklich abbrechen?  J / Enter = ja, andere Taste = weiter", colWarn
	case j.cancelled.Load():
		state, sc = "Breche ab, warte auf den letzten Block ...", colWarn
	case paused:
		state, sc = "PAUSE (P = weiter)", colWarn
	case resting && restEnd.IsZero():
		state, sc = "EINBRUCH: warte, bis die Platte den letzten Block abgearbeitet hat ...", colWarn
	case resting:
		state, sc = fmt.Sprintf("ERHOLUNG: Platte räumt ihren Cache, weiter in %d s (R = sofort)", int(time.Until(restEnd).Seconds())+1), colMark
	default:
		if state = last; j.why(time.Now()) != "" {
			state, sc = j.why(time.Now()), colWarn
		}
	}
	a.ghost(x, 7, fit(state, iw), sc)
	if nerr > 0 {
		t := fmt.Sprintf(" %d Fehler ", nerr)
		a.solid(w-len(t)-3, 0, t, colDir, colRed)
		a.ghost(x, 8, fit("Letzter Fehler: "+lastErr, iw), colWarn)
	}

	// Laufende Dateien; angehaltene bleiben sichtbar.
	graph := clamp((h-14)/2, 0, 7)
	y, end := 9, h-3-graph-1
	for _, s := range slots {
		if s == nil || y > end {
			continue
		}
		mark, c := "►", colText
		if s.parked.Load() {
			mark, c = "▪", colDim
		}
		info := fmt.Sprintf(" %s/%s", human(s.done.Load()), human(s.size))
		if p := s.phase.Load().(string); p != "" {
			info = " " + p
		} else if s.parked.Load() {
			info += " wartet"
		}
		bw := 16
		nw := iw - bw - len(info) - 3
		a.ghost(x, y, mark+" "+fit(tail(s.name, nw), nw)+" "+bar(bw, s.done.Load(), s.size)+info, c)
		y++
	}
	if graph >= 2 {
		top := 1.0
		from := max(len(hist)-iw, 0)
		for _, v := range hist[from:] {
			top = max(top, v)
		}
		a.ghost(x, h-3-graph, "Verlauf (max "+human(int64(top))+"/s)", colDim)
		for i, v := range hist[from:] {
			px := int(v/top*float64(graph*2) + 0.5)
			c := colFrame
			if v < top/5 {
				c = colWarn
			}
			for r := range graph {
				switch {
				case px >= 2*r+2:
					a.ghost(x+i, h-3-r, "█", c)
				case px == 2*r+1:
					a.ghost(x+i, h-3-r, "▄", c)
				}
			}
		}
	}
	a.solid(0, h-1, fit(" +/- Dateien  ◄/► Block  ▲/▼ Limit  A Autopilot  S Schutz  P Pause  R weiter  M 3D-Bild  Esc Hintergrund  Entf Abbruch", w), colBlack, colCursor)
}

type jobReport struct {
	title, text string
	bad         bool
	log         string
	hasLog      bool
	costKey     string
	cost        copyCost
	task        *task
	badNames    []fileItem
}

func buildReport(j *job, skipped int, label string) jobReport {
	el := time.Since(j.start)
	title := "Fertig: " + label
	switch {
	case errors.Is(j.fatal, errSourceGone):
		title = "ANGEHALTEN – Quelle verschwand: " + label
	case j.fatal != nil:
		title = "Angehalten (Ziel voll): " + label
	case j.cancelled.Load():
		title = "Abgebrochen: " + label
	case len(j.errs) > 0:
		title = "Mit Fehlern: " + label
	}
	t := fmt.Sprintf("%d von %d Dateien, %s in %s (Schnitt %s/s)", j.filesOK.Load(), len(j.plan.files),
		human(j.done.Load()), dur(el), human(int64(float64(j.done.Load())/max(el.Seconds(), 0.001))))
	if n := j.plan.identical; n > 0 {
		t += fmt.Sprintf("\n%d identische übersprungen", n)
	}
	if skipped > 0 {
		t += fmt.Sprintf("\n%d abweichende am Ziel behalten", skipped)
	}
	if j.restNo > 0 {
		t += fmt.Sprintf("\n%d Erholungspausen/Neustarts eingelegt", j.restNo)
	}
	if p := j.power.result(); p != "" {
		t += "\n" + p
	}
	if errors.Is(j.fatal, errSourceGone) {
		t += "\n\n⚠ Mehrere Quelldateien wurden WÄHREND des Kopierens entfernt – sehr wahrscheinlich\n" +
			"vom Virenschutz. Vorgang angehalten, um die Quelle nicht weiter zu gefährden.\n" +
			"Prüfe den Schutzverlauf in der Windows-Sicherheit."
	}
	lines := append(append(append([]string{title, t, ""}, j.errs...), j.plan.problems...), j.events...)
	log := filepath.Join(appDir(), "letzte-kopie.txt")
	os.WriteFile(log, []byte("\ufeff"+strings.Join(lines, "\r\n")), 0o644)
	bad := len(j.errs) > 0 || j.fatal != nil
	if len(j.errs) > 0 {
		t += fmt.Sprintf("\n\n%d FEHLER, zum Beispiel:\n", len(j.errs)) + strings.Join(j.errs[:min(4, len(j.errs))], "\n")
	}
	if j.cancelled.Load() || len(j.errs) > len(j.badNames) {
		t += "\n\nEinfach denselben Auftrag nochmal starten: Fertige Dateien werden übersprungen."
	}
	t += j.plan.empty.text()
	if n := len(j.badNames); n > 0 {
		t += fmt.Sprintf("\n\nZu lange Namen: %d. Die Liste zum Umbenennen kommt, sobald alle Kopieraufträge fertig sind.", n)
	}
	return jobReport{title: title, text: t, bad: bad, log: log, hasLog: len(j.errs)+len(j.plan.problems)+len(j.events) > 0, badNames: j.badNames}
}

func (a *app) showReport(r jobReport) {
	btn := []string{"OK"}
	if r.hasLog {
		btn = append(btn, "Protokoll")
	}
	l, twins := r.task.unreadable()
	if twins > 0 {
		r.text += fmt.Sprintf("\n\nGute Nachricht: %d nicht lesbare Dateien gibt es noch einmal, mit gleichem Namen und gleicher Größe. Diese Fassung ist lesbar und liegt am Ziel.", twins)
	}
	if len(l) > 0 {
		btn = append(btn, salvBtn)
		r.text += fmt.Sprintf("\n\n%d Dateien ließen sich nicht ganz lesen. „%s“ holt davon alles, was noch geht.", len(l), salvBtn)
	}
	for {
		k := a.choose(r.title, r.text, r.bad, btn...)
		if k <= 0 {
			return
		}
		if btn[k] == salvBtn {
			if a.salvageAll(l, "dorthin, wo sie bei der Kopie hingehört hätten") {
				return
			}
		} else {
			a.view(r.log)
			if len(l) == 0 {
				return
			}
		}
	}
}

func (a *app) runBench(long bool) {
	target := a.p[a.act].path
	d := inspectDisk(target)
	head := "Laufwerk: " + d.describe() + "\nOrdner: " + target + "\n\n"
	title, text := "Autotest", "Schreibt und liest bis zu 3 GB je Messung in einem Testordner und löscht ihn wieder. Dauert ein bis zwei Minuten. Bitte nebenher nichts auf die Platte kopieren."
	if long {
		title, text = "Dauertest", "Schreibt bis zu 100 GB am Stück, bis die Platte einbricht, und misst dann die nötige Erholungspause. Bei 150 MB/s etwa 12 Minuten, nach einem Einbruch bis zu 10 Minuten mehr. Die Testdateien werden danach gelöscht."
	}
	text += "\n\nTipp: Webbrowser und andere Programme schließen und den Computer während des Tests in Ruhe lassen – sonst wird die Messung ungenau."
	if a.choose(title, head+text, false, "Start", "Abbrechen") == 0 {
		a.benchAll(title, []string{target}, long, false)
	}
}

// runBenchFull testet DIESES Laufwerk vollständig: erst Autotest, dann Dauertest.
func (a *app) runBenchFull() {
	switch a.choose("Vollständiger Test (Auto + Dauer)", "Welche Laufwerke sollen getestet werden?", false, "Dieses Laufwerk", "Alle Laufwerke", "Abbrechen") {
	case 0:
	case 1:
		a.benchAllFull()
		return
	default:
		return
	}
	target := a.p[a.act].path
	d := inspectDisk(target)
	head := "Laufwerk: " + d.describe() + "\nOrdner: " + target + "\n\n"
	text := "Vollständiger Test: erst Autotest (Kalibrierung, 1–2 min), dann Dauertest\n" +
		"(Cache-Einbruch messen, bis ~20 min). Testdateien werden danach gelöscht.\n\n" +
		"Tipp: Nebenher nichts auf die Platte kopieren und andere Programme schließen."
	if a.choose("Vollständiger Test (Auto + Dauer)", head+text, false, "Start", "Abbrechen") == 0 {
		a.benchAll("Vollständiger Test", []string{target}, false, true)
	}
}

// startTest bietet beim Programmstart an, die Laufwerke zu vermessen.
func (a *app) startTest() {
	if a.cfg.StartTest == startTestOff {
		return
	}
	type cand struct {
		root, text string
		on         bool
	}
	var cs []cand
	for _, d := range a.drives {
		if !(d.kind == "Fest" && d.free >= 2<<30 || d.kind == ramDisk && d.free > 1<<30) {
			continue
		}
		in := a.driveDiskSoon(d.root)
		if in.key == "" { // schläft oder ist beschäftigt: Der Start wartet nicht darauf
			continue
		}
		_, known := a.cfg.Profiles[in.key]
		if known && a.cfg.StartTest == startTestNew {
			continue
		}
		cs = append(cs, cand{d.root, fmt.Sprintf("%s %s  %s frei  %s", d.root, d.label, human(d.free), in.describe()), true})
	}
	if len(cs) == 0 {
		return
	}
	var fs []field
	for i := range cs {
		fs = append(fs, field{cs[i].root, func() string {
			if cs[i].on {
				return "testen"
			}
			return "auslassen"
		}, func(int) { cs[i].on = !cs[i].on }, "Dieses Laufwerk jetzt vermessen oder überspringen. Die Testdateien löscht Medusa danach wieder."})
	}
	info := []string{"Medusa misst, wie viele Lese- und Schreibvorgänge gleichzeitig",
		"gehen, bevor die Geschwindigkeit abstürzt. Etwa 1-2 min je Platte,", "Testdateien werden wieder gelöscht.",
		"Tipp: Webbrowser und andere Programme schließen und den Computer",
		"während des Tests in Ruhe lassen – sonst wird die Messung ungenau.", ""}
	for _, c := range cs {
		info = append(info, "!"+c.text)
	}
	if !a.form("Laufwerkstest beim Start", info, fs, "START") {
		return
	}
	var roots []string
	for _, c := range cs {
		if c.on {
			roots = append(roots, c.root)
		}
	}
	if len(roots) > 0 {
		a.benchAll("Laufwerkstest", roots, false, false)
	}
}

// seenAs: das Ergebnis der Messung in Worten.
func seenAs(d diskInfo) string {
	if d.media() == ramDisk {
		return "RAM-Disk, liegt im Arbeitsspeicher"
	}
	if d.surelyHDD() && measOf(d.key).kind() == "SSD" {
		return "mechanische Platte (die schnellen Zugriffe kamen aus einem Cache)"
	}
	return map[string]string{"HDD": "mechanische Platte", "SSD": "SSD/Flash, nichts Mechanisches", "": "nicht eindeutig, gilt als " + d.media()}[measOf(d.key).kind()]
}

// benchOne misst ein Laufwerk und speichert das Ergebnis im Profil pr.
func (a *app) benchOne(target string, long bool, pr *profile, stop *atomic.Bool, log func(string)) error {
	b, err := newBench(target, stop, log)
	if err != nil && !long && strings.EqualFold(filepath.VolumeName(os.TempDir()), filepath.VolumeName(target)) {
		b, err = newBench(os.TempDir(), stop, log) // Wurzel von C: ist oft gesperrt
	}
	if err != nil {
		return err
	}
	defer func() {
		log("Räume Testdateien weg ...")
		b.cleanup()
	}()
	b.ram = inspectDisk(target).ram
	if free, _ := freeSpace(target); !b.ram && free > 1<<30 {
		log("Laufwerk warmlaufen lassen (zählt nicht) ...") // Köpfe geparkt oder Drehzahl reduziert: Der erste Wert wäre zu schlecht
		if _, err := b.large(1, 32, 256<<20); err != nil {
			return err
		}
	}
	if in := inspectDisk(target); in.bus != "NVMe" { // zuerst, solange die Platte ruhig ist
		if ms, ok := calmAccess(in, func() (float64, bool) { return measureAccess(target) }, accessWait); ok {
			setAccess(in.key, ms)
			log("Zugriffszeit gemessen: " + seenAs(in) + " (" + accessText(in.key) + ")")
		}
	}
	if long {
		pr.RestSec, pr.CacheGB = 0, 0
		return b.endurance(target, a.cfg.Options.GuardMB, pr)
	}
	q, err := b.quick(target)
	if err != nil {
		return err
	}
	q.RestSec, q.CacheGB = pr.RestSec, pr.CacheGB
	*pr = q
	if t := rndText(q); t != "" {
		log(t)
	}
	in := inspectDisk(target)
	if in.key != "" {
		noteProfile(in.key, q)
	}
	if in.key != "" && in.bus != "NVMe" {
		if ms, ok := rndAccess(q); ok && measOf(in.key).ms == 0 {
			setAccess(in.key, ms)
			noteProfile(in.key, q)
		}
		log("Daran erkannt: " + seenAs(in))
	}
	log(fmt.Sprintf("ERGEBNIS: empfohlen %d gleichzeitig (kleine Dateien: %d), Block %d MB", q.Workers, q.SmallWorkers, q.BlockMB))
	log(fmt.Sprintf("FESTGELEGT für dieses Laufwerk: %d gleichzeitige Schreib-, %d Lesevorgänge (darüber bricht das Tempo ein)", q.MaxWrite, q.MaxRead))
	return nil
}

// benchAllFull testet ALLE festen Laufwerke VOLLSTÄNDIG (Autotest + Dauertest).
func (a *app) benchAllFull() {
	var roots []string
	var names []string
	for _, d := range listDrives() {
		if d.kind == "CD/DVD" || d.kind == "Netz" || d.free < 512<<20 {
			continue // CD/Netz/zu klein überspringen; RAM-Disks & Co. sind dabei
		}
		roots = append(roots, d.root)
		note := ""
		if d.free < 17<<30 {
			note = ", nur Autotest" // zu klein für den Dauertest
		}
		names = append(names, d.root[:2]+" ("+human(d.free)+" frei"+note+")")
	}
	if len(roots) == 0 {
		a.message("Alle Laufwerke testen", "Kein geeignetes Laufwerk gefunden (mind. 512 MB frei, keine CD/Netzlaufwerke).")
		return
	}
	msg := "Vollständiger Test (Autotest + Dauertest) für:\n  " + strings.Join(names, "\n  ") +
		"\n\nDas kann je Platte 15-30 Minuten dauern, schreibt über den Cache hinaus und\nhinterlässt keine Testdateien. Bitte nebenher nichts kopieren." +
		"\n\nTipp: Für ein genaues Ergebnis andere Programme schließen (vor allem den\nWebbrowser) und den Computer während des Tests in Ruhe lassen."
	if a.choose("Alle Laufwerke vollständig testen", msg, false, "Start", "Abbrechen") != 0 {
		return
	}
	a.benchAll("Alle Laufwerke – vollständig", roots, false, true)
}

func (a *app) benchAll(title string, targets []string, long, full bool) {
	var mu sync.Mutex
	var lines []string
	log := func(s string) { mu.Lock(); lines = append(lines, s); mu.Unlock() }
	defer keepAwake()()
	var stop atomic.Bool
	type result struct {
		key string
		pr  profile
	}
	results := make(chan result, len(targets))
	old := a.cfg.Profiles
	go func() {
		defer close(results)
		for _, t := range targets {
			if stop.Load() {
				return
			}
			d := inspectDisk(t)
			log("═══ " + t + "  " + d.describe())
			pr, have := old[d.key]
			if !have {
				pr = profile{Workers: 1, SmallWorkers: 1, BlockMB: 16, Tested: time.Now().Format("02.01.2006")}
			}
			var err error
			if full { // vollständig: erst Autotest, dann (wenn möglich) Dauertest
				if err = a.benchOne(t, false, &pr, &stop, log); err == nil {
					if e2 := a.benchOne(t, true, &pr, &stop, log); e2 != nil {
						log("Dauertest übersprungen: " + e2.Error())
					}
				}
			} else {
				err = a.benchOne(t, long, &pr, &stop, log)
			}
			if err != nil {
				log("FEHLER: " + err.Error())
				continue
			}
			results <- result{d.key, pr}
		}
	}()
	defer a.wake(200 * time.Millisecond)()
	finished := false
	fresh := map[string]profile{}
	for {
		for more := !finished; more; {
			select {
			case r, ok := <-results:
				if ok {
					fresh[r.key] = r.pr
					continue
				}
				finished, more = true, false
				// Erst jetzt übernehmen: der Hintergrund liest die Profile nicht mehr.
				for k, v := range fresh {
					a.cfg.Profiles[k] = v
					noteProfile(k, v)
				}
				a.cfg.save()
				a.reload()
				if len(fresh) > 0 {
					log("Gespeichert. Gilt ab jetzt beim Kopieren.")
				}
			default:
				more = false
			}
		}
		a.draw()
		x, y, w := a.box(title, 76, a.h-2, colDlg)
		rows := a.h - 6
		mu.Lock()
		show := lines[max(len(lines)-rows, 0):]
		for i, l := range show {
			c := colDlgTx
			if strings.HasPrefix(l, "═") || strings.HasPrefix(l, "ERGEBNIS") || strings.HasPrefix(l, "GRENZE") {
				c = colMark
			} else if strings.HasPrefix(l, "FEHLER") || strings.Contains(l, "ABSTURZ") || strings.HasPrefix(l, "EINBRUCH") {
				c = colWarn
			}
			a.solid(x, y+i, fit(l, w), c, colDlg)
		}
		mu.Unlock()
		var zone [2]int
		hy := y + rows + 1
		switch {
		case finished:
			z0 := x
			xx := a.solid(x, hy, " Enter = zurück ", colBlack, colTitle)
			zone = [2]int{z0, xx}
		case stop.Load():
			a.solid(x, hy, "Breche ab ...", colDim, colDlg)
		default:
			z0 := x
			xx := a.solid(x, hy, " Esc = abbrechen ", colBlack, colTitle)
			zone = [2]int{z0, xx}
		}
		switch ev := a.next().(type) {
		case *tcl.EventKey:
			if finished && (ev.Key() == tcl.KeyEnter || ev.Key() == tcl.KeyEscape) {
				return
			}
			if ev.Key() == tcl.KeyEscape {
				stop.Store(true)
			}
		case *tcl.EventMouse:
			if ev.Buttons()&tcl.Button1 != 0 {
				mx, my := ev.Position()
				if my == hy && mx >= zone[0] && mx < zone[1] {
					if finished {
						return
					}
					stop.Store(true)
				}
			}
		}
	}
}

// defenderSetup schaltet die Defender-Umgehung ein. Das Eintragen der Ausnahmen
// braucht Adminrechte; ohne sie bietet Medusa den Neustart als Administrator an.
func (a *app) defenderSetup() {
	if slowEdition {
		return
	}
	if !defenderPresent() {
		if a.cfg.Defender {
			a.cfg.Defender = false
			a.cfg.save()
		}
		a.message("Windows-Defender", "Auf diesem System ist der Windows-Defender nicht aktiv (oder es läuft ein anderes Schutzprogramm). Es gibt nichts auszusetzen.")
		return
	}
	if a.cfg.Defender {
		if a.choose("Windows-Defender", "Die Beschleunigung ist eingeschaltet.\n\nDefender lässt Medusa dauerhaft in Ruhe. Quelle und Ziel sind einmal für den ganzen Kopiervorgang ausgenommen, auch bei Kopien vom Handy. Eine Minute nach der letzten Kopie prüft Defender sie wieder.\n\nOb es wirkt, zeigt beim Kopieren vom Handy die Zeile „Auslastung“: Windows-Defender sollte dort nahe 0 % bleiben.", false, "Ausschalten", "Anlassen") == 0 {
			a.cfg.Defender = false
			a.cfg.save()
			a.busy("Windows-Defender", func(_ func() bool, show func(string)) error {
				show("Die Ausnahmen werden entfernt ...")
				defHeld.flush()
				return defLetGo(removeExclusions)
			})
		}
		return
	}
	text := "Windows-Defender prüft jede gelesene und geschriebene Datei mit. Das bremst große Kopien stark, obwohl die Dateien schon auf dem Rechner sind.\n\n" +
		"Eingeschaltet lässt Defender Medusa dauerhaft in Ruhe: Was Medusa öffnet oder schreibt, prüft er nicht mit. Quelle und Ziel nimmt Medusa zusätzlich aus, solange kopiert wird. Für alle anderen Programme bleibt Defender eingeschaltet. Ausschalten geht hier jederzeit wieder.\n\n" +
		"⚠ Nur für eigene Dateien, denen du vertraust. Bei fremden Dateien bitte aus lassen, zum Beispiel fremde Festplatten, USB-Sticks oder Downloads aus unbekannter Quelle: Schadprogramme fallen beim Kopieren sonst nicht auf.\n\n" +
		"Dafür sind einmalig Administratorrechte nötig."
	if a.choose("Windows-Defender beschleunigen", text, false, "Einschalten", "Abbrechen") != 0 {
		return
	}
	if !isAdmin() {
		if a.choose("Administratorrechte nötig", "Zum Eintragen der Ausnahmen muss Medusa als Administrator laufen.\n\nJetzt als Administrator neu starten? (Windows fragt nach Ihrer Zustimmung.)", false, "Neu starten", "Abbrechen") != 0 {
			return
		}
		if relaunchAsAdmin("/defender") {
			a.cfg.Defender = true
			a.cfg.save()
			a.quit = true
		} else {
			a.message("Fehler", "Der Neustart als Administrator wurde abgelehnt oder ist fehlgeschlagen.")
		}
		return
	}
	p := a.runDefProbe()
	if p.err != nil {
		a.message("Fehler", "Der Defender ließ die Änderung nicht zu:\n"+p.err.Error())
		return
	}
	a.cfg.Defender, a.cfg.DefenderSeen = true, p.kind()
	a.cfg.save()
	defEnsure(addExclusions)
	a.message("Windows-Defender", "Eingeschaltet, auch für Kopien vom Handy. Defender lässt Medusa ab jetzt\ndauerhaft in Ruhe.\n\n"+p.text())
}

// speedEstimate rechnet aus den Autotest-Werten hoch, wie viel schneller Medusa
// (mit angepasster Parallelität) gegenüber einem Einzelstrom wie im Windows-
// Explorer kopiert – je nach Paketgröße. Kein echter Explorer-Lauf, ein Modell.
func (a *app) speedEstimate() {
	d := a.driveDisk(a.p[a.act].path)
	pr, ok := a.cfg.Profiles[d.key]
	if !ok || pr.SingleRate <= 0 || pr.BurstRate <= 0 {
		a.message("Geschwindigkeit hochrechnen", "Für dieses Laufwerk gibt es noch keinen Autotest mit Burst-Messung.\n\nBitte zuerst F2 → Autotest ausführen.")
		return
	}
	in, okIn := a.input("Geschwindigkeit hochrechnen", "Größe des Kopierauftrags (z. B. 2 GB, 500 MB):", "2 GB")
	if !okIn {
		return
	}
	size := parseSize(in)
	if size <= 0 {
		return
	}
	burstGB := pr.CacheGB
	estimated := ""
	if burstGB <= 0 {
		burstGB = 2
		estimated = " (geschätzt, Dauertest für den echten Wert)"
	}
	within := float64(size) <= burstGB*(1<<30)
	single := pr.SingleRate // Einzelstrom (wie Explorer)
	medusa := pr.BurstRate  // Medusa, kleine Pakete
	used := pr.BurstWorkers
	if !within {
		medusa = single // außerhalb des Bursts bringt Parallelität keinen Vorteil
		used = pr.SustainWorkers
	}
	tE := float64(size) / single
	tM := float64(size) / medusa
	factor := tE / tM
	var b strings.Builder
	fmt.Fprintf(&b, "Laufwerk: %s\n", d.describe())
	fmt.Fprintf(&b, "Burst-Fenster: ~%.1f GB%s\n\n", burstGB, estimated)
	fmt.Fprintf(&b, "Autotest: Einzelstrom %s/s, Burst %s/s mit %d gleichzeitig,\n", human(int64(single)), human(int64(pr.BurstRate)), pr.BurstWorkers)
	fmt.Fprintf(&b, "nachhaltig %d gleichzeitig für große Mengen.\n\n", pr.SustainWorkers)
	if within {
		fmt.Fprintf(&b, "Dein Paket (%s) PASST ins Burst-Fenster.\n", human(size))
		fmt.Fprintf(&b, "Medusa startet mit %d gleichzeitig.\n\n", used)
		fmt.Fprintf(&b, "Explorer (1 Strom):  ~%s\n", dur(time.Duration(tE*1e9)))
		fmt.Fprintf(&b, "Medusa (%d gleichz.): ~%s\n\n", used, dur(time.Duration(tM*1e9)))
		fmt.Fprintf(&b, ">>> etwa %.1f× schneller <<<", factor)
	} else {
		fmt.Fprintf(&b, "Dein Paket (%s) ist GRÖSSER als das Burst-Fenster.\n", human(size))
		fmt.Fprintf(&b, "Medusa kopiert schonend mit %d gleichzeitig und hält die Rate stabil.\n", used)
		if pr.SustainRate > 0 {
			fmt.Fprintf(&b, "Nachhaltiges Tempo (Dauertest): ~%s/s → Medusa ~%s.\n", human(int64(pr.SustainRate)), dur(time.Duration(tM*1e9)))
		} else {
			fmt.Fprintf(&b, "Für das genaue nachhaltige Tempo bitte den Dauertest laufen lassen.\n")
		}
		fmt.Fprintf(&b, "Der Explorer bricht hier oft auf wenige hundert KB/s ein (voller\n")
		fmt.Fprintf(&b, "Cache) – dann ist Medusa ein Vielfaches schneller.")
	}
	b.WriteString("\n\n(Hochrechnung aus den Autotest-Werten, kein echter Explorer-Lauf.)")
	a.message("Geschwindigkeit hochrechnen", b.String())
}

// welcome begrüßt beim allerersten Start, gibt einen Tipp und bietet an, alle
// Laufwerke zu vermessen und am Ende den Defender zu beschleunigen.
func (a *app) welcome() {
	a.cfg.Welcomed = true
	a.cfg.save()
	tip := "Medusa kopiert große Festplatten (auch SMR, z. B. Seagate Barracuda) ohne den\n" +
		"Cache-Einbruch, der den Windows-Explorer ausbremst – oft ein Vielfaches schneller.\n\n" +
		"Tipp: Bedienung wie beim Norton Commander. Tab wechselt die Spalte, F5 kopiert,\n" +
		"F2 öffnet das Medusa-Menü. Doppelklick oder Enter öffnet Ordner.\n\n" +
		"Damit Medusa das Beste aus jeder Platte holt, misst es einmalig Tempo und\n" + map[bool]string{
		false: "Belastbarkeit und kann den Windows-Defender beim Kopieren beschleunigen.\n\n",
		true:  "Belastbarkeit.\n\n"}[slowEdition] +
		"Jetzt optimieren? (dauert je Platte 1–2 Minuten, hinterlässt keine Testdateien)"
	if a.choose("Willkommen bei Medusa Commander  ·  "+credit, tip, false, "Jetzt optimieren", "Später") != 0 {
		return
	}
	var roots []string
	for _, d := range listDrives() {
		if d.kind == "Fest" && d.free > 2<<30 || d.kind == ramDisk && d.free > 1<<30 {
			roots = append(roots, d.root)
		}
	}
	if len(roots) > 0 {
		a.benchAll("Laufwerke vermessen", roots, false, false)
	}
	// Zum Abschluss die Admin-Anfrage für die Defender-Beschleunigung.
	a.defenderSetup()
}

// copyAllMarker kennzeichnet den Pseudo-Eintrag „Ganzes Medium kopieren (alles)"
// oben in der Geräteansicht.
const copyAllMarker = "::copyall::"

func copyAllEntry() entry {
	return entry{name: "★ GANZES MEDIUM KOPIEREN (alles) ►", dir: true, quick: true, size: -1, path: copyAllMarker}
}

// copyWholeMedium kopiert den kompletten Inhalt des aktuellen Geräte-Speichers
// in die andere Spalte (rekursiv, zuverlässig – ADB/Apple pull, MTP Datei-für-Datei).
func (a *app) copyWholeMedium() {
	p, o := a.p[a.act], a.p[1-a.act]
	if !isDevicePath(p.path) {
		a.message("Ganzes Medium kopieren", "Das geht nur in einer Geräte-Ansicht (Handy/Tablet).")
		return
	}
	if isDevicePath(o.path) {
		a.message("Ganzes Medium kopieren", "Bitte in der anderen Spalte einen Ordner auf dem PC öffnen,\nin den alles kopiert werden soll.")
		return
	}
	if idevIsPath(p.path) {
		a.copyFlow([]source{{path: p.path}}, o.path, false, false)
		return
	}
	a.copySelect(p.path, o.path)
}
