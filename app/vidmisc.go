package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

// AVI: Reihen von Stücken (Nummer, Art, Länge, Inhalt), am Ende ein Verzeichnis (idx1).
// Medusa geht die Stücke durch und schreibt Länge und Verzeichnis neu.

type aviStream struct {
	kind  string
	codec string
	unit  uint32 // Bytes je Tonstück, 0 = zählt nach Stücken
	n     uint32
	bytes int64
	at    int64 // hier steht strh im Ergebnis
	rate  float64
}

func aviChunk(b []byte, streams int) bool { // 00dc, 01wb ...
	if len(b) < 8 || b[0] < '0' || b[0] > '9' || b[1] < '0' || b[1] > '9' || int(b[0]-'0')*10+int(b[1]-'0') >= streams {
		return false
	}
	switch string(b[2:4]) {
	case "dc", "db", "wb", "tx", "sb", "pc":
		return true
	}
	return false
}

func (v *vidFix) avi() error {
	head, err := v.part(0, 4<<20)
	if err != nil {
		return err
	}
	i := bytes.Index(head, []byte("movi"))
	if i < 32 || string(head[i-8:i-4]) != "LIST" || string(head[12:16]) != "LIST" || string(head[20:24]) != "hdrl" {
		return errors.New("Der Kopf der AVI-Datei ist beschädigt, ohne ihn geht es nicht")
	}
	hl := 20 + int(le.Uint32(head[16:]))
	if hl > i-8 {
		hl = i - 8
	}
	hdr := slices.Clone(head[:hl])
	moviEnd := int64(i) + int64(le.Uint32(head[i-4:]))
	var st []*aviStream
	odml := false
	var walk func(from, to int)
	walk = func(from, to int) {
		for at := from; at+8 <= to; {
			n := int(le.Uint32(hdr[at+4:]))
			e := min(at+8+n, to)
			switch string(hdr[at : at+4]) {
			case "LIST":
				if at+12 <= e && string(hdr[at+8:at+12]) == "strl" {
					st = append(st, &aviStream{})
				}
				walk(at+12, e)
			case "strh":
				if len(st) > 0 && e-at >= 8+48 {
					b, s := hdr[at+8:], st[len(st)-1]
					s.kind, s.codec, s.unit, s.at = string(b[:4]), string(b[4:8]), le.Uint32(b[44:]), int64(at+8)
					s.rate = float64(le.Uint32(b[24:])) / float64(max(le.Uint32(b[20:]), 1))
				}
			case "strf":
				if len(st) > 0 && st[len(st)-1].kind == "vids" && e-at >= 8+20 {
					st[len(st)-1].codec = string(hdr[at+24 : at+28])
				}
			case "indx": // Verzeichnis der alten Datei
				copy(hdr[at:], "JUNK")
				odml = true
			}
			at = e + n&1
		}
	}
	walk(24, hl)
	if len(st) == 0 || st[0].at == 0 && len(st) == 1 {
		return errors.New("Der Kopf der AVI-Datei ist beschädigt, ohne ihn geht es nicht")
	}
	// Alte Angaben zu Schlüsselbildern, wenn das Verzeichnis noch da ist.
	hasIdx := odml
	if h, err := v.part(moviEnd+moviEnd&1, 8); err != nil {
		return err
	} else if len(h) == 8 && string(h[:4]) == "idx1" && moviEnd+8+int64(le.Uint32(h[4:])) <= v.size+1 {
		hasIdx = true
	}
	if le.Uint32(head[4:]) == 0 || int64(le.Uint32(head[4:]))+8 > v.size+1 {
		v.any = true
		if miss := int64(le.Uint32(head[4:])) + 8 - v.size; miss > 0 {
			v.note("Es fehlen %s.", human(miss))
		}
	}
	if !hasIdx {
		v.note("Das Verzeichnis zum Spulen fehlte und wurde neu gebaut.")
	}
	was := float64(0)
	for _, s := range st {
		if s.kind == "vids" && s.rate > 0 {
			was = float64(le.Uint32(hdr[s.at+32:])) / s.rate
		}
	}
	if err := v.write(hdr, []byte("LIST\x00\x00\x00\x00")); err != nil {
		return err
	}
	base := v.at
	if err := v.write([]byte("movi")); err != nil {
		return err
	}
	var idx []byte
	buf := make([]byte, 1<<20)
	valid := func(b []byte, at int64) bool {
		return aviChunk(b, len(st)) && int64(le.Uint32(b[4:])) <= min(v.size-at-8, 64<<20)
	}
	maxPic := uint32(0)
	for at := int64(i + 4); at+8 <= v.size; {
		h, err := v.part(at, 16)
		if err != nil {
			return err
		}
		if len(h) < 8 {
			break
		}
		n := int64(le.Uint32(h[4:]))
		switch id := string(h[:4]); {
		case id == "RIFF" || id == "LIST":
			at += 12
			continue
		case id == "idx1" || id == "JUNK" || id[:2] == "ix" || id == "indx":
			at += 8 + n + n&1
			continue
		}
		if !valid(h, at) {
			if aviChunk(h, len(st)) && at+8+n > v.size { // das angefangene letzte
				v.any = true
				if n < 64<<20 {
					break
				}
			}
			if allZero(h) && v.size-at < 4096 {
				break
			}
			next, err := v.find(at+1, v.size, 16, func(b []byte, p int64) bool {
				if len(b) < 16 || !valid(b, p) {
					return false
				}
				n := int64(le.Uint32(b[4:]))
				q, _ := v.part(p+8+n+n&1, 8)
				return n > 0 && (len(q) < 8 || valid(q, p+8+n+n&1) || string(q[:4]) == "idx1" || string(q[:4]) == "RIFF" || string(q[:2]) == "ix")
			})
			if err != nil {
				return err
			}
			if next < 0 {
				if v.size-at > 16 {
					v.note("Eine beschädigte Stelle fiel weg.")
				}
				break
			}
			v.note("Eine beschädigte Stelle fiel weg.")
			at = next
			continue
		}
		s := st[int(h[0]-'0')*10+int(h[1]-'0')]
		if v.at+n+int64(len(idx)) > math.MaxUint32-1<<20 {
			return errors.New("AVI-Dateien über 4 GB kann Medusa nicht reparieren")
		}
		if int64(len(buf)) < n+1 {
			buf = make([]byte, n+1)
		}
		b, err := v.read(buf[:n], at+8)
		if err != nil {
			return err
		}
		if n > 0 && allZero(b[:min(n, 256)]) && s.kind == "vids" {
			b, n = b[:0], 0 // leeres Stück: das vorige Bild bleibt stehen
			v.any = true
		}
		flag := uint32(0)
		if s.kind != "vids" || aviKey(s.codec, b, s.n) {
			flag = 0x10
		}
		idx = append(idx, h[:4]...)
		idx = le.AppendUint32(le.AppendUint32(le.AppendUint32(idx, flag), uint32(v.at-base)), uint32(n))
		s.n++
		s.bytes += n
		maxPic = max(maxPic, uint32(n))
		if err := v.write(h[:4], le.AppendUint32(nil, uint32(n)), b, make([]byte, n&1)); err != nil {
			return err
		}
		v.show(at)
		n = int64(le.Uint32(h[4:]))
		at += 8 + n + n&1
	}
	end := v.at
	if err := v.write([]byte("idx1"), le.AppendUint32(nil, uint32(len(idx))), idx); err != nil {
		return err
	}
	set := func(at int64, x uint32) { v.out.WriteAt(le.AppendUint32(nil, x), at) }
	set(4, uint32(v.at-8))
	set(base-4, uint32(end-base))
	for _, s := range st {
		if s.at == 0 {
			continue
		}
		n := s.n
		if s.unit > 0 && s.kind == "auds" {
			n = uint32(s.bytes / int64(s.unit))
		}
		set(s.at+32, n)
		if s.kind == "vids" {
			if s.n == 0 {
				return errors.New("Von den Bildern ist nichts übrig")
			}
			if s.rate > 0 {
				v.secs, v.of = float64(s.n)/s.rate, was
			}
			if string(hdr[24:28]) == "avih" {
				set(32+16, s.n)
				set(32+12, le.Uint32(hdr[32+12:])|0x10)
			}
			if k := bytes.Index(hdr, []byte("dmlh")); k > 0 && k+12 <= len(hdr) {
				set(int64(k+8), s.n)
			}
		}
	}
	return nil
}

