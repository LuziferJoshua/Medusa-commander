package app

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// NTFS lesen, das Dateisystem von Windows. Gebraucht wird es für virtuelle Festplatten:
// Echte NTFS-Laufwerke zeigt Windows selbst.

type ntFS struct {
	dev     io.ReaderAt
	cl      int64 // Clustergröße
	rec     int64 // Größe eines Eintrags in der Dateiliste (MFT)
	size    int64
	mft     *ntStream
	label   string
	mu      sync.Mutex
	unit    []byte // zuletzt ausgepackter Block einer gepackten Datei
	unitOf  *ntStream
	unitNo  int64
	streams map[uint64]*ntNode
}

type ntRun struct{ vcn, lcn, n int64 } // lcn -1 = Lücke, lauter Nullen

// ntStream ist der Inhalt einer Datei oder eines Verzeichnisses.
type ntStream struct {
	data   []byte // kleine stehen direkt im Eintrag
	runs   []ntRun
	size   int64
	init   int64 // dahinter wurde nie geschrieben: Nullen
	unit   int64 // gepackt: so viele Cluster gehören zusammen
	sealed bool  // verschlüsselt
	begun  bool  // der Anfang mit den Größen war dabei
}

type ntNode struct {
	dir    bool
	hidden bool
	mtime  time.Time
	tag    uint32 // Verknüpfung oder ausgelagerter Inhalt
	data   *ntStream
	root   []byte // Verzeichnis: der Anfang
	alloc  *ntStream
	used   *ntStream // welche Blöcke davon gelten
	name   string
}

const (
	ntLink  = 0xA000000C // symbolische Verknüpfung
	ntMount = 0xA0000003 // Ordner, der woandershin zeigt
	ntWof   = 0x80000017 // von Windows gepackt („Compact OS“)
	ntDedup = 0x80000013 // Inhalt liegt in einem Sammelspeicher
)

var errNTBad = errors.New("Das NTFS-Dateisystem ist an dieser Stelle beschädigt.")

func ntOpen(dev io.ReaderAt, size int64) (*ntFS, error) {
	b := make([]byte, 512)
	if err := readAll(dev, b, 0); err != nil || string(b[3:11]) != "NTFS    " {
		return nil, errNotDisc
	}
	le := binary.LittleEndian
	ss, per := int64(le.Uint16(b[11:])), int64(b[13])
	if per > 128 {
		per = 1 << min(256-per, 30)
	}
	f := &ntFS{dev: dev, cl: ss * per, size: size, streams: map[uint64]*ntNode{}}
	if ss < 256 || ss > 4096 || f.cl <= 0 || f.cl > 2<<20 || f.cl&(f.cl-1) != 0 {
		return nil, errNTBad
	}
	if k := int8(b[64]); k < 0 {
		f.rec = 1 << min(-int(k), 30)
	} else {
		f.rec = int64(k) * f.cl
	}
	at := int64(le.Uint64(b[48:]))
	if f.rec < 512 || f.rec > 64<<10 || at <= 0 || at > size/f.cl {
		return nil, errNTBad
	}
	saved := false
	// Die Dateiliste steht selbst in der Dateiliste, als Eintrag 0.
	f.mft = &ntStream{runs: []ntRun{{0, at, (f.rec*16 + f.cl - 1) / f.cl}}, size: f.rec * 16, init: f.rec * 16}
	for i := range 2 { // beim zweiten Mal sind auch ausgelagerte Teile der Liste erreichbar
		delete(f.streams, 0)
		n, err := f.load(0)
		if at := int64(le.Uint64(b[56:])); err != nil && i == 0 && at > 0 && at <= size/f.cl { // von den ersten Einträgen gibt es eine Kopie
			f.mft = &ntStream{runs: []ntRun{{0, at, (f.rec*4 + f.cl - 1) / f.cl}}, size: f.rec * 4, init: f.rec * 4}
			if n, err = f.load(0); err == nil {
				i = 2
			}
		}
		if err != nil {
			if i == 1 && saved {
				break
			}
			return nil, err
		}
		saved = i == 2
		if n.data == nil || len(n.data.runs) == 0 {
			return nil, errNTBad
		}
		f.mft = n.data
	}
	if r, err := f.record(3, 0); err == nil { // $Volume
		f.attrs(r, func(typ uint32, name string, a []byte) {
			if v := ntValue(a); typ == 0x60 && v != nil {
				f.label = strings.TrimSpace(ntText(v))
			}
		})
	}
	return f, nil
}

