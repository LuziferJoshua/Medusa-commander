package app

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf16"
)

// UDF: das Dateisystem von DVD und Blu-ray, nur lesen. Bei Windows-ISOs steht im alten
// ISO-9660-Teil nur eine LIESMICH, alles andere steht hier.

const udfMax = 200_000 // so viele Stücke bzw. Einträge höchstens, gegen kaputte Images

var errUdf = errors.New("das Dateisystem im Image ist beschädigt oder zu neu")

// udfRun ist ein Stück einer Datei am Stück. hole: nicht geschrieben, lauter Nullen.
type udfRun struct {
	lba  uint32
	n    int64
	hole bool
}

type udfPart struct {
	start uint32
	runs  []udfRun // Metadaten-Partition (Blu-ray): liegt selbst in einer Datei
	ok    bool
}

type udfVol struct {
	d     *discImg
	parts []udfPart
}

// at: Block lb der Partition part als Sektor des Images.
func (v *udfVol) at(part int, lb uint32) (uint32, error) {
	if part < 0 || part >= len(v.parts) || !v.parts[part].ok {
		return 0, errUdf
	}
	p := v.parts[part]
	if p.runs == nil {
		return p.start + lb, nil
	}
	off := int64(lb) * 2048
	for _, r := range p.runs {
		if off < r.n && !r.hole {
			return r.lba + uint32(off/2048), nil
		}
		if off -= r.n; off < 0 {
			break
		}
	}
	return 0, errUdf
}

func (v *udfVol) block(part int, lb uint32) ([]byte, error) {
	s, err := v.at(part, lb)
	if err != nil {
		return nil, err
	}
	return v.d.udfSector(s)
}

func (d *discImg) udfSector(lba uint32) ([]byte, error) {
	b, _, err := d.sector(lba)
	if err != nil {
		return nil, err
	}
	if len(b) < 2048 {
		return nil, io.ErrUnexpectedEOF
	}
	return b[:2048], nil
}

func udfTag(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }

// udfText: Namen stehen mit 8 oder 16 Bit je Zeichen da, das erste Byte sagt es.
func udfText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var u []uint16
	if b[0] == 16 || b[0] == 255 {
		for i := 1; i+1 < len(b); i += 2 {
			u = append(u, binary.BigEndian.Uint16(b[i:]))
		}
	} else {
		for _, c := range b[1:] {
			u = append(u, uint16(c))
		}
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00")
}

func udfTime(b []byte) time.Time {
	le := binary.LittleEndian
	y, m, day := int(int16(le.Uint16(b[2:]))), int(b[4]), int(b[5])
	if y < 1970 || y > 2200 || m < 1 || m > 12 || day < 1 || day > 31 {
		return time.Time{}
	}
	zone := time.Local
	if tz := int(int16(le.Uint16(b)<<4) >> 4); tz >= -1440 && tz <= 1440 {
		zone = time.FixedZone("", tz*60)
	}
	return time.Date(y, time.Month(m), day, int(b[6]), int(b[7]), int(b[8]), 0, zone).Local()
}

