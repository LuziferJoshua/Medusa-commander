package app

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Leser für die Linux-Dateisysteme ext2, ext3 und ext4. In dieser Datei schreibt keine
// einzige Funktion etwas auf den Datenträger, das macht nur extwrite.go.
//
// Wurde die Platte unter Linux ohne Auswerfen abgezogen, stehen die letzten
// Änderungen nur im Journal. Linux trägt sie beim nächsten Einhängen nach. Medusa
// merkt sich stattdessen, welcher Block im Journal neuer ist, und liest ihn von dort.

var (
	errExtBad   = errors.New("das Linux-Dateisystem ist an dieser Stelle beschädigt")
	errExtCrypt = errors.New("ist unter Linux verschlüsselt und lässt sich ohne den Schlüssel nicht lesen")
	errNoExt    = errors.New("kein ext-Dateisystem")
)

const (
	extChunk  = 64 << 10 // so viel wird für Verzeichnisdaten am Stück gelesen
	extChunks = 512      // so viele Stücke bleiben im Speicher (32 MB)
	extDirs   = 4096     // so viele gelesene Ordner bleiben im Speicher
	extRoot   = 2

	extInComp   = 0x1
	extInType   = 0x2
	extInJrnl   = 0x4
	extInJDev   = 0x8
	extInMeta   = 0x10
	extIn64     = 0x80
	extInKnown  = extInType | extInJrnl | extInMeta | 0x40 | extIn64 | 0x100 | 0x200 | 0x400 | 0x1000 | 0x2000 | 0x4000 | 0x8000 | 0x10000 | 0x20000
	extFlCrypt  = 0x800
	extFlExtent = 0x80000
	extFlInline = 0x10000000
)

type extFS struct {
	dev      io.ReaderAt
	bs       int64 // Blockgröße
	blocks   uint64
	inodes   uint32
	inoSize  int64
	ipg, bpg uint32
	first    uint32 // erster Datenblock
	compat   uint32
	incompat uint32
	rocompat uint32
	metaBg   uint32
	backup   [2]uint32
	desc     int64
	label    string
	uuid     string
	free     atomic.Int64 // ohne die Reserve für den Verwalter
	total    int64
	super    []byte            // Superblock, wie er auf dem Datenträger steht
	jrnl     map[uint64]uint64 // Block -> neuere Fassung im Journal
	jesc     map[uint64]bool   // dort steht statt der Journal-Kennung eine Null
	jown     bool              // das Journal stammt von einer unterbrochenen Medusa-Kopie

	mu    sync.Mutex
	chunk map[int64][]byte
	dirs  map[uint32]*extDir
	over  map[uint64][]byte // geändert, aber noch nicht geschrieben; die Blöcke selbst ändern sich nie

	rw func() (extDev, error) // öffnet den Datenträger zum Schreiben, nil = geht nicht
	w  extWriter
}

type extInode struct {
	no     uint32
	mode   uint16
	flags  uint32
	size   int64
	sect   uint64
	mtime  time.Time
	birth  time.Time
	block  [60]byte
	inline []byte
}

// extEnt ist ein Eintrag in einem Ordner. name ist schon unter Windows erlaubt
// und im Ordner eindeutig, raw steht auf dem Datenträger.
type extEnt struct {
	name, raw string
	ino       uint32
	typ       uint8
	blk       uint32 // der wievielte Block des Ordners
}

// extDir ist ein gelesener Ordner. low und raw entstehen erst beim ersten Suchen.
type extDir struct {
	list  []extEnt
	stale bool               // list passt nicht mehr, low schon
	low   map[string]*extEnt // Name in Kleinbuchstaben
	raw   map[string]*extEnt
}

func (d *extDir) index() {
	if d.low != nil {
		return
	}
	d.low, d.raw = make(map[string]*extEnt, len(d.list)), make(map[string]*extEnt, len(d.list))
	for i := range d.list {
		x := d.list[i]
		d.low[strings.ToLower(x.name)], d.raw[x.raw] = &x, &x
	}
}

