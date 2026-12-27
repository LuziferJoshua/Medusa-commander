package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Direkt einsortieren: Der Platz einer Datei (Art/Jahr, auf Wunsch /Monat) steht fest, bevor
// sie vom Handy kommt. Kopiert wird gleich dorthin. Bei USB-Debugging steht das
// Datum in der Dateiliste, bei MTP meist im Dateinamen: Dort sucht das Skript den
// Platz selbst aus (Spot), nach denselben Regeln wie aim.
//
// Liegt dort schon eine Datei mit gleichem Namen und genau gleicher Größe, gilt sie
// als vorhanden und wird nicht geholt.
//
// Zwei Fälle entscheiden sich erst, wenn die Datei da ist, und werden zum
// Schluss nachgesehen (settle), durch Umbenennen am Ziel:
//   - kein Datum im Namen: Es steht vielleicht in der Datei.
//   - den Namen gibt es dort schon, die Größe ist anders: Sie kommt als „Name (2)“ an. Dann
//     entscheiden Hash und Regel.

// sortLoose: angekommen, aber der endgültige Platz ist noch nicht geprüft.
type sortLoose struct {
	size int64
	name string // so soll sie heißen, wenn der Name frei ist
}

// fixedKind: Solche Dateien ändern sich unter gleichem Namen nicht.
func fixedKind(rel string) bool {
	switch sortKind(rel) {
	case "Bilder", "Videos", "Audio", "Archive", "Sticker", pdfDir:
		return true
	}
	return false
}

func (s *sorter) dir(rel string, t time.Time) string {
	kind := sortKind(rel)
	c := ""
	if s.cat {
		c = catOf(rel, kind)
	}
	return s.dirIn(filepath.Join(kind, c), t)
}

// dirIn: der Ordner nach Datum in d.
func (s *sorter) dirIn(d string, t time.Time) string {
	if s.deep < 0 {
		return d
	}
	if t.IsZero() {
		return filepath.Join(d, sortNoDate)
	}
	d = filepath.Join(d, t.Format("2006"))
	if s.deep > 0 {
		d = filepath.Join(d, monthDE[int(t.Month())])
	}
	if s.deep > 1 {
		d = filepath.Join(d, t.Format("2006-01-02"))
	}
	return d
}

// sortDeep: -1 = nur Art, ohne Datum, 0 = nur Jahr, 1 = Jahr und Monat, 2 = auch Tag.
func (c *config) sortDeep() int {
	switch {
	case c.SortType:
		return -1
	case c.SortMonth && c.SortDay:
		return 2
	case c.SortMonth:
		return 1
	}
	return 0
}

// elsewhere zählt, was Medusa früher anders geordnet hat. Null, wenn diese Frage
// für die jetzige Ordnung schon mit „So lassen“ beantwortet wurde.
func (s *sorter) elsewhere() (n int) {
	b, _ := os.ReadFile(s.list)
	to := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		switch f := strings.Split(l, "\t"); {
		case len(f) == 2 && f[0] == "L" && f[1] == s.layout():
			return 0
		case len(f) >= 3:
			to[f[0]] = f[2]
		}
	}
	dirs := map[string]bool{}
	for id, p := range to {
		if _, ok := s.moveTo(id, p); ok {
			d := filepath.Dir(p)
			there, known := dirs[d]
			if !known {
				there = exists(filepath.Join(s.dst, d))
				dirs[d] = there
			}
			if there {
				n++
			}
		}
	}
	return n
}

