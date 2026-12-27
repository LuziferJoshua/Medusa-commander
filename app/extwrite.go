package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
)

// Schreiben auf ext2, ext3 und ext4. So bleibt das Dateisystem heil, auch wenn mitten
// im Kopieren das Kabel abgeht:
//
//   - Der Inhalt neuer Dateien kommt nur in Blöcke, die auf dem Datenträger frei sind.
//   - Alles andere (Ordner, Belegung, Dateiköpfe) sammelt sich im Speicher (over) und
//     geht alle paar Sekunden gemeinsam hinaus: erst ins Journal, dann an seinen Platz.
//     Bricht es dabei ab, gilt entweder der alte oder der neue Stand, nie etwas dazwischen.
//   - Frei gewordene Blöcke werden erst danach wieder benutzt.
//
// ext2 hat kein Journal. Dort steht währenddessen „nicht sauber“ im Superblock, dann
// prüft Linux die Partition beim nächsten Einhängen von selbst.
//
// Was Medusa nicht sicher beherrscht oder was nicht zusammenpasst, wird abgelehnt.

const (
	extMark     = 0x4D454455 // steht im Journal, wenn Medusa es geschrieben hat
	extFlImmut  = 0x10 | 0x20
	extFlIndex  = 0x1000
	extFlFold   = 0x40000000
	extRoSuper  = 0x1
	extRoLarge  = 0x2
	extRoHuge   = 0x8
	extRoGdt    = 0x10
	extRoNlink  = 0x20
	extRoCsum   = 0x400
	extRoKnown  = extRoSuper | extRoLarge | extRoHuge | extRoGdt | extRoNlink | 0x40 | extRoCsum
	extWrKnown  = extInType | extInJrnl | 0x40 | extIn64 | 0x200 | 0x2000 | 0x4000 | 0x8000 | 0x20000
	extBgNoIno  = 1 // Inode-Tabelle der Gruppe noch nie benutzt
	extBgNoBlk  = 2 // Belegung der Gruppe steht noch nicht auf dem Datenträger
	extMaxBatch = 4096
	extNameMax  = 255
)

var (
	errExtFull   = errors.New("die Linux-Partition ist voll")
	errExtChange = errors.New("die Linux-Partition hat sich seit dem Einlesen geändert. Medusa liest sie neu ein, bitte noch einmal versuchen")
	errExtDirty  = errors.New("sie wurde unter Linux nicht sauber ausgeworfen. Bitte einmal unter Linux öffnen und richtig auswerfen, danach kann Medusa darauf schreiben")
	errExtLong   = errors.New("der Name ist zu lang, Linux erlaubt 255 Bytes (Umlaute zählen doppelt)")
	errNotEmpty  = errors.New("der Ordner ist nicht leer")
)

// extDev ist der zum Schreiben geöffnete Datenträger, Stelle 0 = Anfang der Partition.
type extDev interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
	Close() error
}

type extRun struct {
	log, no, n uint64 // ab Block log der Datei: n Blöcke ab no
}

type extWriter struct {
	mu     sync.Mutex // eine Änderung nach der anderen
	dev    extDev     // offen, solange etwas aussteht
	broken error      // danach wird nichts mehr geschrieben
	files  int        // so viele Dateien werden gerade geschrieben
	timer  *time.Timer
	onFail func(err error, lost bool) // lost: Es stand noch etwas aus

	undo  map[uint64][]byte // was vor der laufenden Änderung in over stand
	freed []extRun          // in der laufenden Änderung frei geworden
	seen  map[uint32]bool   // Ordner, deren Liste die laufende Änderung angefasst hat

	held   map[uint32][]byte // je Gruppe: Blöcke, die trotz freier Belegung tabu sind
	taken  uint64            // davon für Dateien in Arbeit
	wait   []extRun          // frei, sobald alles geschrieben ist
	groups map[uint32]bool   // geänderte Gruppen
	good   map[uint32]bool   // Belegung geprüft
	most   map[uint32]uint64 // längstes freies Stück, höchstens
	zone   []extRun          // Verwaltungsbereiche, sortiert
	goal   uint64            // hier geht es weiter
	hint   map[uint32]uint64 // Ordner -> ab diesem Block ist vielleicht noch Platz
	jmap   []uint64          // Lage des Journals
}

func (w *extWriter) waiting() (n uint64) {
	for _, x := range w.wait {
		n += x.n
	}
	return n
}

// ---- Prüfsummen ----

func extCrc(seed uint32, b ...[]byte) uint32 {
	c := ^seed
	for _, x := range b {
		c = crc32.Update(c, crcTable, x)
	}
	return ^c
}

