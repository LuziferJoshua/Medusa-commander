package app

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// FAT12, FAT16, FAT32 und exFAT lesen: Disketten, alte Windows-Versionen und die
// Startpartition neuer Rechner, wenn sie in einer virtuellen Festplatte liegen.

type fatFS struct {
	dev   io.ReaderAt
	cl    int64  // Clustergröße
	n     uint32 // so viele Cluster
	fat   int64  // hier beginnt die Tabelle
	more  int64  // so weit dahinter liegt ihre Kopie, 0 = keine
	data  int64  // hier Cluster 2
	root  fatNode
	top   int64 // FAT12/16: hier liegt das oberste Verzeichnis
	bits  int   // 12, 16, 32, 64 = exFAT
	label string
	mu    sync.Mutex
	last  map[fatNode][]uint32
}

type fatNode struct {
	first uint32
	size  int64
	plain bool // exFAT: liegt am Stück, steht nicht in der Tabelle
	top   bool
	empty int64 // exFAT: hinten nie beschrieben, dort gelten Nullen
}

var errFatBad = errors.New("Das FAT-Dateisystem ist an dieser Stelle beschädigt.")

func fatOpen(dev io.ReaderAt, size int64) (*fatFS, error) {
	b := make([]byte, 512)
	if err := readAll(dev, b, 0); err != nil || b[510] != 0x55 || b[511] != 0xAA {
		return nil, errNotDisc
	}
	le := binary.LittleEndian
	f := &fatFS{dev: dev, last: map[fatNode][]uint32{}}
	if string(b[3:11]) == "EXFAT   " {
		s, c := b[108], b[109]
		if s < 9 || s > 12 || c > 25-s {
			return nil, errFatBad
		}
		ss := int64(1) << s
		f.bits, f.cl, f.n = 64, ss<<c, le.Uint32(b[92:])
		f.fat, f.data = int64(le.Uint32(b[80:]))*ss, int64(le.Uint32(b[88:]))*ss
		f.root = fatNode{first: le.Uint32(b[96:]), size: 256 << 20}
	} else {
		ss, per, keep, fats := int64(le.Uint16(b[11:])), int64(b[13]), int64(le.Uint16(b[14:])), int64(b[16])
		if b[0] != 0xEB && b[0] != 0xE9 || ss < 512 || ss > 4096 || ss&(ss-1) != 0 || per == 0 || per&(per-1) != 0 || keep == 0 || fats == 0 || fats > 2 || b[21] < 0xF0 {
			return nil, errNotDisc
		}
		tops, all, len1 := int64(le.Uint16(b[17:]))*32, int64(le.Uint16(b[19:])), int64(le.Uint16(b[22:]))
		if all == 0 {
			all = int64(le.Uint32(b[32:]))
		}
		if len1 == 0 {
			len1 = int64(le.Uint32(b[36:]))
		}
		f.cl, f.fat, f.top = ss*per, keep*ss, (keep+fats*len1)*ss
		if f.data = f.top + (tops+ss-1)/ss*ss; fats == 2 {
			f.more = len1 * ss
		}
		n := (all*ss - f.data) / f.cl
		if len1 == 0 || n <= 0 || n >= 0x0FFFFFF5 {
			return nil, errFatBad
		}
		f.n = uint32(n)
		switch {
		case tops == 0:
			f.bits, f.root = 32, fatNode{first: le.Uint32(b[44:]), size: 256 << 20}
		case n < 4085:
			f.bits, f.root = 12, fatNode{size: tops, top: true}
		default:
			f.bits, f.root = 16, fatNode{size: tops, top: true}
		}
	}
	if f.n == 0 || f.n > 0xFFFFFFF5 || f.data >= size {
		return nil, errFatBad
	}
	if _, err := f.list(nil); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *fatFS) kind() string {
	switch f.bits {
	case 12:
		return "FAT12"
	case 16:
		return "FAT16"
	case 32:
		return "FAT32"
	}
	return "exFAT"
}

// next: der Cluster nach c, laut der Tabelle, die bei fat beginnt.
func (f *fatFS) next(c uint32, fat int64) (n uint32, last bool, err error) {
	le := binary.LittleEndian
	b := make([]byte, 4)
	bits := min(f.bits, 32)
	if err := readAll(f.dev, b[:max(bits/8, 2)], fat+int64(c)*int64(bits)/8); err != nil {
		return 0, false, err
	}
	switch f.bits {
	case 12:
		n = uint32(le.Uint16(b)) >> (c & 1 * 4) & 0xFFF
		return n, n >= 0xFF8, nil
	case 16:
		n = uint32(le.Uint16(b))
		return n, n >= 0xFFF8, nil
	case 32:
		n = le.Uint32(b) & 0x0FFFFFFF
		return n, n >= 0x0FFFFFF8, nil
	}
	n = le.Uint32(b)
	return n, n >= 0xFFFFFFF8, nil
}

