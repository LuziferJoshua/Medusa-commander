package app

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dhowden/tag"
)

var monthDE = []string{"", "01 Januar", "02 Februar", "03 März", "04 April", "05 Mai", "06 Juni",
	"07 Juli", "08 August", "09 September", "10 Oktober", "11 November", "12 Dezember"}

// sortCtx trägt die Daten, aus denen Ordnernamen gebildet werden.
type sortCtx struct {
	mtime time.Time
	meta  tag.Metadata // nil, wenn keine/keine lesbaren Tags
	base  string
	kind  string // Bilder, Videos ...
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
			return first(c.meta.Genre(), "Unbekanntes Genre")
		}
		return "Unbekanntes Genre"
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
		"Gilt, wenn am Ziel schon eine Datei mit diesem Namen, aber anderem Inhalt liegt. Gleicher Inhalt kommt nie doppelt. Heißen zwei neue Dateien gleich, wird immer nummeriert, damit keine verloren geht."}
}

// newerThan: Sekundengenau, manche Laufwerke runden auf 2 s.
func newerThan(a, b time.Time) bool { return a.Sub(b) > 2*time.Second }

// sortChoice: die Auswahl im Fenster. Sie bleibt gemerkt, damit mehrere Quellen
// nacheinander gleich einsortiert werden. „Verschieben“ gehört nicht dazu.
type sortChoice struct {
	Way, Preset, Music int // Music: 0 = wie alles andere, sonst musicPresets[Music-1]
	Other              bool
	Custom             string
}

func (c *sortChoice) check() {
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
	move   bool
	same   int                 // sameNumber ...
	music  []string            // eigene Ebenen für Musik mit Tags (nur byKind)
	taken  map[string]fileItem // Zielpfad (klein) → was dorthin kommt, auch aus wartenden Aufträgen
}