func ntText(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func ntTime(t uint64) time.Time {
	if t == 0 || t > 1<<62 {
		return time.Time{}
	}
	return time.Unix(int64(t/1e7)-11644473600, int64(t%1e7)*100)
}

// ntFix prüft einen Block und setzt die letzten zwei Byte jedes Sektors wieder ein.
func ntFix(b []byte, magic string) bool {
	le := binary.LittleEndian
	if string(b[:4]) != magic {
		return false
	}
	at, n := int(le.Uint16(b[4:])), int(le.Uint16(b[6:]))
	if n == 0 || at+2*n > len(b) || (n-1)*512 > len(b) {
		return false
	}
	for i := 1; i < n; i++ {
		end := b[i*512-2 : i*512]
		if end[0] != b[at] || end[1] != b[at+1] {
			return false // nur halb geschrieben
		}
		copy(end, b[at+2*i:at+2*i+2])
	}
	return true
}

// record liest einen Eintrag der Dateiliste. seq: zählt mit, wie oft der Platz neu
// vergeben wurde, 0 = egal.
func (f *ntFS) record(no uint64, seq uint16) ([]byte, error) {
	if no > 1<<40 {
		return nil, errNTBad
	}
	b := make([]byte, f.rec)
	if n, err := f.read(f.mft, b, int64(no)*f.rec); n < len(b) {
		if err == nil || err == io.EOF {
			err = errNTBad
		}
		return nil, err
	}
	le := binary.LittleEndian
	if !ntFix(b, "FILE") || le.Uint16(b[22:])&1 == 0 || seq != 0 && le.Uint16(b[16:]) != seq {
		return nil, errNTBad
	}
	return b, nil
}

// attrs geht durch die Angaben eines Eintrags.
func (f *ntFS) attrs(b []byte, fn func(typ uint32, name string, a []byte)) {
	le := binary.LittleEndian
	for at := int64(le.Uint16(b[20:])); at+24 <= int64(len(b)); {
		typ, n := le.Uint32(b[at:]), int64(le.Uint32(b[at+4:]))
		if typ == 0xFFFFFFFF || n < 24 || at+n > int64(len(b)) {
			return
		}
		a := b[at : at+n]
		if nl, no := int64(a[9])*2, int64(le.Uint16(a[10:])); no+nl <= n {
			fn(typ, ntText(a[no:no+nl]), a)
		}
		at += n
	}
}

// ntValue: der Wert, wenn er direkt im Eintrag steht.
func ntValue(a []byte) []byte {
	le := binary.LittleEndian
	n, at := int64(le.Uint32(a[16:])), int64(le.Uint16(a[20:]))
	if a[8] != 0 || at+n > int64(len(a)) {
		return nil
	}
	return a[at : at+n : at+n]
}

// take nimmt einen Teil eines Inhalts auf. Große, zerstückelte Dateien haben mehrere.
func (s *ntStream) take(a []byte) bool {
	le := binary.LittleEndian
	flags := le.Uint16(a[12:])
	s.sealed = s.sealed || flags&0x4000 != 0
	if a[8] == 0 {
		v := ntValue(a)
		if v == nil {
			return false
		}
		s.data, s.size, s.init, s.begun = slices.Clone(v), int64(len(v)), int64(len(v)), true
		if s.data == nil {
			s.data = []byte{}
		}
		return true
	}
	if len(a) < 64 {
		return false
	}
	vcn, at := int64(le.Uint64(a[16:])), int(le.Uint16(a[32:]))
	if vcn == 0 {
		s.size, s.init, s.begun = int64(le.Uint64(a[48:])), int64(le.Uint64(a[56:])), true
		if flags&0xFF != 0 {
			if s.unit = 1 << min(le.Uint16(a[34:]), 20); s.unit < 2 || s.unit > 64 {
				return false
			}
		}
		if s.size < 0 || s.init < 0 {
			return false
		}
	}
	lcn := int64(0)
	for at < len(a) && a[at] != 0 {
		nl, ol := int(a[at]&15), int(a[at]>>4)
		if at++; nl == 0 || nl > 8 || ol > 8 || at+nl+ol > len(a) {
			return false
		}
		n, off := int64(0), int64(0)
		for i := range nl {
			n |= int64(a[at+i]) << (8 * i)
		}
		for i := range ol {
			off |= int64(a[at+nl+i]) << (8 * i)
		}
		if ol > 0 && ol < 8 && a[at+nl+ol-1]&0x80 != 0 {
			off -= 1 << (8 * ol)
		}
		at += nl + ol
		if n <= 0 || n > 1<<48 || vcn < 0 || vcn > 1<<48 {
			return false
		}
		r := ntRun{vcn, -1, n}
		if ol > 0 {
			if lcn += off; lcn < 0 || lcn > 1<<48 {
				return false
			}
			r.lcn = lcn
		}
		s.runs = append(s.runs, r)
		vcn += n
	}
	return true
}

// load liest alles über eine Datei. ref: Nummer, oben die Zählung.
func (f *ntFS) load(ref uint64) (*ntNode, error) {
	f.mu.Lock()
	if n := f.streams[ref]; n != nil {
		f.mu.Unlock()
		return n, nil
	}
	f.mu.Unlock()
	le := binary.LittleEndian
	no := ref & (1<<48 - 1)
	b, err := f.record(no, uint16(ref>>48))
	if err != nil {
		return nil, err
	}
	n := &ntNode{dir: le.Uint16(b[22:])&2 != 0}
	bad, wide := false, false
	list := &ntStream{}
	one := func(typ uint32, name string, a []byte) {
		into := func(s **ntStream) {
			if *s == nil {
				*s = &ntStream{}
			}
			bad = !(*s).take(a) || bad
		}
		v := ntValue(a)
		switch {
		case typ == 0x10 && len(v) >= 36:
			n.mtime, n.hidden = ntTime(le.Uint64(v[8:])), le.Uint32(v[32:])&2 != 0
		case typ == 0x20:
			if wide = true; !list.begun {
				bad = !list.take(a) || bad
			}
		case typ == 0x80 && name == "":
			into(&n.data)
		case typ == 0x90 && name == "$I30":
			n.root = slices.Clone(v)
		case typ == 0xA0 && name == "$I30":
			into(&n.alloc)
		case typ == 0xB0 && name == "$I30":
			into(&n.used)
		case typ == 0xC0 && len(v) >= 4:
			n.tag = le.Uint32(v)
		}
	}
	f.attrs(b, one)
	if wide { // der Platz reichte nicht, der Rest steht in weiteren Einträgen
		l := make([]byte, min(list.size, 1<<20))
		if k, err := f.read(list, l, 0); k < len(l) {
			return nil, err
		}
		seen := map[uint64]bool{no: true}
		for len(l) >= 26 {
			step := int(le.Uint16(l[4:]))
			if step < 26 || step > len(l) {
				break
			}
			more := le.Uint64(l[16:])
			if k := more & (1<<48 - 1); !seen[k] && len(seen) < 10000 {
				seen[k] = true
				if b, err := f.record(k, uint16(more>>48)); err == nil {
					f.attrs(b, one)
				} else if no != 0 { // die Dateiliste selbst: im ersten Durchgang noch nicht erreichbar
					bad = true
				}
			}
			l = l[step:]
		}
	}
	for _, s := range []*ntStream{n.data, n.alloc, n.used} {
		if s == nil {
			continue
		}
		slices.SortFunc(s.runs, func(a, b ntRun) int {
			switch {
			case a.vcn < b.vcn:
				return -1
			case a.vcn > b.vcn:
				return 1
			}
			return 0
		})
		bad = bad || !s.begun
	}
	if bad {
		return nil, errNTBad
	}
	f.mu.Lock()
	if len(f.streams) >= 20000 {
		clear(f.streams)
	}
	f.streams[ref] = n
	f.mu.Unlock()
	return n, nil
}

// find: das Stück, in dem dieser Cluster liegt.
func (s *ntStream) find(vcn int64) (ntRun, bool) {
	i := sort.Search(len(s.runs), func(i int) bool { return s.runs[i].vcn+s.runs[i].n > vcn })
	if i == len(s.runs) || s.runs[i].vcn > vcn {
		return ntRun{}, false
	}
	return s.runs[i], true
}

func (f *ntFS) read(s *ntStream, p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, errNTBad
	}
	if s.sealed {
		return 0, errors.New("Die Datei ist von Windows verschlüsselt (EFS).")
	}
	for n < len(p) {
		at := off + int64(n)
		if at >= s.size {
			return n, io.EOF
		}
		part := p[n:min(int64(len(p)), int64(n)+s.size-at)]
		switch {
		case s.data != nil:
			copy(part, s.data[at:])
		case at >= s.init:
			clear(part)
		case s.unit > 0:
			u := s.unit * f.cl
			f.mu.Lock()
			if f.unitOf != s || f.unitNo != at/u {
				var b []byte
				if b, err = f.unpack(s, at/u); err != nil {
					f.mu.Unlock()
					return n, err
				}
				f.unit, f.unitOf, f.unitNo = b, s, at/u
			}
			part = part[:min(int64(len(part)), s.init-at)]
			part = part[:copy(part, f.unit[at%u:])]
			f.mu.Unlock()
		default:
			r, ok := s.find(at / f.cl)
			if !ok {
				return n, errNTBad
			}
			in := at - r.vcn*f.cl
			part = part[:min(int64(len(part)), r.n*f.cl-in, s.init-at)]
			if r.lcn < 0 {
				clear(part)
			} else if err := readAll(f.dev, part, r.lcn*f.cl+in); err != nil {
				return n, err
			}
		}
		n += len(part)
	}
	return n, nil
}

