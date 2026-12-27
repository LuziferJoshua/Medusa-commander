package app

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Platten aus einem NAS (QNAP, Synology …) und Linux-Verbünde, nur zum Lesen. Ein NAS
// teilt jede Platte auf: vorn kleine Bereiche für sein System, dahinter der große für
// die Daten. Den setzt Linux aus allen Platten zusammen (md), oft liegt darin noch eine
// weitere Verwaltung (LVM), und erst dann kommt das Dateisystem.

// mdSuper: die Angaben, die md auf jede Platte schreibt.
type mdSuper struct {
	uuid      string
	level     int // -1 aneinandergehängt, 0 abwechselnd (Striping), 1 gespiegelt
	disks     int
	role      int // Platz in der Reihe, -1 = Reserve
	chunk     int64
	off, size int64 // wo die Daten auf der Partition liegen
	layout    int   // 2 = neue Aufteilung bei verschieden großen Platten
	events    uint64
	tail      bool // Angaben stehen hinter den Daten
}

const mdMagic = 0xa92b4efc

// mdLook liest die Angaben von md, nil = keine.
func mdLook(r io.ReaderAt, size int64) *mdSuper {
	le := binary.LittleEndian
	for _, at := range []int64{4096, 0, (size/512 - 16) &^ 7 * 512} { // 1.2, 1.1, 1.0
		b := make([]byte, 4096)
		if at < 0 || at+4096 > size || readAll(r, b, at) != nil || le.Uint32(b) != mdMagic || le.Uint32(b[4:]) != 1 || int64(le.Uint64(b[144:]))*512 != at {
			continue
		}
		m := &mdSuper{uuid: fmt.Sprintf("%x", b[16:32]), level: int(int32(le.Uint32(b[72:]))), disks: int(le.Uint32(b[92:])), role: -1,
			chunk: int64(le.Uint32(b[88:])) * 512, off: int64(le.Uint64(b[128:])) * 512, size: int64(le.Uint64(b[136:])) * 512,
			events: le.Uint64(b[200:]), tail: at > m4k}
		if le.Uint32(b[8:])&4096 != 0 {
			m.layout = int(le.Uint32(b[76:]))
		}
		if n := int64(le.Uint32(b[160:])); n < int64(le.Uint32(b[220:])) && 256+2*n+2 <= 4096 {
			if x := le.Uint16(b[256+2*n:]); x < 0xFF00 {
				m.role = int(x)
			}
		}
		if m.off < 0 || m.size <= 0 || m.off+m.size > size {
			return nil
		}
		return m
	}
	at := (size/512&^127 - 128) * 512 // 0.90
	b := make([]byte, 4096)
	if at < 0 || readAll(r, b, at) != nil || le.Uint32(b) != mdMagic || le.Uint32(b[4:]) != 0 {
		return nil
	}
	w := func(i int) uint32 { return le.Uint32(b[4*i:]) }
	m := &mdSuper{uuid: fmt.Sprintf("%08x%08x%08x%08x", w(5), w(13), w(14), w(15)), level: int(int32(w(7))), disks: int(w(10)), role: int(int32(w(995))),
		chunk: int64(w(65)), size: at, events: uint64(w(40))<<32 | uint64(w(39)), tail: true}
	if m.level == 1 {
		m.size = min(at, int64(w(8))<<10)
	}
	if m.role >= m.disks {
		m.role = -1
	}
	return m
}

const m4k = 4096

// plan ist zusammengesetzt aus Stücken: ab at liegen n Byte bei off auf r.
type joinPiece struct {
	at, n int64
	r     io.ReaderAt
	off   int64
	all   []joinSide // gestreift: reihum je step Byte
	step  int64
	shift int64 // so viele Stücke versetzt beginnt die Reihe
}

type joinSide struct {
	r   io.ReaderAt
	off int64
}

// joined setzt mehrere Platten zu einer zusammen.
type joined struct {
	l    []joinPiece
	size int64
}

func (j *joined) add(p joinPiece) {
	p.at = j.size
	j.size += p.n
	j.l = append(j.l, p)
}

