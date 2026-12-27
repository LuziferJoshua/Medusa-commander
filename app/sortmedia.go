package app

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// „Nur Medien“ mit „Dateien sortieren“: Am Ziel liegen nur Art/Jahr (auf Wunsch /Monat), keine
// Ordner vom Handy. Jede Datei wird gleich an ihren Platz kopiert (sortdirect.go).
// stage gibt es auf der Platte nicht: Der Pfad darunter ist nur die Kennung einer
// Datei. Ältere Versionen haben dort gesammelt und danach einsortiert (run).
//
// Gibt es einen Namen in seinem Ordner schon, entscheidet der Hash: gleich = die
// zweite entfällt, verschieden = „Name (2)“, „Name (3)“ ... oder was in rule steht.
//
// Eine Liste in den Programmdaten merkt sich, was wohin kam. Beim nächsten Mal
// wird es nicht noch einmal vom Handy geholt. Geht sie verloren, wird nur mehr
// kopiert: Am Hash fällt auf, was schon da ist.

const (
	sortNoDate = "Ohne Datum"
	sortOther  = "Sonstiges"
	sortApps   = "Android-Programme"
	sortGone   = "-" // Systemdatei, nicht aufgehoben
	sortKept   = "=" // die vorhandene Datei gleichen Namens blieb
)

type sortEntry struct {
	size int64
	to   string // ab dst, sortGone = weggelassen
}

type sorter struct {
	dev        string // Kennung des Handys
	dst, stage string
	list       string // Datei mit der Liste
	since      time.Time
	old        map[string]sortEntry // Pfad ab stage → Ziel
	deep       int                  // im Jahr noch Ordner je Monat (1) und Tag (2), -1 = auch kein Jahr
	cat        bool                 // zwischen Art und Jahr noch die Medienkategorie
	flat       bool                 // früher anders Geordnetes zuerst umziehen
	rule       int                  // gleicher Name, anderer Inhalt: sameNumber ...
	owner      map[string]string    // Ziel (klein) → Pfad ab stage: von dieser Datei stammt es
	aims       map[string]string    // Pfad ab stage → Platz ab dst in diesem Vorgang, "" = bleibt weg
	first      map[string]string    // Platz zum Schluss prüfen: Name, wenn er frei wäre
	loose      map[string]sortLoose // angekommen, Platz noch zu prüfen
	fin        map[string]bool
	used       map[string]bool // Ordner ab dst
	log        *os.File

	moved, same, again, undated, dropped, kept, over, renamed int
	left                                                      []string // ließ sich nicht einsortieren
	by                                                        map[string]int
	ch                                                        idxChange
}

func newSorter(dst, dev string) *sorter {
	k := fmt.Sprintf("%x", sha256.Sum256([]byte(dev)))
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(dev+"\n"+strings.ToLower(filepath.Clean(dst)))))
	return &sorter{dst: dst, dev: dev, stage: filepath.Join(dst, "~medusa-"+k[:4]), list: filepath.Join(appDir(), "sortiert-"+id[:12]+".txt"),
		since: time.Now(), old: map[string]sortEntry{}, by: map[string]int{}, owner: map[string]string{}, aims: map[string]string{},
		first: map[string]string{}, loose: map[string]sortLoose{}, fin: map[string]bool{}, used: map[string]bool{}}
}