// chain: die Cluster einer Datei, der Reihe nach.
func (f *fatFS) chain(n fatNode, want int64) (out []uint32, err error) {
	f.mu.Lock()
	out = f.last[n]
	f.mu.Unlock()
	if int64(len(out)) >= want || out != nil && n.size == 256<<20 {
		return out, nil
	}
	out = nil
	c := n.first
	for ; int64(len(out)) < min(want, int64(f.n)); out = append(out, c) {
		if len(out) > 0 {
			next, last, err := f.next(c, f.fat)
			if (err != nil || !last && (next < 2 || next-2 >= f.n)) && f.more > 0 {
				next, last, err = f.next(c, f.fat+f.more)
			}
			if err != nil {
				return out, err
			}
			if last {
				break
			}
			c = next
		}
		if c < 2 || c-2 >= f.n {
			return out, errFatBad
		}
	}
	f.mu.Lock()
	if len(f.last) >= 64 {
		clear(f.last)
	}
	f.last[n] = out
	f.mu.Unlock()
	return out, nil
}

func (f *fatFS) read(n fatNode, p []byte, off int64) (done int, err error) {
	if off < 0 {
		return 0, errFatBad
	}
	if off >= n.size {
		return 0, io.EOF
	}
	short := int64(len(p)) > n.size-off
	p = p[:min(int64(len(p)), n.size-off)]
	if n.top {
		if err = readAll(f.dev, p, f.top+off); err != nil {
			return 0, err
		}
		done = len(p)
	} else {
		var l []uint32
		if !n.plain {
			if l, err = f.chain(n, (n.size+f.cl-1)/f.cl); len(l) == 0 && err != nil {
				return 0, err
			}
		}
		for done < len(p) {
			k, in := (off+int64(done))/f.cl, (off+int64(done))%f.cl
			run := int64(1) // aufeinanderfolgende Cluster in einem Rutsch
			var c int64
			if n.plain {
				c, run = int64(n.first)+k, int64(len(p)-done)/f.cl+2
			} else {
				if k >= int64(len(l)) {
					if err == nil {
						err = errFatBad
					}
					return done, err
				}
				for c = int64(l[k]); k+run < int64(len(l)) && int64(l[k+run]) == c+run && run*f.cl < int64(len(p)-done)+in; {
					run++
				}
			}
			if c < 2 || c-2 >= int64(f.n) {
				return done, errFatBad
			}
			part := p[done:min(int64(len(p)), int64(done)+run*f.cl-in)]
			if err := readAll(f.dev, part, f.data+(c-2)*f.cl+in); err != nil {
				return done, err
			}
			done += len(part)
		}
	}
	if from := n.size - n.empty; off+int64(done) > from {
		clear(p[max(from-off, 0):done])
	}
	if short {
		return done, io.EOF
	}
	return done, nil
}

func (f *fatFS) readAt(r discRec, p []byte, off int64) (int, error) {
	n, ok := r.node.(fatNode)
	if !ok {
		return 0, errFatBad
	}
	return f.read(n, p, off)
}

func fatTime(d, t uint16) time.Time {
	if d == 0 {
		return time.Time{}
	}
	return time.Date(1980+int(d>>9), time.Month(d>>5&15), int(d&31), int(t>>11), int(t>>5&63), int(t&31)*2, 0, time.Local)
}

// cp850: die Zeichen ab 128 in den kurzen Namen alter Programme.
var cp850 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜø£Ø×ƒáíóúñÑªº¿®¬½¼¡«»░▒▓│┤ÁÂÀ©╣║╗╝¢¥┐└┴┬├─┼ãÃ╚╔╩╦╠═╬¤ðÐÊËÈıÍÎÏ┘┌█▄¦Ì▀ÓßÔÒõÕµþÞÚÛÙýÝ¯´\u00ad±‗¾¶§÷¸°¨·¹³²■\u00a0")

func fatShort(b []byte, low byte) string {
	part := func(b []byte, low bool) string {
		var r []rune
		for _, c := range b {
			if c >= 128 {
				r = append(r, cp850[c-128])
			} else {
				r = append(r, rune(c))
			}
		}
		s := strings.TrimRight(string(r), " ")
		if low {
			s = strings.ToLower(s)
		}
		return s
	}
	name := part(b[:8], low&8 != 0)
	if x := part(b[8:11], low&16 != 0); x != "" {
		name += "." + x
	}
	return name
}

