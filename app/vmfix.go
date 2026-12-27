package app

import (
	"encoding/binary"
	"io"
	"time"
)

// Rettung für beschädigte virtuelle Festplatten: Fast jedes Format hebt eine Kopie
// seiner wichtigsten Angaben auf. Ist das Original hin, liest Medusa die Kopie. Das Image
// selbst bleibt dabei, wie es ist – eine „Reparatur“ darin könnte den Rest kosten.

// vmPatch legt beim Lesen b über die Stelle at.
type vmPatch struct {
	io.ReaderAt
	at int64
	b  []byte
}

func (x vmPatch) ReadAt(p []byte, off int64) (int, error) {
	n, err := x.ReaderAt.ReadAt(p, off)
	end := x.at + int64(len(x.b))
	if from := max(off, x.at); from < min(off+int64(len(p)), end) {
		k := copy(p[from-off:], x.b[from-x.at:])
		if got := int(from-off) + k; int64(n) >= from-off && got > n { // auch eine unlesbare Stelle
			if n = got; n == len(p) {
				err = nil
			}
		}
	}
	return n, err
}

// vmBackups: dieselbe Partition, aber mit den Kopien an der Stelle der Originale.
func vmBackups(r io.ReaderAt, size int64) (out []io.ReaderAt) {
	le := binary.LittleEndian
	b := make([]byte, 4096)
	if size > 1<<20 && readAll(r, b[:512], size-512) == nil && string(b[3:11]) == "NTFS    " { // letzter Sektor
		out = append(out, vmPatch{r, 0, append([]byte(nil), b[:512]...)})
	}
	if readAll(r, b[:512], 6*512) == nil && b[510] == 0x55 && b[511] == 0xAA && string(b[82:87]) == "FAT32" {
		out = append(out, vmPatch{r, 0, append([]byte(nil), b[:512]...)})
	}
	if readAll(r, b[:512], 12*512) == nil && string(b[3:11]) == "EXFAT   " {
		out = append(out, vmPatch{r, 0, append([]byte(nil), b[:512]...)})
	}
	for _, c := range []struct{ bs, block int64 }{{1024, 8193}, {2048, 16384}, {4096, 32768}} { // ext: in Gruppe 1
		s := make([]byte, 1024)
		if at := c.bs * c.block; at+c.bs > size || readAll(r, s, at) != nil || le.Uint16(s[56:]) != 0xEF53 || int64(1024)<<(le.Uint32(s[24:])&7) != c.bs {
			continue
		}
		blocks, per := int64(le.Uint32(s[4:]))|int64(le.Uint32(s[0x150:])&0xFFFF)<<32, int64(le.Uint32(s[32:]))
		desc := int64(32)
		if le.Uint32(s[96:])&extIn64 != 0 {
			desc = max(int64(le.Uint16(s[0xFE:])), 32)
		} else {
			blocks &= 1<<32 - 1
		}
		if per <= 0 || desc > 1024 || (blocks/per+1)*desc > 64<<20 {
			continue
		}
		// Hinter dem Kopf steht die Liste der Gruppen, auch davon gibt es die Kopie.
		groups := make([]byte, (blocks/per+1)*desc)
		if readAll(r, groups, (c.block+1)*c.bs) == nil {
			out = append(out, vmPatch{vmPatch{r, 1024, s}, (1024/c.bs + 1) * c.bs, groups})
		}
	}
	return out
}

// vmTableOld: Die Aufteilung (GPT) steht am Ende der Platte noch einmal.
func vmTableOld(d *vmDisk, r io.ReaderAt) []lxSlice {
	for _, ss := range []int64{d.sector, 512, 4096} {
		h := make([]byte, 512)
		if readAll(r, h, d.size-ss) != nil || string(h[:8]) != "EFI PART" {
			continue
		}
		first := make([]byte, 512)
		first[450], first[510], first[511] = 0xEE, 0x55, 0xAA
		if l := lxTable(lxDisk{size: d.size, sector: d.sector, dev: vmPatch{vmPatch{r, 0, first}, ss, h}}); len(l) > 0 {
			return l
		}
	}
	return nil
}

const vmSeekFor = 5 * time.Second // auch auf einer langsamen Platte nicht länger

// vmSeek: Von der Aufteilung ist nichts übrig. Partitionen beginnen seit Jahren auf
// vollen Megabyte, früher auf Sektor 63, also steht dort auch jeweils ein Dateisystem.
func vmSeek(d *vmDisk, r io.ReaderAt, add func(no int, off, size int64) int64) {
	end := time.Now().Add(vmSeekFor)
	no := 1
	for at := int64(63 * 512); at < d.size && time.Now().Before(end); {
		if n := vmLength(d, at); n > 0 {
			if used := add(no, at, min(n, d.size-at)); used > 0 {
				at = (at + used + 1<<20 - 1) >> 20 << 20
				no++
				continue
			}
		}
		at = at>>20<<20 + 1<<20
	}
}

// vmLength: Beginnt hier ein Dateisystem, wie groß sagt es selbst zu sein? 0 = nein.
func vmLength(d *vmDisk, at int64) int64 {
	b := make([]byte, 2048)
	if n, _ := d.ReadAt(b, at); n < len(b) {
		return 0
	}
	le := binary.LittleEndian
	n := int64(0)
	switch {
	case string(b[3:11]) == "NTFS    ":
		n = (int64(le.Uint64(b[40:])) + 1) * int64(le.Uint16(b[11:]))
	case string(b[3:11]) == "EXFAT   ":
		n = int64(le.Uint64(b[72:])) << (b[108] & 15)
	case le.Uint16(b[1024+56:]) == 0xEF53 && le.Uint16(b[1024+0x5A:]) == 0: // sonst nur eine Kopie
		n = int64(le.Uint32(b[1024+4:])) << (10 + le.Uint32(b[1024+24:])&7)
	case b[510] == 0x55 && b[511] == 0xAA && (string(b[82:87]) == "FAT32" || string(b[54:57]) == "FAT"):
		if n = int64(le.Uint16(b[19:])); n == 0 {
			n = int64(le.Uint32(b[32:]))
		}
		n *= int64(le.Uint16(b[11:]))
	default:
		return 0
	}
	if n <= 0 {
		return d.size - at
	}
	return n
}