func extCrc16(c uint16, b ...[]byte) uint16 {
	for _, x := range b {
		for _, v := range x {
			c ^= uint16(v)
			for range 8 {
				if c&1 != 0 {
					c = c>>1 ^ 0xA001
				} else {
					c >>= 1
				}
			}
		}
	}
	return c
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

func (e *extFS) csum() bool { return e.rocompat&extRoCsum != 0 }

func (e *extFS) seed() uint32 {
	if e.incompat&0x2000 != 0 {
		return binary.LittleEndian.Uint32(e.super[0x270:])
	}
	return extCrc(^uint32(0), e.super[104:120])
}

func (e *extFS) inoSeed(no uint32, raw []byte) uint32 {
	return extCrc(e.seed(), le32(no), raw[100:104])
}

func (e *extFS) sealInode(no uint32, b []byte) {
	if !e.csum() {
		return
	}
	le := binary.LittleEndian
	hi := e.inoSize > 128 && le.Uint16(b[128:]) >= 4
	le.PutUint16(b[0x7C:], 0)
	if hi {
		le.PutUint16(b[0x82:], 0)
	}
	c := extCrc(e.inoSeed(no, b), b)
	le.PutUint16(b[0x7C:], uint16(c))
	if hi {
		le.PutUint16(b[0x82:], uint16(c>>16))
	}
}

// tail: So viel am Ende eines Ordnerblocks gehört der Prüfsumme.
func (e *extFS) tail() int {
	if e.csum() {
		return 12
	}
	return 0
}

func (e *extFS) sealDir(seed uint32, b []byte) {
	if !e.csum() {
		return
	}
	t := b[len(b)-12:]
	copy(t, []byte{0, 0, 0, 0, 12, 0, 0, 0xDE})
	binary.LittleEndian.PutUint32(t[8:], extCrc(seed, b[:len(b)-12]))
}

func (e *extFS) sealSuper(b []byte) {
	if e.csum() {
		binary.LittleEndian.PutUint32(b[0x3FC:], extCrc(^uint32(0), b[:0x3FC]))
	}
}

// ---- Blöcke im Speicher ----

func (e *extFS) block(no uint64) ([]byte, error) { return e.meta(no, 0, e.bs) }

func (e *extFS) put(no uint64, b []byte) {
	w := &e.w
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := w.undo[no]; !ok {
		w.undo[no] = e.over[no]
	}
	e.over[no] = b
}

// edit ändert n Byte ab Stelle at im Block no.
func (e *extFS) edit(no uint64, at, n int64, f func(b []byte)) error {
	b, err := e.block(no)
	if err != nil {
		return err
	}
	f(b[at : at+n])
	e.put(no, b)
	return nil
}

func (e *extFS) superAt() (no uint64, at int64) { return uint64(1024 / e.bs), 1024 % e.bs }

func (e *extFS) editSuper(f func(b []byte)) error {
	no, at := e.superAt()
	return e.edit(no, at, 1024, f)
}

func get48(b []byte, lo, hi int) uint64 {
	v := uint64(binary.LittleEndian.Uint32(b[lo:]))
	if hi > 0 {
		v |= uint64(binary.LittleEndian.Uint32(b[hi:])) << 32
	}
	return v
}

// space: freie Blöcke laut Superblock und davon für den Verwalter zurückgelegt.
func (e *extFS) space() (free, keep uint64, err error) {
	no, at := e.superAt()
	b, err := e.meta(no, at, 1024)
	if err != nil {
		return 0, 0, err
	}
	fh, kh := 0, 0
	if e.incompat&extIn64 != 0 {
		fh, kh = 0x158, 0x154
	}
	return get48(b, 12, fh), get48(b, 8, kh), nil
}

func (e *extFS) count(blocks, inodes int64) error {
	if blocks == 0 && inodes == 0 {
		return nil
	}
	le := binary.LittleEndian
	return e.editSuper(func(b []byte) {
		hi := 0
		if e.incompat&extIn64 != 0 {
			hi = 0x158
		}
		n := uint64(int64(get48(b, 12, hi)) + blocks)
		if le.PutUint32(b[12:], uint32(n)); hi > 0 {
			le.PutUint32(b[hi:], uint32(n>>32))
		}
		le.PutUint32(b[16:], uint32(int64(le.Uint32(b[16:]))+inodes))
	})
}

// ---- Gruppen ----

type extGroup struct {
	no   uint32
	b    []byte
	wide bool // Felder haben einen zweiten Teil
}

func (g extGroup) at16(lo, hi int) uint32 {
	v := uint32(binary.LittleEndian.Uint16(g.b[lo:]))
	if g.wide {
		v |= uint32(binary.LittleEndian.Uint16(g.b[hi:])) << 16
	}
	return v
}
func (g extGroup) set16(lo, hi int, v uint32) {
	if binary.LittleEndian.PutUint16(g.b[lo:], uint16(v)); g.wide {
		binary.LittleEndian.PutUint16(g.b[hi:], uint16(v>>16))
	}
}
func (g extGroup) at64(lo, hi int) uint64 {
	if !g.wide {
		hi = 0
	}
	return get48(g.b, lo, hi)
}
func (g extGroup) freeBlocks() uint32 { return g.at16(0x0C, 0x2C) }
func (g extGroup) freeInodes() uint32 { return g.at16(0x0E, 0x2E) }
func (g extGroup) usedDirs() uint32   { return g.at16(0x10, 0x30) }
func (g extGroup) blockMap() uint64   { return g.at64(0, 0x20) }
func (g extGroup) inodeMap() uint64   { return g.at64(4, 0x24) }
func (g extGroup) table() uint64      { return g.at64(8, 0x28) }

func (e *extFS) nGroups() uint32 {
	return uint32((e.blocks - uint64(e.first) + uint64(e.bpg) - 1) / uint64(e.bpg))
}

func (e *extFS) groupOf(no uint64) (g uint32, bit uint64) {
	no -= uint64(e.first)
	return uint32(no / uint64(e.bpg)), no % uint64(e.bpg)
}

func (e *extFS) groupStart(g uint32) uint64 { return uint64(e.first) + uint64(g)*uint64(e.bpg) }
func (e *extFS) groupSize(g uint32) uint64 {
	return min(uint64(e.bpg), e.blocks-e.groupStart(g))
}

func (e *extFS) groupAt(g uint32) (no uint64, at int64) {
	per := uint32(e.bs / e.desc)
	return uint64(e.first) + 1 + uint64(g/per), int64(g%per) * e.desc
}

func (e *extFS) group(g uint32) (extGroup, error) {
	no, at := e.groupAt(g)
	b, err := e.meta(no, at, e.desc)
	return extGroup{g, b, e.incompat&extIn64 != 0 && e.desc >= 64}, err
}

func (e *extFS) putGroup(g extGroup) error {
	no, at := e.groupAt(g.no)
	e.w.groups[g.no] = true
	return e.edit(no, at, e.desc, func(b []byte) { copy(b, g.b) })
}

// lazy: Die Kennzeichen „noch nie benutzt“ gelten nur mit Prüfsummen.
func (e *extFS) lazy(g extGroup) uint16 {
	if e.rocompat&(extRoGdt|extRoCsum) == 0 {
		return 0
	}
	return binary.LittleEndian.Uint16(g.b[0x12:])
}

func (e *extFS) sealGroup(g extGroup) {
	le := binary.LittleEndian
	put := func(lo, hi int, c uint32) {
		if le.PutUint16(g.b[lo:], uint16(c)); g.wide {
			le.PutUint16(g.b[hi:], uint16(c>>16))
		}
	}
	e.mu.Lock()
	bm, im := e.over[g.blockMap()], e.over[g.inodeMap()]
	e.mu.Unlock()
	if e.csum() {
		if bm != nil {
			put(0x18, 0x38, extCrc(e.seed(), bm[:e.bpg/8]))
		}
		if im != nil {
			put(0x1A, 0x3A, extCrc(e.seed(), im[:e.ipg/8]))
		}
	}
	le.PutUint16(g.b[0x1E:], 0)
	switch rest := g.b[0x20:]; {
	case e.csum():
		le.PutUint16(g.b[0x1E:], uint16(extCrc(e.seed(), le32(g.no), g.b)))
	case e.rocompat&extRoGdt != 0:
		if !g.wide {
			rest = nil
		}
		le.PutUint16(g.b[0x1E:], extCrc16(0xFFFF, e.super[104:120], le32(g.no), g.b[:0x1E], rest))
	}
}

// zones sammelt alle Bereiche, in denen nie Dateien liegen.
func (e *extFS) zones() error {
	var l []extRun
	per := uint32(e.bs / e.desc)
	gdt := uint64((e.nGroups() + per - 1) / per)
	spare := uint64(binary.LittleEndian.Uint16(e.super[0xCE:]))
	if e.compat&0x10 == 0 {
		spare = 0
	}
	tab := uint64((int64(e.ipg)*e.inoSize + e.bs - 1) / e.bs)
	if e.first > 0 {
		l = append(l, extRun{no: 0, n: uint64(e.first)})
	}
	for i := range e.nGroups() {
		g, err := e.group(i)
		if err != nil {
			return err
		}
		if e.hasSuper(i) {
			l = append(l, extRun{no: e.groupStart(i), n: 1 + gdt + spare})
		}
		for _, r := range []extRun{{no: g.blockMap(), n: 1}, {no: g.inodeMap(), n: 1}, {no: g.table(), n: tab}} {
			if r.no <= uint64(e.first) || r.no+r.n > e.blocks {
				return errExtBad
			}
			l = append(l, r)
		}
	}
	slices.SortFunc(l, func(a, b extRun) int {
		if a.no < b.no {
			return -1
		}
		return 1
	})
	for i := 1; i < len(l); i++ {
		if l[i-1].no+l[i-1].n > l[i].no {
			return errExtBad
		}
	}
	e.w.zone = l
	return nil
}

// zoneFrom: der erste Bereich, der nicht ganz vor no liegt.
func (e *extFS) zoneFrom(no uint64) int {
	i, _ := slices.BinarySearchFunc(e.w.zone, no, func(r extRun, no uint64) int {
		if r.no+r.n <= no {
			return -1
		}
		return 1
	})
	return i
}

// inZone: Berührt das Stück einen Verwaltungsbereich?
func (e *extFS) inZone(no, n uint64) bool {
	i := e.zoneFrom(no)
	return i < len(e.w.zone) && e.w.zone[i].no < no+n
}

// ---- Belegung ----

func bitSet(b []byte, i uint64) bool { return b[i/8]>>(i%8)&1 != 0 }

func countZero(b []byte, n uint64) (z uint64) {
	for _, v := range b[:n/8] {
		z += uint64(8 - bits.OnesCount8(v))
	}
	for i := n &^ 7; i < n; i++ {
		if !bitSet(b, i) {
			z++
		}
	}
	return z
}

// blockMap: die Belegung einer Gruppe, geprüft gegen den Zähler daneben.
func (e *extFS) blockMap(g extGroup) (b []byte, err error) {
	size := e.groupSize(g.no)
	if e.lazy(g)&extBgNoBlk != 0 {
		b = make([]byte, e.bs)
		start := e.groupStart(g.no)
		for _, z := range e.w.zone[e.zoneFrom(start):] {
			if z.no >= start+size {
				break
			}
			for x := max(z.no, start); x < min(z.no+z.n, start+size); x++ {
				b[(x-start)/8] |= 1 << ((x - start) % 8)
			}
		}
		for i := size; i < uint64(e.bs)*8; i++ {
			b[i/8] |= 1 << (i % 8)
		}
	} else if b, err = e.block(g.blockMap()); err != nil {
		return nil, err
	}
	if !e.w.good[g.no] {
		if countZero(b, size) != uint64(g.freeBlocks()) {
			return nil, fmt.Errorf("%w: Belegung von Gruppe %d stimmt nicht", errExtBad, g.no)
		}
		e.w.good[g.no] = true
	}
	return b, nil
}

func (e *extFS) hold(no, n uint64, on bool) {
	for ; n > 0; no, n = no+1, n-1 {
		g, bit := e.groupOf(no)
		h := e.w.held[g]
		if h == nil {
			h = make([]byte, e.bs)
			e.w.held[g] = h
		}
		if on {
			h[bit/8] |= 1 << (bit % 8)
		} else {
			h[bit/8] &^= 1 << (bit % 8)
			delete(e.w.most, g)
		}
	}
}

// pick sucht n freie Blöcke, möglichst am Stück und hinter dem zuletzt vergebenen.
// Sie sind danach vorgemerkt (hold), aber noch nicht als belegt eingetragen.
func (e *extFS) pick(n uint64) (out []extRun, err error) {
	w := &e.w
	if w.goal < uint64(e.first) || w.goal >= e.blocks {
		w.goal = uint64(e.first)
	}
	left, log, all := n, uint64(0), e.nGroups()
	defer func() {
		if left > 0 {
			for _, r := range out {
				e.hold(r.no, r.n, false)
			}
			out = nil
		}
	}()
	first, from := e.groupOf(w.goal)
	last := uint64(0)
	for _, need := range []uint64{8192, 256, 1} {
		if need = min(need, n, uint64(e.bpg)/2); need == last {
			continue
		}
		last = need
		for i := range all + 1 {
			no := (first + i) % all
			if m, ok := w.most[no]; ok && m < min(need, left) {
				continue
			}
			g, err := e.group(no)
			if err != nil {
				return out, err
			}
			if uint64(g.freeBlocks()) < min(need, left) {
				continue
			}
			b, err := e.blockMap(g)
			if err != nil {
				return out, err
			}
			h := w.held[no]
			start, size, bit := e.groupStart(no), e.groupSize(no), uint64(0)
			if i == 0 {
				bit = from
			}
			most := uint64(0)
			whole := bit == 0
			for bit < size && left > 0 {
				v := b[bit/8]
				if h != nil {
					v |= h[bit/8]
				}
				if v == 0xFF {
					bit = bit&^7 + 8
					continue
				}
				if v>>(bit%8)&1 != 0 {
					bit++
					continue
				}
				end := bit + 1
				for end < size && !bitSet(b, end) && (h == nil || !bitSet(h, end)) {
					end++
				}
				if end-bit < min(need, left) {
					most = max(most, end-bit)
					bit = end
					continue
				}
				k := min(end-bit, left)
				if e.inZone(start+bit, k) {
					return out, errExtBad
				}
				e.hold(start+bit, k, true)
				if h == nil {
					h = w.held[no]
				}
				if l := len(out) - 1; l >= 0 && out[l].no+out[l].n == start+bit {
					out[l].n += k
				} else {
					out = append(out, extRun{log, start + bit, k})
				}
				log, left, bit = log+k, left-k, bit+k
				w.goal = start + bit
			}
			if left == 0 {
				return out, nil
			}
			if whole {
				w.most[no] = most
			}
		}
	}
	return out, errExtFull
}

// mark trägt Blöcke als belegt oder frei ein.
func (e *extFS) mark(no, n uint64, used bool) error {
	if n == 0 {
		return nil
	}
	if no < uint64(e.first) || no >= e.blocks || n > e.blocks-no || e.inZone(no, n) {
		return errExtBad
	}
	delta := int64(n)
	for n > 0 {
		gn, bit := e.groupOf(no)
		k := min(n, e.groupSize(gn)-bit)
		g, err := e.group(gn)
		if err != nil {
			return err
		}
		b, err := e.blockMap(g)
		if err != nil {
			return err
		}
		for i := bit; i < bit+k; i++ {
			if bitSet(b, i) == used {
				return errExtBad
			}
			b[i/8] ^= 1 << (i % 8)
		}
		if e.lazy(g)&extBgNoBlk != 0 {
			g.b[0x12] &^= extBgNoBlk
		}
		e.put(g.blockMap(), b)
		d := int64(g.freeBlocks())
		if used {
			d -= int64(k)
		} else {
			d += int64(k)
		}
		g.set16(0x0C, 0x2C, uint32(d))
		if err := e.putGroup(g); err != nil {
			return err
		}
		no, n = no+k, n-k
	}
	if used {
		delta = -delta
	}
	return e.count(delta, 0)
}

// newBlock belegt einen Block für Ordner oder Verzeichnisdaten.
func (e *extFS) newBlock() (uint64, error) {
	r, err := e.pick(1)
	if err != nil {
		return 0, err
	}
	e.hold(r[0].no, 1, false)
	return r[0].no, e.mark(r[0].no, 1, true)
}

// free gibt Blöcke frei. Neu vergeben werden sie erst, wenn das auf dem Datenträger steht.
func (e *extFS) freeRun(no, n uint64) error {
	if err := e.mark(no, n, false); err != nil {
		return err
	}
	e.hold(no, n, true)
	e.w.freed = append(e.w.freed, extRun{no: no, n: n})
	e.mu.Lock()
	defer e.mu.Unlock()
	for x, b := range e.over { // lohnt sich nicht mehr hinauszuschreiben
		if x >= no && x < no+n {
			if _, ok := e.w.undo[x]; !ok {
				e.w.undo[x] = b
			}
			delete(e.over, x)
		}
	}
	return nil
}

// ---- Inodes ----

func (e *extFS) rawInode(no uint32) (b []byte, blk uint64, at int64, err error) {
	if no == 0 || no > e.inodes {
		return nil, 0, 0, errExtBad
	}
	g, err := e.group((no - 1) / e.ipg)
	if err != nil {
		return nil, 0, 0, err
	}
	i := int64((no-1)%e.ipg) * e.inoSize
	blk, at = g.table()+uint64(i/e.bs), i%e.bs
	b, err = e.meta(blk, at, e.inoSize)
	return b, blk, at, err
}

func (e *extFS) editInode(no uint32, f func(b []byte) error) error {
	b, blk, at, err := e.rawInode(no)
	if err != nil {
		return err
	}
	if err := f(b); err != nil {
		return err
	}
	e.sealInode(no, b)
	return e.edit(blk, at, e.inoSize, func(x []byte) { copy(x, b) })
}

func (e *extFS) putTime(b []byte, at, more int, t time.Time) {
	le := binary.LittleEndian
	s := t.Unix()
	if e.inoSize > 128 && 128+int(le.Uint16(b[128:])) >= more+4 {
		s = min(max(s, -1<<31), 1<<34-1<<31-1)
		x := uint32((s-int64(int32(s)))>>32)&3 | uint32(t.Nanosecond())<<2
		le.PutUint32(b[more:], x)
	} else {
		s = min(max(s, -1<<31), 1<<31-1)
	}
	le.PutUint32(b[at:], uint32(s))
}

func (e *extFS) inodeMap(g extGroup) ([]byte, error) {
	if e.lazy(g)&extBgNoIno == 0 {
		return e.block(g.inodeMap())
	}
	b := make([]byte, e.bs)
	for i := uint64(e.ipg); i < uint64(e.bs)*8; i++ {
		b[i/8] |= 1 << (i % 8)
	}
	return b, nil
}

// newInode belegt eine freie Nummer, möglichst in der Gruppe near.
func (e *extFS) newInode(near uint32, dir bool) (uint32, error) {
	low := max(binary.LittleEndian.Uint32(e.super[84:]), 11)
	all := (e.inodes + e.ipg - 1) / e.ipg
	for i := range all {
		gn := (near + i) % all
		g, err := e.group(gn)
		if err != nil {
			return 0, err
		}
		if g.freeInodes() == 0 {
			continue
		}
		b, err := e.inodeMap(g)
		if err != nil {
			return 0, err
		}
		k := uint32(0)
		for k < e.ipg && (bitSet(b, uint64(k)) || gn*e.ipg+k+1 < low) {
			if k%8 == 0 && b[k/8] == 0xFF {
				k += 8
			} else {
				k++
			}
		}
		if k >= e.ipg {
			continue
		}
		b[k/8] |= 1 << (k % 8)
		if e.rocompat&(extRoGdt|extRoCsum) != 0 {
			unused := g.at16(0x1C, 0x32)
			if e.lazy(g)&extBgNoIno != 0 {
				unused = e.ipg
			}
			if e.lazy(g)&extBgNoBlk != 0 { // so macht es Linux auch
				m, err := e.blockMap(g)
				if err != nil {
					return 0, err
				}
				e.put(g.blockMap(), m)
			}
			g.b[0x12] &^= extBgNoIno | extBgNoBlk
			g.set16(0x1C, 0x32, min(unused, e.ipg-k-1))
		}
		e.put(g.inodeMap(), b)
		g.set16(0x0E, 0x2E, g.freeInodes()-1)
		if dir {
			g.set16(0x10, 0x30, g.usedDirs()+1)
		}
		if err := e.putGroup(g); err != nil {
			return 0, err
		}
		return gn*e.ipg + k + 1, e.count(0, -1)
	}
	return 0, fmt.Errorf("%w: Es sind schon so viele Dateien darauf, wie beim Formatieren vorgesehen wurden", errExtFull)
}

func (e *extFS) freeInode(no uint32, dir bool) error {
	g, err := e.group((no - 1) / e.ipg)
	if err != nil {
		return err
	}
	b, err := e.inodeMap(g)
	if err != nil {
		return err
	}
	k := uint64((no - 1) % e.ipg)
	if !bitSet(b, k) || no < 11 {
		return errExtBad
	}
	b[k/8] &^= 1 << (k % 8)
	e.put(g.inodeMap(), b)
	g.set16(0x0E, 0x2E, g.freeInodes()+1)
	if dir {
		g.set16(0x10, 0x30, g.usedDirs()-1)
	}
	if err := e.putGroup(g); err != nil {
		return err
	}
	return e.count(0, 1)
}

// makeInode baut den Kopf einer neuen Datei. Besitzer und Gruppe wie der Ordner.
func (e *extFS) makeInode(parent []byte, mode uint16, mtime, birth time.Time) []byte {
	le := binary.LittleEndian
	b := make([]byte, e.inoSize)
	copy(b[2:4], parent[2:4])
	copy(b[24:26], parent[24:26])
	copy(b[0x78:0x7C], parent[0x78:0x7C])
	if up := le.Uint16(parent); up&0o2000 != 0 && mode&0xF000 == 0x4000 {
		mode |= 0o2000
	}
	le.PutUint16(b, mode)
	if e.inoSize > 128 {
		le.PutUint16(b[128:], uint16(min(32, e.inoSize-128)))
	}
	now := time.Now()
	if birth.IsZero() {
		birth = now
	}
	e.putTime(b, 8, 140, now)
	e.putTime(b, 12, 132, now)
	e.putTime(b, 16, 136, mtime)
	if e.inoSize > 128 {
		e.putTime(b, 144, 148, birth)
	}
	le.PutUint32(b[100:], rand.Uint32())
	return b
}

func (e *extFS) setSectors(b []byte, blocks uint64) error {
	le := binary.LittleEndian
	n := blocks * uint64(e.bs/512)
	if n >= 1<<32 && e.rocompat&extRoHuge == 0 || n >= 1<<48 {
		return errTooBig
	}
	if le.PutUint32(b[28:], uint32(n)); e.rocompat&extRoHuge != 0 {
		le.PutUint16(b[0x74:], uint16(n>>32))
	}
	return nil
}

func setSize(b []byte, n uint64) {
	binary.LittleEndian.PutUint32(b[4:], uint32(n))
	binary.LittleEndian.PutUint32(b[108:], uint32(n>>32))
}

func aclOf(b []byte) uint64 {
	return uint64(binary.LittleEndian.Uint32(b[104:])) | uint64(binary.LittleEndian.Uint16(b[0x76:]))<<32
}

// ---- Wo liegt der Inhalt? ----

// blocksOf: alle Stücke einer Datei und die Blöcke, in denen diese Liste steht.
func (e *extFS) blocksOf(b []byte) (runs []extRun, index []uint64, err error) {
	le := binary.LittleEndian
	mode, flags := le.Uint16(b)&0xF000, le.Uint32(b[32:])
	size := uint64(le.Uint32(b[4:]))
	if mode != 0x8000 && mode != 0x4000 && mode != 0xA000 || flags&extFlInline != 0 ||
		mode == 0xA000 && size < 60 && flags&extFlExtent == 0 {
		return nil, nil, nil
	}
	add := func(log, no, n uint64) {
		if l := len(runs) - 1; l >= 0 && runs[l].no+runs[l].n == no && runs[l].log+runs[l].n == log {
			runs[l].n += n
		} else {
			runs = append(runs, extRun{log, no, n})
		}
	}
	if flags&extFlExtent != 0 {
		var walk func(b []byte, depth int) error
		walk = func(b []byte, depth int) error {
			cnt := int(le.Uint16(b[2:]))
			if le.Uint16(b) != 0xF30A || 12+12*cnt > len(b) || depth >= 0 && int(le.Uint16(b[6:])) != depth || le.Uint16(b[6:]) > 6 {
				return errExtBad
			}
			for i := range cnt {
				x := b[12+12*i:]
				if d := int(le.Uint16(b[6:])); d > 0 {
					at := uint64(le.Uint32(x[4:])) | uint64(le.Uint16(x[8:]))<<32
					c, err := e.block(at)
					if err != nil {
						return err
					}
					if err := walk(c, d-1); err != nil {
						return err
					}
					index = append(index, at)
					continue
				}
				n := uint64(le.Uint16(x[4:]))
				if n > 32768 {
					n -= 32768
				}
				add(uint64(le.Uint32(x)), uint64(le.Uint32(x[8:]))|uint64(le.Uint16(x[6:]))<<32, n)
			}
			return nil
		}
		return runs, index, walk(b[40:100], -1)
	}
	per := uint64(e.bs / 4)
	var walk func(no uint64, log, span uint64) error
	walk = func(no uint64, log, span uint64) error {
		if no == 0 {
			return nil
		}
		if span == 0 {
			add(log, no, 1)
			return nil
		}
		c, err := e.block(no)
		if err != nil {
			return err
		}
		for i := range per {
			if err := walk(uint64(le.Uint32(c[4*i:])), log+i*span, span/per); err != nil {
				return err
			}
		}
		index = append(index, no)
		return nil
	}
	log := uint64(0)
	for i := range 15 {
		span := uint64(0)
		for range i - 11 {
			span = max(span*per, 1)
		}
		if err := walk(uint64(le.Uint32(b[40+4*i:])), log, span); err != nil {
			return nil, nil, err
		}
		if i < 12 {
			log++
		} else {
			log += span * per
		}
	}
	return runs, index, nil
}

// setBlocks schreibt die Liste der Stücke in den Dateikopf b. old: Blöcke der alten
// Liste, sie werden wieder benutzt oder freigegeben.
func (e *extFS) setBlocks(no uint32, b []byte, runs []extRun, old []uint64) error {
	le := binary.LittleEndian
	used, data := uint64(0), uint64(0)
	next := func() (uint64, error) {
		used++
		if n := len(old); n > 0 {
			x := old[n-1]
			old = old[:n-1]
			return x, nil
		}
		return e.newBlock()
	}
	for _, r := range runs {
		data += r.n
	}
	clear(b[40:100])
	if e.incompat&0x40 != 0 {
		le.PutUint32(b[32:], le.Uint32(b[32:])|extFlExtent)
		var cur []byte
		for _, r := range runs {
			for r.n > 0 {
				k := min(r.n, 32768)
				cur = le.AppendUint32(cur, uint32(r.log))
				cur = le.AppendUint16(cur, uint16(k))
				cur = le.AppendUint16(cur, uint16(r.no>>32))
				cur = le.AppendUint32(cur, uint32(r.no))
				r.log, r.no, r.n = r.log+k, r.no+k, r.n-k
			}
		}
		head := func(b []byte, n, most, depth int) {
			le.PutUint16(b, 0xF30A)
			le.PutUint16(b[2:], uint16(n))
			le.PutUint16(b[4:], uint16(most))
			le.PutUint16(b[6:], uint16(depth))
		}
		depth, most := 0, int(e.bs-12)/12
		for ; len(cur) > 48; depth++ {
			var up []byte
			for len(cur) > 0 {
				k := min(len(cur)/12, most)
				at, err := next()
				if err != nil {
					return err
				}
				x := make([]byte, e.bs)
				head(x, k, most, depth)
				copy(x[12:], cur[:12*k])
				if t := 12 + 12*most; e.csum() {
					le.PutUint32(x[t:], extCrc(e.inoSeed(no, b), x[:t]))
				}
				e.put(at, x)
				up = append(up, cur[:4]...)
				up = le.AppendUint32(up, uint32(at))
				up = le.AppendUint16(up, uint16(at>>32))
				up = le.AppendUint16(up, 0)
				cur = cur[12*k:]
			}
			cur = up
		}
		head(b[40:], len(cur)/12, 4, depth)
		copy(b[52:], cur)
	} else {
		le.PutUint32(b[32:], le.Uint32(b[32:])&^extFlExtent)
		per := uint64(e.bs / 4)
		i := 0
		at := func(log uint64) uint32 { // Aufrufe nur mit steigendem log
			for i < len(runs) && log >= runs[i].log+runs[i].n {
				i++
			}
			if i == len(runs) || log < runs[i].log {
				return 0
			}
			return uint32(runs[i].no + log - runs[i].log)
		}
		end := uint64(0)
		if n := len(runs); n > 0 {
			end = runs[n-1].log + runs[n-1].n
			for _, r := range runs {
				if r.no+r.n > 1<<32 {
					return errTooBig
				}
			}
		}
		var fill func(log, span uint64) (uint32, error)
		fill = func(log, span uint64) (uint32, error) {
			if log >= end {
				return 0, nil
			}
			if span == 0 {
				return at(log), nil
			}
			blk, err := next()
			if err != nil {
				return 0, err
			}
			x := make([]byte, e.bs)
			for k := range per {
				v, err := fill(log+k*span, span/per)
				if err != nil {
					return 0, err
				}
				le.PutUint32(x[4*k:], v)
			}
			e.put(blk, x)
			return uint32(blk), nil
		}
		log := uint64(0)
		for i := range 15 {
			span := uint64(0)
			for range i - 11 {
				span = max(span*per, 1)
			}
			v, err := fill(log, span)
			if err != nil {
				return err
			}
			le.PutUint32(b[40+4*i:], v)
			if i < 12 {
				log++
			} else {
				log += span * per
			}
		}
		if end > log {
			return errTooBig
		}
	}
	for _, x := range old {
		if err := e.freeRun(x, 1); err != nil {
			return err
		}
	}
	if aclOf(b) != 0 {
		used++
	}
	return e.setSectors(b, data+used)
}

// ---- Ordner ----

func (e *extFS) dirOK(in *extInode) error {
	switch {
	case !in.dir():
		return errors.New("das ist kein Ordner")
	case in.flags&extFlCrypt != 0:
		return fmt.Errorf("der Ordner %w", errExtCrypt)
	case in.flags&extFlImmut != 0:
		return errors.New("der Ordner ist unter Linux gegen Änderungen gesperrt")
	case in.flags&(extFlInline|extFlFold) != 0:
		return errors.New("diese Art von Linux-Ordner kann Medusa nur lesen")
	}
	return nil
}

func entLen(name int) int { return (8 + name + 3) &^ 3 }

func (e *extFS) putEnt(b []byte, ino uint32, step int, name string, typ uint8) {
	le := binary.LittleEndian
	if e.incompat&extInType == 0 {
		typ = 0
	}
	le.PutUint32(b, ino)
	le.PutUint16(b[4:], uint16(step))
	b[6], b[7] = byte(len(name)), typ
	copy(b[8:], name)
}

// ents geht durch die Einträge eines Ordnerblocks. fn false = aufhören.
func (e *extFS) ents(b []byte, fn func(at, prev, step int) bool) error {
	end, prev := len(b)-e.tail(), -1
	if e.csum() && (binary.LittleEndian.Uint16(b[end+4:]) != 12 || b[end+7] != 0xDE) {
		return errExtBad
	}
	for at := 0; at < end; {
		step := int(binary.LittleEndian.Uint16(b[at+4:]))
		if step < 8 || step%4 != 0 || at+step > end || entLen(int(b[at+6])) > step && binary.LittleEndian.Uint32(b[at:]) != 0 {
			return errExtBad
		}
		if !fn(at, prev, step) {
			return nil
		}
		prev, at = at, at+step
	}
	return nil
}

// plain macht aus einem Ordner mit Suchbaum einen einfachen. Linux liest beide.
func (e *extFS) plain(in *extInode) error {
	if in.flags&extFlIndex == 0 {
		return nil
	}
	raw, _, _, err := e.rawInode(in.no)
	if err != nil {
		return err
	}
	seed, le, end := e.inoSeed(in.no, raw), binary.LittleEndian, int(e.bs)-e.tail()
	for l := range uint64(in.size / e.bs) {
		no, _, err := e.run(in, l)
		if err != nil || no == 0 {
			return errExtBad
		}
		b, err := e.block(no)
		if err != nil {
			return err
		}
		switch {
		case l == 0: // Wurzel des Baums: „.“ und „..“ bleiben
			if le.Uint16(b[4:]) != 12 || b[8] != '.' || b[20] != '.' || b[21] != '.' {
				return errExtBad
			}
			le.PutUint16(b[16:], uint16(end-12))
			clear(b[24:])
		case le.Uint32(b) == 0 && int64(le.Uint16(b[4:])) == e.bs: // Ast
			clear(b)
			le.PutUint16(b[4:], uint16(end))
		default:
			continue
		}
		e.sealDir(seed, b)
		e.put(no, b)
	}
	in.flags &^= extFlIndex
	return e.editInode(in.no, func(b []byte) error {
		le.PutUint32(b[32:], in.flags)
		return nil
	})
}

// touch: Der Ordner hat sich geändert.
func (e *extFS) touch(no uint32, links int) error {
	return e.editInode(no, func(b []byte) error {
		now := time.Now()
		e.putTime(b, 12, 132, now)
		e.putTime(b, 16, 136, now)
		return e.addLinks(b, links)
	})
}

func (e *extFS) addLinks(b []byte, d int) error {
	if d == 0 {
		return nil
	}
	le := binary.LittleEndian
	n, dir := int(le.Uint16(b[26:])), le.Uint16(b)&0xF000 == 0x4000
	if dir && n == 1 { // zu viele Unterordner zum Zählen
		return nil
	}
	if n += d; n > 65000 || n < 0 {
		if !dir || n < 0 || e.rocompat&extRoNlink == 0 {
			return errors.New("zu viele Einträge in einem Linux-Ordner")
		}
		n = 1
	}
	le.PutUint16(b[26:], uint16(n))
	return nil
}

// dirAdd trägt einen Namen ein. Dass es ihn noch nicht gibt, ist schon geprüft.
func (e *extFS) dirAdd(dir uint32, name string, ino uint32, typ uint8) error {
	in, err := e.inode(dir)
	if err != nil {
		return err
	}
	if err := errors.Join(e.dirOK(in), e.plain(in)); err != nil {
		return err
	}
	raw, _, _, err := e.rawInode(dir)
	if err != nil {
		return err
	}
	seed, le, need, n := e.inoSeed(dir, raw), binary.LittleEndian, entLen(len(name)), uint64(in.size/e.bs)
	if n == 0 || in.size%e.bs != 0 {
		return errExtBad
	}
	done := func(blk uint64) error {
		e.w.hint[dir] = blk
		e.cache(in, func(d *extDir) {
			x := &extEnt{name: name, raw: name, ino: ino, typ: typ, blk: uint32(blk)}
			d.low[lowName(name)], d.raw[name], d.stale = x, x, true
		})
		return e.touch(dir, 0)
	}
	for l := e.w.hint[dir]; l < n; l++ {
		no, _, err := e.run(in, l)
		if err != nil {
			return err
		}
		if no == 0 {
			continue
		}
		b, err := e.block(no)
		if err != nil {
			return err
		}
		ok := false
		if err := e.ents(b, func(at, _, step int) bool {
			have := entLen(int(b[at+6]))
			if le.Uint32(b[at:]) == 0 {
				have = 0
			}
			if step-have < need {
				return true
			}
			if have > 0 {
				le.PutUint16(b[at+4:], uint16(have))
			}
			e.putEnt(b[at+have:], ino, step-have, name, typ)
			ok = true
			return false
		}); err != nil {
			return err
		}
		if ok {
			e.sealDir(seed, b)
			e.put(no, b)
			return done(l)
		}
	}
	if in.size+e.bs >= 2<<30 {
		return errors.New("der Linux-Ordner ist voll")
	}
	runs, index, err := e.blocksOf(raw)
	if err != nil {
		return err
	}
	no, err := e.newBlock()
	if err != nil {
		return err
	}
	b := make([]byte, e.bs)
	e.putEnt(b, ino, int(e.bs)-e.tail(), name, typ)
	e.sealDir(seed, b)
	e.put(no, b)
	if k := len(runs) - 1; k >= 0 && runs[k].no+runs[k].n == no && runs[k].log+runs[k].n == n {
		runs[k].n++
	} else {
		runs = append(runs, extRun{n, no, 1})
	}
	if err := e.editInode(dir, func(b []byte) error {
		setSizeDir(b, uint32((n+1)*uint64(e.bs)))
		return e.setBlocks(dir, b, runs, index)
	}); err != nil {
		return err
	}
	return done(n)
}

func setSizeDir(b []byte, n uint32) { binary.LittleEndian.PutUint32(b[4:], n) }

// cache ändert die gemerkte Liste eines Ordners, falls es eine gibt.
func (e *extFS) cache(in *extInode, f func(d *extDir)) {
	e.w.seen[in.no] = true
	e.mu.Lock()
	defer e.mu.Unlock()
	if d := e.dirs[in.no]; d != nil {
		d.index()
		f(d)
	}
}

// dirEdit ändert (ino > 0) oder entfernt den Eintrag x.
func (e *extFS) dirEdit(dir uint32, x extEnt, ino uint32, typ uint8) error {
	in, err := e.inode(dir)
	if err != nil {
		return err
	}
	if err := errors.Join(e.dirOK(in), e.plain(in)); err != nil {
		return err
	}
	raw, _, _, err := e.rawInode(dir)
	if err != nil {
		return err
	}
	no, _, err := e.run(in, uint64(x.blk))
	if err != nil || no == 0 {
		return errExtBad
	}
	b, err := e.block(no)
	if err != nil {
		return err
	}
	le, ok := binary.LittleEndian, false
	if err := e.ents(b, func(at, prev, step int) bool {
		if le.Uint32(b[at:]) != x.ino || int(b[at+6]) != len(x.raw) || string(b[at+8:at+8+len(x.raw)]) != x.raw {
			return true
		}
		switch ok = true; {
		case ino > 0:
			if le.PutUint32(b[at:], ino); e.incompat&extInType != 0 {
				b[at+7] = typ
			}
		case prev >= 0:
			le.PutUint16(b[prev+4:], uint16(at-prev+step))
		default:
			le.PutUint32(b[at:], 0)
		}
		return false
	}); err != nil {
		return err
	}
	if !ok {
		return errExtBad
	}
	e.sealDir(e.inoSeed(dir, raw), b)
	e.put(no, b)
	if ino == 0 {
		e.w.hint[dir] = min(e.w.hint[dir], uint64(x.blk))
	}
	e.cache(in, func(d *extDir) {
		if ino > 0 {
			y := x
			y.ino, y.typ = ino, typ
			d.low[lowName(x.name)], d.raw[x.raw] = &y, &y
		} else {
			delete(d.low, lowName(x.name))
			delete(d.raw, x.raw)
		}
		d.stale = true
	})
	return e.touch(dir, 0)
}

// unlink nimmt einer Datei oder einem leeren Ordner einen Namen weg. War es der letzte,
// werden die Blöcke frei.
func (e *extFS) unlink(no uint32) error {
	b, _, _, err := e.rawInode(no)
	if err != nil {
		return err
	}
	le := binary.LittleEndian
	n, dir := le.Uint16(b[26:]), le.Uint16(b)&0xF000 == 0x4000
	if n == 0 {
		return errExtBad
	}
	if le.Uint32(b[32:])&extFlImmut != 0 {
		return errors.New("ist unter Linux gegen Änderungen gesperrt")
	}
	if !dir && n > 1 {
		return e.editInode(no, func(b []byte) error {
			e.putTime(b, 12, 132, time.Now())
			return e.addLinks(b, -1)
		})
	}
	runs, index, err := e.blocksOf(b)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if err := e.freeRun(r.no, r.n); err != nil {
			return err
		}
	}
	for _, x := range index {
		if err := e.freeRun(x, 1); err != nil {
			return err
		}
	}
	if x := aclOf(b); x != 0 { // zusätzliche Eigenschaften, evtl. mit anderen Dateien geteilt
		a, err := e.block(x)
		if err != nil {
			return err
		}
		if le.Uint32(a) != 0xEA020000 || le.Uint32(a[4:]) == 0 {
			return errExtBad
		}
		if k := le.Uint32(a[4:]); k > 1 {
			if le.PutUint32(a[4:], k-1); e.csum() {
				le.PutUint32(a[16:], 0)
				le.PutUint32(a[16:], extCrc(e.seed(), le.AppendUint64(nil, x), a))
			}
			e.put(x, a)
		} else if err := e.freeRun(x, 1); err != nil {
			return err
		}
	}
	if err := e.editInode(no, func(b []byte) error {
		le.PutUint16(b[26:], 0)
		setSizeDir(b, 0)
		le.PutUint32(b[108:], 0)
		le.PutUint32(b[20:], uint32(time.Now().Unix()))
		le.PutUint32(b[104:], 0)
		le.PutUint16(b[0x76:], 0)
		clear(b[40:100])
		if le.Uint32(b[32:])&extFlExtent != 0 {
			copy(b[40:], []byte{0x0A, 0xF3, 0, 0, 4, 0, 0, 0})
		}
		return e.setSectors(b, 0)
	}); err != nil {
		return err
	}
	delete(e.w.hint, no)
	e.w.seen[no] = true
	e.mu.Lock()
	delete(e.dirs, no)
	e.mu.Unlock()
	return e.freeInode(no, dir)
}

