package app

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dhowden/tag"

	"github.com/mattn/go-runewidth"
)

var monthDE = []string{"", "01 Januar", "02 Februar", "03 März", "04 April", "05 Mai", "06 Juni",
	"07 Juli", "08 August", "09 September", "10 Oktober", "11 November", "12 Dezember"}

// sortCtx trägt die Daten, aus denen Ordnernamen gebildet werden.
type sortCtx struct {
	mtime time.Time
	meta  tag.Metadata // nil, wenn keine/keine lesbaren Tags
	base  string
	kind  string // Bilder, Videos ...
	sub   string // Kategorie darin: WhatsApp-Bilder, Kleine Bilder ..., "" = keine
	top   string // Messenger mit eigenem Ordner: WhatsApp ..., "" = keiner
}

// dateTokens brauchen ein Datum.
var dateTokens = map[string]bool{"jahr": true, "quartal": true, "monat": true, "tag": true, "woche": true}

// token liefert den Ordnernamen für einen Baustein.
func token(key string, c sortCtx) string {
	first := func(vals ...string) string {
		for _, v := range vals {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
		return ""
	}
	switch key {
	case "art":
		return first(c.kind, sortOther)
	case "jahr":
		return c.mtime.Format("2006")
	case "quartal":
		return fmt.Sprintf("Q%d", (int(c.mtime.Month())-1)/3+1)
	case "monat":
		return monthDE[int(c.mtime.Month())]
	case "tag":
		return c.mtime.Format("2006-01-02")
	case "woche":
		_, w := c.mtime.ISOWeek()
		return fmt.Sprintf("KW %02d", w)
	case "kuenstler":
		if c.meta != nil {
			return first(c.meta.AlbumArtist(), c.meta.Artist(), "Unbekannter Künstler")
		}
		return "Unbekannter Künstler"
	case "album":
		if c.meta != nil {
			return first(c.meta.Album(), "Unbekanntes Album")
		}
		return "Unbekanntes Album"
	case "genre":
		if c.meta != nil {
			return first(c.meta.Genre(), noGenre)
		}
		return noGenre
	case "mjahr":
		if c.meta != nil {
			if y := c.meta.Year(); y > 0 {
				return fmt.Sprint(y)
			}
		}
		return "Jahr unbekannt"
	}
	return ""
}

func sanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`\/:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimRight(strings.TrimSpace(s), ". ")
	if len([]rune(s)) > 120 {
		s = string([]rune(s)[:120])
	}
	if s == "" {
		return "Unbekannt"
	}
	return s
}

type sortPreset struct {
	name   string
	levels []string
}

var kindPresets = []sortPreset{
	{"Art / Jahr", []string{"art", "jahr"}},
	{"Art / Jahr / Monat", []string{"art", "jahr", "monat"}},
	{"nur Art", []string{"art"}},
	{"Jahr / Monat / Art", []string{"jahr", "monat", "art"}},
	{"Art / Jahr / Monat / Tag", []string{"art", "jahr", "monat", "tag"}},
}
var datePresets = []sortPreset{
	{"Jahr", []string{"jahr"}},
	{"Jahr / Monat", []string{"jahr", "monat"}},
	{"Jahr / Quartal / Monat", []string{"jahr", "quartal", "monat"}},
	{"Jahr / Monat / Tag", []string{"jahr", "monat", "tag"}},
	{"Jahr / Kalenderwoche", []string{"jahr", "woche"}},
}
var musicPresets = []sortPreset{
	{"Künstler / Album", []string{"kuenstler", "album"}},
	{"Genre / Künstler / Album", []string{"genre", "kuenstler", "album"}},
	{"Genre / Jahr / Künstler", []string{"genre", "mjahr", "kuenstler"}},
	{"Genre / Jahr", []string{"genre", "mjahr"}},
	{"Künstler", []string{"kuenstler"}},
	{"Genre / Künstler", []string{"genre", "kuenstler"}},
	{"Jahr (Tag) / Künstler", []string{"mjahr", "kuenstler"}},
}

var audioExt = map[string]bool{"mp3": true, "flac": true, "m4a": true, "ogg": true, "opus": true, "wav": true, "aac": true, "wma": true}

// Wonach sortiert wird.
const (
	byKind = iota
	byDate
	byTags
)

var sortWays = []struct {
	name, help string
	presets    []sortPreset
}{
	byKind: {"Art und Aufnahmedatum", "Bilder, Videos, Audio, Dokumente usw. in eigene Ordner. Das Datum kommt aus dem Dateinamen oder aus der Aufnahme selbst, sonst zählt das Änderungsdatum.", kindPresets},
	byDate: {"Änderungsdatum", "Nur nach dem Änderungsdatum der Dateien.", datePresets},
	byTags: {"Musik-Tags (Genre/Künstler/Album)", "Musikdateien nach ihren Tags: Künstler, Album, Genre.", musicPresets},
}

// Beim Einsortieren gibt es den Namen am Ziel schon, mit anderem Inhalt.
const (
	sameNumber = iota // „Name (2)“ danebenstellen
	sameKeep          // vorhandene behalten, nur ergänzen
	sameNewer         // die neuere Version bleibt
	sameOver          // überschreiben
)

var sameText = []string{"nummerieren, daneben stellen", "vorhandene behalten, nur ergänzen", "neuere Version bleibt", "überschreiben"}

// sameField ist die Zeile dazu in den Fenstern.
func sameField(v *int) field {
	return field{"Gleicher Name am Ziel", func() string { return sameText[clamp(*v, 0, len(sameText)-1)] },
		func(d int) { *v = (clamp(*v, 0, len(sameText)-1) + d + len(sameText)) % len(sameText) },
		"Gilt, wenn am Ziel schon eine Datei mit diesem Namen, aber anderem Inhalt liegt. Gleicher Inhalt kommt nie doppelt. Heißen zwei neue Dateien gleich, wird immer nummeriert, damit keine verloren geht.\n⚠ Bei überschreiben und neuere Version bleibt ist die alte Fassung am Ziel endgültig weg."}
}

// sameStamp: Unter diesem Namen liegt schon eine Datei mit gleicher Größe und gleichem Datum.
// Bei großen hat die Medusa sehr wahrscheinlich beim letzten Mal kopiert, dann genügen
// Stichproben.
const stampBig = 32 << 20

func sameStamp(a, b fs.FileInfo) bool {
	d := a.ModTime().Sub(b.ModTime())
	return a.Size() == b.Size() && d < 2*time.Second && d > -2*time.Second
}

// newerThan: Sekundengenau, manche Laufwerke runden auf 2 s.
func newerThan(a, b time.Time) bool { return a.Sub(b) > 2*time.Second }

// sortChoice: die Auswahl im Fenster. Sie bleibt gemerkt, damit mehrere Quellen
// nacheinander gleich einsortiert werden. „Verschieben“ gehört nicht dazu.
type sortChoice struct {
	Way, Preset, Music int // Music: 0 = wie alles andere, sonst musicPresets[Music-1]
	Other              bool
	Custom             string
	Cat                int  // catIn ...
	NoSmall            bool // keine eigenen Ordner für Kleines
	NoSeries           bool // Serien wie andere Videos
	Whole              bool // auch Programm-, Projekt- und DVD-Ordner sortieren
}

// Nach Herkunft trennen.
const (
	catIn   = iota // Bilder/WhatsApp-Bilder
	catOwn         // WhatsApp/Bilder, alles andere wie catIn
	catNone        // Bilder
)

var catText = []string{"ja, in jeder Art", "ja, WhatsApp & Co. ganz extra", "nein"}

func (c *sortChoice) check() {
	c.Cat = clamp(c.Cat, 0, catNone)
	c.Way = clamp(c.Way, 0, len(sortWays)-1)
	c.Preset = clamp(c.Preset, 0, len(sortWays[c.Way].presets)-1)
	c.Music = clamp(c.Music, 0, len(musicPresets))
}

// sortJob ist ein Auftrag „Dateien sortieren“.
type sortJob struct {
	src    []source
	target string
	way    int
	levels []string
	exts   map[string]bool // leer = alle
	other  bool            // auch unbekannte Dateiarten
	off    map[string]bool // abgewählte Arten, nil = keine Auswahl getroffen
	cat    int             // nach Herkunft: Kamera, WhatsApp, Download ... (catIn ...)
	small  bool            // Kleines in eigene Ordner
	series bool            // Serien in eigene Ordner
	only   string          // nur das: onlySeries, onlyFilms, onlyVideos (sortquick.go)
	whole  bool            // auch Programm-, Projekt- und DVD-Ordner
	move   bool
	same   int                 // sameNumber ...
	log    bool                // Übersprungenes fürs Protokoll merken
	music  []string            // eigene Ebenen für Musik mit Tags (nur byKind)
	taken  map[string]fileItem // Zielpfad (klein) → was dorthin kommt, auch aus wartenden Aufträgen
}

// sortFound: was die Suche außer dem Plan ergab.
type sortFound struct {
	placed   int // liegen schon richtig
	same     int // gleicher Inhalt ist am Ziel schon da
	numbered int // gleicher Name, anderer Inhalt
	stay     int // gleicher Name, die vorhandene bleibt
	over     int // überschreibt die vorhandene
	undated  int
	other    int // unbekannte Art, bleibt liegen
	off      int // abgewählte Art, bleibt liegen
	offKind  map[string]int
	ollama   int // Modelle, die Verschieben auslässt
	mail     int // Postfächer, die Verschieben auslässt
	drivers  int // Treiber, die Verschieben auslässt
	sysDirs  int // Ordner des Betriebssystems, ausgelassen
	sysName  []string
	system   int // Systemdateien
	empty    int // 0 Byte, bleiben liegen
	small    int
	series   int // Folgen von Serien
	shows    map[string]bool
	sets     int // Images aus mehreren Dateien, virtuelle Rechner
	kept     int // Programm-, Projekt- und DVD-Ordner
	keptName []string
	problems []string
	who      map[string][]string // Zeile in rows → ihre Dateien
}

const sortWhoMax = 20000 // so viele je Zeile lassen sich ansehen

// hit zählt eine Datei und merkt sie sich zum Ansehen.
func (f *sortFound) hit(n *int, row, path string) {
	*n++
	if f.who == nil {
		f.who = map[string][]string{}
	}
	if len(f.who[row]) < sortWhoMax {
		f.who[row] = append(f.who[row], path)
	}
}

// organize sortiert den Ordner des aktiven Fensters (Menü).
func (a *app) organize() {
	a.organizeFrom([]source{{a.p[a.act].path, true}})
}

// organizeChosen sortiert, was angeklickt oder markiert ist (Rechtsklick).
func (a *app) organizeChosen(p *panel) {
	var src []source
	for _, e := range p.chosen() {
		src = append(src, source{path: p.full(e)})
	}
	if len(src) > 0 {
		a.organizeFrom(src)
	}
}

func isPhonePath(p string) bool { return mtpIsPath(p) || adbIsPath(p) }

// sortTarget: Vorschlag für das Ziel. Das andere Fenster, wenn es taugt.
func sortTarget(src []source, other string) string {
	if other != "" && other != computerPath && !isDevicePath(other) && !isDisc(other) && !isLocalAgg(other) {
		ok := true
		for _, s := range src {
			ok = ok && !samePath(other, s.path) && !isInside(other, s.path)
		}
		if ok {
			return other
		}
	}
	d := src[0].path
	if st, err := rdStat(d); err != nil || !st.IsDir() {
		d = filepath.Dir(d)
	}
	return filepath.Join(d, "Sortiert")
}

// winRoot: die Wurzel eines Laufwerks, auf dem Windows liegt.
func winRoot(p string) bool {
	return samePath(filepath.Dir(p), p) && exists(filepath.Join(p, "Windows", "System32"))
}

func (a *app) organizeFrom(src []source) {
	const title = "Dateien sortieren"
	other := a.p[1-a.act].path
	first := src[0].path
	switch {
	case first == "" || first == computerPath:
		a.message(title, "Bitte erst ein Laufwerk oder einen Ordner öffnen oder anklicken.")
		return
	case inImage(first) || src[0].contents && isDisc(first):
		a.message(title, "Ein Image kann nur gelesen werden.\nDateien bitte erst mit F5 herauskopieren.")
		return
	case isLocalAgg(first):
		a.message(title, "Das ist eine Sammelansicht. Bitte einen echten Ordner oder ein Laufwerk wählen.")
		return
	case isPhonePath(first):
		a.organizePhone(src, other)
		return
	case isDevicePath(first):
		a.message(title, "Das geht bei diesem Gerät nicht direkt.\nBitte erst auf den PC kopieren und dort sortieren.")
		return
	}
	noProto := a.cfg.NoProto
	job := sortJob{target: sortTarget(src, other), same: a.cfg.SortSame}
	c := a.cfg.SortLast
	if !a.cfg.SortYear { // „Art / Jahr“ steht jetzt an erster Stelle
		if a.cfg.SortYear = true; c.Way == byKind && c.Preset == 1 {
			c.Preset = 0
		}
	}
	c.check()
	if c.Way != byTags && !a.sortForm(&c.Other) {
		return
	}
	fs := []field{
		{"Ziel", func() string { return tail(job.target, 34) }, func(int) {
			if v, ok := a.input(title, "Einsortieren nach (Ordner wird angelegt):", job.target); ok && strings.TrimSpace(v) != "" {
				job.target = a.abs(strings.TrimSpace(v))
			}
		}, "Hier entstehen die neuen Ordner. Es darf auch derselbe Ordner sein, dann wird er an Ort und Stelle geordnet."},
		{"Sortieren nach", func() string { return sortWays[c.Way].name },
			func(d int) { c.Way = (c.Way + d + len(sortWays)) % len(sortWays); c.Preset, c.Custom = 0, "" },
			"Art und Aufnahmedatum, nur Änderungsdatum oder Musik-Tags (Künstler, Album, Genre)."},
		{"Struktur", func() string {
			if c.Custom != "" {
				return "eigenes Muster"
			}
			return sortWays[c.Way].presets[c.Preset].name
		}, func(d int) {
			n := len(sortWays[c.Way].presets)
			c.Custom, c.Preset = "", (c.Preset+d+n)%n
		}, "Die Ordner, in die einsortiert wird. Jede Ebene ist ein Unterordner."},
		{"Eigenes Muster", func() string {
			if c.Custom == "" {
				return "—"
			}
			return c.Custom
		}, func(int) {
			if v, ok := a.input("Eigenes Muster", "Bausteine in {}, Ebenen mit / trennen:", c.Custom); ok {
				c.Custom = strings.TrimSpace(v)
			}
		}, "Erweitert: eigenes Muster mit Bausteinen in {}. {art} {jahr} {quartal} {monat} {woche} {tag}. Musik: {kuenstler} {album} {genre} {mjahr}. Beispiel: {jahr}/{art}"},
		{"Musik", func() string {
			if c.Way != byKind || c.Music == 0 {
				return "wie alles andere"
			}
			return musicPresets[c.Music-1].name
		}, func(d int) { c.Music = (c.Music + d + len(musicPresets) + 1) % (len(musicPresets) + 1) },
			"Nur bei „Art und Aufnahmedatum“: Musik mit Tags bekommt im Ordner „Audio“ eine eigene Ordnung, zum Beispiel nach Genre. Alles andere geht weiter nach Datum."},
		{"Was soll mit?", func() string {
			if c.Way == byTags {
				return "Audiodateien"
			}
			return sortOffText(a.cfg.sortOffNow())
		}, func(int) { a.sortForm(&c.Other) }, "Öffnet noch einmal die Liste der Dateiarten. Bei Musik-Tags sind es immer Audiodateien."},
		{"Nach Herkunft trennen", func() string { return catText[c.Cat] }, func(d int) { c.Cat = (c.Cat + d + len(catText)) % len(catText) },
			"In jeder Art: Im Ordner Bilder entstehen Kamera-Bilder, WhatsApp-Bilder, Download-Bilder, KI-Bilder, Screenshots und Sonstige Bilder. Ebenso bei Videos, Audio, Dokumenten, PDFs und Archiven.\nWhatsApp & Co. ganz extra: Es entsteht ein Ordner WhatsApp, darin Bilder, Videos, Sprachnachrichten, Dokumente und Chat-Sicherungen. Ebenso für Telegram, Signal, Facebook, Instagram, TikTok und Snapchat. Medusa erkennt sie am Ordner- und Dateinamen. Gilt für „Art und Aufnahmedatum“."},
		{"Kleine Dateien", func() string {
			if c.NoSmall {
				return "wie alle anderen"
			}
			return "in eigene Ordner"
		}, func(int) { c.NoSmall = !c.NoSmall }, "Bilder und Videos unter 320 x 240 Punkten und Audio unter einer Minute kommen nach Kleine Bilder, Kleine Videos und Kleine Audios. So bleiben Symbole, Vorschaubilder und Signaltöne unter sich. Gilt für „Art und Aufnahmedatum“."},
		{"Serien", func() string {
			if c.NoSeries {
				return "wie alle Videos"
			}
			return "je Serie ein Ordner"
		}, func(int) { c.NoSeries = !c.NoSeries }, "Videos, die gleich heißen und sich nur in der Nummer unterscheiden, kommen in einen Ordner mit dem Namen der Serie: Videos, Serien, Polizeiruf 110. Medusa erkennt S01E02, 1x02, Folge 12, Staffel 1 und einfache Nummern ab zwei Folgen. Aufnahmen von Kamera und Handy zählen nicht dazu. Gilt für „Art und Aufnahmedatum“."},
		{"Programm- und Projektordner", func() string {
			if c.Whole {
				return "auch sortieren"
			}
			return "ganz lassen"
		}, func(int) { c.Whole = !c.Whole }, "Ordner, die zusammengehören: installierte Programme und Spiele, Programmier-Projekte, DVD- und Blu-ray-Ordner. Windows-Ordner und Systemdateien bleiben immer liegen.\n⚠ Mit „auch sortieren“ und „verschieben“ laufen diese Programme danach nicht mehr."},
		sameField(&job.same),
		protoField(&noProto),
		{"Aktion", func() string {
			if job.move {
				return "verschieben"
			}
			return "kopieren (Original bleibt)"
		}, func(int) { job.move = !job.move }, "Kopieren legt eine geordnete Kopie an. Verschieben räumt die Originale um. Auf demselben Laufwerk geht das schnell, weil nichts kopiert wird.\n⚠ Nach dem Verschieben sind die Dateien am alten Platz weg, und Medusa kann die alte Ordnung nicht wiederherstellen."},
	}
	what := "\"" + tail(first, 34) + "\""
	if len(src) > 1 {
		what = fmt.Sprintf("%d Einträge aus \"%s\"", len(src), tail(filepath.Dir(first), 34))
	}
	info := []string{"Sortiert " + what + " samt Unterordnern.",
		"Gleicher Inhalt kommt nur einmal ans Ziel.",
		"Systemdateien und Windows-Ordner bleiben unberührt."}
	for {
		if !a.form(title, info, fs, "weiter") {
			return
		}
		switch {
		case isDevicePath(job.target) || isDisc(job.target) || isLocalAgg(job.target) || job.target == computerPath:
			a.message(title, "Das Ziel muss ein Ordner auf einem Laufwerk des PCs sein.")
			continue
		case job.move && slices.ContainsFunc(src, func(s source) bool { return winRoot(s.path) }):
			a.message(title, "Von diesem Laufwerk startet Windows. Hier wird nur kopiert,\nnicht verschoben. Einzelne Ordner darauf gehen.")
			job.move = false
			continue
		case job.move && a.copying():
			a.message(title, "Es läuft noch ein Kopiervorgang. Verschieben geht erst danach.")
			continue
		case lxIs(job.target) && a.readOnly(job.target):
			continue
		case job.move && lxIs(first) && a.readOnly(first):
			a.message(title, "Dann wird nur kopiert, auf der Linux-Partition bleibt alles, wie es ist.")
			job.move = false
			continue
		}
		job.levels = sortWays[c.Way].presets[c.Preset].levels
		if c.Custom != "" {
			if job.levels = parsePattern(c.Custom); len(job.levels) == 0 {
				a.message(title, "Das Muster enthält keinen gültigen Baustein in {}.")
				continue
			}
		}
		break
	}
	job.log = !noProto
	if a.cfg.SortSame != job.same || a.cfg.NoProto != noProto {
		a.cfg.SortSame, a.cfg.NoProto = job.same, noProto
		a.cfg.save()
	}
	if a.cfg.SortLast != c {
		a.cfg.SortLast = c
		a.cfg.save()
	}
	job.way, job.other, job.whole = c.Way, c.Other, c.Whole
	job.cat, job.small, job.series = c.Cat, !c.NoSmall, !c.NoSeries
	if c.Way == byKind && c.Music > 0 && c.Custom == "" {
		job.music = musicPresets[c.Music-1].levels
	}
	job.taken = a.sortPending()
	job.exts = map[string]bool{}
	if job.way != byTags {
		job.off = sortOffKinds(a.cfg.sortOffNow())
	}
	a.sortRun(title, src, job, noProto)
}

// sortRun liest die Quelle, zeigt, was wohin kommt, und fängt nach START an.
func (a *app) sortRun(title string, src []source, job sortJob, noProto bool) {
	first := src[0].path
	job.src = src
	var p *plan
	var found sortFound
	if err := a.busyLive("", "", 70, 3, nil, func(stop func() bool, show func(string, []string)) (err error) {
		p, found, err = job.plan(stop, func(s string) {
			l := strings.Split(s, "\n")
			for i := range l {
				l[i] = tail(l[i], 68)
			}
			show("Dateien werden gelesen", l)
		})
		return err
	}); err != nil {
		a.fault(err)
		return
	}
	if len(p.files) == 0 {
		none := "Nichts einzusortieren."
		if found.placed+found.same == 0 {
			switch job.only {
			case onlySeries:
				none = "Keine Serien gefunden.\n\nMedusa erkennt sie am Namen: S01E02, 1x02, Folge 12 oder mehrere Videos, die gleich heißen und sich nur in der Nummer unterscheiden."
			case onlyFilms:
				none = "Keine Filme gefunden.\n\nAls Film zählt ein Video ab 300 MB, das weder zu einer Serie gehört noch von Kamera oder Handy stammt."
			case onlyVideos:
				none = "Keine Videos gefunden."
			case onlyPics:
				none = "Keine Bilder gefunden."
			case onlyDocs:
				none = "Keine Dokumente gefunden."
			}
		}
		found.ask(a, title, none, "", "OK")
		return
	}
	var ex []string
	seen := map[string]bool{}
	for _, f := range p.files { // möglichst verschiedene Ordner zeigen
		if d := filepath.Dir(f.dst); !seen[d] && len(ex) < 7 {
			seen[d] = true
			rel, _ := filepath.Rel(job.target, f.dst)
			ex = append(ex, strings.TrimRight(fit(filepath.Base(f.src), 24), " ")+"  →  "+tail(filepath.Dir(rel), 40))
		}
	}
	near := job.move && sameVolume(p, job.target)
	verb := "Sortieren (kopieren)"
	msg := fmt.Sprintf("%s Dateien, %s\nZiel: %s\n\nBeispiele:\n%s", thousands(int64(len(p.files))), human(p.bytes), tail(job.target, 56), strings.Join(ex, "\n"))
	after := ""
	if job.move {
		verb = "Sortieren (verschieben)"
	}
	if free, total := freeSpace(nearest(job.target)); !near && total > 0 && p.bytes > free {
		after = fmt.Sprintf("\n\n⚠ Nur %s frei. Der Platz reicht nicht!", human(free))
	}
	if found.ask(a, verb, msg, after, "START", "Abbrechen") != 0 {
		return
	}
	if err := putDrvTool(job.target, p); err != nil {
		a.message(title, "Der Installer für die Treiber ließ sich nicht anlegen:\n"+err.Error())
	}
	if near {
		a.recordWork(job.target)
		done, left := 0, []string(nil)
		err := a.busy("Dateien werden einsortiert", func(stop func() bool, show func(string)) (err error) {
			done, left, err = moveSorted(p, src, stop, show)
			return err
		})
		var ch idxChange
		ch.ofPlan(p, true)
		ch.apply()
		a.reload()
		t := fmt.Sprintf("%s von %s Dateien einsortiert.", thousands(int64(done)), thousands(int64(len(p.files))))
		if err != nil {
			t += "\nVorzeitig beendet: " + err.Error()
		}
		if len(left) > 0 {
			t += fmt.Sprintf("\n\n⚠ %d ließen sich nicht verschieben und liegen noch am alten Platz:\n%s", len(left), strings.Join(left[:min(len(left), 6)], "\n"))
		}
		if t += p.empty.text(); noProto || err != nil || len(left) > 0 {
			a.message(title, t)
		}
		if !noProto {
			a.showCopyLog(newCopyLog(p, title, true, nil), t)
		}
		return
	}
	o, _ := a.cfg.suggest(inspectDisk(first), inspectDisk(nearest(job.target)), p)
	o.Move = job.move
	a.enqueue(&task{verb: "Sortieren", label: sortLabel(src), plan: p, opt: o, dst: job.target, src: src, sorted: job.taken, proto: !noProto})
	a.reload()
}

// sortLabel: So heißt der Auftrag in der Anzeige.
func sortLabel(src []source) string {
	if len(src) > 1 {
		return thousands(int64(len(src))) + " Einträge"
	}
	return shorten(filepath.Base(src[0].path), 40)
}

// sortPending: was wartende und laufende Sortieraufträge noch anlegen werden.
func (a *app) sortPending() map[string]fileItem {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	m := map[string]fileItem{}
	for _, t := range a.jobs {
		maps.Copy(m, t.sorted)
	}
	return m
}

// organizePhone: vom Handy geht es über „Nur Medien“ mit „Dateien sortieren“.
func (a *app) organizePhone(src []source, target string) {
	const title = "Dateien sortieren"
	first := src[0].path
	switch {
	case len(src) > 1:
		a.message(title, "Vom Handy bitte einen einzelnen Ordner oder den ganzen Speicher anklicken.")
	case isVirtual(first):
		a.message(title, "Das ist eine Sammelansicht. Bitte einen echten Ordner oder\nden Speicher des Handys anklicken.")
	case target == computerPath || isDevicePath(target) || discView(target) || isLocalAgg(target):
		a.message(title, "Bitte in der anderen Spalte einen Ordner auf dem PC öffnen,\nin den einsortiert werden soll.")
	default:
		was := a.cfg.MediaSort
		a.cfg.MediaSort = true
		if !a.copyMediaAsk(first, target) {
			a.cfg.MediaSort = was
		}
	}
}

// nearest: der Ordner p oder der nächste vorhandene darüber.
func nearest(p string) string {
	for !exists(p) && filepath.Dir(p) != p {
		p = filepath.Dir(p)
	}
	return p
}

func sameVolume(p *plan, target string) bool {
	for _, f := range p.files {
		if !sameVol(f.src, target) {
			return false
		}
	}
	return true
}

// moveSorted verschiebt auf demselben Laufwerk durch Umbenennen. Überschrieben
// wird nur, was der Plan so vorsieht (conflict). Ordner, die dadurch leer werden, verschwinden.
func moveSorted(p *plan, src []source, stop func() bool, show func(string)) (done int, left []string, err error) {
	from := map[string]bool{}
	last := time.Time{}
	p.number()
	for i, f := range p.files {
		if stop() {
			err = errCancelled
			break
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("%s von %s ...", thousands(int64(i)), thousands(int64(len(p.files)))))
		}
		e := fsMkdirAll(filepath.Dir(f.dst))
		if e == nil {
			if _, x := rdLstat(f.dst); f.conflict && x == nil {
				e = replaceFile(f.src, f.dst)
			} else if !errors.Is(x, fs.ErrNotExist) {
				e = os.ErrExist
			} else {
				e = fsRename(f.src, f.dst)
			}
		}
		if e != nil {
			devLog("Sortieren: %s: %v", f.src, e)
			left = append(left, tail(f.src, 60))
			p.result(&f, errState(e), e.Error())
			continue
		}
		done++
		p.result(&f, stNew, "")
		from[filepath.Dir(f.src)] = true
	}
	for d := range from {
		for slices.ContainsFunc(src, func(s source) bool { return isInside(d, s.path) }) && fsRemove(d) == nil { // geht nur, wenn er leer ist
			d = filepath.Dir(d)
		}
	}
	if e := lxSync(); err == nil { // erst jetzt steht es sicher auf der Linux-Partition
		err = e
	}
	return done, left, err
}

func fileSize(d fs.DirEntry) int64 {
	if in, err := d.Info(); err == nil {
		return in.Size()
	}
	return -1
}

func (f *sortFound) skipKind(kind, path string) {
	for _, k := range sortPicks { // so, wie es in der Auswahl heißt
		if slices.Contains(k.kinds, kind) {
			kind = k.label
			break
		}
	}
	if f.offKind == nil {
		f.offKind = map[string]int{}
	}
	f.offKind[kind]++
	f.hit(&f.off, "off", kind+": "+path)
}

// offText: „3× Schriften, 1× Treiber“, die häufigsten zuerst.
func (f *sortFound) offText() string {
	l := slices.SortedFunc(maps.Keys(f.offKind), func(a, b string) int { return cmp.Or(f.offKind[b]-f.offKind[a], strings.Compare(a, b)) })
	for i, k := range l {
		l[i] = thousands(int64(f.offKind[k])) + "× " + k
	}
	if len(l) > 4 {
		l = append(l[:4], "...")
	}
	return strings.Join(l, ", ")
}

// sortRow: eine Zeile der Zusammenfassung. Ein Klick darauf zeigt die Dateien.
type sortRow struct {
	n         int
	key, text string
}

func (r sortRow) line() string { return thousands(int64(r.n)) + " " + r.text }

func (f *sortFound) showText() string {
	if len(f.shows) == 1 {
		return "1 Serie"
	}
	return thousands(int64(len(f.shows))) + " Serien"
}

func (f *sortFound) rows() []sortRow {
	all := []sortRow{
		{f.placed, "placed", "liegen schon richtig"}, {f.same, "same", "mit gleichem Inhalt gibt es am Ziel schon, sie bleiben liegen"},
		{f.numbered, "numbered", "mit gleichem Namen, aber anderem Inhalt werden nummeriert"},
		{f.stay, "stay", "mit gleichem Namen gibt es am Ziel schon, die vorhandenen bleiben"},
		{f.over, "over", "ersetzen eine vorhandene Datei (wird überschrieben)"},
		{f.undated, "undated", "ohne Datum kommen in „" + sortNoDate + "“"}, {f.small, "small", "kleine Bilder, Videos und Audios kommen in eigene Ordner"},
		{f.series, "series", "Videos gehören zu " + f.showText() + ", je Serie ein eigener Ordner"},
		{f.sets, "sets", "Archive, Images, virtuelle Rechner, Programme, Modelle, Postfächer und Treiber aus mehreren Dateien bekommen je einen eigenen Ordner"},
		{f.ollama, "ollama", "Modelle von Ollama bleiben liegen: Verschieben würde Ollama durcheinanderbringen. Mit „Kopieren“ kommen sie mit, jedes in seinem Ordner"},
		{f.mail, "mail", "Postfächer von Mailprogrammen bleiben liegen: Nach dem Verschieben fände das Programm sie nicht mehr. Mit „Kopieren“ kommen sie mit"},
		{f.drivers, "drivers", "eingerichtete Treiber bleiben liegen, Windows braucht sie. Mit „Kopieren“ kommen sie mit"},
		{f.off, "off", "Dateien bleiben liegen, weil ihre Art in der Auswahl aus ist: " + f.offText()}, {f.empty, "empty", "Dateien sind leer (0 Byte), meist abgebrochene Downloads. Sie bleiben liegen"}, {f.other, "other", "unbekannter Art (bleiben liegen)"}, {f.system, "system", "Systemdateien ausgelassen (bleiben liegen)"},
		{f.sysDirs, "sysDirs", "Ordner des Betriebssystems ausgelassen (" + strings.Join(f.sysName, ", ") + "). Soll einer davon doch mit, bitte allein markieren"},
		{f.kept, "kept", "Programm-, Projekt- und DVD-Ordner bleiben ganz (" + strings.Join(f.keptName, ", ") + ")"},
		{len(f.problems), "problems", "Ordner oder Dateien waren nicht lesbar"},
	}
	return slices.DeleteFunc(all, func(r sortRow) bool { return r.n == 0 })
}

func (f *sortFound) text() string {
	t := ""
	for _, r := range f.rows() {
		t += "\n" + r.line()
	}
	if t != "" {
		t = "\n" + t
	}
	return t
}

// ask zeigt text mit der Zusammenfassung darunter. Jede Zeile davon lässt sich anklicken.
func (f *sortFound) ask(a *app, title, text, after string, buttons ...string) int {
	rows := f.rows()
	links := map[int]bool{}
	if len(rows) > 0 {
		at := strings.Count(text, "\n") + 3
		text += "\n\nAnklicken zeigt die Dateien:"
		for i, r := range rows {
			links[at+i] = true
			text += "\n▸ " + r.line()
		}
		buttons = append(buttons, "Dateien zeigen")
		for {
			switch n := a.chooseLinks(title, text+after, false, links, buttons...); {
			case n >= chooseLink:
				f.show(a, rows[n-chooseLink-at])
			case n == len(buttons)-1:
				var l []string
				for _, r := range rows {
					l = append(l, r.line())
				}
				if k := a.list("Welche Dateien?", "Enter = Dateien zeigen   Esc = zurück", l, 0, nil); k >= 0 {
					f.show(a, rows[k])
				}
			default:
				return n
			}
		}
	}
	return a.choose(title, text+after, false, buttons...)
}

// show listet die Dateien einer Zeile auf.
func (f *sortFound) show(a *app, r sortRow) {
	who := f.who[r.key]
	if r.key == "problems" {
		who = f.problems[:min(len(f.problems), sortWhoMax)]
	}
	items := make([]string, len(who))
	for i, p := range who {
		kind, path, ok := strings.Cut(p, ": ")
		if r.key != "off" || !ok {
			kind, path = "", p
		} else {
			kind += ": "
		}
		items[i] = kind + tail(path, max(a.w-12-runewidth.StringWidth(kind), 20))
	}
	hint := "Esc = zurück"
	if r.n > len(who) {
		hint += "   Hier stehen die ersten " + thousands(int64(len(who)))
	}
	for sel := 0; sel >= 0; {
		sel = a.list("Dateien: "+tail(r.line(), 60), hint, items, sel, nil)
	}
}

// sortByName: Das sucht man nach Namen, nicht nach Jahr.
var sortByName = []string{kindAI, kindDrv, kindGit}

// splitSystem: Wer auf einem Laufwerk alles markiert, will seine Dateien ordnen und nicht die
// des Betriebssystems. Sind nur dessen Ordner markiert, ist es Absicht.
func splitSystem(all []source) (own, sys []source) {
	for _, s := range all {
		path := filepath.Clean(s.path)
		up, name := filepath.Split(path)
		if up = filepath.Clean(up); up != path && isDriveRoot(up) && mediaSkipDir(up, up, name, true) {
			if in, err := rdLstat(path); err == nil && (in.IsDir() || in.Mode()&fs.ModeSymlink != 0) {
				sys = append(sys, s)
				continue
			}
		}
		own = append(own, s)
	}
	if !slices.ContainsFunc(own, func(s source) bool {
		in, err := rdStat(s.path)
		return err == nil && in.IsDir()
	}) {
		return all, nil
	}
	return own, sys
}

// sortProgress: Wie weit ist das Einlesen?
type sortProgress struct {
	n, all int
	start  time.Time // erst werden nur die Ordner gelesen, ab hier die Dateien
	dir    string    // hier gerade
	cmp    string    // diese Datei wird mit einer gleich großen verglichen
}

func (s *sortProgress) text() string {
	if s.start.IsZero() {
		return fmt.Sprintf("Ordner werden gelesen, %s Dateien gefunden\n%s", thousands(int64(s.all)), s.dir)
	}
	t := fmt.Sprintf("%s von %s Dateien (%d %%)", thousands(int64(s.n)), thousands(int64(s.all)), s.n*100/max(s.all, 1))
	if d := time.Since(s.start); d > 15*time.Second && s.n > 100 {
		if m := int((d * time.Duration(s.all-s.n) / time.Duration(s.n)).Minutes() + 0.5); m > 1 {
			t += fmt.Sprintf(", noch etwa %d Minuten", m)
		} else {
			t += ", gleich fertig"
		}
	}
	t += "\n" + s.dir
	if s.cmp != "" {
		t += "\nGibt es schon, vergleiche den Inhalt: " + tail(s.cmp, 28)
	}
	return t
}

// plan liest die Quellen und bestimmt für jede Datei ihren Platz.
func (j *sortJob) plan(stop func() bool, show func(string)) (*plan, sortFound, error) {
	p := &plan{keepSkips: j.log}
	var found sortFound
	begun := time.Now()
	if j.taken == nil {
		j.taken = map[string]fileItem{}
	}
	now := sortProgress{}
	sums := map[string]string{}
	sum := func(path string) string {
		h, ok := sums[path]
		if !ok {
			now.cmp = filepath.Base(path)
			show(now.text())
			h, _ = hashFile(path)
			now.cmp = ""
			sums[path] = h
		}
		return h
	}
	// same: gleicher Inhalt? there ist nil, wenn b noch nicht am Ziel liegt.
	same := func(a, b string, in, there fs.FileInfo) bool {
		if there != nil && in.Size() > stampBig && sameStamp(in, there) {
			ha, ea := partHash(a, in.Size(), 16)
			hb, eb := partHash(b, in.Size(), 16)
			return ea == nil && eb == nil && ha == hb
		}
		h := sum(a)
		return h != "" && h == sum(b)
	}
	last := begun
	tell := func(dir string) {
		if now.dir = dir; time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(now.text())
		}
	}
	put := func(path, dst string, in, old fs.FileInfo) {
		it := fileItem{src: path, dst: dst, size: in.Size(), mtime: in.ModTime(), conflict: old != nil}
		if old != nil {
			it.oldSize, it.oldTime = old.Size(), old.ModTime()
		}
		j.taken[strings.ToLower(dst)] = it
		p.files = append(p.files, it)
		p.bytes += it.size
	}
	// Liegt dst in einer Quelle, die gerade geordnet wird? Dann ist die Datei dort
	// selbst noch an der Reihe und darf nicht überschrieben werden.
	inSrc := func(dst string) bool {
		return slices.ContainsFunc(j.src, func(s source) bool {
			return samePath(dst, s.path) || isInside(dst, s.path) && !isInside(j.target, s.path)
		})
	}
	// place: der Ordner nach den Ebenen des Musters
	place := func(ctx sortCtx, levels []string) (dir string, noDate bool) {
		dir = j.target
		if !slices.Contains(levels, "art") {
			dir = filepath.Join(dir, ctx.top)
		}
		for _, lv := range levels {
			if lv == "art" {
				dir = filepath.Join(dir, ctx.top)
			}
			switch {
			case lv == "klein":
				dir = filepath.Join(dir, ctx.sub)
			case !ctx.mtime.IsZero() || !dateTokens[lv]:
				if dir = filepath.Join(dir, sanitizeName(token(lv, ctx))); lv == "art" {
					dir = filepath.Join(dir, ctx.sub)
				}
			case !noDate:
				dir, noDate = filepath.Join(dir, sortNoDate), true
			}
		}
		return dir, noDate
	}
	relOf := func(root, path string) string { // mit dem Namen der Quelle: „Stickers“ zählt
		rel, err := filepath.Rel(filepath.Dir(root), path)
		if err != nil {
			rel = filepath.Base(path)
		}
		return rel
	}
	var series map[string]string // Video → Serie
	var parts []sortPart         // was zu einem Image oder virtuellen Rechner gehören kann, kommt zum Schluss
	var sets []*sortSet
	// kind "": nach dem Namen
	add := func(root, path string, d fs.DirEntry, kind string) error {
		name := d.Name()
		low := strings.ToLower(name)
		ext := strings.TrimPrefix(filepath.Ext(low), ".")
		if sysJunk(name) {
			found.hit(&found.system, "system", path)
			p.skip(path, fileSize(d), -1, stSys)
			return nil
		}
		if j.way == byTags && !audioExt[ext] || j.way != byTags && kind == "" && !extAllowed(name, j.exts) {
			return nil
		}
		rel := relOf(root, path)
		if kind == "" {
			kind = sortKindPC(rel)
			if kind == "Archive" && j.off != nil && !j.off[kindGit] && j.way != byTags && isGitZip(path) {
				kind = kindGit
			}
		}
		if j.off[kind] {
			found.skipKind(kind, path)
			p.skip(path, -1, -1, stOff)
			return nil
		}
		in, err := d.Info()
		if err != nil {
			found.problems = append(found.problems, path)
			p.skip(path, -1, -1, stLock)
			return nil
		}
		ctx := sortCtx{mtime: in.ModTime(), base: name}
		ctx.kind = kind
		if (ctx.kind == sortOther || ctx.kind == kindFirm) && len(j.exts) > 0 && inSet("."+ext) { // Images gewählt, das ist keines
			return nil
		}
		if ctx.kind == sortOther && (j.way == byKind || j.off != nil) && !j.other {
			found.hit(&found.other, "other", path)
			p.skip(path, in.Size(), -1, stKind)
			return nil
		}
		if in.Size() == 0 && !isPhonePath(path) {
			found.hit(&found.empty, "empty", path)
			p.blank(path, -1)
			return nil
		}
		switch j.way {
		case byKind:
			ctx.mtime = sortDate(path, in.ModTime(), begun)
		case byTags:
			ctx.meta = readTags(path)
		}
		levels, small := j.levels, false
		if j.way == byKind {
			ctx.top, ctx.sub, small = j.group(rel, path, ctx.kind, in.Size())
		}
		if len(j.music) > 0 && ctx.kind == "Audio" && !small && ctx.top == "" {
			if m := readTags(path); m != nil && m.Genre()+m.Artist()+m.Album() != "" {
				ctx.meta, ctx.sub, levels = m, "", append([]string{"art"}, j.music...)
			}
		}
		if j.way == byKind && slices.Contains(sortByName, ctx.kind) {
			levels = []string{"art"}
		}
		if small && !slices.Contains(levels, "art") {
			levels = append(slices.Clone(levels), "klein")
		}
		dir, noDate := place(ctx, levels)
		var before []string // früher anders einsortiert?
		if s := series[path]; s != "" && ctx.kind == "Videos" {
			before = append(before, dir)
			dir, noDate, small = filepath.Join(j.seriesRoot(), s), false, false
			defer func(n int) {
				if len(p.files) > n {
					if found.shows == nil {
						found.shows = map[string]bool{}
					}
					found.shows[s] = true
					found.hit(&found.series, "series", path)
				}
			}(len(p.files))
		}
		if j.only == onlyFilms {
			before = append(before, dir)
			dir, noDate, small = j.videoRoot(filmDir), false, false
		}
		for _, was := range []string{"", catOf(rel, ctx.kind)} {
			c := ctx
			c.top, c.sub = "", was
			d, _ := place(c, levels)
			before = append(before, d)
		}
		for _, d := range before {
			if old := filepath.Join(d, name); j.way == byKind && d != dir && !samePath(old, path) && !inSrc(old) {
				if st, err := rdLstat(old); err == nil && st.Mode().IsRegular() && st.Size() == in.Size() {
					if same(path, old, in, st) {
						found.hit(&found.same, "same", path)
						p.skip(path, in.Size(), -1, stTwin)
						return nil
					}
				}
			}
		}
		for i := 1; ; i++ {
			dst := filepath.Join(dir, name)
			if i > 1 {
				dst = filepath.Join(dir, numbered(dir, name, i))
			}
			if samePath(path, dst) {
				found.hit(&found.placed, "placed", path)
				p.skip(path, in.Size(), -1, stPlaced)
				return nil
			}
			key := strings.ToLower(dst)
			there, size := dst, int64(-1)
			var old fs.FileInfo // liegt schon am Ziel
			if o, ok := j.taken[key]; ok {
				there, size = o.src, o.size
			} else if st, err := rdLstat(dst); err == nil {
				if st.Mode().IsRegular() {
					size, old = st.Size(), st
				}
			} else if errors.Is(err, fs.ErrNotExist) {
				put(path, dst, in, nil)
				if small {
					found.hit(&found.small, "small", path)
				}
				if i > 1 {
					found.hit(&found.numbered, "numbered", path)
				}
				if noDate {
					found.hit(&found.undated, "undated", path)
				}
				return nil
			} else {
				found.problems = append(found.problems, path)
				p.skip(path, in.Size(), -1, stLock)
				return nil
			}
			if samePath(there, path) { // dieselbe Datei doppelt ausgewählt
				return nil
			}
			if size == in.Size() {
				if same(path, there, in, old) {
					found.hit(&found.same, "same", path)
					p.skip(path, in.Size(), -1, stTwin)
					return nil
				}
			}
			if i == 1 && old != nil && j.same != sameNumber && !inSrc(dst) {
				if j.same == sameOver || j.same == sameNewer && newerThan(in.ModTime(), old.ModTime()) {
					put(path, dst, in, old)
					found.hit(&found.over, "over", path)
				} else {
					found.hit(&found.stay, "stay", path)
					p.kept(&fileItem{src: path, size: in.Size(), mtime: in.ModTime(), oldSize: old.Size(), oldTime: old.ModTime()}, -1)
				}
				return nil
			}
			if stop() {
				return errCancelled
			}
		}
	}
	models := j.off != nil && !j.off[kindAI] && j.way != byTags
	bad := func(f string) {
		found.problems = append(found.problems, f)
		p.skip(f, -1, -1, stLock)
	}
	read := map[string]bool{}
	ollama := func(dir string) error { // die Modelle aus einer Sammlung von Ollama
		k := strings.ToLower(filepath.Clean(dir))
		if !models || read[k] {
			return nil
		}
		read[k] = true
		tell(dir)
		l, err := ollamaModels(dir, stop, bad)
		if j.move { // Ollama fände sie nicht mehr, und mehrere Modelle teilen sich Dateien
			for _, s := range l {
				found.hit(&found.ollama, "ollama", s.name)
			}
			return err
		}
		sets = append(sets, l...)
		return err
	}
	src, sys := splitSystem(j.src)
	for _, s := range sys {
		p.skip(s.path, -1, -1, stSys)
		if found.hit(&found.sysDirs, "sysDirs", s.path); len(found.sysName) < 4 {
			found.sysName = append(found.sysName, filepath.Base(s.path))
		}
	}
	type todo struct {
		root, path string
		d          fs.DirEntry
	}
	if models {
		for _, d := range ollamaFar(j.src) {
			if err := ollama(d); err != nil {
				return nil, found, err
			}
		}
	}
	gits := j.off != nil && !j.off[kindGit] && j.way != byTags
	drivers := j.off != nil && !j.off[kindDrv] && j.way != byTags
	if drivers {
		for _, w := range winSystems(j.src) {
			l, err := winDrivers(w, stop, tell, bad)
			if err != nil {
				return nil, found, err
			}
			if j.move { // Windows braucht sie
				for _, s := range l {
					found.hit(&found.drivers, "drivers", s.name)
				}
				continue
			}
			sets = append(sets, l...)
		}
	}
	var files []todo // erst alle Ordner lesen: Dann steht fest, wie viele Dateien es sind
	mails := j.off != nil && !j.off[kindMail] && j.way != byTags
	mail := func(dir, name string, how int) error { // ein Mailprogramm im Benutzerordner
		k := strings.ToLower(dir)
		if read[k] {
			return nil
		}
		read[k] = true
		tell(dir)
		s, err := wholeDir(kindMail, dir, dir, stop, bad)
		if err != nil {
			return err
		}
		if s.parts = slices.DeleteFunc(s.parts, func(p sortPart) bool {
			return mailLock(p) || how == mailFiles && !mailExt[strings.ToLower(filepath.Ext(p.path))]
		}); len(s.parts) == 0 {
			return nil
		}
		if j.move {
			found.hit(&found.mail, "mail", dir)
			return nil
		}
		if s.name = name; how == mailFiles {
			for _, x := range s.parts {
				files = append(files, todo{dir, x.path, x.d})
				now.all++
			}
			return nil
		}
		sets = append(sets, s)
		return nil
	}
	for _, s := range src {
		root := filepath.Clean(s.path)
		wide := filepath.Dir(root) == root || lxIsRoot(root)
		base := root // so nennt rdWalk die Wurzel
		if !lxIs(root) {
			base = lp(root)
		}
		err := rdWalk(root, func(fp string, d fs.DirEntry, err error) error {
			if stop() {
				return errCancelled
			}
			path := root
			if fp != base {
				r, e := filepath.Rel(base, fp)
				if e != nil {
					return nil
				}
				path = filepath.Join(root, r)
			}
			if err != nil {
				found.problems = append(found.problems, path)
				p.skip(path, -1, -1, stLock)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				tell(path)
				if fp != base && ollamaHome(d.Name()) {
					if m := filepath.Join(path, "models"); exists(filepath.Join(m, "manifests")) {
						return cmp.Or(ollama(m), fs.SkipDir)
					}
					return fs.SkipDir
				}
				if fp != base && (mediaSkipDir(root, filepath.Dir(path), d.Name(), wide) || strings.HasPrefix(d.Name(), "~medusa-") ||
					samePath(path, j.target)) { // was schon im Ziel liegt, ist sortiert
					return fs.SkipDir
				}
				names := sync.OnceValue(func() []string { return dirNames(path) })
				if isOllama(names()) {
					return cmp.Or(ollama(path), fs.SkipDir)
				}
				if isBlobs(names()) { // allein ausgewählt: Die Listen liegen daneben
					if up := filepath.Dir(path); exists(filepath.Join(up, "manifests")) {
						path = up
					}
					return cmp.Or(ollama(path), fs.SkipDir)
				}
				if mails {
					if err := mailAt(path, names(), mail); err != nil {
						return err
					}
				}
				keep, kind := "", kindVM
				if fp != base {
					keep = keepNames(path, names)
				}
				if keep == "" && j.off != nil && fp != base && isGitDir(path, names()) {
					keep = keepProj
				}
				if keep != keepVM {
					if drivers && keep != keepProj && isDriverDir(path, names(), 2) {
						keep, kind = keepVM, kindDrv
					} else if mails && (isMailProfile(names()) || isMailDir(names())) {
						keep, kind = keepVM, kindMail
					} else if models && isModelDir(names()) {
						keep, kind = keepVM, kindAI
					} else if gits && (keep == keepProj || isGitDir(path, names())) {
						keep, kind = keepVM, kindGit
					} else if keep != keepProj && j.off != nil && !j.off[kindPort] && isPortable(path, names()) {
						keep, kind = keepVM, kindPort
					}
				}
				if keep == keepVM {
					if j.way == byTags {
						return fs.SkipDir
					}
					s, err := wholeDir(kind, root, path, stop, bad)
					if kind == kindMail {
						s.parts = slices.DeleteFunc(s.parts, mailLock)
					}
					if err == nil && len(s.parts) > 0 && s.allowed(j.exts) {
						sets = append(sets, s)
					}
					return cmp.Or(err, fs.SkipDir)
				}
				if keep != "" && !j.whole {
					p.skip(path, -1, -1, stWhole)
					if found.hit(&found.kept, "kept", path); len(found.keptName) < 3 {
						found.keptName = append(found.keptName, d.Name())
					}
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if j.way != byTags && inSet(strings.ToLower(filepath.Ext(path))) && !sysJunk(d.Name()) {
				if in, err := d.Info(); err == nil {
					parts = append(parts, sortPart{path: path, root: root, d: d, in: in})
					return nil
				}
			}
			files = append(files, todo{root, path, d})
			now.all++
			return nil
		})
		if err != nil {
			return nil, found, err
		}
	}
	if j.off != nil && !j.off["Archive"] && j.way != byTags { // die Teile eines Archivs
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.path
		}
		vols, taken := volSets(names)
		for _, at := range vols {
			s := &sortSet{kind: "Archive"}
			for _, i := range at {
				f := files[i]
				in, err := f.d.Info()
				if err != nil {
					bad(f.path)
					continue
				}
				s.name, _ = volName(f.d.Name())
				s.parts = append(s.parts, sortPart{path: f.path, root: f.root, d: f.d, in: in, to: f.d.Name()})
			}
			if len(s.parts) > 0 {
				sets = append(sets, s)
			}
		}
		if len(taken) > 0 {
			rest := files[:0]
			for i, f := range files {
				if !taken[i] {
					rest = append(rest, f)
				}
			}
			files = rest
			now.all = len(files)
		}
	}
	if j.series && j.way == byKind && !j.off["Videos"] {
		var l, have []string
		for _, f := range files {
			if rel := relOf(f.root, f.path); isVideo(f.path) && sortKindPC(rel) == "Videos" && extAllowed(f.path, j.exts) && ownVideo(rel) {
				l = append(l, f.path)
			}
		}
		if len(l) > 0 {
			d, _ := rdDir(j.seriesRoot())
			for _, e := range d {
				if e.IsDir() {
					have = append(have, e.Name())
				}
			}
		}
		series = findSeries(l, have)
	}
	if j.only != "" {
		rest := files[:0]
		for _, f := range files {
			rel := relOf(f.root, f.path)
			if kind := sortKindPC(rel); j.only == onlyPics || j.only == onlyDocs {
				if kind == j.only || j.only == onlyDocs && kind == pdfDir {
					rest = append(rest, f)
				}
			} else if !isVideo(f.path) || kind != "Videos" {
				continue
			} else if j.only == onlyVideos || j.only == onlySeries && series[f.path] != "" || j.only == onlyFilms && series[f.path] == "" && ownVideo(rel) && fileSize(f.d) >= filmMin {
				rest = append(rest, f)
			} else {
				p.skip(f.path, fileSize(f.d), -1, stNoShow)
			}
		}
		files = rest
		now.all = len(files)
	}
	now.start = time.Now()
	for i, f := range files {
		if stop() {
			return nil, found, errCancelled
		}
		now.n = i
		tell(filepath.Dir(f.path))
		if err := add(f.root, f.path, f.d, ""); err != nil {
			return nil, found, err
		}
		files[i] = todo{}
	}
	if len(parts)+len(sets) == 0 {
		return p, found, nil
	}
	show("Archive, Images und ganze Ordner ...")
	made, extra := makeSets(parts)
	if len(extra) > 0 { // Tonspuren aus einem CUE-Blatt gehören zum Image, nicht zur Musik
		pull := map[string]bool{}
		for f, s := range extra {
			if in, err := rdLstat(f); err == nil && in.Mode().IsRegular() {
				s.parts = append(s.parts, sortPart{path: f, root: s.parts[0].root, d: fs.FileInfoToDirEntry(in), in: in, to: filepath.Base(f)})
				pull[strings.ToLower(f)] = true
			}
		}
		p.files = slices.DeleteFunc(p.files, func(f fileItem) bool {
			out := pull[strings.ToLower(f.src)]
			if out {
				delete(j.taken, strings.ToLower(f.dst))
				p.bytes -= f.size
			}
			return out
		})
	}
	for _, s := range append(sets, made...) {
		if !s.whole && (len(s.parts) == 1 || s.kind == "") {
			for _, x := range s.parts {
				if s.kind != "" && !s.allowed(j.exts) {
					continue
				}
				kind := s.kind
				if kind == "" && biosImage(x.path, x.in.Size()) {
					kind = kindFirm
				}
				if err := add(x.root, x.path, x.d, kind); err != nil {
					return nil, found, err
				}
			}
			continue
		}
		if !s.allowed(j.exts) || j.off[s.kind] {
			for _, x := range s.parts {
				found.skipKind(s.kind, x.path)
				p.skip(x.path, x.in.Size(), -1, stOff)
			}
			continue
		}
		m := s.main()
		ctx := sortCtx{mtime: m.in.ModTime(), base: s.name, kind: s.kind}
		if j.way == byKind {
			ctx.mtime = sortDate(m.path, m.in.ModTime(), begun)
			ctx.top, ctx.sub, _ = j.group(relOf(m.root, m.path), m.path, s.kind, m.in.Size())
		}
		dir, noDate := place(ctx, j.levels)
		if s.whole && s.kind != kindVM || slices.Contains(sortByName, s.kind) { // die sucht man nach Namen, nicht nach Jahr
			dir, noDate = filepath.Join(j.target, s.kind, s.sub), false
		}
		look := func(x sortPart, dst string) (int, error) {
			if samePath(x.path, dst) {
				return setHere, nil
			}
			there, size := dst, int64(-1)
			if o, ok := j.taken[strings.ToLower(dst)]; ok {
				if there, size = o.src, o.size; samePath(there, x.path) { // doppelt ausgewählt
					return setTwin, nil
				}
			} else if st, err := rdLstat(dst); err == nil {
				if st.Mode().IsRegular() {
					size = st.Size()
				}
			} else if notThere(err) {
				return setFree, nil
			}
			if size == x.in.Size() {
				if s.ollama && strings.HasPrefix(filepath.Base(x.to), "sha256-") {
					return setTwin, nil // der Name ist die Prüfsumme, viele Gigabyte noch einmal zu lesen lohnt nicht
				}
				if h := sum(x.path); h != "" && h == sum(there) {
					return setTwin, nil
				}
			}
			return setClash, nil
		}
		to, what, i, err := putSet(s, dir, look, stop)
		if err != nil {
			return nil, found, err
		}
		fresh := false
		for k, x := range s.parts {
			switch what[k] {
			case setHere:
				found.hit(&found.placed, "placed", x.path)
				p.skip(x.path, x.in.Size(), -1, stPlaced)
			case setTwin:
				found.hit(&found.same, "same", x.path)
				p.skip(x.path, x.in.Size(), -1, stTwin)
			default:
				put(x.path, filepath.Join(to, x.to), x.in, nil)
				if fresh = true; noDate {
					found.hit(&found.undated, "undated", x.path)
				}
			}
		}
		if fresh {
			if found.hit(&found.sets, "sets", to); i > 1 {
				found.hit(&found.numbered, "numbered", to)
			}
		}
	}
	return p, found, nil
}

// group: die Ordner, in die eine Datei nach Größe oder Herkunft gehört. sub liegt
// in der Art, top darüber. Liegt sie schon in so einem Ordner, bleibt es dabei.
func (j *sortJob) group(rel, path, kind string, size int64) (top, sub string, small bool) {
	ext := strings.ToLower(filepath.Ext(rel))
	if j.cat == catOwn {
		if top = messengerOf(rel); top == "WhatsApp" && kind == "Audio" && strings.HasPrefix(strings.ToLower(filepath.Base(rel)), "ptt-") {
			return top, "Sprachnachrichten", false
		}
	}
	if j.small && maybeSmall(kind, ext, size) && isSmall(kind, path) {
		return top, smallDir[kind], true
	}
	if j.cat == catNone || top != "" {
		return top, "", false
	}
	for _, d := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if catKnown(kind, d) && d != catRest(kind) && d != smallDir[kind] {
			return "", d, false
		}
	}
	if maybeShot(rel, kind, ext) && isShot(path) {
		return "", catShots, false
	}
	return "", catOf(rel, kind), false
}

func parsePattern(s string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		key := strings.Trim(strings.TrimSpace(part), "{}")
		key = strings.ToLower(key)
		if token(key, sortCtx{mtime: time.Now()}) != "" || key == "mjahr" {
			out = append(out, key)
		}
	}
	return out
}

func readTags(path string) tag.Metadata {
	f, err := rdOpen(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	m, err := tag.ReadFrom(f)
	if err != nil {
		return nil
	}
	return m
}
