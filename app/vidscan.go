package app

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
)

// Fehlt „moov“ ganz (Kamera ausgegangen, Aufnahme abgebrochen), sucht Medusa die Bilder
// selbst: Bei H.264 und H.265 steht vor jedem Teilbild seine Länge. Wie die Bilder zu lesen
// sind, verrät ein heiles Video vom selben Gerät. AAC-Ton hat keine Längen, er entfällt.

type bitReader struct {
	b  []byte
	at int
}

// unesc nimmt die Schutzbytes aus einem NAL (00 00 03).
func unesc(b []byte) []byte {
	out := make([]byte, 0, len(b))
	z := 0
	for _, c := range b {
		if z >= 2 && c == 3 {
			z = 0
			continue
		}
		if z++; c != 0 {
			z = 0
		}
		out = append(out, c)
	}
	return out
}

func (r *bitReader) u(n int) (v uint32) {
	for range n {
		v <<= 1
		if i := r.at >> 3; i < len(r.b) {
			v |= uint32(r.b[i]>>(7-r.at&7)) & 1
		}
		r.at++
	}
	return v
}

func (r *bitReader) ue() uint32 {
	n := 0
	for r.u(1) == 0 {
		if n++; n > 31 || r.at > len(r.b)*8 {
			return math.MaxUint32
		}
	}
	return 1<<n - 1 + r.u(n)
}

func (r *bitReader) se() int {
	v := int(r.ue())
	if v&1 != 0 {
		return (v + 1) / 2
	}
	return -v / 2
}

type vidSPS struct {
	w, h       int
	planes     bool // Farben einzeln
	numBits    int
	pocType    uint32
	pocBits    int
	frameOnly  bool
	fps        float64
	prof       [3]byte
	extraBits  int  // H.265: aus dem PPS
	outputFlag bool //
}

func readSPS264(b []byte) *vidSPS {
	if len(b) < 5 {
		return nil
	}
	s := &vidSPS{prof: [3]byte(b[1:4])}
	r := &bitReader{b: unesc(b[4:])}
	r.ue()
	chroma := uint32(1)
	switch b[1] {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		if chroma = r.ue(); chroma == 3 {
			s.planes = r.u(1) == 1
		}
		r.ue()
		r.ue()
		r.u(1)
		if r.u(1) == 1 {
			for i := range map[bool]int{false: 8, true: 12}[chroma == 3] {
				if r.u(1) == 1 {
					last, next := 8, 8
					for range map[bool]int{true: 16, false: 64}[i < 6] {
						if next != 0 {
							next = (last + r.se() + 256) % 256
						}
						if next != 0 {
							last = next
						}
					}
				}
			}
		}
	}
	s.numBits = int(r.ue()) + 4
	switch s.pocType = r.ue(); s.pocType {
	case 0:
		s.pocBits = int(r.ue()) + 4
	case 1:
		r.u(1)
		r.se()
		r.se()
		for range min(r.ue(), 255) {
			r.se()
		}
	}
	r.ue()
	r.u(1)
	s.w, s.h = int(r.ue()+1)*16, int(r.ue()+1)*16
	if s.frameOnly = r.u(1) == 1; !s.frameOnly {
		s.h *= 2
		r.u(1)
	}
	r.u(1)
	if r.u(1) == 1 {
		x, y := 2, 2
		if chroma == 3 {
			x = 1
		}
		if chroma != 1 {
			y = 1
		}
		if !s.frameOnly {
			y *= 2
		}
		s.w -= x * int(r.ue()+r.ue())
		s.h -= y * int(r.ue()+r.ue())
	}
	if r.u(1) == 1 { // VUI
		if r.u(1) == 1 && r.u(8) == 255 {
			r.u(32)
		}
		if r.u(1) == 1 {
			r.u(1)
		}
		if r.u(1) == 1 {
			r.u(4)
			if r.u(1) == 1 {
				r.u(24)
			}
		}
		if r.u(1) == 1 {
			r.ue()
			r.ue()
		}
		if r.u(1) == 1 {
			tick, scale := r.u(32), r.u(32)
			if tick > 0 {
				s.fps = float64(scale) / float64(tick) / 2
			}
		}
	}
	if s.numBits > 16 || s.pocBits > 16 || s.w <= 0 || s.h <= 0 || s.w > 1<<14 || s.h > 1<<14 {
		return nil
	}
	return s
}