// ---- Änderungen ----

// unwritable nennt den Grund, warum Medusa hier nur lesen kann.
func (e *extFS) unwritable() error {
	le := binary.LittleEndian
	b := e.super
	feat := func(s string) error {
		return fmt.Errorf("sie benutzt eine Funktion, mit der Medusa nur lesen kann (%s)", s)
	}
	switch {
	case e.rw == nil:
		return errors.New("Medusa kann sie nur lesen")
	case le.Uint32(b[76:]) == 0:
		return errors.New("das ist eine sehr alte Fassung von ext2")
	case e.incompat&^extWrKnown != 0:
		return feat(fmt.Sprintf("%#x", e.incompat&^extWrKnown))
	case e.rocompat&^extRoKnown != 0:
		return feat(fmt.Sprintf("%#x, nur lesen", e.rocompat&^extRoKnown))
	case e.compat&0x200 != 0:
		return feat("sparse_super2")
	case e.csum() && b[0x175] != 1, e.bs > 4096, e.bpg%8 != 0, e.ipg%8 != 0, uint64(e.bpg) > uint64(e.bs)*8, uint64(e.ipg) > uint64(e.bs)*8:
		return feat("ungewöhnliche Aufteilung")
	case le.Uint32(b[20:]) != map[bool]uint32{true: 1, false: 0}[e.bs == 1024], uint64(e.inodes) != uint64(e.nGroups())*uint64(e.ipg):
		return feat("ungewöhnliche Aufteilung")
	case le.Uint16(b[58:])&2 != 0:
		return errors.New("Linux hat darauf Fehler festgestellt. Bitte erst unter Linux reparieren (e2fsck)")
	case le.Uint16(b[58:])&1 == 0, le.Uint32(b[0xE8:]) != 0:
		return errExtDirty
	case e.incompat&extInJrnl != 0 && !e.jown:
		return errExtDirty
	case e.compat&4 != 0 && le.Uint32(b[0xE0:]) != 8:
		return feat("Journal auf einer anderen Platte")
	}
	return nil
}

