package app

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
)

// Was auf einer virtuellen Festplatte liegt: die Partitionen als Ordner, darin die
// Dateien. Alles nur zum Lesen, das Image bleibt unverändert.

// volume ist ein Dateisystem in einem Image. node nil = der oberste Ordner.
type volume interface {
	list(node any) ([]discRec, error)
	readAt(r discRec, p []byte, off int64) (int, error)
}

// vmCache merkt sich kleine Stücke: Verzeichnisse bestehen aus lauter winzigen
// Angaben, und oft liegen sie nebeneinander.
type vmCache struct {
	d  io.ReaderAt
	mu sync.Mutex
	m  map[int64][]byte
}

const vmStep = 64 << 10

func (c *vmCache) ReadAt(p []byte, off int64) (n int, err error) {
	if len(p) >= vmStep {
		return c.d.ReadAt(p, off)
	}
	for n < len(p) {
		no := (off + int64(n)) / vmStep
		c.mu.Lock()
		b := c.m[no]
		c.mu.Unlock()
		if b == nil {
			b = make([]byte, vmStep)
			k, err := c.d.ReadAt(b, no*vmStep)
			if b = b[:k]; err != nil && err != io.EOF { // nur diese Stelle, daneben kann es gut sein
				k, err := c.d.ReadAt(p[n:], off+int64(n))
				return n + k, err
			}
			c.mu.Lock()
			if c.m == nil || len(c.m) >= 128 {
				c.m = map[int64][]byte{}
			}
			c.m[no] = b
			c.mu.Unlock()
		}
		in := off + int64(n) - no*vmStep
		if in >= int64(len(b)) {
			return n, io.EOF
		}
		n += copy(p[n:], b[in:])
	}
	return n, nil
}

// vmVol merkt sich die zuletzt gelesenen Ordner und trägt das Dateisystem ein.
type vmVol struct {
	volume
	mu sync.Mutex
	m  map[any][]discRec
}

func (v *vmVol) list(node any) ([]discRec, error) {
	v.mu.Lock()
	l, ok := v.m[node]
	v.mu.Unlock()
	if ok {
		return l, nil
	}
	l, err := v.volume.list(node)
	used := map[string]bool{}
	for i := range l {
		r := &l[i]
		r.vol = v
		n := safeName(r.name)
		for base, k := n, 2; used[strings.ToLower(n)]; k++ {
			ext := filepath.Ext(base)
			n = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, ext), k, ext)
		}
		used[strings.ToLower(n)] = true
		r.name = n
	}
	if err == nil {
		v.mu.Lock()
		if v.m == nil || len(v.m) >= 64 {
			v.m = map[any][]discRec{}
		}
		v.m[node] = l
		v.mu.Unlock()
	}
	return l, err
}

// extVol: Linux in der virtuellen Festplatte.
type extVol struct{ e *extFS }

type extNode struct {
	no   uint32
	path string // gezeigte Namen, für Verknüpfungen
}

func (v extVol) list(node any) (out []discRec, err error) {
	n, ok := node.(extNode)
	if !ok {
		n.no = extRoot
	}
	in, err := v.e.inode(n.no)
	if err != nil {
		return nil, err
	}
	l, err := v.e.readDir(in)
	for _, x := range l {
		r := discRec{name: x.name, hidden: strings.HasPrefix(x.name, ".")}
		path := strings.TrimPrefix(n.path+"/"+x.name, "/")
		in, bad := v.e.inode(x.ino)
		if bad == nil && in.link() {
			r.link = true
			if in, bad = v.e.find(strings.Split(path, "/"), true); bad != nil {
				continue // zeigt ins Leere
			}
		}
		if bad != nil {
			r.lost = bad
		} else {
			if !in.dir() && !in.fsMode().IsRegular() {
				continue // Geräte und Ähnliches
			}
			if r.dir, r.mtime, r.node = in.dir(), in.mtime, (extNode{in.no, path}); !r.dir {
				r.size = in.size
			}
		}
		out = append(out, r)
	}
	return out, err
}

func (v extVol) readAt(r discRec, p []byte, off int64) (int, error) {
	n, _ := r.node.(extNode)
	in, err := v.e.inode(n.no)
	if err != nil {
		return 0, err
	}
	if in.flags&extFlCrypt != 0 {
		return 0, fmt.Errorf("Die Datei %w", errExtCrypt)
	}
	return v.e.readAt(in, p, off)
}

// vmRoot: die Partitionen, wenn es mehrere sind.
type vmRoot []discRec

func (v vmRoot) list(any) ([]discRec, error)                { return v, nil }
func (v vmRoot) readAt(discRec, []byte, int64) (int, error) { return 0, io.EOF }

