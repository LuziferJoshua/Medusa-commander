package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type fileItem struct {
	src, dst string
	size     int64
	mtime    time.Time
	conflict bool  // Ziel existiert und ist anders
	newer    bool  // Quelle ist neuer als Ziel
	larger   bool  // Quelle ist größer als Ziel
	id       int32 // Platz im Auftrag, fürs Protokoll
	oldSize  int64 // bei conflict: was am Ziel liegt
	oldTime  time.Time
	dir      int // Nummer des Ordners in der Reihenfolge von oben nach unten
}

type dirItem struct {
	src, dst string
	mtime    time.Time
	root     bool // Laufwerkswurzel: nie löschen, keine Zeit setzen
}

type plan struct {
	files     []fileItem
	dirs      []dirItem
	bytes     int64
	identical int
	sameBytes int64 // ihre Größe
	conflicts int
	keepSkips bool       // Übersprungenes fürs Kopierprotokoll merken
	skips     []skipItem // siehe dort
	skipWhy   map[int]string
	res       []uint8          // Ergebnis je Datei (st…)
	reasons   map[int32]string // Grund je Datei
	resMu     *sync.Mutex
	problems  []string // Hinweise und Fehler beim Einlesen
	empty     emptyFiles
}

type policy int

const (
	policySkip      policy = iota // behalten (abweichende überspringen)
	policyDuplicate               // behalten + Duplikat (Original bleibt, Quelle als „ (N)")
	policyLarger                  // behalten, aber größere Quelle übernehmen
	policyNewer                   // behalten, aber neuere Quelle übernehmen
	policyOverwrite               // immer ersetzen
)

// source ist ein Eintrag, der kopiert werden soll. Bei contents wird nur der
// Inhalt übernommen (ganzes Laufwerk).
type source struct {
	path     string
	contents bool
}

const tmpSuffix = ".medusa~"

var systemNames = map[string]bool{
	"system volume information": true, "$recycle.bin": true, "pagefile.sys": true,
	"hiberfil.sys": true, "swapfile.sys": true, "dumpstack.log.tmp": true, "lost+found": true,
}

// sameFile: Führen beide Pfade zur selben Datei?
func sameFile(a string, x fs.FileInfo, b string, y fs.FileInfo) bool {
	p, ok := x.(lxInfo)
	q, ok2 := y.(lxInfo)
	if ok && ok2 {
		return p.in.no == q.in.no && sameVol(a, b)
	}
	return os.SameFile(x, y)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isInside(child, parent string) bool {
	child, parent = filepath.Clean(child), filepath.Clean(parent)
	if !strings.HasSuffix(parent, string(filepath.Separator)) {
		parent += string(filepath.Separator)
	}
	if runtime.GOOS == "windows" {
		child, parent = strings.ToLower(child), strings.ToLower(parent)
	}
	return strings.HasPrefix(child, parent)
}

var errCancelled = errors.New("abgebrochen")

type scanner struct {
	p         plan
	found     atomic.Int64
	foundSize atomic.Int64
	todo      atomic.Int64 // davon neu oder geändert, in Byte
	cancel    atomic.Bool
	mech      bool // Quelle oder Ziel ist eine mechanische Platte: Zielordner im Ganzen lesen
	lists     int  // so viele Zielordner wurden dafür gelesen
	saved     int  // so viele Einzelabfragen entfielen
}

func (s *scanner) run(sources []source, dstDir string) (*plan, error) {
	up := &destDir{path: dstDir, lister: s}
	var loose []func() error // einzelne Dateien der obersten Ebene kommen zuletzt
	for _, so := range sources {
		target := dstDir
		if !so.contents {
			target = filepath.Join(dstDir, filepath.Base(so.path))
		}
		if samePath(so.path, target) {
			return nil, fmt.Errorf("Quelle und Ziel sind identisch: %s", so.path)
		}
		if isInside(target, so.path) {
			return nil, fmt.Errorf("Ziel liegt innerhalb der Quelle: %s", so.path)
		}
		info, err := rdLstat(so.path)
		if errors.Is(err, fs.ErrPermission) { // kein Zugriff: überspringen und melden
			s.note("Kein Zugriff, ausgelassen: %s", so.path)
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !so.contents {
			loose = append(loose, func() error { return s.walk(so.path, target, info, false, -1, up) })
			continue
		}
		if err := s.walk(so.path, target, info, so.contents, -1, up); err != nil {
			return nil, err
		}
	}
	for _, f := range loose {
		if err := f(); err != nil {
			return nil, err
		}
	}
	return &s.p, nil
}

func (s *scanner) note(format string, a ...any) {
	s.p.problems = append(s.p.problems, fmt.Sprintf(format, a...))
}

// walk geht zuerst in die Unterordner und nimmt danach die Dateien des Ordners:
// bis ans Ende des ersten Astes, ein Schritt zurück, nächster Ast.
func (s *scanner) walk(src, dst string, info fs.FileInfo, driveRoot bool, dir int, up *destDir) error {
	if s.cancel.Load() {
		return errCancelled
	}
	// Laufwerkswurzeln selbst dürfen Einhängepunkte sein, alles darunter nicht:
	// Verknüpfungen könnten im Kreis führen.
	if !driveRoot && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket) != 0 {
		s.note("Verknüpfung/Sonderdatei ausgelassen: %s", src)
		return nil
	}
	if info.IsDir() || driveRoot {
		me := len(s.p.dirs)
		s.p.dirs = append(s.p.dirs, dirItem{src, dst, info.ModTime(), driveRoot})
		entries, err := rdDir(src)
		if err != nil {
			s.note("Ordner nicht lesbar: %s: %v", src, err)
		}
		here := &destDir{path: dst, up: up, lister: s}
		if driveRoot { // Inhalt eines Laufwerks: dst ist der Zielordner selbst
			here.up = nil
		}
		var files []func() error
		for _, e := range entries {
			if driveRoot && systemNames[strings.ToLower(e.Name())] {
				s.p.skip(filepath.Join(src, e.Name()), -1, me, stSys)
				continue
			}
			in, err := e.Info()
			if err != nil {
				s.note("Nicht lesbar: %s: %v", filepath.Join(src, e.Name()), err)
				continue
			}
			visit := func() error {
				return s.walk(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), in, false, me, here)
			}
			if !in.IsDir() {
				files = append(files, visit)
			} else if err := visit(); err != nil {
				return err
			}
		}
		for _, f := range files {
			if err := f(); err != nil {
				return err
			}
		}
		return nil
	}
	if info.Size() == 0 && neverEmpty(src) && info.Mode().IsRegular() {
		s.p.blank(src, dir)
		return nil
	}
	it := fileItem{src: src, dst: dst, size: info.Size(), mtime: info.ModTime(), dir: dir}
	s.found.Add(1)
	s.foundSize.Add(it.size)
	if s.mech && len(s.p.dirs) >= planDirs {
		up.load()
		if up.lacks(filepath.Base(dst)) { // neu
			s.saved++
			s.p.files = append(s.p.files, it)
			s.p.bytes += it.size
			s.todo.Add(it.size)
			return nil
		}
		if up.same(&it) {
			s.saved++
			s.p.identical++
			s.p.sameBytes += it.size
			s.p.skip(src, it.size, dir, stSame)
			return nil
		}
	}
	if have, err := rdLstat(dst); err == nil {
		if si, e := rdStat(src); e == nil && sameFile(src, si, dst, have) {
			s.note("Quelle und Ziel sind dieselbe Datei, ausgelassen: %s", src)
			return nil
		}
		if have.IsDir() {
			s.note("Ziel ist ein Ordner, Datei ausgelassen: %s", dst)
			return nil
		}
		diff := it.mtime.Sub(have.ModTime())
		if have.Mode().IsRegular() && have.Size() == it.size && sameTime(&it, have.ModTime()) {
			s.p.identical++
			s.p.sameBytes += it.size
			s.p.skip(src, it.size, dir, stSame)
			return nil
		}
		it.conflict, it.oldSize, it.oldTime = true, have.Size(), have.ModTime()
		it.newer = diff > 2*time.Second
		it.larger = it.size > have.Size()
		s.p.conflicts++
	}
	s.p.files = append(s.p.files, it)
	s.p.bytes += it.size
	s.todo.Add(it.size)
	return nil
}