func (e *extFS) begin() error {
	w := &e.w
	if w.broken != nil {
		return w.broken
	}
	if w.dev != nil {
		return nil
	}
	if err := e.unwritable(); err != nil {
		return err
	}
	dev, err := e.rw()
	if err != nil {
		return err
	}
	if err := e.same(dev); err != nil {
		dev.Close()
		return e.fail(err)
	}
	w.dev = dev
	if w.held == nil {
		w.held, w.groups, w.good, w.most, w.hint = map[uint32][]byte{}, map[uint32]bool{}, map[uint32]bool{}, map[uint32]uint64{}, map[uint32]uint64{}
	}
	if e.incompat&extInJrnl != 0 {
		if err := e.recover(); err != nil {
			return e.fail(err)
		}
	}
	if w.zone == nil {
		if err := e.zones(); err != nil {
			return e.fail(err)
		}
		// Bricht es ab, bevor der Superblock auf das Journal verweist, gilt dessen Eintrag
		// nicht. Er muss weg, sonst spielt ihn e2fsck später doch noch ein.
		if j, err := e.journal(0); err != nil {
			return e.fail(err)
		} else if j != nil && binary.BigEndian.Uint32(j.sb[28:]) != 0 {
			if err := steps(func() error { return j.head(0, j.seq) }, dev.Sync); err != nil {
				return e.fail(err)
			}
		}
	}
	return nil
}