func (j *joined) ReadAt(p []byte, off int64) (done int, err error) {
	if off < 0 {
		return 0, errors.New("ungültige Stelle")
	}
	for done < len(p) {
		at := off + int64(done)
		if at >= j.size {
			return done, io.EOF
		}
		i, ok := slices.BinarySearchFunc(j.l, at, func(x joinPiece, at int64) int { return cmp.Compare(x.at, at) })
		if !ok {
			i--
		}
		x := &j.l[i]
		in := at - x.at
		n := min(int64(len(p)-done), x.n-in)
		r, from := x.r, x.off+in
		if x.all != nil {
			k, c := int64(len(x.all)), in/x.step
			s := x.all[(c+x.shift)%k]
			r, from = s.r, s.off+c/k*x.step+in%x.step
			n = min(n, x.step-in%x.step)
		}
		got, err := r.ReadAt(p[done:done+int(n)], from)
		if done += got; int64(got) < n {
			if err == nil || err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return done, err
		}
	}
	return done, nil
}

// lxMember: eine Partition, die zu etwas Größerem gehört.
type lxMember struct {
	part *lxPart
	r    io.ReaderAt
	size int64
	md   *mdSuper // nil: LVM liegt direkt darin
	key  string   // ändert sich, wenn eine andere Platte dahintersteckt
}

// mdJoin baut aus den Platten eines Verbunds das Ganze. l: je Platz eine.
func mdJoin(l []*lxMember) (*joined, error) {
	j, m := &joined{}, l[0].md
	size := func(x *lxMember) int64 {
		if m.chunk > 0 {
			return x.md.size / m.chunk * m.chunk
		}
		return x.md.size
	}
	if m.level == -1 {
		for _, x := range l {
			j.add(joinPiece{n: size(x), r: x.r, off: x.md.off})
		}
		return j, nil
	}
	if m.chunk < 512 || m.chunk%512 != 0 {
		return nil, errExtBad
	}
	for done := int64(0); ; { // sind die Platten verschieden groß, geht es mit den größeren weiter
		p := joinPiece{step: m.chunk}
		next := int64(0)
		for _, x := range l {
			if s := size(x); s > done {
				p.all = append(p.all, joinSide{x.r, x.md.off + done})
				if next == 0 || s < next {
					next = s
				}
			}
		}
		if len(p.all) == 0 {
			return j, nil
		}
		if p.n = (next - done) * int64(len(p.all)); m.layout != 2 {
			p.shift = j.size / m.chunk % int64(len(p.all)) // Linux vor 3.14 zählte einfach weiter
		}
		done = next
		j.add(p)
	}
}

// ---- LVM ----

// lvmNode ist ein Eintrag der Beschreibung: name { … } oder name = Wert.
type lvmNode struct {
	name string
	val  []string
	sub  []*lvmNode
}

func (n *lvmNode) at(name string) *lvmNode {
	if n != nil {
		for _, x := range n.sub {
			if x.name == name {
				return x
			}
		}
	}
	return nil
}

func (n *lvmNode) text(name string) string {
	if x := n.at(name); x != nil && len(x.val) > 0 {
		return x.val[0]
	}
	return ""
}

func (n *lvmNode) num(name string) int64 {
	v, _ := strconv.ParseInt(n.text(name), 10, 64)
	return v
}

func lvmParse(s string) *lvmNode {
	var words []string
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == 0:
			i = len(s)
		case c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '"':
			k := i + 1
			for k < len(s) && s[k] != '"' {
				if s[k] == '\\' {
					k++
				}
				k++
			}
			words = append(words, s[i:min(k, len(s))])
			i = k + 1
		case strings.IndexByte("{}[]=", c) >= 0:
			words = append(words, string(c))
			i++
		case c <= ' ' || c == ',':
			i++
		default:
			k := i
			for k < len(s) && s[k] > ' ' && strings.IndexByte("{}[]=,#\"", s[k]) < 0 {
				k++
			}
			words = append(words, s[i:k])
			i = k
		}
	}
	at := 0
	var block func(depth int) []*lvmNode
	block = func(depth int) (out []*lvmNode) {
		for at < len(words) && words[at] != "}" && depth < 20 {
			n := &lvmNode{name: words[at]}
			if at++; at >= len(words) {
				break
			}
			switch words[at] {
			case "{":
				at++
				n.sub = block(depth + 1)
				at++
			case "=":
				if at++; at < len(words) && words[at] == "[" {
					for at++; at < len(words) && words[at] != "]"; at++ {
						n.val = append(n.val, strings.TrimPrefix(words[at], `"`))
					}
				} else if at < len(words) {
					n.val = []string{strings.TrimPrefix(words[at], `"`)}
				}
				at++
			}
			out = append(out, n)
		}
		return out
	}
	return &lvmNode{sub: block(0)}
}