// flatten zieht um in die Ordner, die jetzt gelten (moveTo). Kopiert wird nichts.
func (s *sorter) flatten(stop func() bool, show func(string)) error {
	var l []string
	for id, e := range s.old {
		if _, ok := s.moveTo(id, e.to); ok {
			l = append(l, id)
		}
	}
	slices.SortFunc(l, func(a, b string) int { return strings.Compare(s.old[a].to, s.old[b].to) })
	rule, moved, same, again := s.rule, s.moved, s.same, s.again
	s.rule = sameNumber // hier geht nichts verloren
	defer func() { s.rule, s.moved, s.same, s.again = rule, moved, same, again }()
	gone := map[string]string{} // alter Platz → neuer
	last := time.Time{}
	for i, id := range l {
		if stop() {
			return errCancelled
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("Dateien ziehen in die neuen Ordner um: %s von %s ...", thousands(int64(i)), thousands(int64(len(l)))))
		}
		e := s.old[id]
		up, _ := s.moveTo(id, e.to)
		p := filepath.Join(s.dst, e.to)
		st, err := os.Lstat(lp(p))
		if err != nil {
			delete(s.loose, id)
			if to, ok := gone[strings.ToLower(e.to)]; ok { // gleicher Inhalt: schon mit umgezogen
				s.old[id] = sortEntry{e.size, to}
				s.note(fmt.Sprintf("%s\t%d\t%s", id, e.size, to))
			} else {
				delete(s.old, id)
			}
			continue
		}
		if l := strings.Split(filepath.ToSlash(up), "/"); len(l) > 1 {
			if c := s.look(id, p, e.size); c != "" {
				l[1] = c
				up = filepath.Join(l...)
			}
		}
		to, err := s.place(p, up, filepath.Base(e.to), e.size, st.ModTime())
		if err != nil {
			devLog("Umziehen: %s: %v", e.to, err)
			continue
		}
		if k := strings.ToLower(e.to); s.owner[k] == id {
			delete(s.owner, k)
		}
		if _, ok := s.owner[strings.ToLower(to)]; !ok {
			s.owner[strings.ToLower(to)] = id
		}
		s.old[id], gone[strings.ToLower(e.to)] = sortEntry{e.size, to}, to
		line := fmt.Sprintf("%s\t%d\t%s", id, e.size, to)
		if x, ok := s.loose[id]; ok {
			line += "\t" + x.name
		}
		s.note(line)
		s.used[filepath.Dir(e.to)] = true
		if kindOf(to) != 0 {
			s.ch.files(filepath.Join(s.dst, to))
		}
	}
	devLog("Umgezogen in die neuen Ordner: %d Dateien", len(l))
	return nil
}

// begin liest die Liste. Ein Sammelordner von einer älteren Medusa-Version wird
// zuerst aufgelöst.
func (s *sorter) begin(stop func() bool, show func(string)) error {
	s.load()
	if !exists(s.stage) {
		return s.up(stop, show)
	}
	if err := s.run(nil, nil, true, stop, show); err != nil {
		return err
	}
	s.old, s.loose = map[string]sortEntry{}, map[string]sortLoose{}
	s.load()
	return s.up(stop, show)
}

func (s *sorter) up(stop func() bool, show func(string)) error {
	if s.flat {
		return s.flatten(stop, show)
	}
	return nil
}