// aviKey: Kommt der Player hier ohne die Bilder davor aus?
func aviKey(codec string, b []byte, n uint32) bool {
	switch c := string(bytes.ToUpper([]byte(codec))); c {
	case "XVID", "DIVX", "DX50", "FMP4", "MP4V", "3IV2", "M4S2", "MP4S":
		i := bytes.Index(b, []byte{0, 0, 1, 0xb6})
		return i >= 0 && i+4 < len(b) && b[i+4]>>6 == 0
	case "DIV3", "DIV4", "DIV5", "MP43", "MP42", "MPG4", "AP41":
		return len(b) > 0 && b[0]>>6 == 0
	case "H264", "X264", "AVC1", "DAVC":
		for i := 0; i+3 < len(b); i++ {
			if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
				if t := b[i+3] & 31; t == 5 {
					return true
				} else if t == 1 {
					return false
				}
			}
		}
		return false
	case "MJPG", "DVSD", "DV25", "DVHD", "DVCS", "HFYU", "FFV1", "YUY2", "UYVY", "\x00\x00\x00\x00", "AVRN", "JPEG", "MJPA", "MAGY", "ULRG":
		return true
	}
	return n == 0
}

// TS und M2TS: lauter gleich große Pakete, jedes fängt mit 0x47 an.