// load liest die Liste. Nur was noch unverändert am Ziel liegt, zählt.
func (s *sorter) load() {
	since := time.Time{}
	if f, err := os.Open(s.list); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			l := strings.Split(sc.Text(), "\t")
			switch {
			case len(l) == 2 && l[0] == "B": // Beginn eines Vorgangs
				if n, e := strconv.ParseInt(l[1], 10, 64); e == nil {
					since = time.Unix(n, 0)
				}
			case len(l) == 3 || len(l) == 4:
				if n, e := strconv.ParseInt(l[1], 10, 64); e == nil {
					s.old[l[0]] = sortEntry{n, l[2]}
					if delete(s.loose, l[0]); len(l) == 4 {
						s.loose[l[0]] = sortLoose{n, l[3]}
					}
				}
			}
		}
		f.Close()
	}
	for rel, e := range s.old { // damals behalten, jetzt gilt eine andere Regel
		if e.to == sortKept && s.rule != sameKeep && s.rule != sameNewer {
			delete(s.old, rel)
		}
	}
	dirs := map[string]map[string]int64{} // jeden Ordner einmal lesen statt jede Datei einzeln
	for rel, e := range s.old {
		if e.to == sortGone || e.to == sortKept {
			continue
		}
		d, name := filepath.Split(e.to)
		m, ok := dirs[d]
		if !ok {
			m = map[string]int64{}
			l, _ := os.ReadDir(lp(filepath.Join(s.dst, d)))
			for _, x := range l {
				if i, err := x.Info(); err == nil && i.Mode().IsRegular() {
					m[x.Name()] = i.Size()
				}
			}
			dirs[d] = m
		}
		if n, ok := m[name]; !ok || n != e.size {
			delete(s.old, rel)
			delete(s.loose, rel)
		}
	}
	for rel, e := range s.old {
		if e.to != sortGone && e.to != sortKept {
			s.owner[strings.ToLower(e.to)] = rel
			if _, ok := s.loose[rel]; !ok && safeFile(filepath.Base(e.to)) != filepath.Base(e.to) { // von früher, Name noch zu verbessern
				s.loose[rel] = sortLoose{e.size, filepath.Base(e.to)}
			}
		}
	}
	for rel, e := range maps.Clone(s.old) { // frühere Kennung mit Punkt am Ende
		if r := safeRel(rel); r != rel {
			if _, ok := s.old[r]; !ok {
				s.old[r] = e
			}
		}
	}
	if (exists(s.stage) || len(s.loose) > 0) && !since.IsZero() {
		s.since = since // von damals ist noch etwas zu prüfen
	} else {
		s.note("B\t" + strconv.FormatInt(s.since.Unix(), 10))
	}
}

func (s *sorter) note(line string) {
	if s.log == nil {
		f, err := os.OpenFile(s.list, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		s.log = f
	}
	s.log.WriteString(line + "\n")
}

func (s *sorter) close() {
	if s.log != nil {
		s.log.Close()
		s.log = nil
	}
}

func (s *sorter) rel(p string) string {
	if r, err := filepath.Rel(s.stage, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	if r, err := filepath.Rel(s.dst, p); err == nil && !strings.HasPrefix(r, "..") {
		if id, ok := s.owner[strings.ToLower(r)]; ok {
			return id
		}
	}
	return p
}

// has: Diese Datei wurde schon früher einsortiert, in derselben Größe.
func (s *sorter) has(local string, size int64) bool {
	if s == nil {
		return false
	}
	e, ok := s.old[s.rel(local)]
	return ok && e.size == size
}

// tell meldet der MTP-Kopie, was sie nicht mehr holen muss. Die Größe am Handy
// ist dort nicht bekannt. Bei dem, was sich unter gleichem Namen ändern kann
// (Dokumente, Chat-Sicherungen), fragt das Skript deshalb danach (lines, „W“).
func (s *sorter) tell(r *mtpRun) {
	if s == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for rel, e := range s.old {
		if e.to == sortGone || e.to == sortKept {
			s.aims[rel] = ""
			continue
		}
		if !fixedKind(rel) {
			continue
		}
		p := filepath.Join(s.dst, e.to)
		s.aims[rel], s.fin[rel] = e.to, true
		if _, twice := r.known[p]; !twice {
			r.known[p] = e.size
			r.had++
			r.hadBytes += e.size
			r.done += e.size
		}
	}
}

// sortKind: Ordner der ersten Ebene für die Datei rel.
func sortKind(rel string) string {
	ext := strings.ToLower(filepath.Ext(rel))
	switch {
	case strings.HasPrefix(ext, ".crypt"):
		return "Chat-Sicherungen"
	case ext == ".vcf" || ext == ".vcard" || ext == ".ics":
		return "Kontakte"
	case ext == ".webp" && strings.Contains(strings.ToLower(filepath.Dir(rel)), "sticker"):
		return "Sticker"
	case appExt[ext]:
		return sortApps
	}
	for _, h := range mediaHomes {
		if mediaExt(h.id)[ext] {
			return h.dir
		}
	}
	return sortOther
}

// appExt: Installationsdateien für Android, auch geteilte und solche aus App-Läden.
var appExt = setOf(".apk", ".apks", ".apkm", ".xapk", ".aab", ".obb")

// sortJunk: Merkdateien von Android und Windows, kein Inhalt.
func sortJunk(name string) bool {
	l := strings.ToLower(name)
	return phoneSys(name, false) || l == "thumbs.db" || l == "desktop.ini"
}

// sortDate: Aufnahmedatum. Erst der Name, dann was in der Datei steht, zuletzt
// das Änderungsdatum. Gibt das Handy keines heraus, trägt die Kopie die Uhrzeit
// des Kopierens (nach since): Das ist dann keines.
func sortDate(path string, mtime, since time.Time) time.Time {
	ok, name := sortDateOK, filepath.Base(path)
	if t := nameTime(name); !t.IsZero() {
		return t
	}
	var t time.Time
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		t = exifDate(path)
	case ".mp4", ".m4v", ".mov", ".3gp":
		t = mp4Date(path)
	}
	if ok(t) {
		return t
	}
	if ok(mtime) && mtime.Before(since.Add(-2*time.Second)) {
		return mtime
	}
	return time.Time{}
}

// exifDate: Aufnahmezeit aus einem JPEG, sonst leer.
func exifDate(path string) (t time.Time) {
	if b := exifPart(path); b != nil {
		return tiffDate(b)
	}
	return t
}

// exifPart: die Angaben zur Aufnahme in einem JPEG, nil = keine.
func exifPart(path string) []byte {
	f, err := os.Open(lp(path))
	if err != nil {
		return nil
	}
	defer f.Close()
	b := make([]byte, 128<<10)
	n, _ := io.ReadFull(f, b)
	b = b[:n]
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return nil
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xFF && b[i+1] != 0xDA; {
		size := int(b[i+2])<<8 | int(b[i+3])
		if seg := b[i+4 : min(max(i+2+size, i+4), len(b))]; b[i+1] == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return seg[6:]
		}
		i += 2 + max(size, 2)
	}
	return nil
}