// id: Kennung der Datei in der Liste, ihr Pfad am Handy (ab stage).
func (s *sorter) id(p string) string {
	if r, err := filepath.Rel(s.stage, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

// claim: Die Datei id bekommt den Platz to (ab dst). name: ihr Name, wenn er frei
// wäre. check: Platz zum Schluss noch einmal prüfen.
func (s *sorter) claim(id, to, name string, check bool) {
	s.owner[strings.ToLower(to)] = id
	s.used[filepath.Dir(to)] = true
	s.aims[id] = to
	if check {
		s.first[id] = name
	}
}

// drop: Die Datei id wird gar nicht erst geholt.
func (s *sorter) drop(id string, size int64) {
	s.aims[id] = ""
	if sortJunk(filepath.Base(id)) {
		s.dropped++
		s.note(fmt.Sprintf("%s\t%d\t%s", id, size, sortGone))
		return
	}
	s.kept++
	s.note(fmt.Sprintf("%s\t%d\t%s", id, size, sortKept))
}

// aim sucht den Platz für eine Datei vom Handy (local: Pfad ab stage, mtime laut
// Handy). there: Sie liegt schon da. ok = false: Sie bleibt weg.
func (s *sorter) aim(local, name string, size int64, mtime time.Time) (path string, there, ok bool) {
	id := s.id(local)
	if sortJunk(name) {
		s.drop(id, size)
		return "", false, false
	}
	t := nameTime(name)
	named := !t.IsZero()
	if !named && sortDateOK(mtime) {
		t = mtime
	}
	dir := s.dir(id, t)
	x := filepath.Ext(name)
	for n := 1; ; n++ {
		to := filepath.Join(dir, name)
		if n > 1 {
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, x), n, x))
		}
		if _, taken := s.owner[strings.ToLower(to)]; taken && (n > 1 || s.owner[strings.ToLower(to)] != id) {
			continue
		}
		if st, err := os.Lstat(lp(filepath.Join(s.dst, to))); !os.IsNotExist(err) {
			if p := filepath.Join(s.dst, to); n == 1 && err == nil && st.Mode().IsRegular() && st.Size() == size && !zeroEnd(p, size) {
				s.twin(id, to, size)
				return p, true, true
			}
			if n == 1 && s.rule == sameKeep {
				s.drop(id, size)
				return "", false, false
			}
			continue
		}
		s.claim(id, to, name, n > 1 || !named && inFileDate(name))
		return filepath.Join(s.dst, to), false, true
	}
}

// twin: Die Datei id liegt schon als to am Ziel, gleich groß.
func (s *sorter) twin(id, to string, size int64) {
	s.owner[strings.ToLower(to)] = id
	s.aims[id], s.fin[id] = to, true
	delete(s.first, id)
	s.note(fmt.Sprintf("%s\t%d\t%s", id, size, to))
}

// zeroEnd: Am Ende stehen nur Nullen. Windows legt Dateien manchmal gleich in
// voller Größe an, nach einem Absturz fehlt dann der Rest. Solche werden geholt
// und verglichen.
func zeroEnd(path string, size int64) bool {
	f, err := os.Open(lp(path))
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, min((size+1)/2, 64))
	n, _ := f.ReadAt(b, size-int64(len(b)))
	return size > 0 && len(bytes.Trim(b[:n], "\x00")) == 0
}

// orig: Pfad mit dem Namen, den die Datei am Handy hat.
func (s *sorter) orig(path string) string {
	if s == nil {
		return path
	}
	return s.rel(path)
}

// told: Das Skript hat einen Platz ausgesucht („U <Datei> <Platz> [<Name>]“).
func (s *sorter) told(f []string) {
	if s == nil || len(f) < 3 {
		return
	}
	id := s.id(unB64(f[1]))
	if f[2] == "-" {
		s.drop(id, 0)
		return
	}
	to, err := filepath.Rel(s.dst, unB64(f[2]))
	if err != nil {
		return
	}
	name, twice := filepath.Base(to), len(f) > 3
	if twice {
		name = filepath.Base(unB64(f[3]))
	}
	s.claim(id, to, name, twice || nameTime(name).IsZero())
}

// done: Die Datei liegt vollständig an ihrem Platz.
func (s *sorter) done(path string, size int64) {
	if s == nil {
		return
	}
	id := s.rel(path)
	to, ok := s.aims[id]
	if !ok || to == "" || s.fin[id] {
		return
	}
	s.fin[id] = true
	name, check := s.first[id]
	if !check && s.unsure(id, size) {
		name, check = filepath.Base(to), true
	}
	if check {
		s.loose[id] = sortLoose{size, name}
		s.old[id] = sortEntry{size, to}
		s.note(fmt.Sprintf("%s\t%d\t%s\t%s", id, size, to, name))
		return
	}
	s.moved++
	s.landed(id, to, size)
}

