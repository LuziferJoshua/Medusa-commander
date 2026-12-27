package app

import (
	"archive/tar"
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Festplatten virtueller Rechner lesen: VirtualBox (VDI), VMware (VMDK), Hyper-V und
// Virtual PC (VHDX, VHD), QEMU (QCOW2), gepackte Pakete (OVA) und einfache Abbilder.
// Fast alle speichern nur die Blöcke, in denen etwas steht. Eine Tabelle sagt, wo in der
// Datei der Block liegt. Was darauf ist, liest vmfs.go.

// vmExt: diese Dateien sind Festplatten oder Disketten.
var vmExt = setOf(".vdi", ".vmdk", ".vhd", ".vhdx", ".avhd", ".avhdx", ".qcow2", ".qcow", ".ova")

// vmRun: So geht es ab einer Stelle weiter.
type vmRun struct {
	src io.ReaderAt // nil = lauter Nullen
	pos int64
	n   int64 // so viele Byte am Stück
}

type vmDisk struct {
	size   int64
	sector int64
	at     func(off int64) (vmRun, error)
	files  []io.Closer
}

func (d *vmDisk) close() {
	for _, f := range d.files {
		f.Close()
	}
	d.files = nil
}

func (d *vmDisk) ReadAt(p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, errVMBad
	}
	for n < len(p) {
		at := off + int64(n)
		if at >= d.size {
			return n, io.EOF
		}
		r, err := d.at(at)
		if err != nil {
			return n, err
		}
		if r.n <= 0 {
			return n, errVMBad
		}
		part := p[n:min(int64(len(p)), int64(n)+r.n, int64(n)+d.size-at)]
		if r.src == nil {
			clear(part)
		} else if k, err := r.src.ReadAt(part, r.pos); k < len(part) {
			// Der letzte Block darf kürzer sein. Fehlt er ganz, ist die Datei abgeschnitten.
			if k == 0 || err != nil && err != io.EOF {
				if err == nil || err == io.EOF {
					err = errVMShort
				}
				return n, err
			}
			clear(part[k:])
		}
		n += len(part)
	}
	return n, nil
}

var (
	errVMBad   = errors.New("Die Image-Datei ist beschädigt.")
	errVMShort = errors.New("Die Image-Datei ist abgeschnitten, ein Teil fehlt.")
	errVMSnap  = errors.New("Das ist ein Schnappschuss von Hyper-V. Er enthält nur die Änderungen seit damals, das kann Medusa nicht lesen.\nBitte die eigentliche Festplatte (.vhdx oder .vhd) öffnen.")
)

const (
	vmDepth = 32        // so viele Schnappschüsse hintereinander
	vmTable = 256 << 20 // größer ist keine echte Tabelle
	vmBlock = 64 << 20  // und kein Block
)

