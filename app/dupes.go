package app

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"medusa2/tcl"
)

type dupFile struct {
	path  string
	size  int64
	mtime time.Time
	side  int // 0 = linke/aktive Spalte, 1 = rechte
}

func extAllowed(name string, exts map[string]bool) bool {
	if len(exts) == 0 {
		return true
	}
	return exts[strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))]
}

// dupeFind ist der Zusatzmodus "Datenquellen vergleichen / Duplikate finden".
func (a *app) dupeFind() {
	const title = "Duplikate finden"
	pc := func(p string) bool {
		return p != "" && p != computerPath && !isDevicePath(p) && !discView(p) && !isLocalAgg(p)
	}
	if !pc(a.p[a.act].path) {
		a.message(title, "Das geht in einem Ordner oder Laufwerk des PCs.\nBitte erst eines öffnen. Handys vorher auf den PC kopieren.")
		return
	}
	bothPossible := pc(a.p[1-a.act].path) && !samePath(a.p[0].path, a.p[1].path)
	scope := 0 // 0 aktive Spalte, 1 beide Spalten
	kind := 0
	mode := 0 // 0 manuell, 1 automatisch
	rule := 0
	custom := ""
	opt := dupeOpt{}
	fs := []field{
		{"Suchbereich", func() string {
			if scope == 1 && bothPossible {
				return "beide Spalten vergleichen"
			}
			scope = 0
			return "nur aktive Spalte"
		}, func(int) {
			if bothPossible {
				scope = 1 - scope
			}
		}, "Nur im Ordner der aktiven Spalte suchen, oder die Ordner beider Spalten miteinander vergleichen (jeweils mit Unterordnern).\n⚠ Liegt in der anderen Spalte deine Sicherung, ist dort jede Datei doppelt, und das soll so sein. Dann nur die aktive Spalte durchsuchen, sonst löschst du die Sicherung."},
		{"Dateityp", func() string { return mediaKinds[kind].name }, func(d int) { kind = (kind + d + len(mediaKinds)) % len(mediaKinds) },
			"Nur Dateien dieses Typs vergleichen. „Alle Dateien“ vergleicht jede Datei außer denen des Systems."},
		{"Eigene Endungen (optional)", func() string {
			if custom == "" {
				return "—"
			}
			return custom
		}, nil, "Erweitert: eigene Liste von Endungen, z. B. \"psd,ai,indd\". Überschreibt den Dateityp oben."},
		{"Prüfung", func() string {
			if opt.quick {
				return "Stichproben (viel schneller)"
			}
			return "ganzer Inhalt (am sichersten)"
		}, func(int) { opt.quick = !opt.quick }, "Verglichen werden nur Dateien mit genau gleicher Größe. Ganzer Inhalt: Jede davon wird komplett gelesen, bei Terabytes dauert das viele Stunden. Stichproben: Bei großen Bildern, Videos, Audios und Archiven liest Medusa nur 16 Stellen, das reicht dort praktisch immer. Alle anderen Dateien werden auch dann ganz verglichen."},
		{"Programm- und Projektordner", func() string {
			if opt.all {
				return "auch durchsuchen"
			}
			return "auslassen"
		}, func(int) { opt.all = !opt.all }, "Ordner, die zusammengehören: installierte Programme und Spiele, Programmier-Projekte, DVD- und Blu-ray-Ordner. Windows-Ordner bleiben immer außen vor.\n⚠ Programme brauchen ihre doppelten Dateien. Löschst du sie, starten die Programme vielleicht nicht mehr."},
		{"Entscheidung", func() string {
			if mode == 1 {
				return "automatisch nach Regel"
			}
			return "manuell je Fund"
		}, func(int) { mode = 1 - mode }, "Manuell: bei jedem Fund selbst wählen, welche Kopie bleibt. Automatisch: eine Regel entscheidet für alle. Vor dem Löschen fragt Medusa in beiden Fällen."},
		{"Regel (bei automatisch)", func() string { return dupRules[rule] }, func(d int) { rule = (rule + d + len(dupRules)) % len(dupRules) },
			"Welche Kopie bei „automatisch“ behalten wird. Alle anderen wandern in den Papierkorb."},
	}
	fs[2].change = func(int) {
		if v, ok := a.inputOpt("Eigene Endungen", "Endungen mit Komma trennen (leer = Dateityp verwenden):", custom, true); ok {
			custom = strings.TrimSpace(v)
		}
	}
	if !a.form(title, []string{"Sucht gleiche Dateien, auch auf ganzen Laufwerken. Gelöscht wird", "erst nach Rückfrage, und nur in den Papierkorb."}, fs, "suchen") {
		return
	}

	opt.exts = map[string]bool{}
	if custom != "" {
		for _, e := range strings.Split(custom, ",") {
			if e = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(e)), ".")); e != "" {
				opt.exts[e] = true
			}
		}
	} else {
		for _, e := range mediaKinds[kind].ext {
			opt.exts[e] = true
		}
	}

	roots := []string{a.p[a.act].path}
	if scope == 1 && bothPossible {
		roots = []string{a.p[0].path, a.p[1].path}
	}
	var sets dupeGroups
	var note dupeNote
	if err := a.busy("Suche gleiche Dateien ...", func(stop func() bool, show func(string)) (err error) {
		sets, note, err = findDupes(roots, opt, stop, show)
		return err
	}); err != nil {
		a.fault(err)
		return
	}
	if len(sets) == 0 {
		a.message(title, "Keine Duplikate gefunden."+note.text())
		return
	}
	head := fmt.Sprintf("%s Gruppen gleicher Dateien gefunden.\nDurch Entfernen der Kopien werden %s frei.%s", thousands(int64(len(sets))), human(sets.waste()), note.text())
	log := filepath.Join(appDir(), "duplikate.txt")
	os.WriteFile(log, []byte("\ufeff"+sets.report()), 0o644)
	btn := []string{"Weiter", "Liste ansehen", "Abbrechen"}
	if mode == 0 && len(sets) > 20 {
		btn = []string{"Einzeln wählen", "Liste ansehen", "Alle nach Regel", "Abbrechen"}
		head += "\n\n„Alle nach Regel“ entscheidet für alle Gruppen: " + dupRules[rule] + "."
	}