// landed: id hat ihren endgültigen Platz.
func (s *sorter) landed(id, to string, size int64) {
	if oddName(filepath.Base(id)) {
		s.by[sortKind(to)]++
	} else {
		s.by[sortKind(id)]++
	}
	if strings.EqualFold(filepath.Base(filepath.Dir(to)), sortNoDate) {
		s.undated++
	}
	if kindOf(to) != 0 {
		s.ch.files(filepath.Join(s.dst, to))
	}
	s.note(fmt.Sprintf("%s\t%d\t%s", id, size, to))
}

// settle prüft, was seinen endgültigen Platz noch nicht hat.
func (s *sorter) settle(stop func() bool, show func(string)) error {
	var l []string
	for id := range s.loose {
		l = append(l, id)
	}
	slices.Sort(l)
	last := time.Time{}
	for i, id := range l {
		if stop() {
			for _, id := range l[i:] {
				s.left = append(s.left, filepath.Join(s.dst, s.old[id].to))
			}
			return errCancelled
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			show(fmt.Sprintf("Datum und Namen prüfen: %s von %s ...", thousands(int64(i)), thousands(int64(len(l)))))
		}
		x, at := s.loose[id], s.old[id].to
		p := filepath.Join(s.dst, at)
		st, err := os.Lstat(lp(p))
		if err != nil && strings.TrimRight(at, ". ") != at { // ohne den Punkt angelegt
			p = strings.TrimRight(p, ". ")
			st, err = os.Lstat(lp(p))
		}
		if err != nil || st.Size() != x.size {
			delete(s.loose, id)
			continue
		}
		moved := s.moved
		t := sortDate(p, st.ModTime(), s.since)
		name, as := goodName(p, x.name), id
		if name != x.name { // die Endung sagt erst jetzt, was es ist
			as = filepath.Join(filepath.Dir(id), name)
			s.renamed++
		}
		dir := s.dir(as, t)
		if c := s.look(as, p, x.size); c != "" {
			dir = s.dirIn(filepath.Join(sortKind(as), c), t)
		}
		to, err := s.place(p, dir, name, x.size, st.ModTime())
		if err != nil {
			devLog("Einsortieren: %s: %v", id, err)
			s.left = append(s.left, p)
			continue
		}
		delete(s.loose, id)
		if k := strings.ToLower(at); !strings.EqualFold(to, at) && s.owner[k] == id {
			delete(s.owner, k)
		}
		if s.moved > moved {
			s.owner[strings.ToLower(to)] = id
			s.landed(id, to, x.size)
		} else {
			s.note(fmt.Sprintf("%s\t%d\t%s", id, x.size, to))
		}
		if r := safeRel(id); r != id {
			s.note(fmt.Sprintf("%s\t%d\t%s", r, x.size, to))
		}
	}
	if s.renamed > 0 {
		devLog("Einsortieren: %d Dateien ohne brauchbare Endung umbenannt", s.renamed)
	}
	return nil
}

// torn: Ist old der Rest einer abgerissenen Kopie von from (Absturz, Stromausfall)?
// Dann endet er mittendrin, oder ab einer Stelle stehen nur Nullen.
func torn(old, from string) bool {
	a, err := os.Open(lp(old))
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := os.Open(lp(from))
	if err != nil {
		return false
	}
	defer b.Close()
	x, y := make([]byte, 256<<10), make([]byte, 256<<10)
	for rest := false; ; {
		n, e := io.ReadFull(a, x)
		m, _ := io.ReadFull(b, y)
		if n > m {
			return false
		}
		k := 0
		if !rest {
			for k < n && x[k] == y[k] {
				k++
			}
			rest = k < n
		}
		if rest && len(bytes.Trim(x[k:n], "\x00")) > 0 {
			return false
		}
		if errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) {
			return true
		}
		if e != nil {
			return false
		}
	}
}