// vmOpenDisk öffnet eine Datei als Festplatte.
func vmOpenDisk(path string, depth int) (*vmDisk, error) {
	if depth > vmDepth {
		return nil, errors.New("Zu viele Schnappschüsse hintereinander.")
	}
	path = vmMain(path)
	f, err := rdOpen(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	d, err := vmDetect(f, st.Size(), path, depth)
	if err != nil {
		f.Close()
		return nil, err
	}
	d.files = append(d.files, f)
	if d.sector == 0 {
		d.sector = 512
	}
	return d, nil
}

var vmPiece = regexp.MustCompile(`(?i)-(flat|[sf]\d{3})\.vmdk$`)

// vmMain: Liegt die Platte in mehreren Teilen, nennt eine kleine Datei alle anderen.
func vmMain(path string) string {
	if m := vmPiece.FindStringIndex(path); m != nil {
		if p := path[:m[0]] + path[len(path)-5:]; there(p) {
			return p
		}
	}
	return path
}

func vmDetect(f io.ReaderAt, size int64, path string, depth int) (*vmDisk, error) {
	h := make([]byte, 1024)
	n, err := f.ReadAt(h, 0)
	if n < 512 {
		if err == nil || err == io.EOF {
			err = errVMShort
		}
		return nil, err
	}
	switch {
	case binary.LittleEndian.Uint32(h[0x40:]) == 0xBEDA107F:
		return vdiOpen(f, path, depth)
	case string(h[:4]) == "KDMV":
		return vmdkSparse(f, size, path, depth, true)
	case string(h[:4]) == "COWD":
		return nil, errVMKind("VMware ESX (COWD)")
	case strings.HasPrefix(string(h), "# Disk DescriptorFile"):
		b, _ := io.ReadAll(io.NewSectionReader(f, 0, min(size, 1<<20)))
		return vmdkText(string(b), path, depth)
	case string(h[:4]) == "QFI\xfb":
		return qcowOpen(f, path, depth)
	case string(h[:4]) == "QED\x00":
		return nil, errVMKind("QED")
	case string(h[:8]) == "vhdxfile":
		return vhdxOpen(f)
	}
	foot := make([]byte, 512)
	if size >= 512 && readAll(f, foot, size-512) == nil && string(foot[:8]) == "conectix" {
		return vhdOpen(f, foot, size)
	}
	if string(h[:8]) == "conectix" { // hinten abgeschnitten, vorn liegt eine Kopie
		return vhdOpen(f, h[:512], size)
	}
	return &vmDisk{size: size, at: func(off int64) (vmRun, error) { return vmRun{f, off, size - off}, nil }}, nil
}

func errVMKind(what string) error {
	return fmt.Errorf("Dieses Format (%s) kann Medusa nicht lesen.", what)
}

// vmOld öffnet die Platte, auf der ein Schnappschuss aufbaut, und hängt sie an d.
func vmOld(d *vmDisk, path string, depth int) (*vmDisk, error) {
	old, err := vmOpenDisk(path, depth+1)
	if err != nil {
		return nil, fmt.Errorf("Der Schnappschuss baut auf „%s“ auf: %w", filepath.Base(path), err)
	}
	d.files = append(d.files, old)
	return old, nil
}

func (d *vmDisk) Close() error { d.close(); return nil }

// vmGap: Der Block steht nicht in dieser Datei. Dann gilt der Stand davor oder Null.
func vmGap(old *vmDisk, off, n int64) vmRun {
	if old == nil || off >= old.size {
		return vmRun{n: n}
	}
	return vmRun{old, off, min(n, old.size-off)}
}

// vmNear sucht die Datei, die ein Image nennt. Der gespeicherte Pfad stammt oft von
// einem anderen Rechner, darum zählt zuerst der Name im selben Ordner. Netzwerkpfade und
// Geräte bleiben tabu: Ein fremdes Image soll Medusa nirgendwohin schicken.
func vmNear(path, name string) (string, error) {
	base := name[strings.LastIndexAny(name, `\/`)+1:]
	if path != "" && base != "" && base != "." && base != ".." {
		here := []string{filepath.Join(filepath.Dir(path), base)}
		if rel := filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")); filepath.IsLocal(strings.TrimPrefix(rel, ".."+string(filepath.Separator))) {
			here = append(here, filepath.Join(filepath.Dir(path), rel))
		}
		for _, p := range here {
			if !samePath(p, path) && there(p) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("Es fehlt die Datei „%s“. Sie gehört zu diesem Image und muss im selben Ordner liegen.", base)
}

// ---- VirtualBox: VDI ----

func vdiOpen(f io.ReaderAt, path string, depth int) (*vmDisk, error) {
	h := make([]byte, 512)
	if err := readAll(f, h, 0); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	if le.Uint16(h[0x46:]) != 1 {
		return nil, errVMKind("sehr altes VDI")
	}
	kind, table, data := le.Uint32(h[0x4C:]), int64(le.Uint32(h[0x154:])), int64(le.Uint32(h[0x158:]))
	d := &vmDisk{size: int64(le.Uint64(h[0x170:])), sector: int64(le.Uint32(h[0x168:]))}
	block, extra, n := int64(le.Uint32(h[0x178:])), int64(le.Uint32(h[0x17C:])), int64(le.Uint32(h[0x180:]))
	if d.size <= 0 || block < 512 || block > vmBlock || extra > block || n*4 > vmTable || (d.size+block-1)/block > n {
		return nil, errVMBad
	}
	if d.sector != 512 && d.sector != 4096 {
		d.sector = 512
	}
	b := make([]byte, n*4)
	if err := readAll(f, b, table); err != nil {
		return nil, errVMShort
	}
	var old *vmDisk
	if id := string(h[0x1A8:0x1B8]); kind == 4 && id != string(make([]byte, 16)) {
		p := vdiFind(path, id)
		if p == "" {
			return nil, errors.New("Das ist ein Schnappschuss von VirtualBox. Die Festplatte, auf der er aufbaut, liegt nicht im selben Ordner und nicht darüber.")
		}
		var err error
		if old, err = vmOld(d, p, depth); err != nil {
			return nil, err
		}
	}
	d.at = func(off int64) (vmRun, error) {
		in := off % block
		switch k := le.Uint32(b[off/block*4:]); k {
		case 0xFFFFFFFF:
			return vmGap(old, off, block-in), nil
		case 0xFFFFFFFE:
			return vmRun{n: block - in}, nil
		default:
			return vmRun{f, data + int64(k)*(block+extra) + extra + in, block - in}, nil
		}
	}
	return d, nil
}

// vdiFind sucht die Platte mit dieser Kennung: Schnappschüsse liegen in einem
// Unterordner, die Festplatte selbst eine Ebene höher.
func vdiFind(path, id string) string {
	if path == "" {
		return ""
	}
	dir := filepath.Dir(path)
	for _, dir := range []string{dir, filepath.Dir(dir), filepath.Join(dir, "Snapshots")} {
		l, _ := rdDir(dir)
		for _, e := range l {
			p := filepath.Join(dir, e.Name())
			if e.IsDir() || !strings.EqualFold(filepath.Ext(p), ".vdi") || samePath(p, path) {
				continue
			}
			f, err := rdOpen(p)
			if err != nil {
				continue
			}
			h := make([]byte, 0x198)
			err = readAll(f, h, 0)
			f.Close()
			if err == nil && string(h[0x188:]) == id {
				return p
			}
		}
	}
	return ""
}

// ---- VMware: VMDK ----

// vmdkSparse: eine Datei mit Tabelle. alone: sie ist die ganze Platte und bringt ihre
// Beschreibung selbst mit.
func vmdkSparse(f io.ReaderAt, size int64, path string, depth int, alone bool) (*vmDisk, error) {
	le := binary.LittleEndian
	h := make([]byte, 512)
	if err := readAll(f, h, 0); err != nil {
		return nil, err
	}
	if alone {
		off, n := le.Uint64(h[28:]), le.Uint64(h[36:])
		if off > 0 && off < 1<<40 && n > 0 && n <= 2048 {
			b := make([]byte, n*512)
			if err := readAll(f, b, int64(off)*512); err != nil {
				return nil, errVMShort
			}
			t := vmdkRead(string(b))
			if t.old != "" {
				d, err := vmdkSparse(f, size, path, depth, false)
				if err != nil {
					return nil, err
				}
				return vmdkOld(d, t, path, depth)
			}
		}
	}
	if le.Uint64(h[56:]) == math.MaxUint64 { // für den Versand gepackt, die Angaben stehen hinten
		if size < 1536 || readAll(f, h, size-1024) != nil || string(h[:4]) != "KDMV" {
			return nil, errVMShort
		}
	}
	flags, grain, per, gd := le.Uint32(h[8:]), le.Uint64(h[20:]), int64(le.Uint32(h[44:])), le.Uint64(h[56:])
	total := le.Uint64(h[12:])
	packed := flags&(1<<16) != 0
	if total == 0 || total > 1<<42 || grain == 0 || grain > vmBlock/512 || per == 0 || per > 1<<20 || gd == 0 || gd > 1<<42 {
		return nil, errVMBad
	}
	d, g := &vmDisk{size: int64(total) * 512}, int64(grain)*512
	n := (d.size + g*per - 1) / (g * per)
	if n*4 > vmTable {
		return nil, errVMBad
	}
	dir, spare := make([]byte, n*4), make([]byte, n*4) // die Tabellen gibt es zweimal
	err := readAll(f, dir, int64(gd)*512)
	if at := le.Uint64(h[48:]); at == 0 || at > 1<<42 || at == gd || readAll(f, spare, int64(at)*512) != nil {
		spare = nil
	}
	if err != nil {
		if spare == nil {
			return nil, errVMShort
		}
		dir = spare
	}
	tabs, zip := vmTabs{f: f, size: per * 4}, vmZip{}
	d.at = func(off int64) (vmRun, error) {
		in := off % g
		at := off / (g * per) * 4
		no := int64(le.Uint32(dir[at:]))
		if spare != nil && (no == 0 || no*512 >= size) {
			if k := int64(le.Uint32(spare[at:])); k > 0 && k*512 < size {
				no = k
			}
		}
		if no == 0 {
			return vmRun{pos: -1, n: g*per - off%(g*per)}, nil
		}
		t, err := tabs.get(no * 512)
		if err != nil {
			return vmRun{}, err
		}
		at = int64(le.Uint32(t[off/g%per*4:]))
		switch {
		case at == 0:
			return vmRun{pos: -1, n: g - in}, nil
		case at == 1 && flags&4 != 0:
			return vmRun{n: g - in}, nil
		case !packed:
			return vmRun{f, at*512 + in, g - in}, nil
		}
		b, err := zip.get(at, func() ([]byte, error) {
			m := make([]byte, 12)
			if err := readAll(f, m, at*512); err != nil {
				return nil, errVMShort
			}
			n := int64(le.Uint32(m[8:]))
			if n == 0 || n > 2*g+1024 {
				return nil, errVMBad
			}
			r, err := zlib.NewReader(io.NewSectionReader(f, at*512+12, n))
			if err != nil {
				return nil, errVMBad
			}
			return vmUnpack(r, g)
		})
		return vmRun{bytes.NewReader(b), in, g - in}, err
	}
	return d, nil
}

// vmdkInfo: die Beschreibung einer VMDK-Platte.
type vmdkInfo struct {
	old   string // baut auf dieser auf
	parts [][]string
}

var vmdkPart = regexp.MustCompile(`(?m)^\s*(?:RW|RDONLY|NOACCESS)\s+(\d+)\s+(\w+)(?:\s+"([^"]*)"(?:\s+(\d+))?)?`)

func vmdkRead(s string) (t vmdkInfo) {
	s, _, _ = strings.Cut(s, "\x00")
	cid, hint := "", ""
	for l := range strings.Lines(s) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "parentcid":
			cid = strings.ToLower(strings.TrimSpace(v))
		case "parentfilenamehint":
			hint = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	if cid != "" && cid != "ffffffff" && hint != "" {
		t.old = hint
	}
	t.parts = vmdkPart.FindAllStringSubmatch(s, -1)
	return t
}

// vmdkText: eine kleine Textdatei nennt die Dateien, aus denen die Platte besteht.
func vmdkText(s, path string, depth int) (*vmDisk, error) {
	t := vmdkRead(s)
	if len(t.parts) == 0 || len(t.parts) > 4096 {
		return nil, errVMBad
	}
	type piece struct {
		from, n int64
		d       *vmDisk
		pos     int64
	}
	d := &vmDisk{}
	fail := func(err error) (*vmDisk, error) { d.close(); return nil, err }
	var l []piece
	for _, m := range t.parts {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || n <= 0 || n > 1<<42 {
			return fail(errVMBad)
		}
		p := piece{from: d.size, n: n * 512}
		d.size += p.n
		kind := strings.ToUpper(m[2])
		if kind != "ZERO" {
			if kind != "SPARSE" && kind != "FLAT" && kind != "VMFS" {
				return fail(errVMKind("VMware " + kind))
			}
			file, err := vmNear(path, m[3])
			if err != nil {
				return fail(err)
			}
			f, err := rdOpen(file)
			if err != nil {
				return fail(err)
			}
			d.files = append(d.files, f)
			st, err := f.Stat()
			if err != nil {
				return fail(err)
			}
			if kind == "SPARSE" {
				if p.d, err = vmdkSparse(f, st.Size(), file, depth, false); err != nil {
					return fail(fmt.Errorf("„%s“: %w", filepath.Base(file), err))
				}
			} else {
				size := st.Size()
				p.d = &vmDisk{size: size, at: func(off int64) (vmRun, error) { return vmRun{f, off, size - off}, nil }}
				if p.pos, _ = strconv.ParseInt(m[4], 10, 64); p.pos < 0 || p.pos > 1<<42 {
					return fail(errVMBad)
				}
				p.pos *= 512
			}
		}
		l = append(l, p)
	}
	d.at = func(off int64) (vmRun, error) {
		i := 0
		for j := len(l); i+1 < j; { // das letzte Stück, das davor beginnt
			if m := (i + j) / 2; l[m].from <= off {
				i = m
			} else {
				j = m
			}
		}
		p := l[i]
		in := off - p.from
		if p.d == nil {
			return vmRun{n: p.n - in}, nil
		}
		if in+p.pos >= p.d.size {
			return vmRun{}, errVMShort
		}
		r, err := p.d.at(in + p.pos)
		r.n = min(r.n, p.n-in)
		return r, err
	}
	if t.old != "" {
		return vmdkOld(d, t, path, depth)
	}
	return d, nil
}

// vmdkOld legt den Schnappschuss d über die Platte, auf der er aufbaut. Lücken haben
// dort pos -1, ausdrückliche Nullen nicht.
func vmdkOld(d *vmDisk, t vmdkInfo, path string, depth int) (*vmDisk, error) {
	p, err := vmNear(path, t.old)
	if err == nil {
		var old *vmDisk
		if old, err = vmOld(d, p, depth); err == nil {
			top := d.at
			d.at = func(off int64) (vmRun, error) {
				r, err := top(off)
				if err == nil && r.src == nil && r.pos < 0 {
					r = vmGap(old, off, r.n)
				}
				return r, err
			}
			return d, nil
		}
	}
	d.close()
	return nil, err
}

// vmTabs hält die zuletzt gebrauchten Tabellen im Speicher.
type vmTabs struct {
	mu   sync.Mutex
	f    io.ReaderAt
	size int64
	m    map[int64][]byte
}

func (t *vmTabs) get(at int64) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if b := t.m[at]; b != nil {
		return b, nil
	}
	b := make([]byte, t.size)
	if err := readAll(t.f, b, at); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			err = errVMShort
		}
		return nil, err
	}
	if t.m == nil || int64(len(t.m))*t.size > 16<<20 {
		t.m = map[int64][]byte{}
	}
	t.m[at] = b
	return b, nil
}