// sortFound: was die Suche außer dem Plan ergab.
type sortFound struct {
	placed   int // liegen schon richtig
	same     int // gleicher Inhalt ist am Ziel schon da
	numbered int // gleicher Name, anderer Inhalt
	kept     int // gleicher Name, die vorhandene bleibt
	over     int // überschreibt die vorhandene
	undated  int
	other    int // unbekannte Art, bleibt liegen
	problems []string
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
	if other != "" && other != computerPath && !isDevicePath(other) && !discView(other) && !isLocalAgg(other) {
		ok := true
		for _, s := range src {
			ok = ok && !samePath(other, s.path) && !isInside(other, s.path)
		}
		if ok {
			return other
		}
	}
	d := src[0].path
	if st, err := os.Stat(lp(d)); err != nil || !st.IsDir() {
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
	case discView(first):
		a.message(title, "Ein CD-/DVD-Image kann nur gelesen werden.\nDateien bitte erst mit F5 herauskopieren.")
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
	job := sortJob{target: sortTarget(src, other), same: a.cfg.SortSame}
	c, kind := a.cfg.SortLast, 0
	if !a.cfg.SortYear { // „Art / Jahr“ steht jetzt an erster Stelle
		if a.cfg.SortYear = true; c.Way == byKind && c.Preset == 1 {
			c.Preset = 0
		}
	}
	c.check()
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
		{"Dateityp", func() string { return mediaKinds[kind].name }, func(d int) { kind = (kind + d + len(mediaKinds)) % len(mediaKinds) },
			"Nur Dateien dieses Typs einsortieren. Bei Musik-Tags sind es immer Audiodateien."},
		{"Unbekannte Dateien", func() string {
			if c.Other {
				return "in den Ordner „" + sortOther + "“"
			}
			return "liegen lassen"
		}, func(int) { c.Other = !c.Other }, "Dateiarten, die Medusa nicht zuordnen kann, etwa Programme und ihre Bestandteile. Gilt für „Art und Aufnahmedatum“."},
		sameField(&job.same),
		{"Aktion", func() string {
			if job.move {
				return "verschieben"
			}
			return "kopieren (Original bleibt)"
		}, func(int) { job.move = !job.move }, "Kopieren legt eine geordnete Kopie an. Verschieben räumt die Originale um. Auf demselben Laufwerk geht das schnell, weil nichts kopiert wird. Ordner mit Programmen oder Projekten bitte nicht verschieben."},
	}
	what := "\"" + tail(first, 34) + "\""
	if len(src) > 1 {
		what = fmt.Sprintf("%d Einträge aus \"%s\"", len(src), tail(filepath.Dir(first), 34))
	}
	info := []string{"Sortiert " + what + " samt Unterordnern.",
		"Gleicher Inhalt kommt nur einmal ans Ziel.",
		"Windows- und Programmordner bleiben unberührt."}
	for {
		if !a.form(title, info, fs, "weiter") {
			return
		}
		switch {
		case isDevicePath(job.target) || discView(job.target) || isLocalAgg(job.target) || job.target == computerPath:
			a.message(title, "Das Ziel muss ein Ordner auf einem Laufwerk des PCs sein.")
			continue
		case job.move && slices.ContainsFunc(src, func(s source) bool { return winRoot(s.path) }):
			a.message(title, "Von diesem Laufwerk startet Windows. Hier wird nur kopiert,\nnicht verschoben. Einzelne Ordner darauf gehen.")
			job.move = false
			continue
		case job.move && a.copying():
			a.message(title, "Es läuft noch ein Kopiervorgang. Verschieben geht erst danach.")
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
	if a.cfg.SortSame != job.same {
		a.cfg.SortSame = job.same
		a.cfg.save()
	}
	if a.cfg.SortLast != c {
		a.cfg.SortLast = c
		a.cfg.save()
	}
	job.way, job.other = c.Way, c.Other
	if c.Way == byKind && c.Music > 0 && c.Custom == "" {
		job.music = musicPresets[c.Music-1].levels
	}
	job.taken = a.sortPending()
	job.src, job.exts = src, map[string]bool{}
	if job.way != byTags {
		for _, e := range mediaKinds[kind].ext {
			job.exts[e] = true
		}
	}
	var p *plan
	var found sortFound
	if err := a.busy("Dateien werden gelesen", func(stop func() bool, show func(string)) (err error) {
		p, found, err = job.plan(stop, show)
		return err
	}); err != nil {
		a.fault(err)
		return
	}
	if len(p.files) == 0 {
		a.message(title, "Nichts einzusortieren."+found.text())
		return
	}
	var ex []string
	for _, f := range p.files[:min(len(p.files), 5)] {
		rel, _ := filepath.Rel(job.target, f.dst)
		ex = append(ex, strings.TrimRight(fit(filepath.Base(f.src), 24), " ")+"  →  "+tail(filepath.Dir(rel), 36))
	}
	near := job.move && sameVolume(p, job.target)
	verb := "Sortieren (kopieren)"
	msg := fmt.Sprintf("%s Dateien, %s\nZiel: %s\n\nBeispiele:\n%s%s", thousands(int64(len(p.files))), human(p.bytes), tail(job.target, 56), strings.Join(ex, "\n"), found.text())
	if job.move {
		verb = "Sortieren (verschieben)"
	}
	if free, total := freeSpace(nearest(job.target)); !near && total > 0 && p.bytes > free {
		msg += fmt.Sprintf("\n\n⚠ Nur %s frei. Der Platz reicht nicht!", human(free))
	}
	if a.choose(verb, msg, false, "START", "Abbrechen") != 0 {
		return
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
		a.message(title, t)
		return
	}
	o, _ := a.cfg.suggest(inspectDisk(first), inspectDisk(nearest(job.target)), p)
	o.Move = job.move
	a.enqueue(&task{verb: "Sortieren", label: shorten(filepath.Base(first), 40), plan: p, opt: o, dst: job.target, src: src, sorted: job.taken})
	a.reload()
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
		if !strings.EqualFold(filepath.VolumeName(f.src), filepath.VolumeName(target)) {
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
	for i, f := range p.files {
		if stop() {
			err = errCancelled
			break
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("%s von %s ...", thousands(int64(i)), thousands(int64(len(p.files)))))
		}
		e := os.MkdirAll(lp(filepath.Dir(f.dst)), 0o777)
		if e == nil {
			if _, x := os.Lstat(lp(f.dst)); f.conflict && x == nil {
				e = replaceFile(f.src, f.dst)
			} else if !os.IsNotExist(x) {
				e = os.ErrExist
			} else {
				e = os.Rename(lp(f.src), lp(f.dst))
			}
		}
		if e != nil {
			devLog("Sortieren: %s: %v", f.src, e)
			left = append(left, tail(f.src, 60))
			continue
		}
		done++
		from[filepath.Dir(f.src)] = true
	}
	for d := range from {
		for slices.ContainsFunc(src, func(s source) bool { return isInside(d, s.path) }) && os.Remove(lp(d)) == nil { // geht nur, wenn er leer ist
			d = filepath.Dir(d)
		}
	}
	return done, left, err
}

func (f *sortFound) text() string {
	t := ""
	for _, x := range []struct {
		n    int
		text string
	}{{f.placed, "liegen schon richtig"}, {f.same, "mit gleichem Inhalt gibt es am Ziel schon, sie bleiben liegen"},
		{f.numbered, "mit gleichem Namen, aber anderem Inhalt werden nummeriert"},
		{f.kept, "mit gleichem Namen gibt es am Ziel schon, die vorhandenen bleiben"},
		{f.over, "ersetzen eine vorhandene Datei (wird überschrieben)"},
		{f.undated, "ohne Datum kommen in „" + sortNoDate + "“"}, {f.other, "unbekannter Art (bleiben liegen)"},
		{len(f.problems), "Ordner oder Dateien waren nicht lesbar"}} {
		if x.n > 0 {
			t += "\n" + thousands(int64(x.n)) + " " + x.text
		}
	}
	if t != "" {
		t = "\n" + t
	}
	return t
}

// plan liest die Quellen und bestimmt für jede Datei ihren Platz.
func (j *sortJob) plan(stop func() bool, show func(string)) (*plan, sortFound, error) {
	p := &plan{}
	var found sortFound
	now := time.Now()
	if j.taken == nil {
		j.taken = map[string]fileItem{}
	}
	sums := map[string]string{}
	sum := func(path string) string {
		h, ok := sums[path]
		if !ok {
			show("vergleiche Inhalt: " + fit(filepath.Base(path), 40))
			h, _ = hashFile(path)
			sums[path] = h
		}
		return h
	}
	n, last := 0, now
	put := func(path, dst string, in fs.FileInfo, over bool) {
		it := fileItem{src: path, dst: dst, size: in.Size(), mtime: in.ModTime(), conflict: over}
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
	add := func(root, path string, d fs.DirEntry) error {
		name := d.Name()
		low := strings.ToLower(name)
		ext := strings.TrimPrefix(filepath.Ext(low), ".")
		if sysFile(name, false) || low == "thumbs.db" || low == "desktop.ini" || strings.HasSuffix(low, tmpSuffix) {
			return nil
		}
		if j.way == byTags && !audioExt[ext] || j.way != byTags && !extAllowed(name, j.exts) {
			return nil
		}
		in, err := d.Info()
		if err != nil {
			found.problems = append(found.problems, path)
			return nil
		}
		ctx := sortCtx{mtime: in.ModTime(), base: name}
		if n++; time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("%s Dateien", thousands(int64(n))))
		}
		rel, err := filepath.Rel(filepath.Dir(root), path) // mit dem Namen der Quelle: „Stickers“ zählt
		if err != nil {
			rel = name
		}
		ctx.kind = sortKind(rel)
		if ctx.kind == sortOther && j.way == byKind && !j.other {
			found.other++
			return nil
		}
		switch j.way {
		case byKind:
			ctx.mtime = sortDate(path, in.ModTime(), now)
		case byTags:
			ctx.meta = readTags(path)
		}
		levels := j.levels
		if len(j.music) > 0 && ctx.kind == "Audio" {
			if m := readTags(path); m != nil && m.Genre()+m.Artist()+m.Album() != "" {
				ctx.meta, levels = m, append([]string{"art"}, j.music...)
			}
		}
		dir, noDate := j.target, false
		for _, lv := range levels {
			if ctx.mtime.IsZero() && dateTokens[lv] {
				if !noDate {
					dir, noDate = filepath.Join(dir, sortNoDate), true
				}
				continue
			}
			dir = filepath.Join(dir, sanitizeName(token(lv, ctx)))
		}
		x := filepath.Ext(name)
		for i := 1; ; i++ {
			dst := filepath.Join(dir, name)
			if i > 1 {
				dst = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, x), i, x))
			}
			if samePath(path, dst) {
				found.placed++
				return nil
			}
			key := strings.ToLower(dst)
			there, size := dst, int64(-1)
			var old fs.FileInfo // liegt schon am Ziel
			if o, ok := j.taken[key]; ok {
				there, size = o.src, o.size
			} else if st, err := os.Lstat(lp(dst)); err == nil {
				if st.Mode().IsRegular() {
					size, old = st.Size(), st
				}
			} else if os.IsNotExist(err) {
				put(path, dst, in, false)
				if i > 1 {
					found.numbered++
				}
				if noDate {
					found.undated++
				}
				return nil
			} else {
				found.problems = append(found.problems, path)
				return nil
			}
			if samePath(there, path) { // dieselbe Datei doppelt ausgewählt
				return nil
			}
			if size == in.Size() {
				if h := sum(path); h != "" && h == sum(there) {
					found.same++
					return nil
				}
			}
			if i == 1 && old != nil && j.same != sameNumber && !inSrc(dst) {
				if j.same == sameOver || j.same == sameNewer && newerThan(in.ModTime(), old.ModTime()) {
					put(path, dst, in, true)
					found.over++
				} else {
					found.kept++
				}
				return nil
			}
			if stop() {
				return errCancelled
			}
		}
	}
	for _, s := range j.src {
		root := filepath.Clean(s.path)
		wide := filepath.Dir(root) == root
		base := lp(root)
		err := filepath.WalkDir(base, func(fp string, d fs.DirEntry, err error) error {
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
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if fp != base && (mediaSkipDir(root, filepath.Dir(path), d.Name(), wide) || strings.HasPrefix(d.Name(), "~medusa-") ||
					samePath(path, j.target)) { // was schon im Ziel liegt, ist sortiert
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			return add(root, path, d)
		})
		if err != nil {
			return nil, found, err
		}
	}
	return p, found, nil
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
	f, err := os.Open(lp(path))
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