func readSPS265(sps, pps []byte) *vidSPS {
	if len(sps) < 16 || len(pps) < 3 {
		return nil
	}
	s := &vidSPS{frameOnly: true}
	r := &bitReader{b: unesc(sps[2:])}
	r.u(4)
	layers := int(r.u(3))
	r.u(1)
	r.at += 96 // Profil
	var sub [8][2]uint32
	for i := range layers {
		sub[i] = [2]uint32{r.u(1), r.u(1)}
	}
	if layers > 0 {
		r.at += 2 * (8 - layers)
	}
	for i := range layers {
		r.at += int(sub[i][0]*88 + sub[i][1]*8)
	}
	r.ue()
	if r.ue() == 3 {
		s.planes = r.u(1) == 1
	}
	s.w, s.h = int(r.ue()), int(r.ue())
	if r.u(1) == 1 {
		for range 4 {
			r.ue()
		}
	}
	r.ue()
	r.ue()
	s.pocBits = int(r.ue()) + 4
	p := &bitReader{b: unesc(pps[2:])}
	p.ue()
	p.ue()
	p.u(1)
	s.outputFlag = p.u(1) == 1
	s.extraBits = int(p.u(3))
	if s.pocBits > 16 {
		return nil
	}
	return s
}

// nalUnit ist das Wichtigste aus dem Kopf eines NAL.
type nalUnit struct {
	ok, pic, first, idr, sync bool
	param, start              bool // SPS, PPS, SEI ...: hier fängt ein neues Bild an
	num, poc                  uint32
	field, bottom             bool
}

func (s *vidSPS) nal264(b []byte) (n nalUnit) {
	if len(b) < 2 || b[0]&0x80 != 0 {
		return n
	}
	ref, typ := b[0]>>5&3, b[0]&31
	switch typ {
	case 6, 9:
		n.ok = ref == 0 && (typ == 6 && b[1] < 200 || typ == 9 && b[1]&31 == 16)
		n.start = true
		return n
	case 7, 8:
		n.ok, n.param, n.start = ref != 0 && (typ == 8 || s == nil || len(b) > 3 && b[1] == s.prof[0] && b[3] == s.prof[2]), true, true
		return n
	case 1, 5:
	default:
		return n
	}
	if s == nil || typ == 5 && ref == 0 {
		return n
	}
	r := &bitReader{b: unesc(b[1:])}
	mb, st, pps := r.ue(), r.ue(), r.ue()
	if mb > uint32(s.w*s.h/256+1) || st > 9 || pps > 3 || typ == 5 && st%5 != 2 && st%5 != 4 {
		return n
	}
	if s.planes {
		r.u(2)
	}
	n.num = r.u(s.numBits)
	if !s.frameOnly {
		if n.field = r.u(1) == 1; n.field {
			n.bottom = r.u(1) == 1
		}
	}
	if typ == 5 {
		if n.num != 0 || r.ue() > 65535 {
			return n
		}
	}
	if s.pocType == 0 {
		n.poc = r.u(s.pocBits)
	}
	n.ok, n.pic, n.first, n.idr = true, true, mb == 0, typ == 5
	n.sync = n.idr
	return n
}

func (s *vidSPS) nal265(b []byte) (n nalUnit) {
	if len(b) < 3 || b[0]&0x81 != 0 || b[1]&0xf8 != 0 || b[1]&7 == 0 {
		return n
	}
	typ := b[0] >> 1
	switch {
	case typ >= 32 && typ <= 35 || typ == 39:
		n.ok, n.param, n.start = true, typ < 35, true
		return n
	case typ == 40:
		n.ok = true
		return n
	case typ > 21 || typ > 9 && typ < 16:
		return n
	}
	r := &bitReader{b: unesc(b[2:])}
	n.first = r.u(1) == 1
	irap := typ >= 16
	if irap {
		r.u(1)
	}
	if r.ue() > 3 {
		return n
	}
	n.idr = typ == 19 || typ == 20
	if n.first {
		r.u(s.extraBits)
		if st := r.ue(); st > 2 || irap && st != 2 {
			return n
		}
		if s.outputFlag {
			r.u(1)
		}
		if s.planes {
			r.u(2)
		}
		if !n.idr {
			n.poc = r.u(s.pocBits)
		}
	}
	n.ok, n.pic, n.sync = true, true, irap
	return n
}

