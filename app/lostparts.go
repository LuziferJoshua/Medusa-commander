package app

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Verlorene Bereiche suchen: Hat Windows eine Platte „initialisiert“ oder kurz formatiert,
// fehlt nur das Verzeichnis, wo die Bereiche liegen. Die Kennungen von NAS-Verbünden und
// Linux stehen meist noch da. Medusa sucht sie und merkt sich die Stellen selbst, auf die
// Platte schreibt es nichts.

const lostNo = 101 // ab hier zählen gefundene Bereiche

type lostHit struct {
	start, size int64
	rank        int   // 0 = Verbund, 1 = LVM, 2 = ext, 3 = ext, nur noch die Zweitschrift
	tail        int64 // Verbund im alten Format: hier stehen die Angaben, der Anfang ist unbekannt
	guess       int64 // vermuteter Anfang dazu, -1 = keiner
	alt         int64 // ext: Größe des Ganzen
	seen        int64 // hier stand die Kennung
}

type lostScan struct {
	d    lxDisk
	hits []lostHit
	at   atomic.Int64 // schon gelesen
	bad  atomic.Int64
	good atomic.Bool // wenigstens etwas gelesen
	gone atomic.Bool // Platte antwortet nicht mehr oder ist gesperrt
	done [][2]int64
}

// extHead: sieht b wie der Kopf eines ext-Dateisystems aus?
func extHead(b []byte) (bs, total, group int64, ok bool) {
	le := binary.LittleEndian
	if len(b) < 1024 || le.Uint16(b[56:]) != 0xEF53 || le.Uint32(b[24:]) > 6 || le.Uint32(b[76:]) > 1 {
		return
	}
	bs = 1024 << le.Uint32(b[24:])
	first := le.Uint32(b[20:])
	if per := int64(le.Uint32(b[32:])); per < 256 || per > 8*bs || le.Uint32(b[40:]) == 0 || first > 1 || (first == 1) != (bs == 1024) {
		return
	}
	blocks := uint64(le.Uint32(b[4:]))
	if le.Uint32(b[96:])&extIn64 != 0 {
		blocks |= uint64(le.Uint32(b[0x150:])) << 32
	}
	if blocks < 64 || blocks > 1<<40 {
		return
	}
	return bs, int64(blocks) * bs, int64(le.Uint16(b[90:])), true
}

// extSecond: so weit hinter dem Anfang steht die erste Zweitschrift.
func extSecond(b []byte, bs int64) int64 {
	return (int64(binary.LittleEndian.Uint32(b[32:])) + int64(binary.LittleEndian.Uint32(b[20:]))) * bs
}

// mdSum: Prüfsumme der Verbund-Angaben (Format 1).
func mdSum(b []byte) bool {
	le := binary.LittleEndian
	n := 256 + 2*int(le.Uint32(b[220:]))
	if n > len(b) || n < 256 {
		return false
	}
	var sum uint64
	i := 0
	for ; i+4 <= n; i += 4 {
		if i != 216 {
			sum += uint64(le.Uint32(b[i:]))
		}
	}
	if n-i == 2 {
		sum += uint64(le.Uint16(b[i:]))
	}
	return uint32(sum)+uint32(sum>>32) == le.Uint32(b[216:])
}