func tsGrid(b []byte) (size, at int) {
	for _, n := range []int{188, 192} {
		o := n - 188
		for at := range min(n, len(b)) {
			k := 0
			for ; at+o+k*n < len(b) && b[at+o+k*n] == 0x47; k++ {
			}
			if k >= 5 && at+o+k*n >= len(b) {
				return n, at
			}
		}
	}
	return 0, 0
}

func (v *vidFix) ts() error {
	size, at := 0, int64(0)
	for ; at < min(v.size, 256<<20) && size == 0; at += 4096 {
		b, err := v.part(at, 4096)
		if err != nil {
			return err
		}
		if n, o := tsGrid(b); n > 0 {
			size, at = n, at+int64(o)
			break
		}
	}
	if size == 0 {
		return errors.New("Darin ist kein Video zu finden")
	}
	pre := size - 188
	if at > 0 {
		v.note("Am Anfang fielen %s Unbrauchbares weg.", human(at))
	}
	buf := make([]byte, size*8192)
	gone := int64(0)
	for at < v.size {
		b, err := v.read(buf, at)
		if err != nil {
			return err
		}
		n := 0
		for n+size <= len(b) && b[n+pre] == 0x47 && b[n+pre+1]&0x80 == 0 {
			n += size
		}
		if err := v.write(b[:n]); err != nil {
			return err
		}
		v.show(at)
		if at += int64(n); n == len(b) {
			continue
		}
		if v.size-at < int64(size) {
			gone += v.size - at
			break
		}
		next, err := v.find(at+1, v.size, pre+size*3+1, func(b []byte, _ int64) bool {
			return len(b) > pre+size*3 && b[pre] == 0x47 && b[pre+size] == 0x47 && b[pre+size*2] == 0x47 && b[pre+size*3] == 0x47
		})
		if err != nil {
			return err
		}
		if next < 0 {
			next = v.size
		}
		gone += next - at
		at = next
	}
	if gone > 0 {
		v.note("%s beschädigte Daten fielen weg.", human(gone))
	}
	if v.at == 0 {
		return errors.New("Darin ist kein Video zu finden")
	}
	return nil
}