// vmZip hält die zuletzt ausgepackten Blöcke im Speicher.
type vmZip struct {
	mu sync.Mutex
	m  map[int64][]byte
	n  int
}

func (z *vmZip) get(at int64, load func() ([]byte, error)) ([]byte, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if b := z.m[at]; b != nil {
		return b, nil
	}
	b, err := load()
	if err != nil {
		return nil, err
	}
	if z.n += len(b); z.m == nil || z.n > 16<<20 {
		z.m, z.n = map[int64][]byte{}, len(b)
	}
	z.m[at] = b
	return b, nil
}

// vmUnpack packt einen Block von n Byte aus. Am Ende der Platte darf er kürzer sein.
func vmUnpack(r io.Reader, n int64) ([]byte, error) {
	b := make([]byte, n)
	k, err := io.ReadFull(r, b)
	if k == 0 || err != nil && err != io.ErrUnexpectedEOF {
		return nil, errVMBad
	}
	return b, nil
}

// ---- QEMU: QCOW2 ----

func qcowOpen(f io.ReaderAt, path string, depth int) (*vmDisk, error) {
	be := binary.BigEndian
	h := make([]byte, 112)
	if err := readAll(f, h, 0); err != nil {
		return nil, errVMShort
	}
	ver := be.Uint32(h[4:])
	if ver != 2 && ver != 3 {
		return nil, errVMKind("altes QCOW")
	}
	bits, l1n, l1 := be.Uint32(h[20:]), int64(be.Uint32(h[36:])), int64(be.Uint64(h[40:]))
	d := &vmDisk{size: int64(be.Uint64(h[24:]))}
	if d.size <= 0 || bits < 9 || bits > 21 || l1n*8 > vmTable {
		return nil, errVMBad
	}
	if be.Uint32(h[32:]) != 0 {
		return nil, errors.New("Dieses Image ist verschlüsselt.")
	}
	if ver == 3 {
		switch x := be.Uint64(h[72:]); {
		case x&2 != 0:
			return nil, errVMBad
		case x&8 != 0 && h[104] != 0:
			return nil, errVMKind("QCOW2, mit zstd gepackt")
		case x&^(1|8) != 0:
			return nil, errVMKind("QCOW2 mit neuer Erweiterung")
		}
	}
	cl, per := int64(1)<<bits, int64(1)<<(bits-3)
	if (d.size+cl*per-1)/(cl*per) > l1n {
		return nil, errVMBad
	}
	top := make([]byte, l1n*8)
	if err := readAll(f, top, l1); err != nil {
		return nil, errVMShort
	}
	var old *vmDisk
	if off, n := int64(be.Uint64(h[8:])), be.Uint32(h[16:]); off != 0 && n > 0 {
		if n > 1023 {
			return nil, errVMBad
		}
		b := make([]byte, n)
		if err := readAll(f, b, off); err != nil {
			return nil, errVMShort
		}
		p, err := vmNear(path, string(b))
		if err != nil {
			return nil, err
		}
		if old, err = vmOld(d, p, depth); err != nil {
			return nil, err
		}
	}
	const where = 0x00FFFFFFFFFFFE00
	tabs, zip := vmTabs{f: f, size: cl}, vmZip{}
	d.at = func(off int64) (vmRun, error) {
		in := off % cl
		t2 := int64(be.Uint64(top[off/(cl*per)*8:]) & where)
		if t2 == 0 {
			return vmGap(old, off, cl*per-off%(cl*per)), nil
		}
		t, err := tabs.get(t2)
		if err != nil {
			return vmRun{}, err
		}
		x := be.Uint64(t[off/cl%per*8:])
		if x&(1<<62) != 0 {
			s := 62 - (bits - 8)
			at := int64(x & (1<<s - 1))
			n := int64(x>>s&(1<<(bits-8)-1)+1)*512 - at%512
			b, err := zip.get(at, func() ([]byte, error) {
				return vmUnpack(flate.NewReader(io.NewSectionReader(f, at, n)), cl)
			})
			return vmRun{bytes.NewReader(b), in, cl - in}, err
		}
		switch at := int64(x & where); {
		case x&1 != 0 && ver == 3:
			return vmRun{n: cl - in}, nil
		case at == 0:
			return vmGap(old, off, cl-in), nil
		default:
			return vmRun{f, at + in, cl - in}, nil
		}
	}
	return d, nil
}