ask:
	for {
		switch n := a.choose("Duplikate gefunden", head, false, btn...); {
		case n == 1:
			a.view(log)
		case n == 0:
			break ask
		case n == 2 && len(btn) == 4:
			mode = 1
			break ask
		default:
			return
		}
	}
	if mode == 1 {
		a.dupesAuto(sets, rule)
	} else {
		a.dupesManual(sets)
	}
	a.reload()
}

type dupeOpt struct {
	exts  map[string]bool // leer = alle
	quick bool            // große Medien nur an Stichproben vergleichen
	all   bool            // auch Programm- und Projektordner
}

// dupeNote: was die Suche ausgelassen hat.
type dupeNote struct {
	files, kept, bad, links int
}

func (n dupeNote) text() (t string) {
	for _, x := range []struct {
		n    int
		text string
	}{{n.kept, "Programm-, Projekt- und DVD-Ordner ausgelassen"}, {n.links, "sind Verweise auf dieselbe Datei und belegen keinen Platz"}, {n.bad, "nicht lesbar"}} {
		if x.n > 0 {
			t += "\n" + thousands(int64(x.n)) + " " + x.text
		}
	}
	return "\n\n" + thousands(int64(n.files)) + " Dateien durchgesehen." + t
}

const (
	dupePart  = 64 << 10 // Stück am Anfang, in der Mitte und am Ende
	dupeQuick = 16 << 20 // ab hier reichen bei „Stichproben“ 16 Stellen
)