// canWrite: Spricht etwas dagegen, hier zu schreiben?
func (e *extFS) canWrite() error {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	return errors.Join(e.w.broken, e.unwritable())
}

// same prüft, ob auf dem Datenträger noch dasselbe steht wie beim Einlesen. Sonst steckt
// dort inzwischen eine andere Platte, oder Linux hat zwischendurch darauf geschrieben.
func (e *extFS) same(dev io.ReaderAt) error {
	b := make([]byte, 1024)
	if err := readAll(dev, b, 1024); err != nil {
		return err
	}
	if !bytes.Equal(b, e.super) {
		return errExtChange
	}
	return nil
}

func (e *extFS) fail(err error) error {
	w := &e.w
	if w.broken == nil {
		w.broken = err
		dbg("Linux-Partition %q: Schreiben beendet: %v", e.label, err)
		e.mu.Lock()
		lost := len(e.over) > 0
		e.mu.Unlock()
		if w.onFail != nil {
			w.onFail(err, lost)
		}
	}
	e.shut()
	return err
}

func (e *extFS) failed() bool {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	return e.w.broken != nil
}

func (e *extFS) shut() {
	if e.w.dev != nil {
		e.w.dev.Close()
		e.w.dev = nil
	}
}

// do führt eine Änderung ganz oder gar nicht aus.
func (e *extFS) do(f func() error) error {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	return e.change(f)
}