// ---- Virtual PC und Hyper-V: VHD, VHDX ----

func vhdOpen(f io.ReaderAt, foot []byte, size int64) (*vmDisk, error) {
	be := binary.BigEndian
	d := &vmDisk{size: int64(be.Uint64(foot[48:]))}
	if d.size <= 0 {
		return nil, errVMBad
	}
	switch be.Uint32(foot[60:]) {
	case 2:
		d.at = func(off int64) (vmRun, error) { return vmRun{f, off, d.size - off}, nil }
		return d, nil
	case 3:
	case 4:
		return nil, errVMSnap
	default:
		return nil, errVMBad
	}
	h := make([]byte, 1024)
	if err := readAll(f, h, int64(be.Uint64(foot[16:]))); err != nil || string(h[:8]) != "cxsparse" {
		return nil, errVMBad
	}
	table, n, block := int64(be.Uint64(h[16:])), int64(be.Uint32(h[28:])), int64(be.Uint32(h[32:]))
	if block < 4096 || block > vmBlock<<2 || n*4 > vmTable || (d.size+block-1)/block > n {
		return nil, errVMBad
	}
	b := make([]byte, n*4)
	if err := readAll(f, b, table); err != nil {
		return nil, errVMShort
	}
	skip := (block/512/8 + 511) / 512 * 512 // davor steht, welche Sektoren belegt sind
	d.at = func(off int64) (vmRun, error) {
		in := off % block
		if k := be.Uint32(b[off/block*4:]); k != 0xFFFFFFFF {
			return vmRun{f, int64(k)*512 + skip + in, block - in}, nil
		}
		return vmRun{n: block - in}, nil
	}
	return d, nil
}