// look prüft einen Sektor, der eine Kennung enthalten könnte.
func (s *lostScan) look(pos int64, sector []byte) {
	le := binary.LittleEndian
	md, lvm := le.Uint32(sector) == mdMagic, string(sector[:8]) == "LABELONE"
	if !md && !lvm && le.Uint16(sector[56:]) != 0xEF53 {
		return
	}
	b := make([]byte, 4096)
	if n, _ := s.d.dev.ReadAt(b, pos); n < 1024 {
		return
	}
	add := func(h lostHit) {
		if h.start < 0 || h.rank < 2 && h.tail == 0 && h.size <= 0 {
			return
		}
		s.hits = append(s.hits, h)
	}
	switch {
	case md && le.Uint32(b[4:]) == 1:
		so, off, size := int64(le.Uint64(b[144:])), int64(le.Uint64(b[128:])), int64(le.Uint64(b[136:]))
		if so < 0 || so*512 > pos || off < 0 || size <= 0 || off > 1<<40 || size > 1<<40 || !mdSum(b) {
			return
		}
		h := lostHit{start: pos - so*512, size: (off + size) * 512}
		if so > 8 { // steht am Ende: Die Größe muss genau stimmen, damit mdLook es dort wiederfindet
			h.size = so*512 + 8192
		}
		add(h)
	case md && le.Uint32(b[4:]) == 0 && le.Uint32(b[8:]) == 90 && le.Uint32(b[40:]) > 0 && le.Uint32(b[40:]) < 28 && int32(le.Uint32(b[28:])) >= -1 && int32(le.Uint32(b[28:])) < 11:
		h := lostHit{tail: pos, guess: -1}
		if n := int64(le.Uint32(b[32:])) << 10; n > 0 && n%(64<<10) == 0 && n <= pos {
			h.guess = pos - n
		}
		add(h)
	case lvm && string(b[24:32]) == "LVM2 001" && le.Uint32(b[20:]) == 32:
		at := int64(le.Uint64(b[8:]))
		if at < 0 || at > 3 {
			return
		}
		add(lostHit{start: pos - at*512, size: int64(le.Uint64(b[64:])), rank: 1})
	default:
		bs, total, group, ok := extHead(b)
		if !ok {
			return
		}
		h := lostHit{start: pos - 1024, size: total, alt: total, rank: 2, seen: pos}
		second := extSecond(b, bs)
		if group == 1 {
			h.start, h.rank = pos-second, 3
			c := make([]byte, 1024)
			if h.start >= 0 && readAll(s.d.dev, c, h.start+1024) == nil {
				if _, _, _, ok := extHead(c); ok && bytes.Equal(c[104:120], b[104:120]) {
					h.rank = 2
				}
			}
		} else if group != 0 {
			return
		} else if total > second+bs && le.Uint32(b[92:])&0x200 == 0 { // im Journal stehen Abschriften des Kopfes, dazu gehört keine Zweitschrift
			c := make([]byte, 1024)
			if readAll(s.d.dev, c, h.start+second) == nil {
				if _, _, g, ok := extHead(c); !ok || g != 1 || !bytes.Equal(c[104:120], b[104:120]) {
					// Beim Streifen liegt die Zweitschrift auf einer anderen Stelle, dann zählt
					// der Kopf nur, um den Anfang eines alten Verbunds zu finden.
					h.rank = 9
				}
			}
		}
		add(h)
	}
}

// read liest [from, to), was davon noch nicht gelesen ist.
func (s *lostScan) read(from, to int64, stop func() bool) bool {
	from, to = max(from, 0)&^(1<<20-1), min(to, s.d.size)
	buf := make([]byte, 1<<20)
	for at := from; at < to; {
		if stop() {
			return false
		}
		if i := slices.IndexFunc(s.done, func(x [2]int64) bool { return at >= x[0] && at < x[1] }); i >= 0 {
			at = s.done[i][1]
			continue
		}
		n := min(int64(len(buf)), s.d.size-at)
		got, err := s.d.dev.ReadAt(buf[:n], at)
		if got > 0 {
			s.good.Store(true)
		}
		if err != nil && (isGone(err) || !s.good.Load()) {
			s.gone.Store(true)
			return false
		}
		if int64(got) < n { // um die kaputte Stelle herum weiter
			s.bad.Add(1)
			for i := int64(got) &^ (salvStep - 1); i < n && !stop(); i += salvStep {
				part := buf[i:min(i+salvStep, n)]
				if k, _ := s.d.dev.ReadAt(part, at+i); k < len(part) {
					clear(part[k:])
				}
			}
		}
		for i := 0; i+512 <= int(n); i += 512 {
			b := buf[i : i+512]
			if b[56] == 0x53 && b[57] == 0xEF || b[0] == 0xfc && b[1] == 0x4e || b[0] == 'L' && b[1] == 'A' {
				s.look(at+int64(i), b)
			}
		}
		at += n
		s.at.Add(n)
	}
	s.done = append(s.done, [2]int64{from, to})
	return true
}