// vmVolume erkennt das Dateisystem in einem Stück der Platte. kind "" = hier liegt
// nichts, was man zeigen könnte. saved: nur mit den Sicherungskopien lesbar (vmfix.go).
func vmVolume(dev io.ReaderAt, off, size int64) (v volume, kind, label string, saved bool, err error) {
	r := io.NewSectionReader(dev, off, size)
	v, kind, label, err = vmTry(r, size)
	if v != nil || kind == vmSwap || kind != "" && kind != "NTFS" && kind != "FAT" && kind != "ext" {
		return v, kind, label, false, err
	}
	for _, r := range vmBackups(r, size) {
		if v, kind, label, err := vmTry(r, size); v != nil {
			return v, kind, label, true, err
		}
	}
	return v, kind, label, false, err
}

const vmSwap = "Auslagerung"

func vmTry(r io.ReaderAt, size int64) (v volume, kind, label string, err error) {
	if f, err := ntOpen(r, size); err == nil {
		return &vmVol{volume: f}, "NTFS", f.label, nil
	} else if err != errNotDisc {
		return nil, "NTFS", "", err
	}
	if f, err := fatOpen(r, size); err == nil {
		return &vmVol{volume: f}, f.kind(), f.label, nil
	} else if err != errNotDisc {
		return nil, "FAT", "", err
	}
	kind, why, from := lxOther(r)
	switch {
	case kind == "Windows":
		return nil, "BitLocker", "", errors.New("Diese Partition ist mit BitLocker verschlüsselt.")
	case kind != "":
		return nil, kind, "", errors.New(strings.ReplaceAll(why, " Bitte nicht formatieren!", ""))
	case why != "":
		return nil, vmSwap, "", nil // enthält nie Dateien
	}
	e, err := extOpen(io.NewSectionReader(r, from, size-from))
	if errors.Is(err, errNoExt) || e == nil && err != nil && isDefect(err) {
		return nil, "", "", nil
	}
	if err != nil {
		return nil, "ext", "", err
	}
	return &vmVol{volume: extVol{e}}, e.kind(), e.label, nil
}

const vmSaved = " (gerettet)"

// vmParts: alle Partitionen einer Platte als Ordner.
func vmParts(d *vmDisk, seek bool) (out []discRec) {
	c, lost := &vmCache{d: d}, false
	add := func(no int, off, size int64) int64 {
		v, kind, label, saved, err := vmVolume(c, off, size)
		if kind == "" || kind == vmSwap {
			return 0
		}
		name := kind
		if label != "" {
			name = label + " · " + kind
		}
		if no > 0 {
			name = fmt.Sprintf("Teil %d · %s", no, name)
		}
		if saved || lost {
			name += vmSaved
		}
		out = append(out, discRec{name: safeName(name), dir: true, vol: v, lost: err})
		return size
	}
	if add(0, 0, d.size) > 0 { // ohne Aufteilung, etwa eine Diskette
		return out
	}
	l := lxTable(lxDisk{size: d.size, sector: d.sector, dev: c})
	if len(l) == 0 {
		l, lost = vmTableOld(d, c), true
	}
	for _, s := range l {
		add(s.no, s.off, s.size)
	}
	if len(l) == 0 && seek {
		vmSeek(d, c, add)
	}
	return out
}

func vmOpen(path string) (*discImg, error) {
	st, err := rdStat(path)
	if err != nil {
		return nil, err
	}
	img := &discImg{mod: st.ModTime()}
	var disks []vmNamed
	if strings.EqualFold(filepath.Ext(path), ".ova") {
		l, f, err := ovaOpen(path)
		if err != nil {
			return nil, err
		}
		disks, img.vm = l, []io.Closer{f}
	} else {
		d, err := vmOpenDisk(path, 0)
		if err != nil {
			return nil, err
		}
		disks, img.vm = []vmNamed{{"", d}}, []io.Closer{d}
	}
	var all []discRec
	for _, x := range disks {
		l := vmParts(x.d, !strings.EqualFold(filepath.Ext(path), ".bin"))
		if len(disks) > 1 {
			for i := range l {
				l[i].name = safeName(x.name + " · " + l[i].name)
			}
		}
		all = append(all, l...)
	}
	switch {
	case len(all) == 0:
		img.close()
		return nil, errors.New("Auf dieser virtuellen Festplatte ist keine Partition, die Medusa kennt. Vielleicht ist sie noch leer.")
	case len(all) == 1 && all[0].lost != nil:
		img.close()
		return nil, all[0].lost
	case len(all) == 1 && !strings.HasSuffix(all[0].name, vmSaved):
		img.root = discRec{dir: true, vol: all[0].vol}
	default:
		img.root = discRec{dir: true, vol: vmRoot(all)}
	}
	return img, nil
}