// vhdxID: Kennungen stehen in der Datei halb verdreht.
func vhdxID(s string) string {
	b := make([]byte, 16)
	var a, c, e uint32
	var g, h uint64
	fmt.Sscanf(s, "%08x-%04x-%04x-%04x-%012x", &a, &c, &e, &g, &h)
	binary.LittleEndian.PutUint32(b, a)
	binary.LittleEndian.PutUint16(b[4:], uint16(c))
	binary.LittleEndian.PutUint16(b[6:], uint16(e))
	binary.BigEndian.PutUint64(b[8:], g<<48|h)
	return string(b)
}

var (
	vhdxBat    = vhdxID("2DC27766-F623-4200-9D64-115E9BFD4A08")
	vhdxMeta   = vhdxID("8B7CA206-4790-4B9A-B8FE-575F050F886E")
	vhdxParam  = vhdxID("CAA16737-FA36-4D43-B3B6-33F0AA44E76B")
	vhdxSize   = vhdxID("2FA54224-CD1B-4876-B211-5DBED83BF4B8")
	vhdxSector = vhdxID("8141BF1D-A96F-4709-BA47-F233A8FAAB5F")
)

func vhdxOpen(f io.ReaderAt) (*vmDisk, error) {
	le := binary.LittleEndian
	seq, open, found := uint64(0), false, false
	for _, at := range []int64{64 << 10, 128 << 10} { // der jüngere Kopf gilt
		h := make([]byte, 80)
		if readAll(f, h, at) == nil && string(h[:4]) == "head" && (!found || le.Uint64(h[8:]) > seq) {
			seq, open, found = le.Uint64(h[8:]), string(h[48:64]) != string(make([]byte, 16)), true
		}
	}
	if !found {
		return nil, errVMBad
	}
	if open {
		return nil, errors.New("Dieser virtuelle Rechner läuft noch oder wurde nicht richtig beendet.\nBitte in Hyper-V einmal starten und herunterfahren, dann geht es.")
	}
	var bat, meta int64
	var batN int64
	for _, at := range []int64{192 << 10, 256 << 10} {
		h := make([]byte, 64<<10)
		if readAll(f, h, at) != nil || string(h[:4]) != "regi" {
			continue
		}
		for i := range min(int64(le.Uint32(h[8:])), 2047) {
			switch e := h[16+32*i:]; string(e[:16]) {
			case vhdxBat:
				bat, batN = int64(le.Uint64(e[16:])), int64(le.Uint32(e[24:]))/8
			case vhdxMeta:
				meta = int64(le.Uint64(e[16:]))
			}
		}
		break
	}
	h := make([]byte, 64<<10)
	if bat <= 0 || meta <= 0 || batN*8 > vmTable || readAll(f, h, meta) != nil || string(h[:8]) != "metadata" {
		return nil, errVMBad
	}
	d, block := &vmDisk{}, int64(0)
	for i := range min(int64(le.Uint16(h[10:])), 2047) {
		e, v := h[32+32*i:], make([]byte, 8)
		at := meta + int64(le.Uint32(e[16:]))
		switch id := string(e[:16]); id {
		case vhdxParam, vhdxSize:
			if readAll(f, v, at) != nil {
				return nil, errVMShort
			}
			if id == vhdxSize {
				d.size = int64(le.Uint64(v))
			} else if block = int64(le.Uint32(v)); v[4]&2 != 0 {
				return nil, errVMSnap
			}
		case vhdxSector:
			if readAll(f, v[:4], at) != nil {
				return nil, errVMShort
			}
			d.sector = int64(le.Uint32(v))
		}
	}
	if d.size <= 0 || block < 1<<20 || block > 256<<20 || block&(block-1) != 0 || d.sector != 512 && d.sector != 4096 {
		return nil, errVMBad
	}
	ratio := d.sector << 23 / block // nach so vielen Blöcken steht ein Eintrag für etwas anderes
	if last := (d.size - 1) / block; last+last/ratio >= batN {
		return nil, errVMBad
	}
	b := make([]byte, batN*8)
	if err := readAll(f, b, bat); err != nil {
		return nil, errVMShort
	}
	d.at = func(off int64) (vmRun, error) {
		k, in := off/block, off%block
		if x := le.Uint64(b[(k+k/ratio)*8:]); x&7 >= 6 {
			return vmRun{f, int64(x>>20<<20) + in, block - in}, nil
		}
		return vmRun{n: block - in}, nil
	}
	return d, nil
}