// lostSort macht aus den Funden aller Platten die Bereiche je Platte.
func lostSort(all []*lostScan) map[*lostScan][]lxSlice {
	out := map[*lostScan][]lxSlice{}
	var starts []lostHit // für das alte Format: Dort beginnt ein ext, das größer ist als eine Platte
	for _, s := range all {
		for _, h := range s.hits {
			if h.alt > 0 && h.tail == 0 {
				starts = append(starts, h)
			}
		}
	}
	for _, s := range all {
		var l []lostHit
		for _, h := range s.hits {
			if h.tail > 0 {
				best := h.guess
				for _, x := range starts { // Verbund mit zwei bis acht Platten
					room := h.tail - x.start
					if n := x.alt / max(room, 1); room > 0 && room%(64<<10) == 0 && x.alt > room && n >= 1 && n <= 8 && x.alt > room*(n+1)*98/100 && x.alt <= room*(n+1) {
						best = x.start
					}
				}
				if best < 0 {
					continue
				}
				h.start, h.size = best, h.tail-best+64<<10
			}
			if h.rank < 9 && h.start < s.d.size {
				l = append(l, h)
			}
		}
		slices.SortStableFunc(l, func(a, b lostHit) int { return cmp.Or(a.rank-b.rank, cmp.Compare(b.size, a.size)) })
		var keep []lostHit
		for _, h := range l {
			// Liegt eine Zweitschrift in einem Verbund, gehört sie zu ihm. Der daraus errechnete
			// Anfang stimmt dann nicht, denn die andere Hälfte steht auf der anderen Platte.
			if !slices.ContainsFunc(keep, func(k lostHit) bool {
				in := func(x int64) bool { return x >= k.start && x < k.start+k.size }
				return in(h.start) || h.rank == 3 && in(h.seen)
			}) {
				keep = append(keep, h)
			}
		}
		slices.SortFunc(keep, func(a, b lostHit) int { return cmp.Compare(a.start, b.start) })
		for i, h := range keep[:min(len(keep), 60)] {
			out[s] = append(out[s], lxSlice{lostNo + i, h.start, min(h.size, s.d.size-h.start)})
		}
	}
	return out
}

// lostEnough: Der große Bereich ist da und passt auf diese eine Platte. Ein Dateisystem, das
// darüber hinausgeht, gehört zu einem Verbund, dessen Angaben vielleicht noch fehlen.
func lostEnough(s *lostScan, l []lxSlice) bool {
	return slices.ContainsFunc(l, func(x lxSlice) bool {
		return x.size > s.d.size*6/10 && slices.ContainsFunc(s.hits, func(h lostHit) bool {
			return h.start == x.off && (h.rank < 2 || h.start+h.alt <= s.d.size) || h.tail > x.off
		})
	})
}

// lostSearch sucht erst dort, wo es meistens steht: am Anfang und am Ende. Fehlt dann noch
// der große Bereich, folgt der Rest.
func lostSearch(all []*lostScan, stop func() bool, phase func(string)) {
	const gb = 1 << 30
	for i, st := range []struct {
		name string
		part func(size int64) (from, to int64)
	}{
		{"Anfang der Platten", func(int64) (int64, int64) { return 0, 5 * gb / 2 }},
		{"Ende der Platten", func(n int64) (int64, int64) { return n - 3*gb/2, n }},
		{"Weiter am Ende", func(n int64) (int64, int64) { return n - 12*gb, n }},
		{"Ganze Platten", func(n int64) (int64, int64) { return 0, n }},
	} {
		phase(st.name)
		now := lostSort(all)
		var wg sync.WaitGroup
		for _, s := range all {
			if i < 2 || !lostEnough(s, now[s]) {
				wg.Go(func() {
					from, to := st.part(s.d.size)
					s.read(from, to, stop)
				})
			}
		}
		wg.Wait()
		if stop() {
			return
		}
	}
}

// ---- gemerkte Bereiche ----

type lostSlice struct{ Off, Size int64 }

var lostMem struct {
	mu     sync.Mutex
	loaded bool
	m      map[string][]lostSlice // Aufteilung der Platte → Bereiche
}

func lostFile() string { return filepath.Join(appDir(), "gefundene-bereiche.json") }

func lostLoad() { // mu gehalten
	if !lostMem.loaded {
		lostMem.loaded, lostMem.m = true, map[string][]lostSlice{}
		if b, err := os.ReadFile(lostFile()); err == nil && json.Unmarshal(b, &lostMem.m) != nil || lostMem.m == nil {
			lostMem.m = map[string][]lostSlice{}
		}
	}
}