// topDown sortiert auf die klassische Reihenfolge um: oberste Ordner zuerst.
func (p *plan) topDown() {
	slices.SortStableFunc(p.files, func(a, b fileItem) int { return a.dir - b.dir })
}

// apply behandelt Konfliktdateien (vorhanden, aber anders) gemäß Auswahl und
// gibt die Zahl der ausgelassenen zurück. Identische (gleiche Größe + Zeit)
// wurden schon beim Einlesen übersprungen und sind hier gar nicht enthalten.
func (p *plan) apply(po policy) int {
	if po == policyOverwrite {
		return 0 // alle abweichenden überschreiben
	}
	taken := map[string]bool{}
	keep := p.files[:0]
	skipped := 0
	for _, f := range p.files {
		if f.conflict {
			switch po {
			case policyDuplicate:
				f.dst = freeDupName(f.dst, taken) // Original bleibt, Quelle als „ (N)" daneben
			case policyLarger:
				if !f.larger { // Quelle nicht größer -> vorhandene behalten
					skipped++
					p.bytes -= f.size
					p.kept(&f, f.dir)
					continue
				}
			case policyNewer:
				if !f.newer { // Quelle nicht neuer -> vorhandene behalten
					skipped++
					p.bytes -= f.size
					p.kept(&f, f.dir)
					continue
				}
			default: // policySkip: abweichende überspringen, vorhandene behalten
				skipped++
				p.bytes -= f.size
				p.kept(&f, f.dir)
				continue
			}
		}
		keep = append(keep, f)
	}
	p.files = keep
	return skipped
}

// freeDupName findet den nächsten freien Namen „Name (1).ext", „Name (2).ext" …,
// der weder am Ziel existiert noch in diesem Durchlauf schon vergeben wurde.
func freeDupName(dst string, taken map[string]bool) string {
	dir, name := filepath.Split(dst)
	for i := 1; ; i++ {
		cand := dir + numbered(dir, name, i)
		if taken[cand] {
			continue
		}
		if _, err := rdLstat(cand); err == nil {
			continue // existiert schon am Ziel
		}
		taken[cand] = true
		return cand
	}
}