func tiffDate(b []byte) (t time.Time) {
	var o binary.ByteOrder = binary.LittleEndian
	if string(b[:2]) == "MM" {
		o = binary.BigEndian
	}
	find := func(at uint32, tag uint16) (val uint32, ok bool) {
		p := int(at)
		if at > 1<<20 || p+2 > len(b) {
			return 0, false
		}
		for i := range int(o.Uint16(b[p:])) {
			e := p + 2 + 12*i
			if e+12 > len(b) {
				return 0, false
			}
			if o.Uint16(b[e:]) == tag {
				return o.Uint32(b[e+8:]), true
			}
		}
		return 0, false
	}
	read := func(ifd uint32, tag uint16) time.Time {
		v, ok := find(ifd, tag)
		if !ok || v > 1<<20 || int(v)+19 > len(b) {
			return time.Time{}
		}
		x, _ := time.ParseInLocation("2006:01:02 15:04:05", string(b[v:v+19]), time.Local)
		return x
	}
	first := o.Uint32(b[4:])
	if sub, ok := find(first, 0x8769); ok {
		t = read(sub, 0x9003) // Aufnahme
	}
	if t.IsZero() {
		t = read(first, 0x0132)
	}
	return t
}

// mp4Date: Aufnahmezeit aus dem Kopf eines MP4-Films.
func mp4Date(path string) (t time.Time) {
	f, err := os.Open(lp(path))
	if err != nil {
		return t
	}
	defer f.Close()
	h := make([]byte, 16)
	at := int64(0)
	for range 200 { // so viele Blöcke hat kein Film auf oberster Ebene
		if _, e := f.ReadAt(h, at); e != nil {
			return t
		}
		size, head := int64(binary.BigEndian.Uint32(h)), int64(8)
		if size == 1 {
			size, head = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		switch string(h[4:8]) {
		case "moov":
			at += head
			continue
		case "mvhd":
			if _, e := f.ReadAt(h, at+head); e != nil {
				return t
			}
			sec := int64(binary.BigEndian.Uint32(h[4:]))
			if h[0] == 1 {
				sec = int64(binary.BigEndian.Uint64(h[4:]))
			}
			if sec > 0 && sec < 1<<33 {
				t = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second).Local()
			}
			return t
		}
		if size < head {
			return t
		}
		at += size
	}
	return t
}