func lostOf(sig string) (l []lxSlice) {
	lostMem.mu.Lock()
	defer lostMem.mu.Unlock()
	lostLoad()
	for i, x := range lostMem.m[sig] {
		l = append(l, lxSlice{lostNo + i, x.Off, x.Size})
	}
	return l
}

// lostKeep merkt sie sich. Zwei gleiche leere Platten kann man an der Aufteilung nicht
// unterscheiden, darum kommen neue dazu, statt die alten zu ersetzen: Was auf einer Platte
// nicht stimmt, übergeht lxRead.
func lostKeep(sig string, l []lxSlice) {
	lostMem.mu.Lock()
	defer lostMem.mu.Unlock()
	lostLoad()
	for _, x := range l {
		if y := (lostSlice{x.off, x.size}); !slices.Contains(lostMem.m[sig], y) {
			lostMem.m[sig] = append(lostMem.m[sig], y)
		}
	}
	if b, err := json.Marshal(lostMem.m); err == nil {
		os.WriteFile(lostFile(), b, 0o644)
	}
}

// ---- ext mit überschriebenem Kopf ----

type patched struct {
	r  io.ReaderAt
	at []int64
	b  [][]byte
}

func (p patched) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.r.ReadAt(b, off)
	for i, at := range p.at {
		lo, hi := max(at, off), min(at+int64(len(p.b[i])), off+int64(n))
		if lo < hi {
			copy(b[lo-off:hi-off], p.b[i][lo-at:])
		}
	}
	return n, err
}

// extBackup: Ist der Anfang überschrieben, steht das Wichtigste noch einmal weiter hinten.
// nil = auch dort nichts.
func extBackup(r io.ReaderAt) io.ReaderAt {
	le := binary.LittleEndian
	for bs := int64(1024); bs <= 64<<10; bs *= 2 {
		at := 8 * bs * bs
		if bs == 1024 {
			at += bs
		}
		b := make([]byte, 1024)
		if readAll(r, b, at) != nil {
			continue
		}
		have, total, group, ok := extHead(b)
		if !ok || have != bs || group != 1 || extSecond(b, bs) != at {
			continue
		}
		p := patched{r, []int64{1024}, [][]byte{b}}
		if incompat := le.Uint32(b[96:]); incompat&0x10 == 0 { // sonst liegt die Gruppenliste verstreut
			desc := int64(32)
			if incompat&extIn64 != 0 {
				desc = max(int64(le.Uint16(b[0xFE:])), 32)
			}
			per := int64(le.Uint32(b[32:])) * bs
			g := make([]byte, min(((total+per-1)/per*desc+bs-1)/bs*bs, 64<<20))
			if readAll(r, g, at+bs) == nil {
				p.at, p.b = append(p.at, int64(le.Uint32(b[20:])+1)*bs), append(p.b, g)
			}
		}
		return p
	}
	return nil
}

// ---- Fenster ----

const lostMenu = "Verlorene NAS- und Linux-Bereiche suchen ..."