func (d *extDir) all() []extEnt {
	if d.stale {
		d.list, d.stale = make([]extEnt, 0, len(d.low)), false
		for _, x := range d.low {
			d.list = append(d.list, *x)
		}
	}
	return d.list
}

func extOpen(dev io.ReaderAt) (*extFS, error) { return extOpenShow(dev, nil) }

// extPeek: Ist das ein ext-Dateisystem, und wie heißt es? Liest nur eine Stelle.
func extPeek(dev io.ReaderAt) (label string, ok bool) {
	b := make([]byte, 1024)
	if readAll(dev, b, 1024) != nil || b[56] != 0x53 || b[57] != 0xEF {
		return "", false
	}
	if binary.LittleEndian.Uint32(b[76:]) > 0 {
		label = extStr(b[120:136])
	}
	return label, true
}

// extSize: So groß ist das ext-Dateisystem laut seinem Kopf, 0 = keines.
func extSize(r io.ReaderAt) int64 {
	b := make([]byte, 1024)
	le := binary.LittleEndian
	if readAll(r, b, 1024) != nil || le.Uint16(b[56:]) != 0xEF53 || le.Uint32(b[24:]) > 6 {
		return 0
	}
	n := uint64(le.Uint32(b[4:]))
	if le.Uint32(b[96:])&extIn64 != 0 {
		n |= uint64(le.Uint32(b[0x150:])) << 32
	}
	return int64(min(n, 1<<46) * 1024 << le.Uint32(b[24:]))
}

// extOpenShow: read zählt mit, wie viel vom Journal schon gelesen ist.
func extOpenShow(dev io.ReaderAt, read *atomic.Int64) (*extFS, error) {
	b := make([]byte, 1024)
	if n, err := dev.ReadAt(b, 1024); n < len(b) {
		if err == nil || err == io.EOF {
			err = errNoExt
		}
		return nil, err
	}
	le := binary.LittleEndian
	if le.Uint16(b[56:]) != 0xEF53 || le.Uint32(b[24:]) > 6 {
		return nil, errNoExt
	}
	e := &extFS{dev: dev, bs: 1024 << le.Uint32(b[24:]), blocks: uint64(le.Uint32(b[4:])), inodes: le.Uint32(b),
		inoSize: 128, ipg: le.Uint32(b[40:]), bpg: le.Uint32(b[32:]), first: le.Uint32(b[20:]), desc: 32,
		chunk: map[int64][]byte{}, dirs: map[uint32]*extDir{}, over: map[uint64][]byte{}, super: b}
	free, keep := uint64(le.Uint32(b[12:])), uint64(le.Uint32(b[8:]))
	if le.Uint32(b[76:]) > 0 {
		e.inoSize = int64(le.Uint16(b[88:]))
		e.compat, e.incompat, e.rocompat = le.Uint32(b[92:]), le.Uint32(b[96:]), le.Uint32(b[100:])
		e.uuid = fmt.Sprintf("%x", b[104:120])
		e.label = extStr(b[120:136])
		e.metaBg = le.Uint32(b[0x104:])
		e.backup = [2]uint32{le.Uint32(b[0x24C:]), le.Uint32(b[0x250:])}
	}
	if e.incompat&extIn64 != 0 {
		e.blocks |= uint64(le.Uint32(b[0x150:])) << 32
		free |= uint64(le.Uint32(b[0x158:])) << 32
		keep |= uint64(le.Uint32(b[0x154:])) << 32
		e.desc = max(int64(le.Uint16(b[0xFE:])), 32)
	}
	if e.incompat&extInJDev != 0 {
		return nil, errors.New("das ist nur ein ausgelagertes Journal, keine Partition mit Dateien")
	}
	if x := e.incompat &^ extInKnown; x != 0 {
		return nil, fmt.Errorf("dieses ext-Dateisystem benutzt eine Funktion, die Medusa nicht kennt (%#x)", x)
	}
	if e.ipg == 0 || e.bpg == 0 || e.blocks == 0 || e.blocks > math.MaxInt64/uint64(e.bs) || e.inoSize < 128 || e.inoSize > e.bs || e.desc > e.bs {
		return nil, errExtBad
	}
	e.total = int64(e.blocks) * e.bs
	e.free.Store(int64(max(min(free, e.blocks), keep)-keep) * e.bs)
	if e.incompat&extInJrnl != 0 && e.compat&4 != 0 {
		if err := e.replay(le.Uint32(b[0xE0:]), read); err != nil {
			return nil, fmt.Errorf("Journal nicht lesbar: %w", err)
		}
	}
	return e, nil
}

