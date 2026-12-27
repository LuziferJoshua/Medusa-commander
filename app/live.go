package app

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Was gerade kopiert wird, erscheint schon währenddessen im Zielfenster. Bei Kopien am PC
// ohne die Platte zu fragen: Medusa weiß ja, was es dort angelegt hat.

const (
	liveEvery = 2 * time.Second
	liveRead  = 5 * time.Second // Kopie vom Handy: Zielordner neu lesen
)

// liveFiles merkt sich fertige Dateien, soweit sie eines der beiden Fenster angehen.
type liveFiles struct {
	mu   sync.Mutex
	path [2]string
	got  [2]map[string]entry // Name im Fenster (klein) → Eintrag
}

var live liveFiles

// watch: Diese Ordner sind gerade zu sehen, "" = keiner.
func (l *liveFiles) watch(paths [2]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, p := range paths {
		if l.path[i] != p {
			l.path[i], l.got[i] = p, nil
		}
	}
}

// add: dst ist fertig. Liegt es tiefer, ist im Fenster der Ordner auf dem Weg dorthin neu.
func (l *liveFiles) add(dst string, size int64, mtime time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, p := range l.path {
		if p == "" || !isInside(dst, p) {
			continue
		}
		rel, err := filepath.Rel(p, dst)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		name, _, deeper := strings.Cut(rel, string(filepath.Separator))
		e := entry{name: name, size: size, mtime: mtime, created: time.Now()}
		if deeper {
			e = entry{name: name, dir: true, size: -1, mtime: time.Now(), created: time.Now()}
		}
		if l.got[i] == nil {
			l.got[i] = map[string]entry{}
		}
		l.got[i][strings.ToLower(name)] = e
	}
}

func (l *liveFiles) take(i int, path string) map[string]entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path[i] != path {
		return nil
	}
	m := l.got[i]
	l.got[i] = nil
	return m
}

// merge fügt neue Einträge ein. Auswahl, Markierungen und Blätterstand bleiben. Die Liste
// entsteht neu, damit Zeiger in die alte gültig bleiben.
func (p *panel) merge(add map[string]entry) bool {
	changed := false
	list := slices.Clone(p.entries)
	for i := range list {
		e := &list[i]
		if e.up || e.quick {
			continue
		}
		k := strings.ToLower(e.name)
		if n, ok := add[k]; ok {
			delete(add, k)
			if !e.dir && !n.dir && (e.size != n.size || !e.mtime.Equal(n.mtime)) {
				e.size, e.mtime, changed = n.size, n.mtime, true
			}
		}
	}
	for _, e := range add {
		e.hidden = strings.HasPrefix(e.name, ".")
		list, changed = append(list, e), true
	}
	if !changed {
		return false
	}
	name, quick := "", false
	if e := p.current(); e != nil {
		name, quick = e.name, e.up || e.quick
	}
	row := p.cur - p.top
	head := 0
	for head < len(list) && (list[head].up || list[head].quick) {
		head++
	}
	p.entries = slices.Clone(list[head:])
	p.order()
	p.entries = append(list[:head:head], p.entries...)
	if !quick {
		for i, e := range p.entries {
			if !e.quick && !e.up && e.name == name {
				p.cur, p.top = i, max(i-row, 0)
				break
			}
		}
	}
	return true
}

// livePaths: die Fenster, in denen etwas auftauchen kann. Handys, Images, Sammelansichten
// und der Verzeichnisbaum gehören nicht dazu.
func (a *app) livePaths() (l [2]string) {
	for i, p := range a.p {
		if p.path != "" && p.path != computerPath && !p.tree && !isDevicePath(p.path) && !discView(p.path) && !isLocalAgg(p.path) {
			l[i] = p.path
		}
	}
	return l
}

// applyLive zeigt, was seit dem letzten Mal fertig wurde.
func (a *app) applyLive(now time.Time) (changed bool) {
	paths := a.livePaths()
	live.watch(paths)
	if now.Sub(a.liveAt) < liveEvery {
		return false
	}
	a.liveAt = now
	for i, p := range a.p {
		if m := live.take(i, paths[i]); paths[i] != "" && len(m) > 0 && p.merge(m) {
			changed = true
		}
	}
	return changed
}

// readLive liest beim Kopieren vom Handy den Zielordner neu, wenn er zu sehen ist.
func (a *app) readLive(now time.Time) {
	if len(a.liveDirs) == 0 || now.Before(a.liveNext) {
		return
	}
	start := time.Now()
	for i, path := range a.livePaths() {
		p := a.p[i]
		if path == "" || !slices.ContainsFunc(a.liveDirs, func(d string) bool { return samePath(d, path) || isInside(d, path) || isInside(path, d) }) {
			continue
		}
		name, row := "", p.cur-p.top
		if e := p.current(); e != nil {
			name = e.name
		}
		if p.load(path, name) == nil {
			p.top = max(p.cur-row, 0)
		}
	}
	a.liveNext = now.Add(max(liveRead, 20*time.Since(start))) // große Ordner seltener
}