// MKV und WEBM: Teile mit Kennung und Länge. Die Bilder stehen in „Clustern“ von einigen
// Sekunden, jeder für sich lesbar.

const (
	mkSegment = 0x18538067
	mkSeek    = 0x114D9B74
	mkInfo    = 0x1549A966
	mkTracks  = 0x1654AE6B
	mkCluster = 0x1F43B675
	mkCues    = 0x1C53BB6B
	mkAttach  = 0x1941A469
	mkChap    = 0x1043A770
	mkTags    = 0x1254C367
)

type mkElem struct {
	id   uint32
	head int64
	size int64 // -1 = unbekannt
}

func mkRead(b []byte) (e mkElem, ok bool) {
	if len(b) < 2 || b[0] < 0x10 {
		return e, false
	}
	n := 1
	for m := byte(0x80); b[0]&m == 0; m >>= 1 {
		n++
	}
	if len(b) < n+1 || b[n] == 0 {
		return e, false
	}
	for _, c := range b[:n] {
		e.id = e.id<<8 | uint32(c)
	}
	k := 1
	for m := byte(0x80); b[n]&m == 0; m >>= 1 {
		k++
	}
	if len(b) < n+k {
		return e, false
	}
	x := uint64(b[n]) & (1<<(8-k) - 1)
	for _, c := range b[n+1 : n+k] {
		x = x<<8 | uint64(c)
	}
	e.head, e.size = int64(n+k), int64(x)
	if x == 1<<(7*k)-1 {
		e.size = -1
	}
	return e, true
}

func mkID(id uint32) (b []byte) {
	for s := 24; s >= 0; s -= 8 {
		if c := byte(id >> s); c != 0 || len(b) > 0 {
			b = append(b, c)
		}
	}
	return b
}

func mkSize(n int64) []byte { return be.AppendUint64(nil, 1<<56|uint64(n)) }

func mkPut(id uint32, parts ...[]byte) []byte {
	b := slices.Concat(parts...)
	return slices.Concat(mkID(id), mkSize(int64(len(b))), b)
}

func mkNum(b []byte) (n uint64) {
	for _, c := range b[:min(len(b), 8)] {
		n = n<<8 | uint64(c)
	}
	return n
}

func mkEach(b []byte, f func(id uint32, body, raw []byte)) {
	for {
		e, ok := mkRead(b)
		if !ok || e.size < 0 || e.head+e.size > int64(len(b)) {
			return
		}
		f(e.id, b[e.head:e.head+e.size], b[:e.head+e.size])
		b = b[e.head+e.size:]
	}
}

func mkTop(id uint32) bool {
	switch id {
	case mkSeek, mkInfo, mkTracks, mkCluster, mkCues, mkAttach, mkChap, mkTags, mkSegment:
		return true
	}
	return false
}