// unpack packt einen Block einer gepackten Datei aus. Sind alle Cluster belegt, war er
// nicht kleiner zu bekommen und steht ungepackt da.
func (f *ntFS) unpack(s *ntStream, no int64) ([]byte, error) {
	out, in := make([]byte, s.unit*f.cl), []byte(nil)
	for v := no * s.unit; v < (no+1)*s.unit; {
		r, ok := s.find(v)
		if !ok || r.lcn < 0 {
			break
		}
		n := min(r.vcn+r.n, (no+1)*s.unit) - v
		b := make([]byte, n*f.cl)
		if err := readAll(f.dev, b, (r.lcn+v-r.vcn)*f.cl); err != nil {
			return nil, err
		}
		in = append(in, b...)
		v += n
	}
	if len(in) == len(out) {
		return in, nil
	}
	if !ntLZ(out, in) {
		return nil, errNTBad
	}
	return out, nil
}

// ntLZ packt LZNT1 aus: Stücke zu 4096 Byte.
func ntLZ(out, in []byte) bool {
	for at := 0; at < len(out) && len(in) >= 2; at += 4096 {
		h := binary.LittleEndian.Uint16(in)
		if h == 0 {
			break
		}
		n := int(h&0xFFF) + 1
		if 2+n > len(in) {
			return false
		}
		b, dst := in[2:2+n], out[at:min(at+4096, len(out))]
		in = in[2+n:]
		if h&0x8000 == 0 {
			copy(dst, b)
			continue
		}
		pos := 0
		for len(b) > 0 && pos < len(dst) {
			flags := b[0]
			b = b[1:]
			for i := 0; i < 8 && len(b) > 0 && pos < len(dst); i++ {
				if flags>>i&1 == 0 {
					dst[pos] = b[0]
					pos, b = pos+1, b[1:]
					continue
				}
				if len(b) < 2 || pos == 0 {
					return false
				}
				t := int(binary.LittleEndian.Uint16(b))
				b = b[2:]
				bits := 12 // je weiter hinten, desto mehr Bit für die Entfernung
				for k := pos - 1; k >= 16; k >>= 1 {
					bits--
				}
				n, back := t&(1<<bits-1)+3, t>>bits+1
				if back > pos {
					return false
				}
				for ; n > 0 && pos < len(dst); n-- {
					dst[pos] = dst[pos-back]
					pos++
				}
			}
		}
	}
	return true
}

