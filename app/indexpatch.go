package app

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Ändert Medusa selbst etwas auf einem Laufwerk, wird im Index nur das
// Geänderte nachgetragen. Der Rest gilt weiter: Die Sammelansichten kennen den
// Weg zu jeder Datei und suchen nicht das ganze Laufwerk neu ab.
type idxChange struct {
	flat map[string]bool // Ordner, deren Dateien neu gelesen werden
	tree map[string]bool // Ordner samt Unterordnern
	gone map[string]bool // Datei oder Ordner ist weg
}

func (c *idxChange) add(m *map[string]bool, paths ...string) {
	for _, p := range paths {
		if p == "" || isDevicePath(p) || discView(p) || isLocalAgg(p) {
			continue
		}
		if *m == nil {
			*m = map[string]bool{}
		}
		(*m)[filepath.Clean(p)] = true
		sums.drop(p)
	}
}

// files: Diese Dateien kamen dazu oder wurden geändert.
func (c *idxChange) files(paths ...string) {
	for _, p := range paths {
		if p != "" {
			c.add(&c.flat, filepath.Dir(p))
		}
	}
}

// removed: Diese Einträge wurden gelöscht (was noch da ist, bleibt).
func (c *idxChange) removed(paths ...string) {
	for _, p := range paths {
		if _, err := os.Lstat(lp(p)); os.IsNotExist(err) {
			c.add(&c.gone, p)
		}
	}
}

// moved: aus from wurde to (Datei oder Ordner).
func (c *idxChange) moved(from, to string) {
	c.add(&c.gone, from)
	if st, err := os.Lstat(lp(to)); err == nil && st.IsDir() {
		c.add(&c.tree, to)
	} else {
		c.files(to)
	}
}

// ofPlan: ein fertiger (oder abgebrochener) Kopierauftrag.
func (c *idxChange) ofPlan(p *plan, move bool) {
	was := map[string]bool{}
	for _, f := range p.files {
		for _, path := range []string{f.dst, f.src} {
			if d := filepath.Dir(path); !was[d] && (move || path == f.dst) && !isDevicePath(path) {
				was[d] = true
				sums.drop(d)
			}
		}
	}
	for _, f := range p.files {
		if kindOf(f.src) != 0 {
			c.files(f.dst)
			if move {
				c.files(f.src)
			}
		}
	}
}

var (
	idxPatchMu sync.Mutex // Nachträge nacheinander
	idxLate    []idxChange
	idxScans   int // laufende Suchen: Sie haben die Änderung vielleicht verpasst (idxMu)
)

// apply trägt die Änderungen im Hintergrund nach.
func (c idxChange) apply() {
	if idxOff.Load() || len(c.flat)+len(c.tree)+len(c.gone) == 0 {
		return
	}
	idxMu.Lock()
	if idxScans > 0 {
		idxLate = append(idxLate, c)
	}
	idxMu.Unlock()
	if len(c.tree) == 0 && len(c.flat) <= 2 && idxPatchMu.TryLock() { // Kleinigkeit: gleich
		idxPatchMu.Unlock()
		if c.now() {
			idxChanged.Store(true)
		}
		return
	}
	go func() {
		backgroundIO()
		if c.now() {
			idxChanged.Store(true)
			wake()
		}
	}()
}

func (c idxChange) now() (changed bool) {
	idxPatchMu.Lock()
	defer idxPatchMu.Unlock()
	roots := map[string]bool{}
	for _, m := range []map[string]bool{c.flat, c.tree, c.gone} {
		for p := range m {
			roots[idxKey(volumeRoot(p))] = true
		}
	}
	for key := range roots {
		idxMu.Lock()
		old := idxDrives[key]
		idxMu.Unlock()
		if old == nil {
			continue
		}
		start := time.Now()
		di := *old
		di.Files = c.files2(old)
		idxMu.Lock()
		ok := idxDrives[key] == old
		if ok {
			idxDrives[key] = &di
		}
		idxMu.Unlock()
		if ok { // sonst hat eine neue Suche übernommen, die trägt selbst nach
			changed = true
			dbgIndex("Index %s: %d Ordner nachgetragen in %v", di.Root, len(c.flat)+len(c.tree), time.Since(start).Round(time.Millisecond))
			di.save()
		}
	}
	return changed
}

// under: Liegt path in einem der Ordner (oder ist er es selbst)?
func under(m map[string]bool, path string) bool {
	for len(m) > 0 {
		if m[path] {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			break
		}
		path = up
	}
	return false
}

func idxFold(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for p := range m {
		out[destKey(p)] = true
	}
	return out
}

func (c idxChange) files2(d *driveIdx) []idxFile {
	key := idxKey(d.Root)
	gone, tree, flat := idxFold(c.gone), idxFold(c.tree), map[string]bool{}
	var add []idxFile
	take := func(full string, de fs.DirEntry) {
		if f, ok := idxEntry(d.Root, full, de); ok {
			add = append(add, f)
		}
	}
	for p := range c.tree {
		if idxKey(volumeRoot(p)) == key && !idxSkipped(d.Root, p) && !under(tree, destKey(filepath.Dir(p))) {
			walkMedia(p, false, idxOff.Load, func(full string, de fs.DirEntry) {
				if !idxSkipped(d.Root, filepath.Dir(full)) {
					take(full, de)
				}
			})
		}
	}
	for p := range c.flat {
		if idxKey(volumeRoot(p)) != key || idxSkipped(d.Root, p) || under(tree, destKey(p)) {
			continue
		}
		l, err := os.ReadDir(lp(p))
		if err != nil && !os.IsNotExist(err) {
			continue // gerade nicht lesbar: Bisheriges behalten
		}
		flat[destKey(p)] = true
		for _, de := range l {
			if !de.IsDir() && de.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
				take(filepath.Join(p, de.Name()), de)
			}
		}
	}
	out := make([]idxFile, 0, len(d.Files)+len(add))
	for _, f := range d.Files {
		full := destKey(filepath.Join(d.Root, f.Rel))
		if !flat[filepath.Dir(full)] && !under(gone, full) && !under(tree, full) {
			out = append(out, f)
		}
	}
	return append(out, add...)
}

// idxSkipped: Diesen Ordner lässt die Suche über das ganze Laufwerk aus.
func idxSkipped(root, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	if err != nil || rel == "." {
		return err != nil
	}
	up := filepath.Clean(root)
	for _, n := range strings.Split(rel, string(filepath.Separator)) {
		if mediaSkipDir(root, up, n, true) {
			return true
		}
		up = filepath.Join(up, n)
	}
	return false
}

// idxCatchUp: Was sich während einer Suche geändert hat, danach noch einmal.
func idxCatchUp() {
	idxMu.Lock()
	idxScans = max(idxScans-1, 0)
	late := idxLate
	if idxScans == 0 {
		idxLate = nil
	}
	idxMu.Unlock()
	var all idxChange
	for _, c := range late {
		for _, m := range []struct {
			to   *map[string]bool
			from map[string]bool
		}{{&all.flat, c.flat}, {&all.tree, c.tree}, {&all.gone, c.gone}} {
			if *m.to == nil {
				*m.to = map[string]bool{}
			}
			maps.Copy(*m.to, m.from)
		}
	}
	for p := range all.gone { // inzwischen wieder da?
		if _, err := os.Lstat(lp(p)); err == nil {
			delete(all.gone, p)
		}
	}
	if len(late) > 0 {
		all.now()
	}
}

func indexGone(paths []string) {
	var c idxChange
	c.removed(paths...)
	c.apply()
}

func indexMoved(from, to string) {
	var c idxChange
	c.moved(from, to)
	c.apply()
}
