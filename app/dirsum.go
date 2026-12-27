package app

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Summen der Ordner für die großen Symbole. Gezählt wird im Hintergrund, immer nur ein
// Ordner auf einmal, nur was zu sehen ist und nie während einer Kopie. Jeder Unterordner
// behält seine Summe: Wer hineingeht oder wiederkommt, löst kein zweites Lesen aus.

const (
	sumKeep  = time.Hour // danach zählt Medusa neu, wenn der Ordner wieder zu sehen ist
	sumMost  = 300000
	sumOther = 30 * time.Second // so bald noch einmal, wenn sich beim Zählen etwas geändert hat
)

type dirSum struct {
	size  int64
	mtime time.Time // des Ordners: anders = darin kam etwas dazu oder weg
	at    time.Time
}

type sumWant struct {
	path  string
	mtime time.Time
}

type dirSums struct {
	mu     sync.Mutex
	m      map[string]dirSum
	want   [2][]sumWant // je Fenster
	paused bool
	busy   bool
	now    string // wird gerade gezählt
	part   int64  // so viel davon schon
	gen    int    // steigt mit jeder Änderung durch Medusa
}

var sums = dirSums{m: map[string]dirSum{}}

func sumKey(path string) string {
	if path = filepath.Clean(path); runtime.GOOS == "windows" && !lxIs(path) {
		return strings.ToLower(path)
	}
	return path
}

// fresh: die gemerkte Summe, falls sie noch gilt. Nur ein neueres Datum zählt als Änderung:
// Das andere Fenster kann noch das alte zeigen, sonst ginge es ewig hin und her. Gesperrt
// aufrufen.
func (s *dirSums) fresh(w sumWant) (dirSum, bool) {
	d, ok := s.m[sumKey(w.path)]
	return d, ok && !w.mtime.After(d.mtime) && time.Since(d.at) < sumKeep
}

// show: der Text für die Ecke. Eine alte Summe bleibt stehen, bis die neue da ist.
func (s *dirSums) show(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.m[sumKey(path)]; ok {
		return human(d.size)
	}
	if s.now == path {
		return "… " + human(s.part)
	}
	return ""
}

// ask nennt die Ordner, die in Fenster i zu sehen sind.
func (s *dirSums) ask(i int, want []sumWant, paused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.want[i], s.paused = want, paused
	if !s.busy && !paused && s.next().path != "" {
		s.busy = true
		go s.run()
	}
}

func (s *dirSums) next() sumWant { // gesperrt aufrufen
	for _, l := range s.want {
		for _, w := range l {
			if _, ok := s.fresh(w); !ok {
				return w
			}
		}
	}
	return sumWant{}
}

// drop: In path hat sich etwas geändert, damit stimmen auch die Ordner darüber nicht mehr.
func (s *dirSums) drop(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	for p := filepath.Clean(path); ; {
		delete(s.m, sumKey(p))
		up := filepath.Dir(p)
		if up == p {
			return
		}
		p = up
	}
}

func (s *dirSums) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	clear(s.m)
}

func (s *dirSums) run() {
	backgroundIO()
	for {
		s.mu.Lock()
		w := s.next()
		if w.path == "" || s.paused {
			s.busy = false
			s.mu.Unlock()
			return
		}
		s.now, s.part = w.path, 0
		s.mu.Unlock()
		last := time.Now()
		_, ok := s.count(w, w.path, &last)
		s.mu.Lock()
		s.now = ""
		s.mu.Unlock()
		if ok {
			wake()
		}
	}
}

// goOn: false, wenn top nicht mehr zu sehen ist oder eine Kopie anfängt. Was bis dahin
// gezählt ist, bleibt gemerkt.
func (s *dirSums) goOn(top string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.paused && slices.ContainsFunc(append(s.want[0][:len(s.want[0]):len(s.want[0])], s.want[1]...), func(w sumWant) bool { return w.path == top })
}

func (s *dirSums) count(w sumWant, top string, last *time.Time) (sum int64, ok bool) {
	s.mu.Lock()
	d, known := s.fresh(w)
	gen := s.gen
	if known {
		s.part += d.size
	}
	s.mu.Unlock()
	if known {
		return d.size, true
	}
	if !s.goOn(top) {
		return 0, false
	}
	list, _ := rdDir(w.path) // nicht lesbar: zählt nichts
	own := int64(0)
	var dirs []sumWant
	for _, e := range list {
		if t := e.Type(); !t.IsRegular() && !t.IsDir() { // Verknüpfungen führen woandershin
			continue
		}
		in, err := e.Info()
		if err != nil {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, sumWant{filepath.Join(w.path, e.Name()), in.ModTime()})
		} else {
			own += in.Size()
		}
	}
	s.mu.Lock()
	s.part += own
	s.mu.Unlock()
	if time.Since(*last) > time.Second {
		*last = time.Now()
		wake()
	}
	for _, d := range dirs {
		n, ok := s.count(d, top, last)
		if !ok {
			return 0, false
		}
		sum += n
	}
	sum += own
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.path == top || len(s.m) < sumMost {
		at := time.Now()
		if s.gen != gen {
			at = at.Add(sumOther - sumKeep)
		}
		s.m[sumKey(w.path)] = dirSum{sum, w.mtime, at}
	}
	return sum, true
}

// sumsHere: Zählt Medusa in diesem Fenster die Ordner? Nicht am Handy, in Images und übers Netz.
func sumsHere(p *panel) bool {
	return p.thumbs && p.path != computerPath && !p.tree && !isDevicePath(p.path) && !discView(p.path) && !isLocalAgg(p.path) &&
		(lxIs(p.path) || isLocalDisk(volumeRoot(p.path)))
}