func (f *fatFS) list(node any) (out []discRec, err error) {
	n, ok := node.(fatNode)
	if !ok {
		n = f.root
	}
	var b []byte // das ganze Verzeichnis
	for step := int64(64 << 10); int64(len(b)) < min(n.size, 256<<20); {
		p := make([]byte, step)
		k, err := f.read(n, p, int64(len(b)))
		b = append(b, p[:k]...)
		if err != nil {
			// Bei FAT steht nirgends, wie lang ein Verzeichnis ist: Es endet mit der Kette.
			if err != io.EOF && (f.bits == 64 && n != f.root || err != errFatBad || len(b) == 0) {
				return nil, err
			}
			break
		}
	}
	if f.bits == 64 {
		return f.listEx(b, n == f.root), nil
	}
	le := binary.LittleEndian
	var long []uint16
	var sum byte
	for ; len(b) >= 32 && b[0] != 0; b = b[32:] {
		e := b[:32]
		if e[0] == 0xE5 {
			long = nil
			continue
		}
		if e[11] == 0x0F { // Stück eines langen Namens, das letzte steht vorn
			if e[0]&0x40 != 0 {
				long, sum = make([]uint16, int(e[0]&31)*13), e[13]
			}
			if i := int(e[0]&31) - 1; i >= 0 && (i+1)*13 <= len(long) && e[13] == sum {
				for k, at := range []int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30} {
					long[i*13+k] = le.Uint16(e[at:])
				}
			}
			continue
		}
		s := [11]byte(e[:11])
		if s[0] == 5 {
			s[0] = 0xE5
		}
		name := fatShort(s[:], e[12])
		check := byte(0)
		for _, c := range e[:11] {
			check = check>>1 | check<<7
			check += c
		}
		if long != nil && check == sum {
			for i, c := range long {
				if c == 0 {
					long = long[:i]
					break
				}
			}
			if t := string(utf16.Decode(long)); t != "" {
				name = t
			}
		}
		long = nil
		if e[11]&8 != 0 {
			if n == f.root && f.label == "" {
				f.label = strings.TrimSpace(fatShort(append(s[:8:8], "   "...), 0) + strings.TrimRight(string(s[8:]), " "))
			}
			continue
		}
		if e[0] == '.' || name == "" {
			continue
		}
		r := discRec{name: name, dir: e[11]&16 != 0, hidden: e[11]&2 != 0, mtime: fatTime(le.Uint16(e[24:]), le.Uint16(e[22:]))}
		c := fatNode{first: uint32(le.Uint16(e[26:])), size: int64(le.Uint32(e[28:]))}
		if f.bits == 32 {
			c.first |= uint32(le.Uint16(e[20:])) << 16
		}
		if r.dir {
			c.size = 256 << 20
		} else {
			r.size = c.size
		}
		r.node = c
		out = append(out, r)
	}
	return out, nil
}

// listEx liest ein exFAT-Verzeichnis: zu jeder Datei mehrere Einträge hintereinander.
func (f *fatFS) listEx(b []byte, root bool) (out []discRec) {
	le := binary.LittleEndian
	for len(b) >= 32 && b[0] != 0 {
		if b[0] == 0x83 && root {
			f.label = ntText(b[2 : 2+2*min(int(b[1]), 11)])
		}
		n := int(b[1]) + 1
		if b[0] != 0x85 || n < 3 || n*32 > len(b) || b[32] != 0xC0 {
			b = b[32:]
			continue
		}
		s := b[32:64]
		r := discRec{dir: le.Uint16(b[4:])&16 != 0, hidden: le.Uint16(b[4:])&2 != 0, mtime: fatTime(le.Uint16(b[14:]), le.Uint16(b[12:]))}
		if z := b[23]; z&0x80 != 0 && !r.mtime.IsZero() { // mit Zeitzone, in Viertelstunden
			t := r.mtime
			r.mtime = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), int(b[21])*1e7,
				time.FixedZone("", int(int8(z<<1)>>1)*15*60)).Local()
		}
		var name []byte
		for i := 2; i < n; i++ {
			if b[32*i] == 0xC1 {
				name = append(name, b[32*i+2:32*i+32]...)
			}
		}
		r.name = ntText(name[:min(len(name), 2*int(s[3]))])
		c := fatNode{first: le.Uint32(s[20:]), size: int64(le.Uint64(s[24:])), plain: s[1]&2 != 0}
		if c.size < 0 {
			c.size = 0
		}
		if v := int64(le.Uint64(s[8:])); !r.dir && v >= 0 && v < c.size {
			c.empty = c.size - v
		}
		if !r.dir {
			r.size = c.size
		}
		if r.node = c; r.name != "" {
			out = append(out, r)
		}
		b = b[32*n:]
	}
	return out
}