func (e *extFS) change(f func() error) error {
	w := &e.w
	if err := e.begin(); err != nil {
		return err
	}
	w.undo, w.freed, w.seen = map[uint64][]byte{}, nil, map[uint32]bool{}
	err := f()
	if err != nil {
		e.mu.Lock()
		for no, b := range w.undo {
			if b == nil {
				delete(e.over, no)
			} else {
				e.over[no] = b
			}
		}
		for no := range w.seen {
			delete(e.dirs, no)
			delete(w.hint, no)
		}
		e.mu.Unlock()
		for _, x := range w.freed {
			e.hold(x.no, x.n, false)
		}
		clear(w.good)
		clear(w.most)
	} else {
		w.wait = append(w.wait, w.freed...)
		if free, keep, err := e.space(); err == nil {
			e.free.Store(int64(max(free, keep)-keep) * e.bs)
		}
	}
	w.undo, w.freed = nil, nil
	e.mu.Lock()
	n := len(e.over)
	e.mu.Unlock()
	if err == nil && n > extMaxBatch/4 {
		err = e.commit()
	}
	e.later()
	return err
}

// later schreibt bald, was aussteht, und schließt den Datenträger wieder.
func (e *extFS) later() {
	w := &e.w
	if w.timer == nil && w.dev != nil {
		d := time.Second
		if w.files > 0 {
			d = 5 * time.Second
		}
		w.timer = time.AfterFunc(d, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.timer = nil
			e.flush()
		})
	}
}

// flush schreibt alles hinaus, was aussteht (mu gehalten).
func (e *extFS) flush() error {
	w := &e.w
	if w.broken != nil {
		return w.broken
	}
	if w.dev == nil {
		return nil
	}
	if err := e.commit(); err != nil {
		return err
	}
	if w.files > 0 {
		e.later()
	} else {
		e.shut()
	}
	return nil
}

// Sync: Danach ist alles auf dem Datenträger.
func (e *extFS) Sync() error {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	return e.flush()
}

// ---- Hinausschreiben ----

type extPut struct {
	no uint64
	b  []byte
}

// store schreibt Blöcke, Nachbarn am Stück, und hält den Zwischenspeicher aktuell.
func (e *extFS) store(l []extPut) error {
	for len(l) > 0 {
		n := 1
		for n < len(l) && l[n].no == l[0].no+uint64(n) && n < int(1<<20/e.bs) {
			n++
		}
		b := make([]byte, 0, n*int(e.bs))
		for _, x := range l[:n] {
			b = append(b, x.b...)
		}
		off := int64(l[0].no) * e.bs
		if _, err := e.w.dev.WriteAt(b, off); err != nil {
			return err
		}
		e.mu.Lock()
		for at := off / extChunk; at <= (off+int64(len(b))-1)/extChunk; at++ {
			if c := e.chunk[at]; c != nil {
				c = slices.Clone(c) // die alte Fassung liest vielleicht gerade jemand
				if d := off - at*extChunk; d >= 0 {
					copy(c[min(d, int64(len(c))):], b)
				} else {
					copy(c, b[-d:])
				}
				e.chunk[at] = c
			}
		}
		e.mu.Unlock()
		l = l[n:]
	}
	return nil
}

func (e *extFS) storeSuper(b []byte) error {
	no, at := e.superAt()
	x, err := e.block(no)
	if err != nil {
		return err
	}
	e.sealSuper(b)
	copy(x[at:], b)
	if err := e.store([]extPut{{no, x}}); err != nil {
		return err
	}
	e.super = slices.Clone(b)
	return nil
}