// place legt from als name in den Ordner dir (ab dst). to: wo sie jetzt liegt.
func (s *sorter) place(from, dir, name string, size int64, mtime time.Time) (to string, err error) {
	if err = os.MkdirAll(lp(filepath.Join(s.dst, dir)), 0o777); err != nil {
		return "", err
	}
	x := filepath.Ext(name)
	sum := ""
	for n := 1; ; n++ {
		to = filepath.Join(dir, name)
		if n > 1 {
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, x), n, x))
		}
		if strings.EqualFold(filepath.Join(s.dst, to), from) { // liegt schon richtig
			s.moved++
			if n > 1 {
				s.again++
			}
			return to, nil
		}
		st, e := os.Lstat(lp(filepath.Join(s.dst, to)))
		if os.IsNotExist(e) {
			for i := 0; ; i++ { // ein Virenscanner hält sie vielleicht noch kurz fest
				if err = os.Rename(lp(from), lp(filepath.Join(s.dst, to))); err == nil || i == 5 {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if err == nil {
				s.moved++
				if n > 1 {
					s.again++
				}
			}
			return to, err
		}
		if e != nil {
			return "", e
		}
		if !st.Mode().IsRegular() {
			continue
		}
		if st.Size() == size {
			if sum == "" {
				if sum, err = hashFile(from); err != nil {
					return "", err
				}
			}
			if h, e := hashFile(filepath.Join(s.dst, to)); e == nil && h == sum {
				if err = os.Remove(lp(from)); err == nil {
					s.same++
				}
				return to, err
			}
		}
		if _, ours := s.owner[strings.ToLower(to)]; !ours && fixedKind(to) && torn(filepath.Join(s.dst, to), from) {
			if err = replaceFile(from, filepath.Join(s.dst, to)); err == nil {
				s.moved++
			}
			return to, err
		}
		if n > 1 || s.rule == sameNumber {
			continue
		}
		if o, ok := s.owner[strings.ToLower(to)]; ok && o != s.rel(from) {
			continue // eine andere Datei vom Handy, die nur gleich heißt
		}
		if s.rule == sameNewer && !mtime.Before(s.since.Add(-2*time.Second)) {
			continue // das Handy nannte kein Datum: welche neuer ist, weiß niemand
		}
		if s.rule == sameOver || s.rule == sameNewer && newerThan(mtime, st.ModTime()) {
			if err = replaceFile(from, filepath.Join(s.dst, to)); err == nil {
				s.moved++
				s.over++
			}
			return to, err
		}
		if err = os.Remove(lp(from)); err == nil {
			s.kept++
		}
		return sortKept, err
	}
}

// run sortiert ein, was in want steht und vollständig ist. all: auch den Rest
// im Sammelordner (von einem früheren Vorgang), außer skip.
func (s *sorter) run(want map[string]int64, skip []string, all bool, stop func() bool, show func(string)) error {
	files := map[string]int64{}
	for p, n := range want {
		if s.rel(p) != p {
			files[p] = n
		}
	}
	bad := map[string]bool{}
	for _, p := range skip {
		bad[p] = true
	}
	when := map[string]time.Time{}
	filepath.WalkDir(s.stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		i, e := d.Info()
		if e != nil || !i.Mode().IsRegular() || bad[p] {
			return nil
		}
		n, ok := files[p]
		if ok && n == i.Size() || !ok && all {
			files[p], when[p] = i.Size(), i.ModTime()
		}
		return nil
	})
	l := slices.Sorted(maps.Keys(when))
	last := time.Time{}
	for i, p := range l {
		if stop() {
			s.left = l[i:]
			return errCancelled
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("%s von %s einsortiert ...", thousands(int64(i)), thousands(int64(len(l)))))
		}
		name, rel := filepath.Base(p), s.rel(p)
		if sortJunk(name) {
			if os.Remove(lp(p)) == nil {
				s.dropped++
				s.note(fmt.Sprintf("%s\t%d\t%s", rel, files[p], sortGone))
			}
			continue
		}
		kind, t := sortKind(rel), sortDate(p, when[p], s.since)
		dir := s.dir(rel, t)
		moved := s.moved
		to, err := s.place(p, dir, name, files[p], when[p])
		if err != nil {
			devLog("Einsortieren: %s: %v", rel, err)
			s.left = append(s.left, p)
			continue
		}
		if to != sortKept {
			s.owner[strings.ToLower(to)] = rel
		}
		if s.moved > moved {
			s.by[kind]++
			if t.IsZero() {
				s.undated++
			}
			if kindOf(to) != 0 {
				s.ch.files(filepath.Join(s.dst, to))
			}
		}
		s.note(fmt.Sprintf("%s\t%d\t%s", rel, files[p], to))
	}
	s.tidy()
	return nil
}