// lines: Plätze für das Skript nach einem Neustart.
func (s *sorter) lines(b *strings.Builder) {
	if s == nil {
		return
	}
	for id, e := range s.old { // ob sie sich geändert haben, sagt die Größe
		if _, ok := s.aims[id]; !ok && e.to != sortGone && e.to != sortKept {
			b.WriteString("W" + filepath.Join(s.stage, id) + "\t" + filepath.Join(s.dst, e.to) + "\r\n")
		}
	}
	for id, to := range s.aims {
		b.WriteString("M" + filepath.Join(s.stage, id) + "\t")
		if to != "" {
			b.WriteString(filepath.Join(s.dst, to))
		}
		b.WriteString("\r\n")
	}
}

// vars: die Regeln für das Skript.
func (s *sorter) vars() string {
	if s == nil {
		return ""
	}
	kind := map[string]string{}
	for _, h := range mediaHomes {
		for e := range mediaExt(h.id) {
			if kind[e] == "" {
				kind[e] = psQuote(h.dir)
			}
		}
	}
	keep := "$false"
	if s.rule == sameKeep {
		keep = "$true"
	}
	var mon []string // $smon: was hinter dem Jahr kommt
	for _, m := range monthDE {
		if s.deep > 0 {
			mon = append(mon, psQuote(string(filepath.Separator)+m))
		} else {
			mon = append(mon, "''")
		}
	}
	tag := "''" // $stag: Muster für den Tagesordner. „''“ = leerer Text, sonst käme ein langes Datum
	if s.deep > 1 {
		tag = `\` + string(filepath.Separator) + "yyyy-MM-dd" // in Anführungszeichen höbe „\“ das nächste auf
	}
	kindOnly := "$false"
	if s.deep < 0 {
		kindOnly = "$true"
	}
	num := func(x string) string { return psQuote(strings.ReplaceAll(x, `\d`, "[0-9]")) }
	return "$sort=$true; $skeep=" + keep + "; $sdst=" + psQuote(s.dst) + "; $sroot=" + psQuote(s.stage) + "\n" + psExts("skind", kind) +
		s.catVars() + "$smon=@(" + strings.Join(mon, ",") + "); $stype=" + kindOnly + "; $stag=" + psQuote(tag) + "\n$sday=[regex]" + num(nameDate.String()) + "; $smil=[regex]" + num(nameMillis.String()) + `
function Kind([string]$n,[string]$pl){
 $x=''; $i=$n.LastIndexOf('.'); if($i -ge 0){ $x=$n.Substring($i).ToLowerInvariant() }
 if($x.StartsWith('.crypt')){ return 'Chat-Sicherungen' }
 if($x -eq '.vcf' -or $x -eq '.vcard' -or $x -eq '.ics'){ return 'Kontakte' }
 if($x -eq '.webp' -and [IO.Path]::GetDirectoryName($pl).Substring($sroot.Length).ToLowerInvariant().Contains('sticker')){ return 'Sticker' }
 if($x -match '^\.([rz][0-9][0-9]|[0-9][0-9][0-9])$'){ $x='.rar' }
 if($skind.ContainsKey($x)){ return $skind[$x] }
 return '` + sortOther + `'
}
function Day([string]$n){   # Jahr (und Monat, Tag) aus dem Namen
 if($stype){ return '' }
 $end=[DateTime]::Now.AddDays(2)
 $m=$sday.Match($n)
 if($m.Success -and $m.Groups[2].Value -eq $m.Groups[4].Value){
  $t=[DateTime]::MinValue
  if([DateTime]::TryParseExact($m.Groups[1].Value+$m.Groups[3].Value+$m.Groups[5].Value,'yyyyMMdd',[Globalization.CultureInfo]::InvariantCulture,[Globalization.DateTimeStyles]::None,[ref]$t)){
   if($t.AddHours(12) -lt $end){ return $t.Year.ToString()+$smon[$t.Month]+$t.ToString($stag,[Globalization.CultureInfo]::InvariantCulture) }
  }
 }
 $m=$smil.Match($n)
 if($m.Success){ $t=[DateTimeOffset]::FromUnixTimeMilliseconds([int64]$m.Groups[1].Value).LocalDateTime; if($t.Year -ge 2008 -and $t -lt $end){ return $t.Year.ToString()+$smon[$t.Month]+$t.ToString($stag,[Globalization.CultureInfo]::InvariantCulture) } }
 return '` + sortNoDate + `'
}
# ZeroEnd: am Ende nur Nullen, also vielleicht der Rest eines Absturzes
function ZeroEnd([string]$p){
 try{ $h=[IO.File]::Open($p,'Open','Read','ReadWrite') }catch{ return $false }
 try{ $n=[int][Math]::Min(64,[Math]::Ceiling($h.Length/2)); $b=[byte[]]::new($n); [void]$h.Seek(-$n,'End'); $n=$h.Read($b,0,$n); for($i=0; $i -lt $n; $i++){ if($b[$i] -ne 0){ return $false } }; return ($n -gt 0) }finally{ $h.Close() }
}
# Spot: der Platz am Ziel für die Datei $n. $pl: ihre Kennung. '' = bleibt weg.
function Spot([string]$pl,[string]$n){
 if($spot.ContainsKey($pl)){ return $spot[$pl] }
 $l=$n.ToLowerInvariant(); $t=''; $u='U '+(B64 $pl)
 if(-not ($l.StartsWith('.') -or $l.EndsWith('.ico') -or $l -eq 'thumbs.db' -or $l -eq 'desktop.ini')){
  $kd=Kind $n $pl; $a=Fit ([IO.Path]::Combine($sdst,$kd,(Cat $pl $kd),(Day $n))) $n 240
  $x=[IO.Path]::GetExtension($a); $b=$a.Substring(0,$a.Length-$x.Length); $t=$a; $k=1
  while($taken.ContainsKey($t.ToLowerInvariant()) -or [IO.File]::Exists($t) -or [IO.Directory]::Exists($t)){
   if($skeep -and $k -eq 1 -and -not $taken.ContainsKey($t.ToLowerInvariant())){ $t=''; break }
   $k++; $t="$b ($k)$x"
  }
 }
 $w=$was[$pl]; if(-not $w -and $t -ne '' -and $k -gt 1 -and -not $taken.ContainsKey($a.ToLowerInvariant())){ $w=$a }
 if($w -and $t -ne ''){ $twin[$t]=$w }
 $spot[$pl]=$t
 if($t -eq ''){ $u+=' -' } else { $taken[$t.ToLowerInvariant()]=1; $u+=' '+(B64 $t); if($k -gt 1){ $u+=' '+(B64 $a) } }
 [void]$su.Add($u)
 return $t
}
`
}

// nameTime: Datum aus dem Dateinamen, sonst leer.
func nameTime(name string) time.Time {
	if m := nameDate.FindStringSubmatch(name); m != nil && m[2] == m[4] {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[3])
		d, _ := strconv.Atoi(m[5])
		if t := time.Date(y, time.Month(mo), d, 12, 0, 0, 0, time.Local); int(t.Month()) == mo && t.Day() == d && sortDateOK(t) {
			return t
		}
	}
	if m := nameMillis.FindStringSubmatch(name); m != nil { // FB_IMG_1609459200000.jpg
		n, _ := strconv.ParseInt(m[1], 10, 64)
		if t := time.UnixMilli(n); t.Year() >= 2008 && sortDateOK(t) {
			return t
		}
	}
	return time.Time{}
}

func sortDateOK(t time.Time) bool { return t.Year() > 1980 && t.Before(time.Now().AddDate(0, 0, 2)) }

// inFileDate: In solchen Dateien kann das Aufnahmedatum stehen.
func inFileDate(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".mp4", ".m4v", ".mov", ".3gp":
		return true
	}
	return false
}