func (a *app) lostParts() {
	const title = "Verlorene Bereiche suchen"
	var disks []lxDisk
	if a.fault(a.busy("Platten werden aufgelistet", func(func() bool, func(string)) error {
		lx.busy.Lock()
		defer lx.busy.Unlock()
		disks = lxDisks()
		return nil
	})); len(disks) == 0 {
		a.message(title, "Keine Platte gefunden. Medusa braucht dafür Administrator-Rechte.")
		return
	}
	slices.SortFunc(disks, func(a, b lxDisk) int { return a.number - b.number })
	letters, known := map[int][]string{}, map[int]bool{}
	for _, d := range a.drives {
		if lxIs(d.root) {
			continue
		}
		if n, _, ok := lxVolume(d.root); ok {
			letters[n] = append(letters[n], strings.TrimRight(d.root, `\`))
		}
	}
	for _, p := range lxParts() {
		if p.fs != nil && p.size > p.disk.size/2 {
			known[p.disk.number] = true
		}
	}
	on := make([]bool, len(disks))
	var fs []field
	for i, d := range disks {
		what := "ohne Laufwerksbuchstaben"
		if l := letters[d.number]; len(l) > 0 {
			what = strings.Join(l, " ")
		}
		if known[d.number] {
			what += ", Linux erkannt"
		}
		on[i] = len(letters[d.number]) == 0 && !known[d.number]
		fs = append(fs, field{fmt.Sprintf("Platte %d, %s", d.number, human(d.size)), func() string { return map[bool]string{true: "suchen", false: "–"}[on[i]] + "  (" + what + ")" },
			func(int) { on[i] = !on[i] }, "Schaltet um, ob Medusa auf dieser Platte sucht. Vorgewählt sind Platten, auf denen Windows und Medusa nichts erkennen."})
	}
	if !a.form(title, []string{"Für NAS- und Linux-Platten, die Windows initialisiert oder kurz", "formatiert hat. Medusa liest nur, es schreibt nichts darauf.", "Bei einem NAS bitte alle Platten daraus zugleich anschließen."}, fs, "suchen") {
		return
	}
	var all []*lostScan
	for i, d := range disks {
		if on[i] {
			all = append(all, &lostScan{d: d})
		}
	}
	if len(all) == 0 {
		return
	}
	cut := false
	a.busyLive("", "   (behält, was bis dahin gefunden ist)", 72, len(all)+3, nil, func(stop func() bool, show func(string, []string)) error {
		var step atomic.Value
		step.Store("")
		end := make(chan struct{})
		go func() {
			lostSearch(all, stop, func(s string) { step.Store(s) })
			close(end)
		}()
		for {
			l := []string{"Suche: " + step.Load().(string), ""}
			for _, s := range all {
				t := fmt.Sprintf("Platte %d: %s von %s gelesen", s.d.number, human(s.at.Load()), human(s.d.size))
				if n := s.bad.Load(); n > 0 {
					t += fmt.Sprintf(", %d Stellen unlesbar", n)
				}
				l = append(l, t)
			}
			show(title, l)
			select {
			case <-end:
				cut = stop()
				return nil
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	a.lostShow(title, all, cut)
}

// lostShow trägt die Funde ein und sagt, was daraus wurde.
func (a *app) lostShow(title string, all []*lostScan, cut bool) {
	n := 0
	found := lostSort(all)
	mine := map[int]bool{}
	for _, s := range all {
		n += len(found[s])
		mine[s.d.number] = true
		if len(found[s]) > 0 {
			lostKeep(s.d.sig, found[s])
		}
	}
	early := ""
	if cut {
		early = "\n\nDie Suche war noch nicht zu Ende. Beim nächsten Mal weiter laufen lassen, dann findet Medusa vielleicht mehr."
	}
	for _, s := range all {
		if s.gone.Load() {
			early += fmt.Sprintf("\n\nPlatte %d ließ sich nicht zu Ende lesen. Bitte Medusa als Administrator starten und das Kabel prüfen.", s.d.number)
		}
	}
	if n == 0 {
		a.message(title, "Keine Bereiche von einem NAS oder von Linux gefunden."+early)
		return
	}
	a.fault(a.busy("Gefundene Bereiche werden gelesen", func(func() bool, func(string)) error {
		lx.busy.Lock()
		for _, s := range all {
			delete(lx.sigs, s.d.number)
		}
		lx.busy.Unlock()
		lxPlug()
		return nil
	}))
	var ok, bad []string
	for _, p := range lxParts() {
		if !mine[p.disk.number] {
			continue
		}
		t := fmt.Sprintf("%s, %s", p.name, human(p.size))
		if p.fs != nil {
			ok = append(ok, "• "+t)
		} else if p.err != nil {
			bad = append(bad, "• "+t+": "+p.err.Error())
		}
	}
	a.reload()
	if len(ok) == 0 && len(bad) == 0 {
		a.message(title, "Es gibt noch Spuren von Bereichen, aber keinen, den Medusa lesen kann."+early)
		return
	}
	t := ""
	if len(ok) > 0 {
		t = "Lesbar und jetzt hinter dem Knopf L zu finden:\n" + strings.Join(ok[:min(len(ok), 8)], "\n") + "\n\nBitte zuerst alles Wichtige auf eine andere Platte kopieren und auf diese hier nichts schreiben. Medusa merkt sich die Stellen."
	}
	if len(bad) > 0 {
		t = strings.TrimSpace(t + "\n\nGefunden, aber nicht lesbar:\n" + strings.Join(bad[:min(len(bad), 3)], "\n"))
	}
	a.message(title, t+early)
}