// tidy entfernt leere Ordner im Sammelordner und zuletzt ihn selbst.
func (s *sorter) tidy() {
	var dirs []string
	filepath.WalkDir(s.stage, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for _, d := range slices.Backward(dirs) {
		os.Remove(lp(d)) // geht nur, wenn er leer ist
	}
}

func (s *sorter) text() string {
	if s.moved+s.same+s.dropped+s.kept+len(s.left) == 0 {
		return "\n\nEinsortiert: nichts Neues."
	}
	parts := []string{"Art", "Jahr", "Monat", "Tag"}[:s.deep+2]
	if s.cat {
		parts = slices.Insert(parts, 1, "Medienkategorie")
	}
	how := parts[0]
	if n := len(parts) - 1; n > 0 {
		how = strings.Join(parts[:n], ", ") + " und " + parts[n]
	}
	t := fmt.Sprintf("\n\nDirekt einsortiert nach %s: %s Dateien", how, thousands(int64(s.moved)))
	var l []string
	for _, k := range slices.Sorted(maps.Keys(s.by)) {
		l = append(l, k+" "+thousands(int64(s.by[k])))
	}
	for i := 0; i < len(l); i += 3 {
		t += "\n  " + strings.Join(l[i:min(i+3, len(l))], ", ")
	}
	if s.same > 0 {
		t += fmt.Sprintf("\nInhalt laut Hash schon da, nicht doppelt abgelegt: %d", s.same)
	}
	if s.again > 0 {
		t += fmt.Sprintf("\nGleicher Name, anderer Inhalt: %d durchnummeriert", s.again)
	}
	if s.kept > 0 {
		t += fmt.Sprintf("\nGleicher Name, die vorhandene Datei blieb: %d", s.kept)
	}
	if s.over > 0 {
		t += fmt.Sprintf("\nVorhandene Dateien ersetzt: %d", s.over)
	}
	if s.undated > 0 {
		t += fmt.Sprintf("\nKein Datum zu finden: %d im Ordner „%s“", s.undated, sortNoDate)
	}
	if s.dropped > 0 {
		t += fmt.Sprintf("\nSystemdateien weggelassen: %d", s.dropped)
	}
	if n := len(s.left); n > 0 {
		t += fmt.Sprintf("\n⚠ Bei %d Dateien fehlt noch die Prüfung von Datum und Namen.\nDer nächste Vorgang holt das nach.", n)
	}
	return t
}

// sortCopied schließt das Einsortieren ab, auch nach einem Abbruch.
func (a *app) sortCopied(r *mtpRun) string {
	s := r.sort
	if s == nil {
		return ""
	}
	var err error
	if len(s.loose) > 0 {
		err = a.busy("Letzte Prüfung am Ziel", s.settle)
	}
	s.close()
	s.ch.apply()
	devLog("Einsortiert: %d, gleich %d, nummeriert %d, ohne Datum %d, weggelassen %d, übrig %d (%v)", s.moved, s.same, s.again, s.undated, s.dropped, len(s.left), err)
	for i, f := range r.failed { // in der Meldung: Pfad am Handy
		if n := s.rel(f); n != f {
			r.failed[i], r.reason[n] = n, r.reason[f]
			if r.final[f] {
				r.final[n] = true
			}
		}
	}
	return s.text()
}