type lvmPV struct {
	id   string
	meta string // Beschreibung der ganzen Gruppe, kann auf einer anderen Platte stehen
}

func lvmLook(r io.ReaderAt) *lvmPV {
	le := binary.LittleEndian
	head := make([]byte, 2048)
	if readAll(r, head, 0) != nil {
		return nil
	}
	for s := 0; s < 4; s++ {
		b := head[512*s:][:512]
		h := int(le.Uint32(b[20:]))
		if string(b[:8]) != "LABELONE" || string(b[24:32]) != "LVM2 001" || h < 32 || h > 400 {
			continue
		}
		pv := &lvmPV{id: string(b[h : h+32])}
		list := 0 // erst die Datenbereiche, dann die für die Beschreibung
		for i := h + 40; i+16 <= 512 && list < 2; i += 16 {
			off, size := int64(le.Uint64(b[i:])), int64(le.Uint64(b[i+8:]))
			if off == 0 {
				list++
				continue
			}
			m := make([]byte, 512)
			if list == 0 || pv.meta != "" || readAll(r, m, off) != nil || string(m[4:20]) != " LVM2 x[5A%r0N*>" {
				continue
			}
			at, n := int64(le.Uint64(m[40:])), int64(le.Uint64(m[48:]))
			if n <= 0 || n > 16<<20 || at < 512 || at >= size {
				continue
			}
			t := make([]byte, n)
			first := min(n, size-at) // der Bereich wird im Kreis beschrieben
			if readAll(r, t[:first], off+at) == nil && readAll(r, t[first:], off+512) == nil {
				pv.meta = string(t)
			}
		}
		return pv
	}
	return nil
}

type lvmVol struct {
	name string
	dev  *joined
	err  error
}

// lvmJoin: die Laufwerke einer LVM-Gruppe. pvs: Kennung → Platte.
func lvmJoin(meta string, pvs map[string]io.ReaderAt) (group string, out []lvmVol) {
	root := lvmParse(meta)
	var vg *lvmNode
	for _, n := range root.sub {
		if n.at("physical_volumes") != nil {
			vg = n
		}
	}
	if vg == nil {
		return "", nil
	}
	ext := vg.num("extent_size") * 512
	type disk struct {
		r     io.ReaderAt
		start int64
	}
	disks := map[string]disk{}
	for _, p := range vg.at("physical_volumes").sub {
		disks[p.name] = disk{pvs[strings.ReplaceAll(p.text("id"), "-", "")], p.num("pe_start") * 512}
	}
	lvs := vg.at("logical_volumes")
	if lvs == nil || ext <= 0 {
		return vg.name, nil
	}
	for _, lv := range lvs.sub {
		if st := lv.at("status"); st == nil || !slices.Contains(st.val, "VISIBLE") {
			continue // nur Innereien
		}
		v := lvmVol{name: lv.name, dev: &joined{}}
		var segs []*lvmNode
		for _, s := range lv.sub {
			if strings.HasPrefix(s.name, "segment") && s.sub != nil {
				segs = append(segs, s)
			}
		}
		slices.SortFunc(segs, func(a, b *lvmNode) int { return cmp.Compare(a.num("start_extent"), b.num("start_extent")) })
		for _, s := range segs {
			if t := s.text("type"); t != "striped" && t != "linear" {
				v.err = fmt.Errorf("Der Datenbereich „%s“ benutzt eine Technik, die Medusa nicht lesen kann (%s). Die Daten sind deshalb nicht kaputt. Bitte nicht formatieren!", lv.name, t)
				break
			}
			l := s.at("stripes")
			n := s.num("extent_count") * ext
			if l == nil || len(l.val) < 2 || len(l.val)%2 != 0 || n <= 0 || s.num("start_extent")*ext != v.dev.size {
				v.err = errExtBad
				break
			}
			p := joinPiece{n: n, step: s.num("stripe_size") * 512}
			for i := 0; i < len(l.val); i += 2 {
				d := disks[l.val[i]]
				k, _ := strconv.ParseInt(l.val[i+1], 10, 64)
				if d.r == nil {
					v.err = errNasPart
				}
				p.all = append(p.all, joinSide{d.r, d.start + k*ext})
			}
			if v.err != nil {
				break
			}
			if len(p.all) == 1 {
				p.r, p.off, p.all = p.all[0].r, p.all[0].off, nil
			} else if p.step <= 0 {
				v.err = errExtBad
				break
			}
			v.dev.add(p)
		}
		if len(segs) > 0 {
			out = append(out, v)
		}
	}
	return vg.name, out
}