func steps(l ...func() error) error {
	for _, f := range l {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

// commit bringt alle Änderungen gemeinsam auf den Datenträger.
func (e *extFS) commit() error {
	w := &e.w
	e.mu.Lock()
	n := len(e.over)
	e.mu.Unlock()
	if n > 0 {
		if err := e.write(); err != nil {
			return e.fail(err)
		}
	}
	for _, x := range w.wait {
		e.hold(x.no, x.n, false)
	}
	w.wait = nil
	return nil
}

func (e *extFS) write() error {
	w, le := &e.w, binary.LittleEndian
	if err := e.same(w.dev); err != nil {
		return err
	}
	w.undo = map[uint64][]byte{}
	defer func() { w.undo = nil }()
	for no := range w.groups {
		g, err := e.group(no)
		if err != nil {
			return err
		}
		e.sealGroup(g)
		at, off := e.groupAt(no)
		if err := e.edit(at, off, e.desc, func(b []byte) { copy(b, g.b) }); err != nil {
			return err
		}
	}
	clear(w.groups)
	sno, sat := e.superAt()
	super, err := e.meta(sno, sat, 1024)
	if err != nil {
		return err
	}
	le.PutUint32(super[0x30:], uint32(time.Now().Unix()))
	e.mu.Lock()
	var l []extPut
	for no, b := range e.over {
		l = append(l, extPut{no, b})
	}
	e.mu.Unlock()
	if !slices.ContainsFunc(l, func(x extPut) bool { return x.no == sno }) {
		b, err := e.block(sno)
		if err != nil {
			return err
		}
		l = append(l, extPut{sno, b})
	}
	slices.SortFunc(l, func(a, b extPut) int {
		if a.no < b.no {
			return -1
		}
		return 1
	})
	k := slices.IndexFunc(l, func(x extPut) bool { return x.no == sno })
	mid := slices.Clone(super) // gilt, solange noch nicht alles an seinem Platz steht
	setMid := func() {
		e.sealSuper(mid)
		l[k].b = slices.Clone(l[k].b)
		copy(l[k].b[sat:], mid)
	}
	old := slices.Clone(e.super)
	j, err := e.journal(len(l))
	if err != nil {
		return err
	}
	if j == nil { // ohne Journal, oder es ist zu klein
		mid[58] &^= 1
		old[58] &^= 1
		setMid()
		err = steps(w.dev.Sync, func() error { return e.storeSuper(old) }, w.dev.Sync,
			func() error { return e.store(l) }, w.dev.Sync,
			func() error { return e.storeSuper(super) }, w.dev.Sync)
	} else {
		le.PutUint32(mid[96:], le.Uint32(mid[96:])|extInJrnl)
		le.PutUint32(old[96:], le.Uint32(old[96:])|extInJrnl)
		setMid()
		err = steps(func() error { return j.body(l) }, w.dev.Sync, j.commit, w.dev.Sync,
			func() error { return j.head(j.first, j.seq) }, w.dev.Sync,
			func() error { return e.storeSuper(old) }, w.dev.Sync,
			func() error { return e.store(l) }, w.dev.Sync,
			func() error { return e.storeSuper(super) }, w.dev.Sync,
			func() error { return j.head(0, j.seq+1) }, w.dev.Sync)
	}
	if err != nil {
		return err
	}
	e.mu.Lock()
	clear(e.over)
	e.mu.Unlock()
	return nil
}

// ---- Journal ----

type extJournal struct {
	e          *extFS
	sb         []byte // erster Block
	first, end uint32
	seq, feat  uint32
	seed       uint32
	at         uint32 // hier geht es weiter
}

func (j *extJournal) tag() int64 {
	size := int64(8)
	if j.feat&2 != 0 {
		size += 4
	}
	if j.feat&8 != 0 {
		size += 2
	}
	if j.feat&16 != 0 {
		size = 16
	}
	return size
}

func (j *extJournal) tail() int64 {
	if j.feat&(8|16) != 0 {
		return 4
	}
	return 0
}

// journal bereitet einen Eintrag für n Blöcke vor. nil = geht nicht über das Journal.
func (e *extFS) journal(n int) (*extJournal, error) {
	if e.compat&4 == 0 {
		return nil, nil
	}
	be := binary.BigEndian
	w := &e.w
	if w.jmap == nil {
		in, err := e.inode(8)
		if err != nil {
			return nil, err
		}
		for l := uint64(0); l < uint64(in.size/e.bs); {
			no, k, err := e.run(in, l)
			if err != nil {
				return nil, err
			}
			if no == 0 || e.inZone(no, k) || no+k > e.blocks {
				return nil, errExtBad
			}
			for i := range min(k, uint64(in.size/e.bs)-l) {
				w.jmap = append(w.jmap, no+i)
			}
			l += k
		}
		if len(w.jmap) < 2 {
			return nil, errExtBad
		}
	}
	sb, err := e.block(w.jmap[0])
	if err != nil {
		return nil, err
	}
	j := &extJournal{e: e, sb: sb, end: be.Uint32(sb[16:]), first: be.Uint32(sb[20:]), seq: be.Uint32(sb[24:]) + 1}
	if string(sb[:4]) != string(jbdMagic) || int64(be.Uint32(sb[12:])) != e.bs || be.Uint32(sb[32:]) != 0 ||
		j.first == 0 || j.first >= j.end || int(j.end) > len(w.jmap) {
		return nil, errExtBad
	}
	if be.Uint32(sb[4:]) == 4 {
		j.feat = be.Uint32(sb[40:])
	}
	if j.feat&^0x3F != 0 || j.feat&(8|16) != 0 && sb[80] != 4 {
		return nil, errors.New("das Journal benutzt eine unbekannte Funktion")
	}
	j.seed = extCrc(^uint32(0), sb[48:64])
	end := j.end
	if j.feat&0x20 != 0 {
		fc := be.Uint32(sb[84:])
		if fc == 0 {
			fc = 256
		}
		end -= min(fc, end)
	}
	per := (e.bs - 12 - 16 - j.tail()) / j.tag()
	if need := int64(n) + (int64(n)+per-1)/per + 1; int64(end)-int64(j.first) < need {
		return nil, nil
	}
	if j.feat&2 == 0 && e.blocks > 1<<32 {
		return nil, nil
	}
	j.at = j.first
	return j, nil
}

func (j *extJournal) block(typ uint32) []byte {
	be := binary.BigEndian
	b := make([]byte, j.e.bs)
	copy(b, jbdMagic)
	be.PutUint32(b[4:], typ)
	be.PutUint32(b[8:], j.seq)
	return b
}

// body schreibt die Kopien aller Blöcke ins Journal, davor jeweils ihre Liste.
func (j *extJournal) body(l []extPut) error {
	be, e := binary.BigEndian, j.e
	var out []extPut
	seq := be.AppendUint32(nil, j.seq)
	add := func(b []byte) { out, j.at = append(out, extPut{e.w.jmap[j.at], b}), j.at+1 }
	for len(l) > 0 {
		d := j.block(1)
		dat := len(out)
		add(d)
		o, first := int64(12), true
		for len(l) > 0 && o+j.tag()+16 <= e.bs-j.tail() {
			b, fl := l[0].b, uint32(2)
			if string(b[:4]) == string(jbdMagic) { // sähe aus wie ein Eintrag des Journals
				b, fl = slices.Clone(b), fl|1
				clear(b[:4])
			}
			next := o + j.tag()
			if first {
				fl &^= 2
				copy(d[next:], j.sb[48:64])
				next += 16
				first = false
			}
			if len(l) == 1 || next+j.tag()+16 > e.bs-j.tail() {
				fl |= 8
			}
			t := d[o:]
			be.PutUint32(t, uint32(l[0].no))
			c := extCrc(j.seed, seq, b)
			if j.feat&16 != 0 {
				be.PutUint32(t[4:], fl)
				be.PutUint32(t[12:], c)
			} else {
				if j.feat&8 != 0 {
					be.PutUint16(t[4:], uint16(c))
				}
				be.PutUint16(t[6:], uint16(fl))
			}
			if j.feat&2 != 0 {
				be.PutUint32(t[8:], uint32(l[0].no>>32))
			}
			add(b)
			o, l = next, l[1:]
			if fl&8 != 0 {
				break
			}
		}
		if j.tail() > 0 {
			be.PutUint32(d[e.bs-4:], extCrc(j.seed, d))
		}
		out[dat].b = d
	}
	return e.store(out)
}

// commit macht den Eintrag gültig.
func (j *extJournal) commit() error {
	be := binary.BigEndian
	b := j.block(2)
	be.PutUint64(b[48:], uint64(time.Now().Unix()))
	be.PutUint32(b[56:], extMark)
	if j.feat&(8|16) != 0 {
		be.PutUint32(b[16:], extCrc(j.seed, b))
	}
	return j.e.store([]extPut{{j.e.w.jmap[j.at], b}})
}

// head: Ab start gilt das Journal, 0 = leer.
func (j *extJournal) head(start, seq uint32) error {
	be := binary.BigEndian
	b := slices.Clone(j.sb)
	be.PutUint32(b[24:], seq)
	be.PutUint32(b[28:], start)
	if j.feat&(8|16) != 0 {
		be.PutUint32(b[0xFC:], 0)
		be.PutUint32(b[0xFC:], extCrc(^uint32(0), b[:1024]))
	}
	return j.e.store([]extPut{{j.e.w.jmap[0], b}})
}

// recover beendet eine Medusa-Kopie, die beim Hinausschreiben unterbrochen wurde.
func (e *extFS) recover() error {
	if !e.jown || len(e.jrnl) == 0 {
		return errExtDirty
	}
	var l []extPut
	for _, no := range slices.Sorted(maps.Keys(e.jrnl)) {
		b, err := e.block(no)
		if err != nil {
			return err
		}
		l = append(l, extPut{no, b})
	}
	sno, sat := e.superAt()
	super, err := e.meta(sno, sat, 1024)
	if err != nil {
		return err
	}
	le := binary.LittleEndian
	le.PutUint32(super[96:], le.Uint32(super[96:])&^extInJrnl)
	if err := steps(func() error { return e.store(l) }, e.w.dev.Sync); err != nil {
		return err
	}
	e.mu.Lock()
	e.jrnl, e.jesc, e.jown = nil, nil, false
	clear(e.dirs)
	e.mu.Unlock()
	e.incompat &^= extInJrnl
	e.rocompat = le.Uint32(super[100:])
	j, err := e.journal(0)
	if err != nil || j == nil {
		return errExtBad
	}
	dbg("Linux-Partition %q: unterbrochene Kopie abgeschlossen, %d Blöcke", e.label, len(l))
	return steps(func() error { return e.storeSuper(super) }, e.w.dev.Sync,
		func() error { return j.head(0, j.seq) }, e.w.dev.Sync)
}

// ---- Was Medusa damit macht ----

func lowName(s string) string { return strings.ToLower(s) }

func extName(s string) error {
	switch {
	case s == "" || s == "." || s == "..":
		return errors.New("das ist kein gültiger Name")
	case len(s) > extNameMax:
		return errExtLong
	}
	for i := range len(s) {
		if s[i] == '/' || s[i] == 0 {
			return errors.New("der Name enthält ein unerlaubtes Zeichen")
		}
	}
	return nil
}

// extFile ist eine neue Datei, die gerade geschrieben wird.
type extFile struct {
	e      *extFS
	dir    uint32
	name   string
	size   int64
	runs   []extRun
	blocks uint64
	pos    int64
	dev    extDev
	done   bool
}

// create reserviert den Platz für eine Datei. Zu sehen ist sie erst nach finish.
func (e *extFS) create(dir uint32, name string, size int64) (*extFile, error) {
	if err := extName(name); err != nil {
		return nil, err
	}
	w := &e.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := e.begin(); err != nil {
		return nil, err
	}
	in, err := e.inode(dir)
	if err == nil {
		err = e.dirOK(in)
	}
	if err != nil {
		return nil, err
	}
	n := uint64((size + e.bs - 1) / e.bs)
	most := uint64(1)<<32 - 1
	if per := uint64(e.bs / 4); e.incompat&0x40 == 0 {
		most = min(most, 12+per+per*per+per*per*per)
	}
	if n > most || n*uint64(e.bs/512) >= 1<<32 && e.rocompat&extRoHuge == 0 {
		return nil, fmt.Errorf("%w: %s", errTooBig, human(size))
	}
	e.nextGoal(dir)
	f := &extFile{e: e, dir: dir, name: name, size: size, blocks: n, dev: w.dev}
	for try := range 2 {
		free, keep, err := e.space()
		if err != nil {
			return nil, err
		}
		more := n/uint64((e.bs-12)/12) + 8 // Listen der Stücke
		if e.incompat&0x40 == 0 {
			more = n/uint64(e.bs/4) + 16
		} else if n < 1<<15 {
			more = n/256 + 4
		}
		if err = errExtFull; free >= keep+w.taken+w.waiting()+n+more {
			if n > 0 {
				f.runs, err = e.pick(n)
			} else {
				err = nil
			}
		}
		if err == nil {
			break
		}
		if try > 0 || !errors.Is(err, errExtFull) || len(w.wait) == 0 {
			e.later()
			return nil, err
		}
		if err := e.commit(); err != nil { // Gelöschtes wird dadurch frei
			return nil, err
		}
	}
	w.taken += n
	w.files++
	return f, nil
}

// nextGoal: Die erste Datei kommt in die Nähe ihres Ordners, danach geht es einfach weiter.
func (e *extFS) nextGoal(dir uint32) {
	if e.w.goal == 0 {
		e.w.goal = e.groupStart((dir - 1) / e.ipg)
	}
}

func (f *extFile) write(p []byte) error {
	e := f.e
	end := int64(f.blocks) * e.bs
	if f.pos+int64(len(p)) < f.size && int64(len(p))%e.bs != 0 {
		return errors.New("Block passt nicht")
	}
	if p = p[:min(int64(len(p)), end-f.pos)]; int64(len(p))%e.bs != 0 {
		q := make([]byte, (int64(len(p))+e.bs-1)/e.bs*e.bs)
		copy(q, p)
		p = q
	}
	for len(p) > 0 {
		l := uint64(f.pos / e.bs)
		i, _ := slices.BinarySearchFunc(f.runs, l, func(r extRun, l uint64) int {
			if r.log+r.n <= l {
				return -1
			}
			return 1
		})
		if i == len(f.runs) || f.runs[i].log > l {
			return errExtBad
		}
		r := f.runs[i]
		k := min(int64(len(p)), int64(r.n-(l-r.log))*e.bs, 8<<20)
		if _, err := f.dev.WriteAt(p[:k], int64(r.no+l-r.log)*e.bs); err != nil {
			return err
		}
		p, f.pos = p[k:], f.pos+k
	}
	return nil
}

// release gibt den reservierten Platz zurück (mu gehalten).
func (f *extFile) release() {
	if f.done {
		return
	}
	f.done = true
	for _, r := range f.runs {
		f.e.hold(r.no, r.n, false)
	}
	f.e.w.taken -= f.blocks
	f.e.w.files--
	f.e.later()
}

func (f *extFile) close() {
	f.e.w.mu.Lock()
	f.release()
	f.e.w.mu.Unlock()
}

// finish trägt die fertige Datei ein. Gab es sie schon, ersetzt sie die alte.
func (f *extFile) finish(size int64, mtime, birth time.Time) error {
	e := f.e
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	if f.done || size != f.size || f.pos < size {
		return errors.New("Datei unvollständig")
	}
	defer f.release()
	return e.change(func() error {
		up, _, _, err := e.rawInode(f.dir)
		if err != nil {
			return err
		}
		if size > 1<<31-1 && e.rocompat&extRoLarge == 0 {
			if err := e.editSuper(func(b []byte) { b[100] |= extRoLarge }); err != nil {
				return err
			}
			e.rocompat |= extRoLarge
		}
		no, err := e.newInode((f.dir-1)/e.ipg, false)
		if err != nil {
			return err
		}
		for _, r := range f.runs {
			if err := e.mark(r.no, r.n, true); err != nil {
				return err
			}
		}
		b := e.makeInode(up, 0o100644, mtime, birth)
		binary.LittleEndian.PutUint16(b[26:], 1)
		setSize(b, uint64(size))
		if err := e.setBlocks(no, b, f.runs, nil); err != nil {
			return err
		}
		if err := e.editInode(no, func(x []byte) error { copy(x, b); return nil }); err != nil {
			return err
		}
		return e.link(f.dir, f.name, no, 1)
	})
}

// link trägt no unter name ein und ersetzt eine vorhandene Datei gleichen Namens.
func (e *extFS) link(dir uint32, name string, no uint32, typ uint8) error {
	in, err := e.inode(dir)
	if err != nil {
		return err
	}
	x, ok, err := e.dirFind(in, name, false)
	if err != nil {
		return err
	}
	if !ok {
		return e.dirAdd(dir, name, no, typ)
	}
	old, err := e.inode(x.ino)
	if err != nil {
		return err
	}
	if old.dir() || typ == 2 {
		return errors.New("diesen Namen gibt es dort schon")
	}
	if err := e.dirEdit(dir, x, no, typ); err != nil {
		return err
	}
	return e.unlink(x.ino)
}

func (e *extFS) mkdir(dir uint32, name string, mtime time.Time) (no uint32, err error) {
	if err := extName(name); err != nil {
		return 0, err
	}
	err = e.do(func() error {
		up, _, _, err := e.rawInode(dir)
		if err != nil {
			return err
		}
		e.nextGoal(dir)
		in, err := e.inode(dir)
		if err != nil {
			return err
		}
		if x, ok, err := e.dirFind(in, name, false); err != nil {
			return err
		} else if ok { // ein anderer Kopierer war schneller
			old, err := e.inode(x.ino)
			if err == nil && !old.dir() {
				err = errors.New("eine Datei mit diesem Namen gibt es dort schon")
			}
			no = x.ino
			return err
		}
		if no, err = e.newInode((dir-1)/e.ipg, true); err != nil {
			return err
		}
		blk, err := e.newBlock()
		if err != nil {
			return err
		}
		b := e.makeInode(up, 0o40755, mtime, time.Time{})
		d := make([]byte, e.bs)
		e.putEnt(d, no, 12, ".", 2)
		e.putEnt(d[12:], dir, int(e.bs)-12-e.tail(), "..", 2)
		e.sealDir(e.inoSeed(no, b), d)
		e.put(blk, d)
		binary.LittleEndian.PutUint16(b[26:], 2)
		setSize(b, uint64(e.bs))
		if err := e.setBlocks(no, b, []extRun{{0, blk, 1}}, nil); err != nil {
			return err
		}
		if err := e.editInode(no, func(x []byte) error { copy(x, b); return nil }); err != nil {
			return err
		}
		if err := e.dirAdd(dir, name, no, 2); err != nil {
			return err
		}
		return e.touch(dir, 1)
	})
	return no, err
}

// remove löscht eine Datei, eine Verknüpfung oder einen leeren Ordner.
func (e *extFS) remove(dir uint32, x extEnt) error {
	return e.do(func() error {
		in, err := e.inode(x.ino)
		if err != nil {
			return err
		}
		if in.dir() {
			if dir == extRoot && x.raw == "lost+found" {
				return errors.New("diesen Ordner braucht Linux")
			}
			if err := e.dirOK(in); err != nil && in.flags&extFlInline == 0 {
				return err
			}
			l, err := e.readDir(in)
			if err != nil {
				return err
			}
			if len(l) > 0 {
				return errNotEmpty
			}
		}
		if err := errors.Join(e.dirEdit(dir, x, 0, 0), e.unlink(x.ino)); err != nil || !in.dir() {
			return err
		}
		return e.touch(dir, -1)
	})
}

// rename gibt dem Eintrag x aus from einen neuen Platz. Eine Datei dort wird ersetzt.
func (e *extFS) rename(from uint32, x extEnt, to uint32, name string) error {
	if err := extName(name); err != nil {
		return err
	}
	return e.do(func() error {
		in, err := e.inode(x.ino)
		if err != nil {
			return err
		}
		if in.flags&extFlImmut != 0 {
			return errors.New("ist unter Linux gegen Änderungen gesperrt")
		}
		if from == extRoot && x.raw == "lost+found" {
			return errors.New("diesen Ordner braucht Linux")
		}
		typ := map[uint16]uint8{0x8000: 1, 0x4000: 2, 0x2000: 3, 0x6000: 4, 0x1000: 5, 0xC000: 6, 0xA000: 7}[in.mode&0xF000]
		if in.dir() { // nicht in sich selbst hinein
			for at := to; at != extRoot; {
				if at == x.ino {
					return errors.New("ein Ordner passt nicht in sich selbst")
				}
				d, err := e.inode(at)
				if err != nil {
					return err
				}
				if at, err = e.parent(d); err != nil {
					return err
				}
			}
		}
		dst, err := e.inode(to)
		if err != nil {
			return err
		}
		if y, ok, err := e.dirFind(dst, name, false); err != nil {
			return err
		} else if ok && y.ino == x.ino && from == to && y.raw == x.raw { // nur Groß- und Kleinschreibung
			if err := e.dirEdit(from, x, 0, 0); err != nil {
				return err
			}
			return e.dirAdd(to, name, x.ino, typ)
		}
		if err := e.link(to, name, x.ino, typ); err != nil {
			return err
		}
		if err := e.dirEdit(from, x, 0, 0); err != nil {
			return err
		}
		if in.dir() && from != to {
			if err := e.setParent(in, to); err != nil {
				return err
			}
			if err := errors.Join(e.touch(from, -1), e.touch(to, 1)); err != nil {
				return err
			}
		}
		return e.editInode(x.ino, func(b []byte) error {
			e.putTime(b, 12, 132, time.Now())
			return nil
		})
	})
}

func (e *extFS) parent(in *extInode) (uint32, error) {
	if in.flags&extFlInline != 0 {
		return binary.LittleEndian.Uint32(in.block[:]), nil
	}
	no, _, err := e.run(in, 0)
	if err != nil || no == 0 {
		return 0, errExtBad
	}
	b, err := e.meta(no, 12, 12)
	if err != nil {
		return 0, err
	}
	if up := binary.LittleEndian.Uint32(b); b[6] == 2 && b[8] == '.' && b[9] == '.' && up != in.no {
		return up, nil
	}
	return 0, errExtBad
}

func (e *extFS) setParent(in *extInode, to uint32) error {
	if err := errors.Join(e.dirOK(in), e.plain(in)); err != nil {
		return err
	}
	if _, err := e.parent(in); err != nil {
		return err
	}
	raw, _, _, err := e.rawInode(in.no)
	if err != nil {
		return err
	}
	no, _, err := e.run(in, 0)
	if err != nil {
		return err
	}
	return e.edit(no, 0, e.bs, func(b []byte) {
		binary.LittleEndian.PutUint32(b[12:], to)
		e.sealDir(e.inoSeed(in.no, raw), b)
	})
}

func (e *extFS) setTime(no uint32, t time.Time) error {
	return e.do(func() error {
		return e.editInode(no, func(b []byte) error {
			e.putTime(b, 16, 136, t)
			e.putTime(b, 12, 132, time.Now())
			return nil
		})
	})
}