// udfFile liest die Beschreibung einer Datei oder eines Ordners.
func (v *udfVol) udfFile(part int, lb uint32) (r discRec, err error) {
	le := binary.LittleEndian
	b, err := v.block(part, lb)
	if err != nil {
		return r, err
	}
	at, when := 176, 84
	switch udfTag(b) {
	case 261:
	case 266:
		at, when = 216, 92
	default:
		return r, errUdf
	}
	r.udf = true
	r.dir = b[27] == 4
	r.size = int64(le.Uint64(b[56:]))
	r.mtime = udfTime(b[when:])
	ea, ad := int64(le.Uint32(b[at-8:])), int64(le.Uint32(b[at-4:]))
	if r.size < 0 || int64(at)+ea+ad > 2048 {
		return r, errUdf
	}
	ads := b[int64(at)+ea : int64(at)+ea+ad]
	kind := le.Uint16(b[34:]) & 7
	if kind == 3 { // kleine Dateien stehen gleich hier
		if r.size > ad {
			return r, errUdf
		}
		r.data = append([]byte{}, ads[:r.size]...)
		return r, nil
	}
	step := map[uint16]int{0: 8, 1: 16}[kind]
	if step == 0 {
		return r, errUdf
	}
	left := r.size
	for more := 0; left > 0 && len(ads) >= step && len(r.runs) < udfMax; {
		raw, pos, in := le.Uint32(ads), le.Uint32(ads[4:]), part
		if step == 16 {
			in = int(le.Uint16(ads[8:]))
		}
		ads = ads[step:]
		n := int64(raw & (1<<30 - 1))
		if n == 0 {
			break
		}
		if raw>>30 == 3 { // hier geht die Liste weiter
			if more++; more > udfMax {
				return r, errUdf
			}
			if b, err = v.block(in, pos); err != nil {
				return r, err
			}
			k := int64(le.Uint32(b[20:]))
			if udfTag(b) != 258 || 24+k > 2048 {
				return r, errUdf
			}
			ads = b[24 : 24+k]
			continue
		}
		for n > 0 && left > 0 { // in einer Metadaten-Partition kann ein Stück geteilt liegen
			run := udfRun{n: min(n, left), hole: raw>>30 != 0}
			if !run.hole {
				if run.lba, err = v.at(in, pos); err != nil {
					return r, err
				}
				if v.parts[in].runs != nil {
					run.n = min(run.n, 2048)
				}
			}
			if k := len(r.runs) - 1; k >= 0 && !run.hole && !r.runs[k].hole && r.runs[k].n%2048 == 0 && int64(r.runs[k].lba)+r.runs[k].n/2048 == int64(run.lba) {
				r.runs[k].n += run.n
			} else {
				r.runs = append(r.runs, run)
			}
			n, left, pos = n-run.n, left-run.n, pos+uint32(run.n/2048)
		}
	}
	return r, nil
}

// udfOpen sucht ein UDF-Dateisystem. root ist danach der oberste Ordner.
func (d *discImg) udfOpen() (root discRec, label string, err error) {
	le := binary.LittleEndian
	a, err := d.udfSector(256)
	if err != nil || udfTag(a) != 2 {
		return root, "", errNotDisc
	}
	v := &udfVol{d: d}
	starts := map[uint16]uint32{}
	var lvd []byte
	for _, at := range []int{16, 24} { // Haupt- und Ersatzliste
		n, from := le.Uint32(a[at:])/2048, le.Uint32(a[at+4:])
		for i := uint32(0); i < min(n, 64) && lvd == nil; i++ {
			b, err := d.udfSector(from + i)
			if err != nil {
				break
			}
			switch udfTag(b) {
			case 5:
				starts[le.Uint16(b[22:])] = le.Uint32(b[188:])
			case 6:
				lvd = b
			}
			if udfTag(b) == 8 {
				break
			}
		}
		for i := uint32(0); lvd != nil && len(starts) == 0 && i < min(n, 64); i++ { // stand dahinter
			if b, err := d.udfSector(from + i); err == nil && udfTag(b) == 5 {
				starts[le.Uint16(b[22:])] = le.Uint32(b[188:])
			}
		}
	}
	if lvd == nil || le.Uint32(lvd[212:]) != 2048 {
		return root, "", errUdf
	}
	if n := int(lvd[84+127]); n > 0 && n < 128 {
		label = strings.TrimSpace(udfText(lvd[84 : 84+n]))
	}
	maps := lvd[440:]
	maps = maps[:min(int(le.Uint32(lvd[264:])), len(maps))]
	type later struct {
		at    int
		base  uint16
		files []uint32
	}
	var meta []later
	for len(maps) >= 6 {
		n := int(maps[1])
		if n < 6 || n > len(maps) {
			break
		}
		p := udfPart{}
		if maps[0] == 1 {
			p.start, p.ok = starts[le.Uint16(maps[4:])]
		} else if n >= 64 {
			num := le.Uint16(maps[38:])
			switch id := string(maps[5:28]); {
			case strings.HasPrefix(id, "*UDF Sparable"):
				p.start, p.ok = starts[num]
			case strings.HasPrefix(id, "*UDF Metadata"):
				meta = append(meta, later{len(v.parts), num, []uint32{le.Uint32(maps[40:]), le.Uint32(maps[44:])}})
			}
		}
		v.parts = append(v.parts, p)
		maps = maps[n:]
	}
	for _, m := range meta { // auch die Kopie versuchen
		start, ok := starts[m.base]
		for _, f := range m.files {
			if !ok || v.parts[m.at].ok {
				break
			}
			w := &udfVol{d: d, parts: make([]udfPart, len(v.parts))}
			for i := range w.parts {
				w.parts[i] = udfPart{start: start, ok: true}
			}
			if r, err := w.udfFile(0, f); err == nil && len(r.runs) > 0 {
				v.parts[m.at] = udfPart{runs: r.runs, ok: true}
			}
		}
	}
	fsd, err := v.block(int(le.Uint16(lvd[256:])), le.Uint32(lvd[252:]))
	if err != nil {
		return root, "", err
	}
	if udfTag(fsd) != 256 {
		return root, "", errUdf
	}
	root, err = v.udfFile(int(le.Uint16(fsd[408:])), le.Uint32(fsd[404:]))
	if err == nil && !root.dir {
		err = errUdf
	}
	d.udf = v
	return root, label, err
}