var errNasPart = errors.New("Diese Partition ist nur ein Teil eines Verbunds aus mehreren Platten, zum Beispiel aus einem NAS. Bitte alle Platten davon zugleich anschließen, dann setzt Medusa sie zusammen. Bitte nicht initialisieren oder formatieren!")

// ---- Zusammensetzen ----

// lxTeam: ein Verbund oder eine LVM-Gruppe, schon gelesen.
type lxTeam struct {
	sig   string
	tries int
	parts []*lxPart
	in    []*lxPart // diese Einzelteile verschwinden dafür aus der Liste
	again bool      // Lesefehler, noch einmal versuchen
}

// lxJoin setzt zusammen, was auf mehreren Platten verteilt ist. lx.busy gehalten.
func lxJoin() {
	var nums []int
	for n := range lx.members {
		nums = append(nums, n)
	}
	slices.Sort(nums)
	arrays := map[string][]*lxMember{}
	var order []string
	var pvs []*lxMember
	for _, n := range nums {
		for _, m := range lx.members[n] {
			if m.md == nil {
				pvs = append(pvs, m)
				continue
			}
			if arrays[m.md.uuid] == nil {
				order = append(order, m.md.uuid)
			}
			arrays[m.md.uuid] = append(arrays[m.md.uuid], m)
		}
	}
	was, now := lx.teams, map[string]*lxTeam{}
	keep := func(key, sig string, in []*lxPart, make func(t *lxTeam)) {
		t := was[key]
		if t == nil || t.sig != sig || t.again && t.tries < 4 {
			tries := 0
			if t != nil && t.sig == sig {
				tries = t.tries
			}
			t = &lxTeam{sig: sig, in: in, tries: tries + 1}
			make(t)
		}
		now[key] = t
	}
	for _, id := range order {
		l := arrays[id]
		m := l[0].md
		row := map[int]*lxMember{}
		for _, x := range l {
			if o := row[x.md.role]; x.md.role >= 0 && (o == nil || x.md.events > o.md.events) {
				row[x.md.role] = x
			}
		}
		if m.level == 1 { // auf jeder liegt alles, die mit dem neuesten Stand zählt
			best := l[0]
			for _, x := range l {
				if x.md.role >= 0 && (best.md.role < 0 || x.md.events > best.md.events) {
					best = x
				}
			}
			var in []*lxPart
			for _, x := range l {
				if x != best {
					in = append(in, x.part)
				}
			}
			keep("md"+id, best.key, in, func(*lxTeam) {})
			if best.part.kind == "LVM" {
				pvs = append(pvs, &lxMember{part: best.part, r: io.NewSectionReader(best.r, best.md.off, best.md.size), size: best.md.size, key: best.key})
			}
			continue
		}
		if len(row) < m.disks || m.disks < 1 {
			continue
		}
		var full []*lxMember
		sig := ""
		var in []*lxPart
		for i := range m.disks {
			if row[i] == nil {
				break
			}
			full, sig, in = append(full, row[i]), sig+row[i].key+"|", append(in, row[i].part)
		}
		if len(full) < m.disks {
			continue
		}
		j, err := mdJoin(full)
		if err != nil {
			continue
		}
		if lvmLook(j) != nil {
			pvs = append(pvs, &lxMember{part: full[0].part, r: j, size: j.size, key: sig})
			keep("md"+id, sig, in[1:], func(*lxTeam) {}) // der erste verschwindet mit der Gruppe
			continue
		}
		keep("md"+id, sig, in, func(t *lxTeam) { t.open(full[0].part, j, "") })
	}
	groups := map[string][]*lxMember{}
	metas, ids := map[string]string{}, map[string]io.ReaderAt{}
	order = nil
	for _, m := range pvs {
		pv := lvmLook(m.r)
		if pv == nil {
			continue
		}
		ids[pv.id] = m.r
		id := ""
		for _, n := range lvmParse(pv.meta).sub {
			if n.at("physical_volumes") != nil {
				id = n.text("id")
			}
		}
		if id == "" {
			continue
		}
		if groups[id] == nil {
			order = append(order, id)
		}
		if lvmSeq(pv.meta) > lvmSeq(metas[id]) || metas[id] == "" {
			metas[id] = pv.meta
		}
		groups[id] = append(groups[id], m)
	}
	for _, id := range order {
		sig := metas[id]
		var in []*lxPart
		for _, m := range groups[id] {
			sig, in = sig+m.key, append(in, m.part)
		}
		keep("lvm"+id, sig, in, func(t *lxTeam) {
			_, l := lvmJoin(metas[id], ids)
			for _, v := range l {
				if v.err != nil {
					q := *in[0]
					q.kind, q.err, q.fs, q.label = "LVM", v.err, nil, v.name
					q.size = cmp.Or(v.dev.size, q.size)
					t.parts = append(t.parts, &q)
					continue
				}
				t.open(in[0], v.dev, v.name)
			}
			if len(l) == 0 {
				t.in = nil
			}
		})
	}
	lx.teams = now
}