func (e *extFS) kind() string {
	switch {
	case e.incompat&(0x40|extIn64|0x200) != 0:
		return "ext4"
	case e.compat&4 != 0:
		return "ext3"
	}
	return "ext2"
}

// extStr macht aus Bytes lesbaren Text. Sehr alte Systeme schrieben Namen in Latin-1.
func extStr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// ---- Blöcke ----

// raw liest Verzeichnisdaten über den Zwischenspeicher.
func (e *extFS) raw(p []byte, off int64) error {
	for len(p) > 0 {
		at := off / extChunk
		e.mu.Lock()
		c := e.chunk[at]
		e.mu.Unlock()
		if c == nil {
			c = make([]byte, extChunk)
			n, err := e.dev.ReadAt(c, at*extChunk)
			if int64(n) <= off-at*extChunk {
				if err == nil || err == io.EOF {
					err = errExtBad
				}
				return err
			}
			if c = c[:n]; err == nil || err == io.EOF {
				e.mu.Lock()
				for k := range e.chunk {
					if len(e.chunk) < extChunks {
						break
					}
					delete(e.chunk, k)
				}
				e.chunk[at] = c
				e.mu.Unlock()
			}
		}
		n := copy(p, c[off-at*extChunk:])
		if n == 0 {
			return errExtBad
		}
		p, off = p[n:], off+int64(n)
	}
	return nil
}

// meta liest n Byte ab Stelle at im Block no, notfalls die neuere Fassung im Journal.
func (e *extFS) meta(no uint64, at, n int64) ([]byte, error) {
	if no >= e.blocks || at+n > e.bs {
		return nil, errExtBad
	}
	b := make([]byte, n)
	e.mu.Lock()
	o := e.over[no]
	from, new := e.jrnl[no]
	esc := e.jesc[no]
	e.mu.Unlock()
	if o != nil {
		copy(b, o[at:])
		return b, nil
	}
	if !new {
		from = no
	}
	if err := e.raw(b, int64(from)*e.bs+at); err != nil {
		return nil, err
	}
	if new && esc {
		for i, m := range jbdMagic {
			if j := int64(i) - at; j >= 0 && j < n {
				b[j] = m
			}
		}
	}
	return b, nil
}

// data liest Dateiinhalt: ab Block no, höchstens p. Ohne Zwischenspeicher.
func (e *extFS) data(no uint64, at int64, p []byte) error {
	if no >= e.blocks || uint64(at+int64(len(p))+e.bs-1)/uint64(e.bs) > e.blocks-no {
		return errExtBad
	}
	e.mu.Lock()
	jrnl := e.jrnl
	e.mu.Unlock()
	for len(p) > 0 && len(jrnl) > 0 { // Blockweise, falls einer davon im Journal neuer ist
		n := min(e.bs-at, int64(len(p)))
		if _, new := jrnl[no]; new {
			b, err := e.meta(no, at, n)
			if err != nil {
				return err
			}
			copy(p, b)
		} else {
			for int64(len(p)) > n {
				if _, new := jrnl[no+uint64((at+n)/e.bs)]; new {
					break
				}
				n = min(n+e.bs, int64(len(p)))
			}
			if err := readAll(e.dev, p[:n], int64(no)*e.bs+at); err != nil {
				return err
			}
		}
		p, no, at = p[n:], no+uint64((at+n)/e.bs), (at+n)%e.bs
	}
	if len(p) == 0 {
		return nil
	}
	if n, err := e.dev.ReadAt(p, int64(no)*e.bs+at); n < len(p) {
		if err == nil || err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if len(jrnl) > 0 {
			return err
		}
		return extSome{n, err}
	}
	return nil
}