// refTracks liest ein heiles Video.
func refTracks(path string) (moov []byte, l []*mtrack, vid *mtrack, sps *vidSPS) {
	f, err := rdOpen(path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	v := &vidFix{src: f, size: st.Size(), stop: func() bool { return false }}
	at, _ := v.mp4Walk(true)
	for _, m := range at {
		if m.name == "moov" && !m.cut && m.size < 256<<20 {
			moov, _ = v.part(m.off+m.head, int(m.size-m.head))
		}
	}
	for _, m := range mboxes(moov) {
		if m.name != "trak" {
			continue
		}
		t := readTrack(m.body)
		if t == nil {
			continue
		}
		if l = append(l, t); vid != nil || t.kind != "vide" || t.nal == 0 {
			continue
		}
		e := mboxes(t.stsd[8:])
		if len(e) == 0 || len(e[0].body) < 78 {
			continue
		}
		if t.hevc {
			var s, p []byte
			c := mfind(e[0].body[78:], "hvcC")
			for n, c := int(c[22]), c[23:]; n > 0 && len(c) >= 5; n-- {
				typ, k := c[0]&63, int(be.Uint16(c[1:]))
				for c = c[3:]; k > 0 && len(c) >= 2; k-- {
					x := int(be.Uint16(c))
					if len(c) < 2+x {
						return
					}
					if typ == 33 && s == nil {
						s = c[2 : 2+x]
					} else if typ == 34 && p == nil {
						p = c[2 : 2+x]
					}
					c = c[2+x:]
				}
			}
			sps = readSPS265(s, p)
		} else if c := mfind(e[0].body[78:], "avcC"); len(c) > 8 && c[5]&31 > 0 {
			if n := int(be.Uint16(c[6:])); len(c) >= 8+n {
				sps = readSPS264(c[8 : 8+n])
			}
		}
		if sps != nil {
			vid = t
		}
	}
	return
}

// refInfo beschreibt ein Video, das als Vorbild taugt, sonst "".
func refInfo(path string) string {
	_, l, vid, sps := refTracks(path)
	if vid == nil || vid.n < 2 {
		return ""
	}
	name := map[bool]string{false: "H.264", true: "H.265"}[vid.hevc]
	if i := slices.IndexFunc(l, func(t *mtrack) bool { return t.kind == "soun" }); i >= 0 && l[i].den*l[i].num > 1 {
		name += " + PCM-Ton"
	}
	return strings.TrimSpace(name + " " + thousandsX(sps.w, sps.h))
}

func thousandsX(w, h int) string {
	return strings.ReplaceAll(thousands(int64(w))+"×"+thousands(int64(h)), ".", "")
}

// mp4Rebuild sucht die Bilder ohne Verzeichnis.
func (v *vidFix) mp4Rebuild(l []matom) (moov []byte, tracks []*mtrack, err error) {
	from := int64(-1)
	for _, m := range l {
		if m.name == "mdat" {
			from = m.off + m.head
			break
		}
	}
	if from < 0 {
		return nil, nil, errNeedRef
	}
	var vid *mtrack
	var sps *vidSPS
	if v.ref != "" && v.ref != "-" {
		moov, tracks, vid, sps = refTracks(v.ref)
		if vid == nil {
			return nil, nil, errNeedRef
		}
	} else {
		if moov, vid, sps, err = v.inband(from); err != nil {
			return nil, nil, err
		}
		tracks = []*mtrack{vid}
	}
	var pcm *mtrack // Ton ohne Umrechnung: jedes Byte zählt, er lässt sich mitnehmen
	if len(tracks) == 2 {
		for _, t := range tracks {
			if t.kind == "soun" && t.fix != 0 {
				pcm = t
			}
		}
	}
	audio := slices.ContainsFunc(tracks, func(t *mtrack) bool { return t.kind == "soun" })

	delta := uint32(1)
	if vid.n > 0 {
		sum := uint64(0)
		for _, d := range vid.durs {
			sum += uint64(d)
		}
		delta = uint32(max(sum/uint64(vid.n), 1))
	} else if sps.fps > 0 {
		delta = max(uint32(float64(vid.scale)/sps.fps+0.5), 1)
	}

	nal := func(b []byte) nalUnit {
		if vid.hevc {
			return sps.nal265(b)
		}
		return sps.nal264(b)
	}
	buf, at0 := make([]byte, 0, 1<<20), int64(0) // Fenster in die Datei
	peek := func(at int64, n int) ([]byte, error) {
		if at < at0 || at+int64(n) > at0+int64(len(buf)) {
			b, err := v.read(buf[:cap(buf)], at)
			if err != nil {
				return nil, err
			}
			buf, at0 = b, at
		}
		b := buf[min(at-at0, int64(len(buf))):]
		return b[:min(n, len(b))], nil
	}
	length := func(b []byte) int64 {
		n := int64(0)
		for _, c := range b[:vid.nal] {
			n = n<<8 | int64(c)
		}
		return n
	}
	look := func(at int64) (n int64, u nalUnit, err error) {
		b, err := peek(at, 64)
		if err != nil || len(b) < vid.nal+4 {
			return 0, u, err
		}
		if n = length(b); n < 3 || n > 24<<20 || at+n > v.size {
			return 0, u, nil
		}
		b = b[vid.nal:]
		return n + int64(vid.nal), nal(b[:min(int64(len(b)), n)]), nil
	}

	type pic struct {
		poc int
		idr bool
	}
	var pics []pic
	vid.sizes, vid.sync, vid.cts, vid.durs, vid.chunks, vid.n = nil, nil, nil, nil, nil, 0
	if pcm != nil {
		pcm.chunks, pcm.n = nil, 0
	}
	desc := uint32(1)
	var prev nalUnit
	hasPic, high, lastPoc := false, 0, 0
	add := func(at, n int64, u nalUnit) {
		k := len(vid.chunks) - 1
		joined := k >= 0 && vid.chunks[k].off+vid.span64(vid.chunks[k]) == at
		same := joined && len(vid.sizes) > 0 && (!hasPic || !u.start && (!u.pic || !u.first || u.field && prev.field && u.bottom != prev.bottom && u.num == prev.num))
		if !same {
			if !joined {
				vid.chunks = append(vid.chunks, mchunk{len(vid.sizes), 0, at, desc})
				k++
			}
			vid.chunks[k].n++
			vid.sizes, vid.sync = append(vid.sizes, 0), append(vid.sync, false)
			pics = append(pics, pic{})
			hasPic = false
		}
		i := len(vid.sizes) - 1
		vid.sizes[i] += uint32(n)
		if u.pic && !hasPic {
			hasPic, vid.sync[i] = true, u.sync
			if u.idr {
				high, lastPoc = 0, 0
			}
			if sps.pocBits > 0 {
				full := 1 << sps.pocBits
				p := int(u.poc)
				if p < lastPoc && lastPoc-p >= full/2 {
					high += full
				} else if p > lastPoc && p-lastPoc > full/2 {
					high -= full
				}
				lastPoc, pics[i] = p, pic{high + p, u.idr}
			}
		}
		if u.pic {
			prev = u
		}
	}
	follows := func(u nalUnit) bool { // passt die Bildnummer zur vorigen?
		if vid.hevc || !u.pic || !prev.ok || u.idr {
			return true
		}
		m := uint32(1)<<sps.numBits - 1
		return (u.num-prev.num)&m <= 2
	}
	for at := from; at < v.size; {
		if v.stop() {
			return nil, nil, errCancelled
		}
		v.show(at)
		n, u, err := look(at)
		if err != nil {
			return nil, nil, err
		}
		if n > 0 && u.ok && follows(u) {
			add(at, n, u)
			at += n
			continue
		}
		// Kein Bild: Ton oder eine kaputte Stelle. Weitersuchen.
		next, err := v.find(at+1, v.size, 64, func(b []byte, p int64) bool {
			if len(b) < 32 || b[0] != 0 {
				return false
			}
			n := length(b)
			if n < 3 || n > 24<<20 || p+n+int64(vid.nal) > v.size {
				return false
			}
			b = b[vid.nal:]
			u := nal(b[:min(int64(len(b)), n)])
			if !u.ok || u.pic && !u.first && !prev.ok {
				return false
			}
			// Zur Sicherheit: Danach muss es weitergehen, oder die Bildnummer passt genau.
			q, w, _ := look(p + n + int64(vid.nal))
			if q > 0 && w.ok {
				return true
			}
			return u.pic && u.first && n > 16 && follows(u) && (vid.hevc || prev.ok || u.idr)
		})
		if err != nil {
			return nil, nil, err
		}
		if next < 0 {
			next = v.size
		}
		if pcm != nil && len(vid.sizes) > 0 {
			// Mehr Ton als Bild kann es nicht sein, dann ist es etwas anderes.
			most := int((float64(len(vid.sizes))*float64(delta)/float64(vid.scale)+1)*float64(pcm.scale)) - pcm.n
			if k := min(int((next-at)*pcm.den/pcm.num), most); k > 0 {
				pcm.chunks = append(pcm.chunks, mchunk{pcm.n, k, at, desc})
				pcm.n += k
			}
		}
		if len(vid.sizes) == 0 && next-from > 256<<20 {
			break
		}
		at = next
	}
	vid.n = len(vid.sizes)
	if vid.n < 2 || !slices.Contains(vid.sync, true) {
		return nil, nil, errNeedRef
	}
	// Reihenfolge der Anzeige: Bei B-Bildern kommt sie nicht mit der Reihenfolge der Datei überein.
	order := make([]int, 0, vid.n)
	rank := make([]int, vid.n)
	delay := 0
	for i := 0; i < vid.n; {
		e := i + 1
		for e < vid.n && !pics[e].idr {
			e++
		}
		order = order[:0]
		for k := i; k < e; k++ {
			order = append(order, k)
		}
		slices.SortStableFunc(order, func(a, b int) int { return pics[a].poc - pics[b].poc })
		for r, k := range order {
			rank[k] = i + r
			delay = max(delay, k-rank[k])
		}
		i = e
	}
	vid.durs = slices.Repeat([]uint32{delta}, vid.n)
	if sps.pocBits > 0 && delay > 0 && delay <= 16 {
		vid.cts = make([]uint32, vid.n)
		for i := range vid.cts {
			vid.cts[i] = uint32(rank[i]-i+delay) * delta
		}
	}
	vid.edits(uint64(delay)*uint64(delta), vid.cts != nil)
	tracks = []*mtrack{vid}
	if pcm != nil && pcm.n > 0 {
		pcm.edits(0, false)
		tracks = append(tracks, pcm)
	} else if audio {
		v.note("Der Ton war ohne Verzeichnis nicht zu retten.")
	}
	if v.ref != "" && v.ref != "-" {
		v.note("Das Inhaltsverzeichnis wurde neu gebaut, Vorbild war %s.", shorten(filepath.Base(v.ref), 40))
	} else {
		v.note("Das Inhaltsverzeichnis wurde neu gebaut.")
	}
	return moov, tracks, nil
}

func (t *mtrack) span64(c mchunk) (n int64) {
	// Die Stücke wachsen nur hinten, der letzte Wert genügt meistens; die Länge merken.
	if t.fix != 0 {
		return t.span(c.n)
	}
	if t.lastFirst != c.first || t.lastN > c.n {
		t.lastFirst, t.lastN, t.lastSum = c.first, 0, 0
	}
	// Das letzte Bild kann noch wachsen, es zählt immer neu.
	for ; t.lastN < c.n-1; t.lastN++ {
		t.lastSum += int64(t.sizes[c.first+t.lastN])
	}
	if c.n > 0 {
		return t.lastSum + int64(t.sizes[c.first+c.n-1])
	}
	return 0
}

// edits ersetzt die Schnittliste des Vorbilds.
func (t *mtrack) edits(start uint64, need bool) {
	var out []byte
	for _, m := range mboxes(t.raw) {
		if m.name != "edts" && m.name != "tref" && m.name != "udta" {
			out = append(out, m.raw...)
		}
	}
	if need {
		out = append(out, mput("edts", mput("elst", u32s(0, 1, 0, uint32(start), 1<<16)))...)
	}
	t.raw = out
}

// inband: Manche Geräte schreiben die Formatbeschreibung (SPS, PPS) auch zwischen die Bilder.
// Dann geht es bei H.264 ohne Vorbild.
func (v *vidFix) inband(from int64) (moov []byte, t *mtrack, sps *vidSPS, err error) {
	var s, p []byte
	_, err = v.find(from, min(v.size, from+64<<20), 512, func(b []byte, at int64) bool {
		if len(b) < 16 || b[0] != 0 || b[1] != 0 {
			return false
		}
		n := int(be.Uint32(b))
		if n < 4 || n+4 > len(b) {
			return false
		}
		if s == nil {
			if b[4]&0x9f == 7 && b[4]&0x60 != 0 && n > 7 && b[6]&3 == 0 && slices.Contains([]byte{66, 77, 88, 100, 110, 122, 244}, b[5]) {
				if x := readSPS264(b[4 : 4+n]); x != nil && n+8 < len(b) && b[n+4] == 0 && b[n+8]&0x9f == 8 {
					s, sps = slices.Clone(b[4:4+n]), x
				}
			}
			return false
		}
		if b[4]&0x9f == 8 {
			p = slices.Clone(b[4 : 4+n])
		}
		return p != nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if p == nil {
		return nil, nil, nil, errNeedRef
	}
	if sps.fps < 1 || sps.fps > 480 {
		sps.fps = 25
		v.note("Die Bildrate stand nirgends, angenommen sind 25 Bilder je Sekunde.")
	}
	avcc := slices.Concat([]byte{1, s[1], s[2], s[3], 0xff, 0xe1, byte(len(s) >> 8), byte(len(s))}, s, []byte{1, byte(len(p) >> 8), byte(len(p))}, p)
	entry := make([]byte, 78)
	entry[7] = 1
	be.PutUint16(entry[24:], uint16(sps.w))
	be.PutUint16(entry[26:], uint16(sps.h))
	be.PutUint32(entry[28:], 72<<16)
	be.PutUint32(entry[32:], 72<<16)
	entry[41], entry[75], entry[76], entry[77] = 1, 24, 0xff, 0xff
	matrix := u32s(1<<16, 0, 0, 0, 1<<16, 0, 0, 0, 1<<30)
	tkhd := slices.Concat(u32s(7, 0, 0, 1, 0, 0, 0, 0, 0, 0), matrix, u32s(uint32(sps.w)<<16, uint32(sps.h)<<16))
	stsd := slices.Concat(u32s(0, 1), mput("avc1", entry, mput("avcC", avcc)))
	minf := mput("minf", mput("vmhd", u32s(1, 0, 0)), mput("dinf", mput("dref", u32s(0, 1), mput("url ", u32s(1)))), mput("stbl", mput("stsd", stsd)))
	hdlr := mput("hdlr", u32s(0, 0), []byte("vide"), u32s(0, 0, 0), []byte("Video\x00"))
	raw := slices.Concat(mput("tkhd", tkhd), mput("mdia", mput("mdhd", u32s(0, 0, 0, 90000, 0, 0x55c40000)), hdlr, minf))
	mvhd := slices.Concat(u32s(0, 0, 0, 1000, 0, 1<<16, 1<<24, 0, 0), matrix, u32s(0, 0, 0, 0, 0, 0, 2))
	return mput("mvhd", mvhd), readTrack(raw), sps, nil
}