// ---- OVA: ein Tar-Archiv mit den Platten darin ----

type vmNamed struct {
	name string
	d    *vmDisk
}

// ovaOpen liefert alle Festplatten aus dem Paket.
func ovaOpen(path string) (out []vmNamed, f io.Closer, err error) {
	file, err := rdOpen(path)
	if err != nil {
		return nil, nil, err
	}
	for t := tar.NewReader(file); ; {
		h, err := t.Next()
		if err != nil {
			break
		}
		if x := strings.ToLower(filepath.Ext(h.Name)); h.Typeflag != tar.TypeReg || !vmExt[x] || x == ".ova" {
			continue
		}
		at, err := file.Seek(0, io.SeekCurrent)
		if err != nil {
			break
		}
		// Ohne Pfad: Was in einem Paket steckt, darf keine Dateien daneben öffnen.
		d, err := vmDetect(io.NewSectionReader(file, at, h.Size), h.Size, "", vmDepth)
		if err != nil {
			file.Close()
			return nil, nil, fmt.Errorf("„%s“: %w", h.Name, err)
		}
		if d.sector == 0 {
			d.sector = 512
		}
		out = append(out, vmNamed{strings.TrimSuffix(filepath.Base(h.Name), filepath.Ext(h.Name)), d})
	}
	if len(out) == 0 {
		file.Close()
		return nil, nil, errors.New("In diesem Paket steckt keine Festplatte, die Medusa lesen kann.")
	}
	return out, file, nil
}