func (v *vidFix) mkv() error {
	at := int64(0)
	next := func(at int64) (mkElem, bool, error) {
		b, err := v.part(at, 16)
		if err != nil {
			return mkElem{}, false, err
		}
		e, ok := mkRead(b)
		return e, ok, nil
	}
	e, ok, err := next(0)
	if err != nil {
		return err
	}
	if !ok || e.id != 0x1A45DFA3 || e.size > 4096 {
		return errors.New("Der Anfang fehlt, ohne ihn lassen sich die Bilder nicht lesen")
	}
	ebml, err := v.part(0, int(e.head+e.size))
	if err != nil {
		return err
	}
	at = e.head + e.size
	if e, ok, err = next(at); err != nil {
		return err
	}
	if !ok || e.id != mkSegment {
		return errors.New("Der Anfang ist beschädigt, ohne ihn lassen sich die Bilder nicht lesen")
	}
	if e.size > 0 && at+e.head+e.size > v.size {
		v.note("Es fehlen %s.", human(at+e.head+e.size-v.size))
	}
	at += e.head

	parts := map[uint32][]byte{} // Info, Tracks ...
	scale, was := 1e6, 0.0
	var durAt, segAt, seekAt int64
	video := uint64(1)
	started, hadCues := false, false
	var cues [][2]int64 // Zeit, Stelle
	first, last := int64(-1), int64(0)
	start := func() error {
		if parts[mkInfo] == nil || parts[mkTracks] == nil {
			return errors.New("Der Anfang ist beschädigt, ohne ihn lassen sich die Bilder nicht lesen")
		}
		started = true
		if err := v.write(ebml, mkID(mkSegment)); err != nil {
			return err
		}
		segAt = v.at
		seekAt = segAt + 8
		if err := v.write(mkSize(0), make([]byte, 100)); err != nil { // Platz für das Verzeichnis
			return err
		}
		var info []byte
		mkEach(parts[mkInfo], func(id uint32, body, raw []byte) {
			switch id {
			case 0x2AD7B1:
				scale = float64(max(mkNum(body), 1))
				info = append(info, raw...)
			case 0x4489:
				if len(body) == 4 {
					was = float64(math.Float32frombits(be.Uint32(body)))
				} else if len(body) == 8 {
					was = math.Float64frombits(be.Uint64(body))
				}
			case 0xBF, 0xEC:
			default:
				info = append(info, raw...)
			}
		})
		info = append(info, mkPut(0x4489, make([]byte, 8))...)
		info = mkPut(mkInfo, info)
		durAt = v.at + int64(len(info)) - 8
		mkEach(parts[mkTracks], func(id uint32, body, _ []byte) {
			var no, typ uint64
			mkEach(body, func(id uint32, b, _ []byte) {
				switch id {
				case 0xD7:
					no = mkNum(b)
				case 0x83:
					typ = mkNum(b)
				}
			})
			if typ == 1 {
				video = no
			}
		})
		return v.write(info, mkPut(mkTracks, parts[mkTracks]))
	}
	// cluster schreibt die heilen Blöcke ab at bis end (-1: bis etwas anderes kommt).
	cluster := func(at, end int64) (int64, error) {
		head := v.at
		n, key := 0, false
		clock := int64(-1)
		var e mkElem
		for {
			if end >= 0 && at >= end || at >= v.size {
				break
			}
			var ok bool
			var err error
			if e, ok, err = next(at); err != nil {
				return at, err
			}
			if ok && mkTop(e.id) && end < 0 {
				break
			}
			switch e.id {
			case 0xE7, 0xA3, 0xA0, 0xA7, 0xAB, 0xEC, 0xBF, 0x5854, 0xAF, 0xA4:
			default:
				ok = false
			}
			if !ok || e.size < 0 || e.size > 256<<20 || end >= 0 && at+e.head+e.size > end {
				v.any = true
				return at, v.mkClose(head, n)
			}
			if at+e.head+e.size > v.size {
				v.any = true
				at = v.size
				break
			}
			b, err := v.part(at, int(e.head+e.size))
			if err != nil {
				return at, err
			}
			body := b[e.head:]
			at += int64(len(b))
			block := body
			switch e.id {
			case 0xE7:
				clock = int64(mkNum(body))
				if err := v.write(mkID(mkCluster), mkSize(0), b); err != nil {
					return at, err
				}
				continue
			case 0xA0:
				block = nil
				key = true
				mkEach(body, func(id uint32, b, _ []byte) {
					switch id {
					case 0xA1:
						block = b
					case 0xFB:
						key = false
					}
				})
			case 0xA3:
				key = len(body) > 3 && body[min(3, len(body)-1)]&0x80 != 0
			default:
				continue
			}
			if clock < 0 { // ohne Zeit nicht brauchbar
				v.any = true
				continue
			}
			if len(block) < 5 || allZero(block[4:min(len(block), 2048)]) {
				v.any = true
				continue
			}
			t := clock + int64(int16(be.Uint16(block[1:])))
			if first < 0 {
				first = t
			}
			last = max(last, t)
			if key && uint64(block[0]&0x7f) == video && (len(cues) == 0 || cues[len(cues)-1][1] != head) {
				cues = append(cues, [2]int64{t, head})
			}
			n++
			if err := v.write(b); err != nil {
				return at, err
			}
		}
		return at, v.mkClose(head, n)
	}
	for at < v.size {
		v.show(at)
		e, ok, err := next(at)
		if err != nil {
			return err
		}
		stop := at + e.head + e.size
		switch {
		case ok && e.id == mkCluster:
			if !started {
				if err := start(); err != nil {
					return err
				}
			}
			end := stop
			if e.size < 0 {
				end = -1
				v.any = true
			}
			if at, err = cluster(at+e.head, end); err != nil {
				return err
			}
			continue
		case ok && e.size >= 0 && stop <= v.size && (mkTop(e.id) && e.id != mkSegment || e.id == 0xEC || e.id == 0xBF):
			if hadCues = hadCues || e.id == mkCues; e.size < 64<<20 && e.id != mkCues && e.id != mkSeek && e.id != 0xEC && e.id != 0xBF && parts[e.id] == nil {
				if parts[e.id], err = v.part(at+e.head, int(e.size)); err != nil {
					return err
				}
			}
			at = stop
			continue
		}
		v.any = true
		n, err := v.find(at+1, v.size, 16, func(b []byte, _ int64) bool {
			if len(b) < 16 || b[0] != 0x1F || b[1] != 0x43 || b[2] != 0xB6 || b[3] != 0x75 {
				return false
			}
			e, ok := mkRead(b)
			return ok && (b[e.head] == 0xE7 || b[e.head] == 0xBF || b[e.head] == 0xAB || b[e.head] == 0xA7 || b[e.head] == 0xEC)
		})
		if err != nil {
			return err
		}
		if n < 0 {
			break
		}
		v.note("Eine beschädigte Stelle fiel weg.")
		at = n
	}
	if !started || first < 0 {
		return errors.New("Von den Bildern ist nichts übrig")
	}
	if !hadCues {
		v.note("Das Verzeichnis zum Spulen fehlte und wurde neu gebaut.")
	}
	seg := segAt + 8
	var seek []byte
	add := func(id uint32, pos int64) {
		seek = append(seek, mkPut(0x4DBB, mkPut(0x53AB, mkID(id)), mkPut(0x53AC, be.AppendUint64(nil, uint64(pos-seg))))...)
	}
	add(mkInfo, seekAt+100)
	for _, id := range []uint32{mkChap, mkAttach, mkTags} {
		if parts[id] != nil {
			if err := v.write(mkPut(id, parts[id])); err != nil {
				return err
			}
		}
	}
	var cue []byte
	for _, c := range cues {
		cue = append(cue, mkPut(0xBB, mkPut(0xB3, be.AppendUint64(nil, uint64(max(c[0], 0)))),
			mkPut(0xB7, mkPut(0xF7, be.AppendUint64(nil, video)), mkPut(0xF1, be.AppendUint64(nil, uint64(c[1]-seg)))))...)
	}
	if len(cue) > 0 {
		add(mkCues, v.at)
		if err := v.write(mkPut(mkCues, cue)); err != nil {
			return err
		}
	}
	s := mkPut(mkSeek, seek)
	s = append(s, 0xEC, byte(0x80|100-len(s)-2)) // Rest als Leerraum
	v.secs, v.of = float64(last)*scale/1e9, was*scale/1e9
	for _, w := range []struct {
		b  []byte
		at int64
	}{{s, seekAt}, {mkSize(v.at - seg), segAt}, {binary.BigEndian.AppendUint64(nil, math.Float64bits(float64(last)+40e6/scale)), durAt}} {
		if _, err := v.out.WriteAt(w.b, w.at); err != nil {
			return err
		}
	}
	return nil
}

// mkClose trägt die Länge eines Clusters ein. Ein leerer verschwindet wieder.
func (v *vidFix) mkClose(head int64, n int) error {
	if n == 0 {
		v.at = head
		return v.out.Truncate(head)
	}
	_, err := v.out.WriteAt(mkSize(v.at-head-12), head+4)
	return err
}
