package app

import (
	"bufio"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"os"
	gopath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Handy-Verzeichnis: Einen Ordner einzulesen dauert am Handy (MTP) Minuten.
// Darum wird jeder gelesene Ordner komplett hinterlegt, egal wobei: beim Öffnen,
// beim Kopieren oder beim Durchsuchen für die ★-Ansichten. Beim nächsten Mal
// steht er sofort da, auch nach einem Neustart. Größe und Datum fragt das
// Durchsuchen nicht ab (je Datei eine Anfrage), sie bleiben leer, bis ein
// Ordner einzeln geöffnet wurde.

type phoneEnt struct {
	N string
	D bool
	S int64 // -1 = unbekannt
	M int64 // UnixNano, 0 = unbekannt
}

type phoneIdx struct {
	Dirs map[string][]phoneEnt // „Interner Speicher/DCIM“, "" = das Gerät selbst
	At   map[string]int64      // Ordner → wann gelesen (Unix)
	Full map[string]time.Time  // Speicher → zuletzt ganz durchsucht
	Part map[string]time.Time  // Speicher → Durchsuchen abgebrochen
}

var (
	phoneMu    sync.Mutex
	phoneMem   = map[string]*phoneIdx{}
	phoneStale = map[string]bool{} // beim nächsten Öffnen frisch lesen
	phoneSave  = map[string]*time.Timer{}
)

// phoneKey erkennt dasselbe Handy wieder: Hersteller und Seriennummer. Die
// Produktnummer ändert sich mit dem USB-Modus.
func phoneKey(dev string) string {
	if l := strings.Split(strings.ToUpper(mtpUsbID(dev)), `\`); len(l) == 3 && len(l[1]) >= 8 && l[2] != "" && !strings.Contains(l[2], "&") {
		return l[1][:8] + " " + l[2]
	}
	return "NAME " + mtpNow(dev)
}

func phoneFile(key string) string {
	return filepath.Join(idxDir(), "handy", strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, key)+".gob")
}

// phoneGet liefert das Verzeichnis eines Handys (phoneMu gehalten).
func phoneGet(key string) *phoneIdx {
	x := phoneMem[key]
	if x == nil {
		x = &phoneIdx{}
		if f, err := os.Open(phoneFile(key)); err == nil {
			if gob.NewDecoder(f).Decode(x) != nil {
				x = &phoneIdx{}
			}
			f.Close()
		}
		if x.Dirs == nil {
			x.Dirs = map[string][]phoneEnt{}
		}
		if x.At == nil {
			x.At = map[string]int64{}
		}
		if x.Full == nil {
			x.Full = map[string]time.Time{}
		}
		if x.Part == nil {
			x.Part = map[string]time.Time{}
		}
		phoneMem[key] = x
	}
	return x
}

// phoneSaveSoon speichert kurz danach, mehrere Änderungen auf einmal (phoneMu gehalten).
func phoneSaveSoon(key string) {
	if idxOff.Load() || phoneSave[key] != nil {
		return
	}
	phoneSave[key] = time.AfterFunc(2*time.Second, func() {
		phoneMu.Lock()
		defer phoneMu.Unlock()
		phoneSave[key] = nil
		phoneWrite(key)
	})
}

func phoneWrite(key string) {
	x, name := phoneMem[key], phoneFile(key)
	if x == nil || idxOff.Load() {
		return
	}
	os.MkdirAll(filepath.Dir(name), 0o755)
	f, err := os.Create(name + ".tmp")
	if err != nil {
		return
	}
	err = gob.NewEncoder(f).Encode(x)
	if e := f.Close(); err == nil && e == nil {
		os.Rename(name+".tmp", name)
	}
}

func phoneRel(path string) string { return strings.Join(mtpSegments(path), "/") }

// set hinterlegt einen Ordner und meldet, ob sich etwas geändert hat. Größe und
// Datum, die diesmal nicht gelesen wurden, bleiben erhalten.
func (x *phoneIdx) set(rel string, l []phoneEnt) bool {
	old, had := x.Dirs[rel]
	know := make(map[string]phoneEnt, len(old))
	for _, e := range old {
		know[e.N] = e
	}
	for i, e := range l {
		if o, ok := know[e.N]; ok && o.D == e.D && !e.D && e.S < 0 {
			l[i].S, l[i].M = o.S, o.M
		}
	}
	x.Dirs[rel], x.At[rel] = l, time.Now().Unix()
	return !had || !slices.Equal(old, l)
}

// phonePut hinterlegt einen einzeln gelesenen Ordner. Leeres überschreibt
// nichts: So antwortet auch ein gesperrtes Handy.
func phonePut(path string, list []mtpEntry) {
	if _, id := aggType(path); id != "" || len(list) == 0 {
		return
	}
	l := make([]phoneEnt, 0, len(list))
	for _, e := range list {
		p := phoneEnt{N: e.name, D: e.dir, S: e.size}
		if e.dir {
			p.S = -1
		}
		if !e.mtime.IsZero() {
			p.M = e.mtime.UnixNano()
		}
		l = append(l, p)
	}
	key := phoneKey(mtpDeviceName(path))
	phoneMu.Lock()
	defer phoneMu.Unlock()
	delete(phoneStale, path)
	if phoneGet(key).set(phoneRel(path), l) {
		phoneSaveSoon(key)
	}
}

// phoneList: der hinterlegte Inhalt eines Ordners.
func phoneList(path string) ([]mtpEntry, bool) {
	key := phoneKey(mtpDeviceName(path))
	phoneMu.Lock()
	defer phoneMu.Unlock()
	l, ok := phoneGet(key).Dirs[phoneRel(path)]
	if !ok || phoneStale[path] || len(l) == 0 {
		return nil, false
	}
	out := make([]mtpEntry, 0, len(l))
	for _, e := range l {
		out = append(out, e.entry())
	}
	return out, true
}

func (e phoneEnt) entry() mtpEntry {
	m := mtpEntry{name: e.N, dir: e.D, size: e.S}
	if e.M != 0 {
		m.mtime = time.Unix(0, e.M)
	} else if !e.D {
		m.mtime = dateOfName(e.N)
	}
	return m
}

// phoneSeen: Kennzeichen des hinterlegten Inhalts, um Änderungen zu erkennen.
func phoneSeen(path string) (string, bool) {
	if !mtpIsPath(path) {
		return "", false
	}
	l, ok := phoneList(path)
	return deviceSig(l), ok
}

// phoneDirty: Dort hat sich etwas geändert, beim nächsten Öffnen frisch lesen.
func phoneDirty(path string) {
	phoneMu.Lock()
	phoneStale[path] = true
	phoneMu.Unlock()
}

// phoneHere: Zeigt Windows das Handy gerade?
func phoneHere(dev string) bool {
	for _, d := range mtpDevices() {
		if n := mtpDeviceName(d.root); n == dev || n == mtpNow(dev) {
			return true
		}
	}
	return false
}

// storages: die Speicher unter rel (rel selbst oder, am Gerät, alle).
func (x *phoneIdx) storages(rel string) (out []string) {
	if rel != "" {
		return []string{strings.SplitN(rel, "/", 2)[0]}
	}
	for _, e := range x.Dirs[""] {
		if e.D {
			out = append(out, e.N)
		}
	}
	return out
}

// phoneAge: Wann wurde root ganz durchsucht? part: nur ein Teil ist bekannt.
func phoneAge(root string) (at time.Time, part, ok bool) {
	key := phoneKey(mtpDeviceName(root))
	phoneMu.Lock()
	defer phoneMu.Unlock()
	x := phoneGet(key)
	l := x.storages(phoneRel(root))
	for _, s := range l {
		t, full := x.Full[s]
		if !full {
			if t = x.Part[s]; t.IsZero() {
				return at, false, false
			}
			part = true
		}
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	return at, part, len(l) > 0
}

// phoneFiles: alle hinterlegten Dateien einer Art unter root.
func phoneFiles(root, id string) (out []mtpEntry) {
	key := phoneKey(mtpDeviceName(root))
	base := strings.TrimRight(root, `\`)
	rel := phoneRel(root)
	plan := newMediaPlan(nil)
	phoneMu.Lock()
	defer phoneMu.Unlock()
	x := phoneGet(key)
	var walk func(rel, path string, mode rune, in string)
	walk = func(rel, path string, mode rune, in string) {
		for _, e := range x.Dirs[rel] {
			sub, full := strings.TrimPrefix(rel+"/"+e.N, "/"), path+`\`+e.N
			if e.D {
				m, r := mode, ""
				if rel != "" { // in heißt es ab dem Speicher
					r = strings.TrimPrefix(in+"/"+e.N, "/")
					m = plan.sub(mode, r)
				}
				if m != mediaSkip && !phoneSys(e.N, true) {
					walk(sub, full, m, r)
				}
			} else if aggExt[id][strings.ToLower(filepath.Ext(e.N))] && !phoneSys(e.N, false) {
				m := e.entry()
				m.path = full
				out = append(out, m)
			}
		}
	}
	in := ""
	if i := strings.IndexByte(rel, '/'); i >= 0 {
		in = rel[i+1:]
	}
	walk(rel, base, mediaPick, in)
	return out
}

// nameDate: Viele Handys schreiben das Datum in den Dateinamen
// (IMG_20240103_120000.jpg, VID-20240103-WA0001.mp4, Screenshot_2024-01-03 ...).
var nameMillis = regexp.MustCompile(`(?:^|[^0-9])(1\d{12})(?:[^0-9]|$)`) // Millisekunden seit 1970

var nameDate = regexp.MustCompile(`(?:^|[^0-9])(20\d\d)([-_.]?)(\d\d)([-_.]?)(\d\d)(?:[-_ T]+(\d\d)[-_.:]?(\d\d)[-_.:]?(\d\d))?(?:[^0-9]|\d{3}(?:[^0-9]|$)|$)`)

func dateOfName(name string) time.Time {
	m := nameDate.FindStringSubmatch(name)
	if m == nil || m[2] != m[4] {
		return time.Time{}
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	t := time.Date(n(1), time.Month(n(3)), n(5), n(6), n(7), n(8), 0, time.Local)
	if t.Month() != time.Month(n(3)) || t.Day() != n(5) || t.Hour() != n(6) || t.Minute() != n(7) || t.After(time.Now().AddDate(0, 0, 2)) {
		return time.Time{}
	}
	return t
}

// phoneRec sammelt, was ein Skript an Ordnern liest („J“-Zeilen). Bricht das
// Handy weg, zeigt Windows überall leere oder halbe Ordner, ohne Fehler. Ein
// Ordner zählt darum erst, wenn danach noch etwas vom Handy kam.
type phoneRec struct {
	dirs        map[string][]phoneEnt
	pend        map[string][]phoneEnt // fertig gelesen, noch nicht bestätigt
	open        map[string][]phoneEnt // noch nicht zu Ende gelesen
	last        string
	files, subs int

	at    map[string]int // Stelle je Name im Ordner atDir
	atDir string
	atLen int
}

// add: „J <fertig 0/1> <Ordner> [<Einträge>]“, Einträge mit D oder F davor, je
// Zeile einer.
func (r *phoneRec) add(f []string) {
	if len(f) < 3 {
		return
	}
	if r.dirs == nil {
		r.dirs, r.pend, r.open = map[string][]phoneEnt{}, map[string][]phoneEnt{}, map[string][]phoneEnt{}
	}
	dir := unB64(f[2])
	r.last = dir
	if len(f) > 3 {
		r.confirm()
		for _, n := range strings.Split(unB64(f[3]), "\n") {
			if len(n) < 2 {
				continue
			}
			e := phoneEnt{N: n[1:], D: n[0] == 'D', S: -1}
			if e.D {
				r.subs++
			} else {
				r.files++
			}
			r.open[dir] = append(r.open[dir], e)
		}
	}
	if f[1] == "1" {
		r.pend[dir] = r.open[dir]
		delete(r.open, dir)
	}
}

func (r *phoneRec) confirm() {
	if len(r.pend) > 0 {
		maps.Copy(r.dirs, r.pend)
		clear(r.pend)
	}
}

func (r *phoneRec) drop() { clear(r.pend); clear(r.open) }

// size merkt die Größe einer Datei, die gerade ankam oder schon da war: Dann
// muss beim nächsten Mal niemand das Handy danach fragen.
func (r *phoneRec) size(local string, n int64) {
	name := gopath.Base(strings.ReplaceAll(local, `\`, "/"))
	for _, m := range []map[string][]phoneEnt{r.pend, r.dirs} {
		if l := m[r.last]; len(l) > 0 {
			if r.at == nil || r.atDir != r.last || r.atLen != len(l) {
				r.at, r.atDir, r.atLen = make(map[string]int, len(l)), r.last, len(l)
				for i, e := range l {
					r.at[e.N] = i
				}
			}
			if i, ok := r.at[name]; ok && !l[i].D {
				l[i].S = n
			}
			return
		}
	}
}

// phoneCommit übernimmt das Gelesene. ok: Das Skript lief ohne Abbruch durch.
// storages: Diese Speicher wurden dabei ganz durchsucht.
func phoneCommit(dev string, r *phoneRec, ok bool, storages ...string) {
	if ok {
		r.confirm()
	} else {
		r.drop()
	}
	if len(r.dirs) == 0 {
		return
	}
	key := phoneKey(dev)
	phoneMu.Lock()
	defer phoneMu.Unlock()
	x := phoneGet(key)
	for rel, l := range r.dirs {
		x.set(rel, slices.Clone(l))
		delete(phoneStale, mtpPrefix+dev+`\`+strings.ReplaceAll(rel, "/", `\`))
	}
	now := time.Now()
	for _, s := range storages {
		if !slices.ContainsFunc(x.Dirs[""], func(e phoneEnt) bool { return e.N == s }) {
			x.Dirs[""] = append(x.Dirs[""], phoneEnt{N: s, D: true, S: -1})
		}
		if ok {
			x.Full[s] = now
			delete(x.Part, s)
		} else if len(x.Dirs[s]) > 0 {
			x.Part[s] = now
		}
	}
	x.prune()
	phoneSaveSoon(key)
}

// phoneFresh: So lange gilt ein gelesener Ordner beim Kopieren noch als bekannt.
// Messenger-Ordner sind ausgenommen, dort kommt ständig etwas dazu.
const phoneFresh = time.Hour

// phoneLists schreibt für das Kopierskript auf, was über die Ordner am Handy
// schon bekannt ist: „P<Ordner>“, darunter „D<Name>“ und „F<Größe>\t<Name>“.
// Liegt davon alles am Ziel, liest das Skript den Ordner gar nicht erst.
func phoneLists(dev string, r *phoneRec) string {
	all := map[string][]phoneEnt{}
	key, plan := phoneKey(dev), newMediaPlan(nil)
	phoneMu.Lock()
	x := phoneGet(key)
	for rel, l := range x.Dirs {
		if at := x.At[rel]; rel == "" || time.Since(time.Unix(at, 0)) > phoneFresh || phoneStale[mtpPrefix+dev+`\`+strings.ReplaceAll(rel, "/", `\`)] {
			continue
		}
		mode, segs := rune(mediaPick), strings.Split(rel, "/")
		for i := range segs[1:] {
			mode = plan.sub(mode, strings.Join(segs[1:i+2], "/"))
		}
		if mode != mediaChat {
			all[rel] = slices.Clone(l)
		}
	}
	phoneMu.Unlock()
	maps.Copy(all, r.dirs)
	if len(all) == 0 {
		return ""
	}
	f, err := os.CreateTemp("", "medusa-ordner-*.txt")
	if err != nil {
		return ""
	}
	w := bufio.NewWriter(f)
	for rel, l := range all {
		fmt.Fprintf(w, "P%s\r\n", rel)
		for _, e := range l {
			if e.D {
				fmt.Fprintf(w, "D%s\r\n", e.N)
			} else {
				fmt.Fprintf(w, "F%d\t%s\r\n", e.S, e.N)
			}
		}
	}
	err = w.Flush()
	if e := f.Close(); err != nil || e != nil {
		os.Remove(f.Name())
		return ""
	}
	return f.Name()
}

// prune wirft Ordner weg, die es laut ihrem Oberordner nicht mehr gibt.
func (x *phoneIdx) prune() {
	keep := map[string]bool{"": true}
	var walk func(rel string)
	walk = func(rel string) {
		for _, e := range x.Dirs[rel] {
			if e.D {
				sub := strings.TrimPrefix(rel+"/"+e.N, "/")
				keep[sub] = true
				walk(sub)
			}
		}
	}
	walk("")
	maps.DeleteFunc(x.At, func(rel string, _ int64) bool { return x.Dirs[rel] == nil })
	maps.DeleteFunc(x.Dirs, func(rel string, _ []phoneEnt) bool {
		return !keep[rel] && gopath.Dir(rel) != "." && x.Dirs[strings.SplitN(rel, "/", 2)[0]] != nil
	})
}

// phoneWalkFunc liest nur Namen, keine Größen. Ausgelassen wird, was auch „Nur
// Medien“ auslässt: Vorschaubilder, Zwischenspeicher und gesperrte App-Ordner.
const phoneWalkFunc = `function B64($s){ [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$s)) }
function Names($end,$at,$n){ $l="J $end "+(B64 $at); if($n.Count -gt 0){ $l+=' '+(B64 ($n.ToArray() -join [string][char]10)) }; Write-Output $l; $n.Clear() }
function Walk($g,$at,$rel,$mode){
 $all=$null; if($g -ne $null){ $all=$g.Items() }
 if($all -eq $null){ Write-Output ("N "+(B64 $at)); return }
 Write-Output ("O "+(B64 $at))
 $n=[Collections.ArrayList]@(); $dirs=[Collections.ArrayList]@(); $kt=[DateTime]::UtcNow
 foreach($c in $all){
  $m=[string]$c.Name
  if($c.IsFolder){
   [void]$n.Add('D'+$m); $cr=$m; if($rel){ $cr=$rel+'/'+$m }; $cm=MediaSub $mode $cr
   if($cm -ne 's'){ [void]$dirs.Add([pscustomobject]@{I=$c;N=$m;R=$cr;M=$cm}) }
  } else { [void]$n.Add('F'+$m) }
  if($n.Count -ge 400 -or ([DateTime]::UtcNow-$kt).TotalMilliseconds -ge 700){ $kt=[DateTime]::UtcNow; Names 0 $at $n }
 }
 Names 1 $at $n
 foreach($d in $dirs){ Walk $d.I.GetFolder ($at+'/'+$d.N) $d.R $d.M }
}
`

// phoneScan durchsucht einen Speicher (oder alle) einmal für alle ★-Ansichten.
// false: Es ist nichts da, was man zeigen könnte.
func (a *app) phoneScan(root string) bool {
	dev := mtpDeviceName(root)
	cfg := a.cfg
	cfg.fixMtp()
	limit := time.Duration(cfg.MtpRead) * time.Minute
	var (
		mu    sync.Mutex
		rec   phoneRec
		act   = time.Now()
		more  time.Duration
		hung  bool
		todo  []string
		t0    = time.Now()
		state = "Handy wird gesucht ..."
	)
	view := func() []string {
		mu.Lock()
		defer mu.Unlock()
		idle := time.Since(act)
		l := []string{
			"Alle Ordner werden einmal gelesen und hinterlegt.",
			"Danach öffnen sich Ordner und alle ★-Ansichten sofort.",
			"",
			"Erkannt: " + fmt.Sprintf("%d Ordner, %d Dateien", rec.subs, rec.files),
			"Dauer:   " + humanDur(time.Since(t0)),
			"► " + state,
		}
		if idle > 10*time.Second && !hung {
			l = append(l, fmt.Sprintf("Handy schweigt seit %d s, Frist %s", int(idle.Seconds()), minText(limit+more)), liveButton+" + 1 Minute – länger warten (Taste +) ")
		}
		return l
	}
	title := "Handy einlesen: " + mtpNow(dev)
	mtpCopying.Store(true)
	err := a.busyLive("⚠ Handy bitte entsperrt lassen und jetzt nicht im Explorer öffnen!", "   (behält, was schon gelesen ist)", 74, 9,
		func(c rune) {
			if c == '+' {
				mu.Lock()
				more += time.Minute
				mu.Unlock()
			}
		},
		func(stop func() bool, show func(string, []string)) error {
			show(title, view())
			quit := make(chan struct{})
			defer close(quit)
			go func() {
				for {
					select {
					case <-quit:
						return
					case <-time.After(250 * time.Millisecond):
						show(title, view())
					}
				}
			}()
			adbRest()
			if !a.mtpReady(dev, stop, func(s string) { mu.Lock(); state = s; mu.Unlock() }) {
				if stop() {
					return errCancelled
				}
				return errors.New("Das Handy antwortet nicht. Bitte entsperren und „Dateiübertragung“ wählen.")
			}
			if segs := mtpSegments(root); len(segs) > 0 {
				todo = segs[:1]
			} else {
				for _, s := range mtpExpand([]source{{path: root}}) {
					if g := mtpSegments(s.path); len(g) == 1 {
						todo = append(todo, g[0])
					}
				}
			}
			for _, s := range todo {
				mu.Lock()
				act, more = time.Now(), 0
				mu.Unlock()
				script := psHead() + newMediaPlan(nil).rules() + phoneWalkFunc + psNavigate(dev, []string{s}) +
					"Walk $f " + psQuote(s) + " '' 'f'\n" + psStillThere(dev, []string{s})
				e := a.streamCmdPid(func() bool {
					mu.Lock()
					defer mu.Unlock()
					hung = hung || time.Since(act) > limit+more
					return hung || stop()
				}, func(l string) {
					f := strings.Fields(l)
					if len(f) < 2 {
						return
					}
					mu.Lock()
					defer mu.Unlock()
					if d := time.Since(act); d > 5*time.Second {
						devLog("Einlesen: Handy schwieg %v in %q", d.Round(time.Second), rec.last)
					}
					act, more = time.Now(), 0
					switch f[0] {
					case "O":
						rec.last = unB64(f[1])
						state = "Ordner „" + tail(rec.last, 55) + "“"
					case "J":
						rec.add(f)
					}
				}, nil, psExe(), append(psArgs(), script)...)
				mu.Lock()
				phoneCommit(dev, &rec, e == nil, s)
				mu.Unlock()
				if stop() {
					return errCancelled
				}
				if hung {
					return fmt.Errorf("Das Handy hat %s lang nicht mehr geantwortet, bei:\n%s", minText(limit), rec.last)
				}
				if e != nil {
					return errors.New("Die Verbindung zum Handy ist beim Einlesen abgebrochen, bei:\n" + rec.last)
				}
			}
			return nil
		})
	mtpCopying.Store(false)
	devLog("Handy eingelesen: %s %v, %d Ordner, %d Dateien in %v, Fehler %v", dev, todo, rec.subs, rec.files, time.Since(t0).Round(time.Second), err)
	_, part, ok := phoneAge(root)
	if err != nil && err != errCancelled {
		s := err.Error()
		if ok && part {
			s += "\n\nWas schon gelesen ist, wird angezeigt. Strg+R liest noch einmal ganz ein."
		}
		a.message("Handy einlesen", s)
	}
	return ok
}

// reread: Strg+R. Handy-Ordner werden dabei wirklich neu gelesen.
func (a *app) reread() {
	sums.clear()
	videoForget()
	tileForget()
	p := a.p[a.act]
	if mtpIsPath(p.path) && !mtpSimOn() {
		if root, id := aggType(p.path); id != "" {
			a.phoneScan(root)
		} else {
			phoneDirty(p.path)
		}
	}
	if adbIsPath(p.path) {
		adbTreeDrop()
	}
	if !a.aggOpen(p.path, true) {
		return
	}
	a.reload()
}

// phoneNote: Stand des Verzeichnisses für die Kopfzeile einer ★-Ansicht.
func phoneNote(root string) string {
	at, part, ok := phoneAge(root)
	if !ok {
		return ""
	}
	s := "Stand " + at.Format("02.01. 15:04")
	if part {
		s += " (unvollständig)"
	}
	return s + " · Strg+R: neu"
}