type ntEntry struct {
	name string
	ref  uint64
}

// names liest ein Verzeichnis.
func (f *ntFS) names(n *ntNode) (out []ntEntry, err error) {
	le := binary.LittleEndian
	bad := false
	take := func(b []byte) { // b beginnt mit dem Kopf der Liste
		if len(b) < 16 {
			bad = true
			return
		}
		at, end := int64(le.Uint32(b)), int64(le.Uint32(b[4:]))
		if end > int64(len(b)) {
			bad, end = true, int64(len(b))
		}
		for at+16 <= end {
			e := b[at:end]
			step, flags := int64(le.Uint16(e[8:])), le.Uint16(e[12:])
			if flags&2 != 0 {
				return
			}
			if step < 16+66 || step > int64(len(e)) || 82+2*int64(e[80]) > step {
				bad = true
				return
			}
			// Zu langen Namen gibt es einen zweiten im alten 8.3-Format, der zählt nicht.
			if ref := le.Uint64(e); e[81] != 2 && (ref&(1<<48-1) >= 24) {
				out = append(out, ntEntry{ntText(e[82 : 82+2*int64(e[80])]), ref})
			}
			at += step
		}
	}
	if len(n.root) < 32 {
		return nil, errNTBad
	}
	take(n.root[16:])
	if step := int64(le.Uint32(n.root[8:])); n.alloc != nil && n.alloc.size > 0 {
		if step < 512 || step > 1<<20 || n.used == nil || n.alloc.size > 8<<30 {
			return out, errNTBad
		}
		used := make([]byte, min(n.used.size, 1<<24))
		if k, err := f.read(n.used, used, 0); k < len(used) {
			return out, err
		}
		b := make([]byte, step)
		for i := range n.alloc.size / step {
			if i/8 >= int64(len(used)) || used[i/8]>>(i%8)&1 == 0 {
				continue
			}
			if k, e := f.read(n.alloc, b, i*step); k < len(b) || !ntFix(b, "INDX") {
				if bad = true; e != nil && e != io.EOF {
					err = e
				}
				continue
			}
			take(b[24:])
		}
	}
	if bad && err == nil {
		err = errNTBad
	}
	return out, err
}