// udfList liest einen Ordner.
func (d *discImg) udfList(dir discRec) (out []discRec, err error) {
	le := binary.LittleEndian
	if dir.size > 64<<20 {
		return nil, errUdf
	}
	b := make([]byte, dir.size)
	if n, err := d.open(dir).ReadAt(b, 0); n < len(b) {
		return nil, err
	}
	for len(b) >= 38 && udfTag(b) == 257 && len(out) < udfMax {
		flags, name, use := b[18], int(b[19]), int(le.Uint16(b[36:]))
		n := (38 + use + name + 3) &^ 3
		if 38+use+name > len(b) {
			break
		}
		if flags&(4|8) == 0 { // nicht gelöscht, nicht „..“
			r, e := d.udf.udfFile(int(le.Uint16(b[28:])), le.Uint32(b[24:]))
			if e != nil {
				err = e
			}
			r.udf = true
			r.name = udfText(b[38+use : 38+use+name])
			r.hidden = flags&1 != 0
			r.dir = flags&2 != 0
			if r.name = strings.Map(func(c rune) rune {
				if c == '/' || c == '\\' || c < 32 {
					return '_'
				}
				return c
			}, r.name); r.name != "" && r.name != "." && r.name != ".." {
				out = append(out, r)
			}
		}
		b = b[min(n, len(b)):]
	}
	return out, err
}

func (d *discImg) udfRead(r discRec, p []byte, off int64) (n int, err error) {
	if off >= r.size {
		return 0, io.EOF
	}
	short := int64(len(p)) > r.size-off
	if short {
		p = p[:r.size-off]
	}
	if r.data != nil {
		n = copy(p, r.data[off:])
	}
	at := int64(0)
	for _, x := range r.runs {
		for n < len(p) && off+int64(n) >= at && off+int64(n) < at+x.n {
			in := off + int64(n) - at
			want := min(int64(len(p)-n), x.n-in)
			if x.hole {
				clear(p[n : n+int(want)])
				n += int(want)
				continue
			}
			skip := in % 2048
			sec := int(min((skip+want+2047)/2048, 64))
			b, _, err := d.sectors(x.lba+uint32(in/2048), sec)
			if err != nil {
				return n, err
			}
			k := copy(p[n:n+int(want)], b[min(skip, int64(len(b))):])
			if k == 0 {
				return n, io.ErrUnexpectedEOF
			}
			n += k
		}
		at += x.n
	}
	if n < len(p) { // die Liste der Stücke war zu kurz
		return n, io.ErrUnexpectedEOF
	}
	if short {
		return n, io.EOF
	}
	return n, nil
}