func lvmSeq(meta string) int64 {
	for _, n := range lvmParse(meta).sub {
		if n.at("physical_volumes") != nil {
			return n.num("seqno")
		}
	}
	return -1
}

// open sieht nach, was im Zusammengesetzten liegt.
func (t *lxTeam) open(from *lxPart, j *joined, name string) {
	q := *from
	q.size, q.fs, q.err, q.label, q.read = j.size, nil, nil, name, nil
	seen := &lxFaults{r: j}
	dev := io.ReaderAt(seen)
	label, ok := extPeek(dev)
	if !ok {
		if x := extBackup(seen); x != nil {
			dev = x
			label, ok = extPeek(dev)
		}
	}
	if !ok {
		kind, why, _ := lxOther(seen)
		if kind == "" && why != "" { // Auslagerung
			return
		}
		if q.kind, q.err = cmp.Or(kind, "RAID"), errors.New(cmp.Or(why, "Medusa hat die Platten zusammengesetzt, findet darin aber kein Dateisystem, das es kennt. Vielleicht ist dieser Bereich leer. Bitte nicht formatieren!")); kind == "Windows" {
			q.err = errors.New("In diesem Verbund liegt ein Windows-Dateisystem. Das kann Medusa so nicht lesen. Bitte nicht formatieren!")
		}
		t.again = seen.bad.Load()
		t.parts = append(t.parts, &q)
		return
	}
	q.kind, q.label = "ext", cmp.Or(label, name)
	n := new(atomic.Int64)
	wait := q
	wait.read, wait.err = n, lxReading{n}
	t.parts = append(t.parts, &wait)
	slot := len(t.parts) - 1
	timer := time.AfterFunc(lxShow, func() {
		lx.pubMu.Lock()
		defer lx.pubMu.Unlock()
		lx.half = &wait
		lxPublish()
	})
	e, err := extOpenShow(dev, n)
	timer.Stop()
	lx.pubMu.Lock()
	lx.half = nil
	lx.pubMu.Unlock()
	if q.err = err; err == nil {
		q.fs, q.kind, q.size = e, e.kind(), e.total
		q.label = cmp.Or(e.label, name)
	} else {
		t.again = seen.bad.Load()
	}
	dbg("Linux-Verbund: %s, %q, %s: %v", q.kind, q.label, human(q.size), q.err)
	t.parts[slot] = &q
}