const ntRoot = 5

func (f *ntFS) list(node any) (out []discRec, err error) {
	ref, _ := node.(uint64)
	if node == nil {
		ref = ntRoot
	}
	n, err := f.load(ref)
	if err != nil {
		return nil, err
	}
	l, err := f.names(n)
	for _, e := range l {
		r := discRec{name: e.name, node: e.ref}
		if c, bad := f.load(e.ref); bad != nil {
			r.lost = bad // der Name steht noch da, der Rest ist nicht lesbar
		} else {
			if c.tag == ntLink || c.tag == ntMount {
				continue // zeigt nur woandershin
			}
			r.dir, r.hidden, r.mtime = c.dir, c.hidden, c.mtime
			if c.data != nil && !c.dir {
				r.size = c.data.size
			}
		}
		out = append(out, r)
	}
	return out, err
}

func (f *ntFS) readAt(r discRec, p []byte, off int64) (int, error) {
	ref, _ := r.node.(uint64)
	n, err := f.load(ref)
	switch {
	case err != nil:
		return 0, err
	case n.tag == ntWof:
		return 0, errors.New("Windows hat die Datei platzsparend gepackt (Compact OS), das kann Medusa nicht auspacken.")
	case n.tag == ntDedup:
		return 0, errors.New("Der Inhalt liegt in einem Sammelspeicher von Windows Server, das kann Medusa nicht lesen.")
	case n.data == nil:
		return 0, io.EOF
	}
	return f.read(n.data, p, off)
}