// extSome: Lesefehler, aber die ersten n Byte sind gelesen.
type extSome struct {
	n int
	error
}

func (e extSome) Unwrap() error { return e.error }

func readAll(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// ---- Inodes ----

func (e *extFS) hasSuper(g uint32) bool {
	if g == 0 {
		return true
	}
	if e.compat&0x200 != 0 {
		return g == e.backup[0] || g == e.backup[1]
	}
	if g == 1 || e.rocompat&1 == 0 {
		return true
	}
	for _, p := range []uint32{3, 5, 7} {
		n := g
		for n%p == 0 {
			n /= p
		}
		if n == 1 {
			return true
		}
	}
	return false
}

func (e *extFS) inode(no uint32) (*extInode, error) {
	if no == 0 || no > e.inodes {
		return nil, errExtBad
	}
	g, i := (no-1)/e.ipg, int64((no-1)%e.ipg)
	per := uint32(e.bs / e.desc)
	at := uint64(e.first) + 1 + uint64(g/per)
	if m := g / per; e.incompat&extInMeta != 0 && m >= e.metaBg {
		at = uint64(e.first) + uint64(m*per)*uint64(e.bpg)
		if e.hasSuper(m * per) {
			at++
		}
	}
	le := binary.LittleEndian
	d, err := e.meta(at, int64(g%per)*e.desc, e.desc)
	if err != nil {
		return nil, err
	}
	tab := uint64(le.Uint32(d[8:]))
	if e.incompat&extIn64 != 0 && e.desc >= 64 {
		tab |= uint64(le.Uint32(d[0x28:])) << 32
	}
	b, err := e.meta(tab+uint64(i*e.inoSize/e.bs), i*e.inoSize%e.bs, e.inoSize)
	if err != nil {
		return nil, err
	}
	in := &extInode{no: no, mode: le.Uint16(b), flags: le.Uint32(b[32:]), size: int64(le.Uint32(b[4:])), sect: uint64(le.Uint32(b[28:]))}
	if t := in.mode & 0xF000; t == 0x8000 || t == 0x4000 && e.incompat&0x4000 != 0 {
		in.size |= int64(le.Uint32(b[108:])) << 32
	}
	if in.size < 0 {
		return nil, errExtBad
	}
	copy(in.block[:], b[40:])
	extra := int64(0)
	if e.inoSize > 128 {
		extra = int64(le.Uint16(b[128:]))
	}
	stamp := func(at, more int64) time.Time {
		s, ns := int64(int32(le.Uint32(b[at:]))), int64(0)
		if 128+extra >= more+4 && more+4 <= e.inoSize {
			x := le.Uint32(b[more:])
			s, ns = s+int64(x&3)<<32, int64(x>>2)
		}
		return time.Unix(s, ns)
	}
	in.mtime = stamp(16, 136)
	if 128+extra >= 152 && e.inoSize >= 152 {
		in.birth = stamp(144, 148)
	}
	if in.flags&extFlInline != 0 {
		in.inline = append(in.inline, in.block[:]...)
		if h := 128 + extra; h+4 <= e.inoSize && le.Uint32(b[h:]) == 0xEA020000 {
			for x := b[h+4:]; len(x) >= 16 && le.Uint32(x) != 0; {
				n := int(x[0])
				if len(x) < 16+n {
					break
				}
				if x[1] == 7 && string(x[16:16+n]) == "data" {
					o, l := int(le.Uint16(x[2:])), int(le.Uint32(x[8:]))
					if v := b[h+4:]; o >= 0 && l >= 0 && o+l <= len(v) {
						in.inline = append(in.inline, v[o:o+l]...)
					}
				}
				x = x[min((16+n+3)&^3, len(x)):]
			}
		}
	}
	return in, nil
}

func (in *extInode) dir() bool  { return in.mode&0xF000 == 0x4000 }
func (in *extInode) link() bool { return in.mode&0xF000 == 0xA000 }

func (in *extInode) fsMode() fs.FileMode {
	m := fs.FileMode(in.mode & 0o777)
	switch in.mode & 0xF000 {
	case 0x8000:
	case 0x4000:
		m |= fs.ModeDir
	case 0xA000:
		m |= fs.ModeSymlink
	case 0x1000:
		m |= fs.ModeNamedPipe
	case 0xC000:
		m |= fs.ModeSocket
	case 0x2000, 0x6000:
		m |= fs.ModeDevice
	default:
		m |= fs.ModeIrregular
	}
	return m
}

// run: Wo liegt Block l der Datei? n Blöcke folgen am Stück, no 0 = Lücke (Nullen).
func (e *extFS) run(in *extInode, l uint64) (no, n uint64, err error) {
	if in.flags&extFlExtent != 0 {
		return e.extent(in, l)
	}
	le := binary.LittleEndian
	per := uint64(e.bs / 4)
	list := func(b []byte, i uint64) (uint64, uint64) { // Block i der Liste und wie viele danach passen
		no, n := uint64(le.Uint32(b[i*4:])), uint64(1)
		for i+n < uint64(len(b)/4) {
			x := uint64(le.Uint32(b[(i+n)*4:]))
			if no == 0 && x != 0 || no != 0 && x != no+n {
				break
			}
			n++
		}
		return no, n
	}
	if l < 12 {
		no, n = list(in.block[:48], l)
		return no, n, nil
	}
	l -= 12
	span := uint64(1)
	for depth := range 3 {
		if l >= span*per {
			l -= span * per
			span *= per
			continue
		}
		at := uint64(le.Uint32(in.block[48+4*depth:]))
		for {
			if at == 0 {
				return 0, span*per - l%(span*per), nil
			}
			i := l / span % per
			b, err := e.meta(at, 0, e.bs)
			if err != nil {
				return 0, 0, err
			}
			if span == 1 {
				no, n = list(b, i)
				return no, n, nil
			}
			at = uint64(le.Uint32(b[i*4:]))
			span /= per
		}
	}
	return 0, 0, errExtBad
}

func (e *extFS) extent(in *extInode, l uint64) (no, n uint64, err error) {
	le := binary.LittleEndian
	b := in.block[:]
	end := uint64(math.MaxUint32) + 1 // ab hier gilt der nächste Ast
	for range 8 {
		if le.Uint16(b) != 0xF30A {
			return 0, 0, errExtBad
		}
		cnt, depth := int(le.Uint16(b[2:])), le.Uint16(b[6:])
		if 12+12*cnt > len(b) {
			return 0, 0, errExtBad
		}
		hit := -1
		for i := range cnt {
			at := uint64(le.Uint32(b[12+12*i:]))
			if at > l {
				end = min(end, at)
				break
			}
			hit = i
		}
		if hit < 0 {
			return 0, end - l, nil
		}
		x := b[12+12*hit:]
		if depth > 0 {
			if b, err = e.meta(uint64(le.Uint32(x[4:]))|uint64(le.Uint16(x[8:]))<<32, 0, e.bs); err != nil {
				return 0, 0, err
			}
			continue
		}
		at, long := uint64(le.Uint32(x)), uint64(le.Uint16(x[4:]))
		blank := long > 32768 // reserviert, aber nie beschrieben: Nullen
		if blank {
			long -= 32768
		}
		if l >= at+long {
			return 0, end - l, nil
		}
		if n = at + long - l; blank {
			return 0, n, nil
		}
		if no = uint64(le.Uint32(x[8:])) | uint64(le.Uint16(x[6:]))<<32; no == 0 {
			return 0, 0, errExtBad
		}
		return no + l - at, n, nil
	}
	return 0, 0, errExtBad
}

// readAt liest Inhalt einer Datei oder eines Ordners.
func (e *extFS) readAt(in *extInode, p []byte, off int64) (int, error) {
	if off < 0 || off >= in.size {
		return 0, io.EOF
	}
	short := int64(len(p)) > in.size-off
	if short {
		p = p[:in.size-off]
	}
	done := 0
	if in.flags&extFlInline != 0 {
		clear(p)
		if off < int64(len(in.inline)) {
			copy(p, in.inline[off:])
		}
		done = len(p)
	}
	for done < len(p) {
		at := off + int64(done)
		no, n, err := e.run(in, uint64(at/e.bs))
		if err != nil {
			return done, err
		}
		in := at % e.bs
		take := int64(len(p) - done)
		if n < uint64(take/e.bs+2) {
			take = min(take, int64(n)*e.bs-in)
		}
		part := p[done : done+int(take)]
		if no == 0 {
			clear(part)
		} else if err := e.data(no, in, part); err != nil {
			var some extSome
			if errors.As(err, &some) { // bis zur kaputten Stelle ist alles da
				return done + some.n, some.error
			}
			return done, err
		}
		done += int(take)
	}
	if short {
		return done, io.EOF
	}
	return done, nil
}

// ---- Ordner ----

func (e *extFS) readDir(in *extInode) ([]extEnt, error) {
	d, err := e.dir(in)
	if d == nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return d.all(), err
}

// dirFind sucht einen Eintrag: raw = so steht er auf dem Datenträger.
func (e *extFS) dirFind(in *extInode, name string, raw bool) (x extEnt, ok bool, err error) {
	d, err := e.dir(in)
	if d == nil {
		return x, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d.index()
	p := d.low[strings.ToLower(name)]
	if raw {
		p = d.raw[name]
	}
	if p == nil {
		return x, false, err
	}
	return *p, true, err
}

func (e *extFS) dir(in *extInode) (*extDir, error) {
	e.mu.Lock()
	d := e.dirs[in.no]
	e.mu.Unlock()
	if d != nil {
		return d, nil
	}
	if !in.dir() {
		return nil, errors.New("das ist kein Ordner")
	}
	if in.flags&extFlCrypt != 0 {
		return nil, fmt.Errorf("der Ordner %w", errExtCrypt)
	}
	var out []extEnt
	var bad error
	le := binary.LittleEndian
	take := func(b []byte, blk uint32) {
		for len(b) >= 8 {
			ino, step, n, typ := le.Uint32(b), int(le.Uint16(b[4:])), int(b[6]), b[7]
			if e.incompat&extInType == 0 {
				typ = 0
			}
			if step == 0xFFFF || step == 0 {
				step = 65536
			}
			if step < 8 || step > len(b) || ino != 0 && 8+n > step {
				bad = errExtBad
				return
			}
			if name := string(b[8 : 8+min(n, step-8)]); ino != 0 && n > 0 && name != "." && name != ".." {
				out = append(out, extEnt{raw: name, ino: ino, typ: typ, blk: blk})
			}
			b = b[step:]
		}
	}
	if in.flags&extFlInline != 0 {
		take(in.inline[4:60], 0) // davor steht die Nummer des übergeordneten Ordners
		take(in.inline[60:], 0)
	} else {
		if in.size > 4<<30 {
			return nil, errExtBad
		}
		b := make([]byte, e.bs)
		for l := range uint64(in.size / e.bs) {
			no, _, err := e.run(in, l)
			if err == nil && no != 0 {
				if b, err = e.meta(no, 0, e.bs); err == nil {
					take(b, uint32(l))
				}
			}
			if err != nil {
				bad = err
			}
		}
	}
	showNames(out)
	d = &extDir{list: out}
	if bad == nil {
		e.mu.Lock()
		defer e.mu.Unlock()
		if old := e.dirs[in.no]; old != nil { // ein anderer war schneller
			return old, nil
		}
		if len(e.dirs) >= extDirs {
			clear(e.dirs)
		}
		e.dirs[in.no] = d
	}
	return d, bad
}

// showNames gibt jedem Eintrag einen Namen, der unter Windows geht. Linux erlaubt
// „a:b“ und unterscheidet „Bild“ von „bild“. Wer schon passt, behält seinen Namen.
func showNames(l []extEnt) {
	used := map[string]bool{}
	for _, clean := range []bool{true, false} {
		for i := range l {
			t := extStr([]byte(l[i].raw))
			n := safeName(t)
			if l[i].name != "" || clean && (n != l[i].raw || used[strings.ToLower(n)]) {
				continue
			}
			for k := 2; used[strings.ToLower(n)]; k++ {
				base, ext := safeName(t), ""
				if j := strings.LastIndexByte(base, '.'); j > 0 && l[i].typ != 2 {
					base, ext = base[:j], base[j:]
				}
				n = fmt.Sprintf("%s (%d)%s", base, k, ext)
			}
			l[i].name = n
			used[strings.ToLower(n)] = true
		}
	}
}

func (e *extFS) readlink(in *extInode) (string, error) {
	if in.flags&extFlCrypt != 0 {
		return "", errExtCrypt
	}
	if in.size > 4096 {
		return "", errExtBad
	}
	b := make([]byte, in.size)
	if in.size < 60 && in.flags&(extFlExtent|extFlInline) == 0 {
		return string(b[:copy(b, in.block[:])]), nil
	}
	if n, err := e.readAt(in, b, 0); n < len(b) {
		return "", err
	}
	return string(b), nil
}

// find sucht einen Pfad (gezeigte Namen). follow: auch am Ende einer Verknüpfung folgen.
func (e *extFS) find(parts []string, follow bool) (*extInode, error) {
	hops := 0
	var walk func(stack []*extInode, parts []string, raw, follow bool) ([]*extInode, error)
	walk = func(stack []*extInode, parts []string, raw, follow bool) ([]*extInode, error) {
		for i, p := range parts {
			switch p {
			case "", ".":
				continue
			case "..":
				if raw {
					stack = stack[:max(len(stack)-1, 1)]
					continue
				}
			}
			hit, ok, err := e.dirFind(stack[len(stack)-1], p, raw)
			if !ok {
				if err == nil {
					err = fs.ErrNotExist
				}
				return nil, err
			}
			in, err := e.inode(hit.ino)
			if err != nil {
				return nil, err
			}
			if in.link() && (follow || i < len(parts)-1) {
				if hops++; hops > 40 {
					return nil, errors.New("Verknüpfungen führen im Kreis")
				}
				to, err := e.readlink(in)
				if err != nil {
					return nil, err
				}
				from := stack
				if strings.HasPrefix(to, "/") {
					from = stack[:1]
				}
				if stack, err = walk(from[:len(from):len(from)], strings.Split(to, "/"), true, true); err != nil {
					return nil, err
				}
				continue
			}
			stack = append(stack[:len(stack):len(stack)], in)
		}
		return stack, nil
	}
	root, err := e.inode(extRoot)
	if err != nil {
		return nil, err
	}
	s, err := walk([]*extInode{root}, parts, false, follow)
	if err != nil {
		return nil, err
	}
	return s[len(s)-1], nil
}

// ---- Journal (jbd2) ----

var jbdMagic = []byte{0xC0, 0x3B, 0x39, 0x98}

// replay geht das Journal durch und merkt sich, welche Blöcke dort neuer sind.
func (e *extFS) replay(no uint32, read *atomic.Int64) error {
	if read == nil {
		read = new(atomic.Int64)
	}
	in, err := e.inode(no)
	if err != nil {
		return err
	}
	be := binary.BigEndian
	// Das Journal ist bis zu 1 GB groß. In kleinen Stücken wartet eine USB-Platte vor
	// jedem auf die nächste Umdrehung und braucht Minuten: Geht es der Reihe nach, liest
	// Medusa immer mehr auf einmal.
	var buf []byte
	var from uint64
	step := int64(extChunk)
	block := func(l uint32) (b []byte, at uint64, err error) {
		at, run, err := e.run(in, uint64(l))
		if err == nil && (at == 0 || at >= e.blocks) {
			err = errExtBad
		}
		if err != nil {
			return nil, at, err
		}
		have := uint64(int64(len(buf)) / e.bs)
		if at < from || at >= from+have {
			if step = min(step*2, 1<<20); at != from+have {
				step = extChunk
			}
			n := int64(min(max(uint64(step/e.bs), 1), max(run, 1), e.blocks-at))
			buf, from = make([]byte, n*e.bs), at
			if err := readAll(e.dev, buf, int64(at)*e.bs); err != nil {
				buf = nil
				return nil, at, err
			}
			read.Add(int64(len(buf)))
		}
		i := int64(at-from) * e.bs
		return buf[i : i+e.bs], at, nil
	}
	sb, _, err := block(0)
	if err != nil {
		return err
	}
	if string(sb[:4]) != string(jbdMagic) || int64(be.Uint32(sb[12:])) != e.bs {
		return errExtBad
	}
	end, first, seq0, start, feat := be.Uint32(sb[16:]), be.Uint32(sb[20:]), be.Uint32(sb[24:]), be.Uint32(sb[28:]), uint32(0)
	if be.Uint32(sb[4:]) == 4 {
		feat = be.Uint32(sb[40:])
	}
	if start == 0 {
		return nil // sauber ausgehängt
	}
	if feat&0x20 != 0 { // hinten liegt ein eigener Bereich für schnelle Einträge
		fc := be.Uint32(sb[84:])
		if fc == 0 {
			fc = 256
		}
		if fc < end {
			end -= fc
		}
	}
	if first == 0 || start < first || end <= first || start >= end || int64(end) > in.size/e.bs {
		return errExtBad
	}
	next := func(l uint32) uint32 {
		if l++; l >= end {
			l = first
		}
		return l
	}
	type change struct {
		to, from uint64
		seq      uint32
		esc      bool
	}
	var all, open []change
	revoked, openRev := map[uint64]uint32{}, map[uint64]uint32{}
	tail := int64(0)
	if feat&(8|16) != 0 {
		tail = 4
	}
	size := int64(8)
	if feat&2 != 0 {
		size += 4
	}
	if feat&8 != 0 {
		size += 2
	}
	if feat&16 != 0 {
		size = 16
	}
	seq := seq0
	own := true
scan:
	for l, n := start, uint32(0); n < end-first; n++ {
		b, _, err := block(l)
		if err != nil {
			return err
		}
		if string(b[:4]) != string(jbdMagic) || be.Uint32(b[8:]) != seq {
			break
		}
		l = next(l)
		switch be.Uint32(b[4:]) {
		case 1: // Beschreibung: Diese Blöcke folgen
			for o := int64(12); o+size <= e.bs-tail; {
				t := b[o:]
				to, fl := uint64(be.Uint32(t)), uint32(be.Uint16(t[6:]))
				if feat&16 != 0 {
					fl = be.Uint32(t[4:])
				}
				if feat&2 != 0 {
					to |= uint64(be.Uint32(t[8:])) << 32
				}
				at, _, err := e.run(in, uint64(l))
				if err != nil || at == 0 {
					break scan
				}
				open = append(open, change{to, at, seq, fl&1 != 0})
				l = next(l)
				n++
				if o += size; fl&2 == 0 {
					o += 16
				}
				if fl&8 != 0 {
					break
				}
			}
		case 2: // abgeschlossen: Erst jetzt gilt es
			all = append(all, open...)
			own = own && be.Uint32(b[56:]) == extMark
			for k, s := range openRev {
				revoked[k] = s
			}
			open = nil
			clear(openRev)
			seq++
		case 5: // widerrufen: ältere Fassungen dieser Blöcke gelten nicht mehr
			w := int64(4)
			if feat&2 != 0 {
				w = 8
			}
			for o := int64(16); o+w <= min(int64(be.Uint32(b[12:])), e.bs-tail); o += w {
				k := uint64(be.Uint32(b[o:]))
				if w == 8 {
					k = be.Uint64(b[o:])
				}
				openRev[k] = seq
			}
		default:
			break scan
		}
	}
	jrnl, jesc := map[uint64]uint64{}, map[uint64]bool{}
	for _, c := range all {
		if s, ok := revoked[c.to]; ok && int32(s-c.seq) >= 0 {
			continue
		}
		jrnl[c.to], jesc[c.to] = c.from, c.esc
	}
	e.jown = own && len(all) > 0
	e.mu.Lock()
	e.jrnl, e.jesc = jrnl, jesc
	clear(e.dirs)
	e.mu.Unlock()
	return nil
}