// partHash: Prüfsumme über n gleichmäßig verteilte Stücke der Datei.
func partHash(path string, size int64, n int) (string, error) {
	f, err := os.Open(lp(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, b := sha256.New(), make([]byte, dupePart)
	for i := range n {
		at := (size - dupePart) * int64(i) / int64(n-1)
		k, err := f.ReadAt(b, max(at, 0))
		if err != nil && err != io.EOF {
			return "", err
		}
		h.Write(b[:k])
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// findDupes sammelt Dateien und vergleicht nur gleich große: erst drei kleine
// Stücke, dann bei gleichen den ganzen Inhalt. Windows- und Programmordner und
// der Papierkorb bleiben außen vor. Gelesen wird Ordner für Ordner, damit der
// Lesekopf mechanischer Platten nicht springt.
func findDupes(roots []string, o dupeOpt, stop func() bool, show func(string)) (sets dupeGroups, note dupeNote, err error) {
	bySize := map[int64][]dupFile{}
	last := time.Now()
	tell := func(f func() string) {
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(f())
		}
	}
	for side, root := range roots {
		root = filepath.Clean(plainPath(root))
		wide := filepath.Dir(root) == root
		base := lp(root)
		err := filepath.WalkDir(base, func(fp string, d os.DirEntry, err error) error {
			if stop() {
				return errCancelled
			}
			p := plainPath(fp)
			if err != nil {
				note.bad++
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if fp == base {
					return nil
				}
				if mediaSkipDir(root, filepath.Dir(p), d.Name(), wide) || len(roots) > 1 && samePath(p, roots[1-side]) { // die andere Spalte liegt hierin
					return filepath.SkipDir
				}
				if k := keepDir(p); !o.all && k != "" && k != keepVM {
					note.kept++
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !extAllowed(d.Name(), o.exts) || sysJunk(d.Name()) {
				return nil
			}
			in, err := d.Info()
			if err != nil || in.Size() == 0 {
				return nil
			}
			bySize[in.Size()] = append(bySize[in.Size()], dupFile{p, in.Size(), in.ModTime(), side})
			note.files++
			tell(func() string { return thousands(int64(note.files)) + " Dateien gefunden" })
			return nil
		})
		if err != nil {
			return nil, note, err
		}
	}
	// pass bildet zu den Kandidaten Prüfsummen und lässt nur Gruppen übrig.
	pass := func(what string, in map[string][]dupFile, cost func(dupFile) int64, sum func(dupFile, func(int)) (string, error)) (map[string][]dupFile, error) {
		type cand struct {
			f   dupFile
			key string
		}
		var l []cand
		var all, done int64
		for k, g := range in {
			if len(g) > 1 {
				for _, f := range g {
					l = append(l, cand{f, k})
					all += cost(f)
				}
			}
		}
		sort.Slice(l, func(i, j int) bool { return l[i].f.path < l[j].f.path })
		out, start := map[string][]dupFile{}, time.Now()
		for _, c := range l {
			if stop() {
				return nil, errCancelled
			}
			was := done
			h, err := sum(c.f, func(n int) {
				done += int64(n)
				tell(func() string {
					t := fmt.Sprintf("%s: %s von %s", what, human(done), human(all))
					if el := time.Since(start).Seconds(); el > 5 && done > 0 {
						t += ", noch ~" + roughDur(el*float64(max(all-done, 0))/float64(done))
					}
					return t
				})
			})
			if err == errCancelled {
				return nil, err
			}
			done = was + cost(c.f)
			if err != nil {
				note.bad++
				continue
			}
			out[c.key+"-"+h] = append(out[c.key+"-"+h], c.f)
		}
		return out, nil
	}
	groups := map[string][]dupFile{}
	for n, g := range bySize {
		groups[fmt.Sprint(n)] = g
	}
	clear(bySize)
	few := func(f dupFile) bool { // Stichproben genügen
		k := sortKind(f.path)
		return o.quick && f.size >= dupeQuick && k != sortOther && k != "Programmieren & KI" && k != "Dokumente"
	}
	if groups, err = pass("Vorauswahl", groups, func(f dupFile) int64 { return min(f.size, 3*dupePart) }, func(f dupFile, tick func(int)) (string, error) {
		if f.size <= 3*dupePart { // wird gleich ganz verglichen
			return "", nil
		}
		h, err := partHash(f.path, f.size, 3)
		tick(3 * dupePart)
		return h, err
	}); err != nil {
		return nil, note, err
	}
	if groups, err = pass("Inhalt", groups, func(f dupFile) int64 {
		if few(f) {
			return 16 * dupePart
		}
		return f.size
	}, func(f dupFile, tick func(int)) (string, error) {
		if few(f) {
			h, err := partHash(f.path, f.size, 16)
			tick(16 * dupePart)
			return h, err
		}
		return hashStop(f.path, stop, tick)
	}); err != nil {
		return nil, note, err
	}
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		sort.Slice(g, func(i, j int) bool { return g[i].path < g[j].path })
		var real []dupFile // zwei Namen für dieselbe Datei sind kein Duplikat
		var seen []os.FileInfo
		for _, f := range g {
			st, err := os.Stat(lp(f.path))
			if err != nil {
				continue
			}
			if slices.ContainsFunc(seen, func(o os.FileInfo) bool { return os.SameFile(o, st) }) {
				note.links++
				continue
			}
			seen, real = append(seen, st), append(real, f)
		}
		if len(real) > 1 {
			sets = append(sets, real)
		}
	}
	sort.Slice(sets, func(i, j int) bool {
		if a, b := sets[i][0].size, sets[j][0].size; a != b {
			return a > b
		}
		return sets[i][0].path < sets[j][0].path
	})
	return sets, note, nil
}

func hashStop(path string, stop func() bool, tick func(int)) (string, error) {
	f, err := os.Open(lp(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, b := sha256.New(), make([]byte, 4<<20)
	for {
		if stop() {
			return "", errCancelled
		}
		n, err := f.Read(b)
		h.Write(b[:n])
		tick(n)
		if err == io.EOF {
			return fmt.Sprintf("%x", h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

func (s dupeGroups) waste() (n int64) {
	for _, g := range s {
		n += g[0].size * int64(len(g)-1)
	}
	return n
}

// report: alle Gruppen als Text.
func (s dupeGroups) report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Gleiche Dateien: %d Gruppen, die Kopien belegen %s\r\n", len(s), human(s.waste()))
	for _, g := range s {
		fmt.Fprintf(&b, "\r\n%d-mal, je %s\r\n", len(g), human(g[0].size))
		for _, f := range g {
			fmt.Fprintf(&b, "   %s   %s\r\n", f.mtime.Format("02.01.2006 15:04"), f.path)
		}
	}
	return b.String()
}

type dupeGroups [][]dupFile

func hashFile(path string) (string, error) {
	f, err := rdOpen(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, struct{ io.Reader }{f}, make([]byte, 1<<20)); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

var dupRules = []string{"neueste behalten", "älteste behalten", "in linker Spalte behalten",
	"in rechter Spalte behalten", "kürzesten Pfad behalten"}

// keeperByRule bestimmt, welche Datei einer Gruppe bleibt.
func keeperByRule(g []dupFile, rule int) int {
	best := 0
	for i := 1; i < len(g); i++ {
		switch rule {
		case 0:
			if g[i].mtime.After(g[best].mtime) {
				best = i
			}
		case 1:
			if g[i].mtime.Before(g[best].mtime) {
				best = i
			}
		case 2:
			if g[i].side < g[best].side {
				best = i
			}
		case 3:
			if g[i].side > g[best].side {
				best = i
			}
		case 4:
			if len(g[i].path) < len(g[best].path) {
				best = i
			}
		}
	}
	return best
}

// dupeDel: f geht in den Papierkorb, weil keep gleich ist und bleibt.
type dupeDel struct{ f, keep dupFile }

func dropRest(g []dupFile, keep int) (del []dupeDel) {
	for i, f := range g {
		if i != keep {
			del = append(del, dupeDel{f, g[keep]})
		}
	}
	return del
}

func dupeSize(del []dupeDel) (n int64) {
	for _, d := range del {
		n += d.f.size
	}
	return n
}

const dupeBin = "\n\nPlatz ist erst frei, wenn du danach den Papierkorb leerst.\nBis dahin lässt sich alles wiederherstellen."

func (a *app) dupesAuto(sets dupeGroups, rule int) {
	var del []dupeDel
	for _, g := range sets {
		del = append(del, dropRest(g, keeperByRule(g, rule))...)
	}
	msg := fmt.Sprintf("Regel: %s\n\n%s Kopien werden in den Papierkorb verschoben (%s).\nIn jeder Gruppe bleibt genau eine Datei erhalten.%s",
		dupRules[rule], thousands(int64(len(del))), human(dupeSize(del)), dupeBin)
	if a.choose("Duplikate automatisch entfernen", msg, true, "In Papierkorb", "Abbrechen") != 0 {
		return
	}
	a.recycleList(del)
}

func (a *app) dupesManual(sets dupeGroups) {
	var del []dupeDel
	for gi, g := range sets {
		items := make([]string, len(g))
		for i, f := range g {
			items[i] = fmt.Sprintf(" %s   %s   %s", fit(tail(f.path, 60), 60), f.mtime.Format("02.01.06 15:04"), human(f.size))
		}
		title := fmt.Sprintf("Gruppe %d/%d – welche Kopie BEHALTEN?", gi+1, len(sets))
		skip := false
		n := a.list(title, "Enter = behalten (Rest löschen)   Entf = diese Gruppe überspringen   Esc = fertig",
			items, 0, func(k *tcl.EventKey, s int) bool {
				if k.Key() == tcl.KeyDelete {
					skip = true
					return true
				}
				return false
			})
		if skip {
			continue
		}
		if n < 0 {
			break // Esc: Rest überspringen, bisher Gewähltes anwenden
		}
		del = append(del, dropRest(g, n)...)
	}
	if len(del) == 0 {
		return
	}
	if a.choose("Duplikate entfernen", fmt.Sprintf("%s Kopien in den Papierkorb verschieben (%s)?%s", thousands(int64(len(del))), human(dupeSize(del)), dupeBin), true, "In Papierkorb", "Abbrechen") != 0 {
		return
	}
	a.recycleList(del)
}

func (a *app) recycleList(del []dupeDel) {
	var gone []string
	changed := 0
	err := a.busy("Verschiebe in den Papierkorb ...", func(stop func() bool, show func(string)) (err error) {
		all := make([]string, len(del))
		for i, d := range del {
			all[i] = d.f.path
		}
		if !a.deleteReady(all, stop, show) {
			return errCancelled
		}
		defer idxPatchMu.Unlock()
		gone, changed, err = recycleDupes(del, recycle, stop, show)
		return err
	})
	indexGone(gone)
	t := fmt.Sprintf("%s von %s Kopien liegen jetzt im Papierkorb.", thousands(int64(len(gone))), thousands(int64(len(del))))
	if changed > 0 {
		t += fmt.Sprintf("\n%s haben sich seit der Suche geändert und blieben liegen.", thousands(int64(changed)))
	}
	if err == errCancelled {
		t += "\nVorzeitig beendet."
	} else if err != nil {
		t += "\n\n⚠ " + err.Error()
	}
	a.message("Duplikate entfernen", t)
}

// recycleDupes löscht in kleinen Portionen. Vorher sieht sie nach, ob die Kopie
// und die, die bleiben soll, noch so sind wie bei der Suche. Scheitert eine
// Portion, geht es mit der nächsten weiter.
func recycleDupes(del []dupeDel, bin func([]string) error, stop func() bool, show func(string)) (gone []string, changed int, err error) {
	same := func(f dupFile) bool {
		st, err := os.Stat(lp(f.path))
		return err == nil && st.Size() == f.size && st.ModTime().Equal(f.mtime)
	}
	for i := 0; i < len(del); i += 100 {
		if stop() {
			return gone, changed, errCancelled
		}
		show(fmt.Sprintf("%s von %s", thousands(int64(i)), thousands(int64(len(del)))))
		var l []string
		for _, d := range del[i:min(i+100, len(del))] {
			if same(d.f) && same(d.keep) {
				l = append(l, d.f.path)
			} else {
				changed++
			}
		}
		if len(l) == 0 {
			continue
		}
		g, e := deleteChecked(l, bin)
		if len(g) == 0 && len(l) > 1 && e != nil && e != errCancelled { // eine einzige kann alle aufhalten, etwa ein zu langer Pfad
			for _, p := range l {
				if stop() {
					return gone, changed, errCancelled
				}
				x, e2 := deleteChecked([]string{p}, bin)
				if g = append(g, x...); e2 != nil {
					e = e2
				}
			}
			if len(g) == len(l) {
				e = nil
			}
		}
		gone = append(gone, g...)
		if e == errCancelled {
			return gone, changed, e
		}
		if e != nil && err == nil {
			err = e
		}
	}
	return gone, changed, err
}
