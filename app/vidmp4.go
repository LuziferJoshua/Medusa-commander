package app

import (
	"errors"
	"math"
	"slices"
	"strings"
)

// MP4, MOV und 3GP. Die Datei besteht aus Teilen (Länge, Name, Inhalt). „mdat“ enthält Bild
// und Ton, „moov“ sagt, wo jedes Bild liegt. Medusa liest „moov“, prüft jedes Bild und
// schreibt ein neues, das nur nennt, was wirklich da ist.

func mp4Atom(s string) bool {
	switch s {
	case "ftyp", "moov", "mdat", "free", "skip", "wide", "uuid", "moof", "sidx", "styp", "mfra", "udta", "meta", "pnot", "emsg", "pdin", "ssix", "prft":
		return true
	}
	return false
}

type mbox struct {
	name string
	raw  []byte // mit Kopf
	body []byte
}

func mboxes(b []byte) (l []mbox) {
	for len(b) >= 8 {
		n, h := int64(be.Uint32(b)), int64(8)
		if n == 1 && len(b) >= 16 {
			n, h = int64(be.Uint64(b[8:])), 16
		} else if n == 0 {
			n = int64(len(b))
		}
		if n < h || n > int64(len(b)) {
			break
		}
		l = append(l, mbox{string(b[4:8]), b[:n:n], b[h:n:n]})
		b = b[n:]
	}
	return l
}

func mfind(b []byte, path ...string) []byte {
	for _, name := range path {
		i := slices.IndexFunc(mboxes(b), func(m mbox) bool { return m.name == name })
		if i < 0 {
			return nil
		}
		b = mboxes(b)[i].body
	}
	return b
}

func mput(name string, parts ...[]byte) []byte {
	b := append(make([]byte, 4), name...)
	for _, p := range parts {
		b = append(b, p...)
	}
	be.PutUint32(b, uint32(len(b)))
	return b
}

func u32s(v ...uint32) (b []byte) {
	for _, x := range v {
		b = be.AppendUint32(b, x)
	}
	return b
}

// mchunk: n Bilder (oder Tonstücke) am Stück ab off.
type mchunk struct {
	first, n int
	off      int64
	desc     uint32
}

type mtrack struct {
	raw       []byte // der alte trak ohne Kopf
	kind      string // vide, soun ...
	scale     uint32
	stsd      []byte
	n         int
	fix       uint32   // alle gleich groß, steht so in stsz
	num, den  int64    // dann belegen den Stücke num Byte
	sizes     []uint32 // sonst
	durs, cts []uint32
	sync      []bool
	rate      uint32 // Dauer eines Stücks bei fester Größe
	chunks    []mchunk
	nal       int  // Länge der Längenangabe, 0 = kein H.264/H.265
	hevc      bool //
	locked    bool // kopiergeschützt
	strict    bool // nal lässt sich hier prüfen
	keep      []bool
	out       []mchunk
	signed    bool // cts mit Vorzeichen
	lastFirst int  // Zwischenstand für span64
	lastN     int
	lastSum   int64
}

// span: so viele Bytes belegen n Stücke fester Größe.
func (t *mtrack) span(n int) int64 { return int64(n) * t.num / t.den }

func readTrack(raw []byte) *mtrack {
	t := &mtrack{raw: raw, num: 1, den: 1}
	if h := mfind(raw, "mdia", "hdlr"); len(h) >= 12 {
		t.kind = string(h[8:12])
	}
	h := mfind(raw, "mdia", "mdhd")
	if len(h) < 20 {
		return nil
	}
	if t.scale = be.Uint32(h[12:]); h[0] == 1 && len(h) >= 32 {
		t.scale = be.Uint32(h[20:])
	}
	stbl := mfind(raw, "mdia", "minf", "stbl")
	t.stsd = mfind(stbl, "stsd")
	if t.scale == 0 || len(t.stsd) < 16 {
		return nil
	}
	if e := mboxes(t.stsd[8:]); len(e) > 0 {
		t.entry(e[0])
		t.locked = strings.HasPrefix(e[0].name, "enc") || e[0].name == "drmi" || e[0].name == "drms"
	}
	sz := mfind(stbl, "stsz")
	if len(sz) < 12 {
		return t
	}
	t.fix, t.n = be.Uint32(sz[4:]), int(be.Uint32(sz[8:]))
	if t.fix == 0 {
		t.n = min(t.n, (len(sz)-12)/4)
		t.sizes = make([]uint32, t.n)
		for i := range t.sizes {
			t.sizes[i] = be.Uint32(sz[12+4*i:])
		}
	} else if t.num == 1 && t.den == 1 {
		t.num = int64(t.fix)
	}
	var offs []int64
	if co := mfind(stbl, "stco"); len(co) >= 8 {
		for co = co[8:]; len(co) >= 4; co = co[4:] {
			offs = append(offs, int64(be.Uint32(co)))
		}
	} else if co := mfind(stbl, "co64"); len(co) >= 8 {
		for co = co[8:]; len(co) >= 8; co = co[8:] {
			offs = append(offs, int64(be.Uint64(co)))
		}
	}
	sc := mfind(stbl, "stsc")
	if len(sc) < 20 {
		return t
	}
	sc = sc[8:]
	at := 0
	for i, off := range offs {
		for len(sc) >= 24 && int(be.Uint32(sc[12:])) <= i+1 {
			sc = sc[12:]
		}
		n := min(int(be.Uint32(sc[4:])), t.n-at)
		if n <= 0 {
			break
		}
		t.chunks = append(t.chunks, mchunk{at, n, off, be.Uint32(sc[8:])})
		at += n
	}
	t.n = at
	tts := mfind(stbl, "stts")
	if t.fix != 0 {
		if len(tts) >= 16 {
			t.rate = be.Uint32(tts[12:])
		}
		return t
	}
	runs := func(b []byte) []uint32 {
		if len(b) < 16 {
			return nil
		}
		l := make([]uint32, 0, t.n)
		for b = b[8:]; len(b) >= 8; b = b[8:] {
			for range min(int(be.Uint32(b)), t.n-len(l)) {
				l = append(l, be.Uint32(b[4:]))
			}
		}
		for len(l) < t.n && len(l) > 0 {
			l = append(l, l[len(l)-1])
		}
		return l
	}
	if t.durs = runs(tts); t.durs == nil {
		t.durs = make([]uint32, t.n)
	}
	t.cts = runs(mfind(stbl, "ctts"))
	if ss := mfind(stbl, "stss"); len(ss) >= 8 {
		t.sync = make([]bool, t.n)
		for ss = ss[8:]; len(ss) >= 4; ss = ss[4:] {
			if i := int(be.Uint32(ss)) - 1; i >= 0 && i < t.n {
				t.sync[i] = true
			}
		}
	}
	return t
}

// entry liest aus der Formatbeschreibung, was zum Prüfen nötig ist.
func (t *mtrack) entry(e mbox) {
	switch e.name {
	case "avc1", "avc3", "hvc1", "hev1", "dvh1", "dvhe", "dva1":
		if len(e.body) < 78 {
			return
		}
		if c := mfind(e.body[78:], "avcC"); len(c) > 6 {
			t.nal = int(c[4]&3) + 1
		} else if c := mfind(e.body[78:], "hvcC"); len(c) > 22 {
			t.nal, t.hevc = int(c[21]&3)+1, true
		}
	case "sowt", "twos", "raw ", "ulaw", "alaw", "lpcm", "in24", "in32", "fl32", "fl64", "ima4", "ipcm", "fpcm", "NONE":
		if len(e.body) < 28 {
			return
		}
		ver, ch, bits := be.Uint16(e.body[8:]), int64(be.Uint16(e.body[16:])), int64(be.Uint16(e.body[18:]))
		switch {
		case ver == 1 && len(e.body) >= 44:
			t.den, t.num = max(int64(be.Uint32(e.body[28:])), 1), max(int64(be.Uint32(e.body[36:])), 1)
		case ver == 2 && len(e.body) >= 64:
			t.num = max(int64(be.Uint32(e.body[56:])), 1)
		case e.name == "ulaw" || e.name == "alaw":
			t.num = max(ch, 1)
		default:
			t.num = max(ch*bits/8, 1)
		}
	}
}

type matom struct {
	name      string
	off, size int64 // mit Kopf
	head      int64
	cut       bool  // geht über das Ende hinaus
	want      int64 // so lang sollte es sein
}

// mp4Walk liest die oberste Ebene. Nach einer kaputten Stelle sucht es den nächsten Teil.
func (v *vidFix) mp4Walk(quick bool) (l []matom, err error) {
	for at := int64(0); at < v.size; {
		h, err := v.part(at, 16)
		if err != nil {
			return nil, err
		}
		if len(h) < 8 {
			break
		}
		m := matom{name: string(h[4:8]), off: at, size: int64(be.Uint32(h)), head: 8}
		if m.size == 1 && len(h) == 16 {
			m.size, m.head = int64(be.Uint64(h[8:])), 16
		} else if m.size == 0 && mp4Atom(m.name) {
			m.size = v.size - at
			if m.name == "mdat" { // „bis zum Ende“ schreiben Kameras vorläufig hinein
				v.any = v.any || !quick
			}
		}
		if mp4Atom(m.name) && m.size >= m.head {
			if m.cut = m.size > v.size-at; m.cut {
				m.want = m.size
			}
			l = append(l, m)
			if !m.cut {
				at += m.size
				continue
			}
		}
		if quick {
			return l, nil
		}
		// Kaputt, oder die Länge stimmt nicht: weitersuchen.
		from := at + 8
		if k := len(l) - 1; k >= 0 && l[k].name == "mdat" && !l[k].cut { // fehlt etwas, liegt der nächste Teil weiter vorn
			from = max(l[k].off+l[k].head, at-64<<20)
		}
		next, err := v.find(from, v.size, 16, func(b []byte, p int64) bool {
			if len(b) < 16 || b[4] != 'm' || b[5] != 'o' && b[5] != 'd' {
				return false
			}
			n := int64(be.Uint32(b))
			switch string(b[4:8]) {
			case "moov":
				return n > 100 && p+n <= v.size && string(b[12:16]) == "mvhd"
			case "moof":
				return n > 16 && p+n <= v.size && string(b[12:16]) == "mfhd"
			}
			return false
		})
		if err != nil {
			return nil, err
		}
		if next < 0 {
			v.any = v.any || v.size-at > 4096
			break
		}
		if k := len(l) - 1; k >= 0 && (l[k].cut || l[k].name == "mdat") {
			if l[k].want == 0 {
				l[k].want = l[k].size
			}
			l[k].size, l[k].cut = next-l[k].off, false
		}
		v.any = true
		at = next
	}
	return l, nil
}

func (v *vidFix) mp4() error {
	l, err := v.mp4Walk(false)
	if err != nil {
		return err
	}
	ftyp := mput("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41"))
	var moov []byte
	frag := false
	for i, m := range l {
		switch {
		case m.cut:
			if i > 0 || m.name == "mdat" {
				v.note("Es fehlen %s.", human(m.off+m.size-v.size))
			}
		case m.name == "ftyp" && m.size < 4096:
			if ftyp, err = v.part(m.off, int(m.size)); err != nil {
				return err
			}
		case m.name == "moov" && m.size < 512<<20 && moov == nil:
			if moov, err = v.part(m.off+m.head, int(m.size-m.head)); err != nil {
				return err
			}
		case m.name == "moof":
			frag = true
		}
	}
	if err := v.write(ftyp); err != nil {
		return err
	}
	var tracks []*mtrack
	for _, m := range mboxes(moov) {
		if m.name == "trak" {
			if t := readTrack(m.body); t != nil {
				tracks = append(tracks, t)
			}
		}
	}
	if frag {
		if len(tracks) == 0 {
			return errors.New("Der Anfang fehlt, ohne ihn lassen sich die Bilder nicht lesen")
		}
		return v.mp4Frags(l, moov, tracks)
	}
	if len(tracks) == 0 {
		if moov, tracks, err = v.mp4Rebuild(l); err != nil {
			return err
		}
	} else if err := v.slip(l, tracks); err != nil {
		return err
	}
	return v.mp4Copy(moov, tracks)
}

// good prüft ein Bild oder Tonstück.
func (t *mtrack) good(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	if t.strict && !t.nalOK(b) {
		return false
	}
	return b[0] != 0 || !allZero(b[:min(len(b), 4096)])
}

func (t *mtrack) nalOK(b []byte) bool {
	for len(b) > t.nal {
		n := 0
		for _, c := range b[:t.nal] {
			n = n<<8 | int(c)
		}
		if n == 0 || n > len(b)-t.nal {
			return false
		}
		b = b[t.nal+n:]
	}
	return len(b) == 0
}

// probe sieht sich verteilt einige Bilder an: Lässt sich ihr Aufbau hier überhaupt prüfen?
func (v *vidFix) probe(t *mtrack) error {
	if t.nal == 0 || t.fix != 0 {
		return nil
	}
	ok, all := 0, 0
	for i := range min(40, len(t.chunks)) {
		c := t.chunks[i*len(t.chunks)/min(40, len(t.chunks))]
		n := int(t.sizes[c.first])
		if n == 0 || n > 32<<20 || c.off+int64(n) > v.size {
			continue
		}
		b, err := v.part(c.off, n)
		if err != nil {
			return err
		}
		if !allZero(b[:min(len(b), 64)]) {
			if all++; t.nalOK(b) {
				ok++
			}
		}
	}
	t.strict = all > 0 && ok*2 >= all
	return nil
}

type mpiece struct {
	t *mtrack
	mchunk
	bytes int64
}

func (v *vidFix) mp4Copy(moov []byte, tracks []*mtrack) error {
	var l []mpiece
	total := int64(0)
	for _, t := range tracks {
		if t.locked {
			return errors.New("Das Video ist kopiergeschützt")
		}
		if err := v.probe(t); err != nil {
			return err
		}
		if t.fix == 0 {
			t.keep = make([]bool, t.n)
		}
		for _, c := range t.chunks {
			for c.n > 0 { // in Stücke bis 4 MB teilen
				p := mpiece{t: t, mchunk: c}
				if t.fix != 0 {
					p.n = int(max(min(int64(c.n), (4<<20)/t.num*t.den), 1))
					p.bytes = t.span(p.n)
				} else {
					for p.n = 0; p.n < c.n && (p.n == 0 || p.bytes < 4<<20); p.n++ {
						p.bytes += int64(t.sizes[c.first+p.n])
					}
				}
				if p.bytes > 256<<20 {
					return errors.New("Das Inhaltsverzeichnis ist beschädigt")
				}
				l = append(l, p)
				total += p.bytes
				c.first, c.n, c.off = c.first+p.n, c.n-p.n, c.off+p.bytes
			}
		}
	}
	if total > v.size*2+1<<20 {
		return errors.New("Das Inhaltsverzeichnis ist beschädigt")
	}
	slices.SortStableFunc(l, func(a, b mpiece) int {
		switch {
		case a.off < b.off:
			return -1
		case a.off > b.off:
			return 1
		}
		return 0
	})
	mdat := v.at
	if err := v.write(u32s(1), []byte("mdat"), make([]byte, 8)); err != nil {
		return err
	}
	lost := 0
	var buf []byte
	for _, p := range l {
		if int64(cap(buf)) < p.bytes {
			buf = make([]byte, p.bytes)
		}
		b, err := v.read(buf[:p.bytes], p.off)
		if err != nil {
			return err
		}
		v.show(p.off)
		t, at := p.t, v.at
		if t.fix != 0 {
			n := int(int64(len(b)) * t.den / t.num)
			lost += p.n - n
			if n > 0 {
				t.out = append(t.out, mchunk{p.first, n, at, p.desc})
				if err := v.write(b[:t.span(n)]); err != nil {
					return err
				}
			}
			continue
		}
		pos, n, w := 0, 0, 0
		for i := p.first; i < p.first+p.n; i++ {
			e := pos + int(t.sizes[i])
			if e > len(b) {
				lost += p.first + p.n - i
				break
			}
			if t.good(b[pos:e]) {
				t.keep[i] = true
				w += copy(b[w:], b[pos:e])
				n++
			} else {
				lost++
			}
			pos = e
		}
		if n > 0 {
			t.out = append(t.out, mchunk{p.first, n, at, p.desc})
			if err := v.write(b[:w]); err != nil {
				return err
			}
		}
	}
	if _, err := v.out.WriteAt(be.AppendUint64(nil, uint64(v.at-mdat)), mdat+8); err != nil {
		return err
	}
	if lost > 0 {
		v.any = true
	}
	if v.slid {
		v.note("Mittendrin fehlte ein Stück, der Rest passt jetzt wieder.")
	}
	for _, t := range tracks { // Lücken mittendrin, das fehlende Ende zählt nicht
		gone, tail := 0, 0
		for _, k := range t.keep {
			if tail++; k {
				gone += tail - 1
				tail = 0
			}
		}
		if t.kind == "vide" && gone == 1 {
			v.note("1 beschädigtes Bild fiel weg.")
		} else if t.kind == "vide" && gone > 0 {
			v.note("%s beschädigte Bilder fielen weg, dort bleibt das Bild kurz stehen.", thousands(int64(gone)))
		}
	}
	return v.mp4Moov(moov, tracks)
}

// mp4Moov schreibt das neue Inhaltsverzeichnis ans Ende.
func (v *vidFix) mp4Moov(moov []byte, tracks []*mtrack) error {
	scale := uint32(1000)
	mvhd := slices.Clone(mfind(moov, "mvhd"))
	if len(mvhd) >= 100 {
		if scale = be.Uint32(mvhd[12:]); mvhd[0] == 1 {
			scale = be.Uint32(mvhd[20:])
		}
	}
	scale = max(scale, 1)
	var traks [][]byte
	longest, pics := 0.0, false
	for _, t := range tracks {
		if t.fix == 0 && !slices.Contains(t.keep, true) || t.fix != 0 && len(t.out) == 0 {
			if t.kind == "soun" && t.n > 0 {
				v.note("Der Ton war nicht zu retten.")
			}
			continue
		}
		b, secs, of := t.build(scale)
		traks = append(traks, mput("trak", b))
		if t.kind == "vide" || t.kind == "soun" {
			longest = max(longest, secs)
			v.of = max(v.of, of)
		}
		pics = pics || t.kind == "vide"
	}
	if !pics {
		return errors.New("Von den Bildern ist nichts übrig")
	}
	v.secs = longest
	setDur(mvhd, 12, 4, uint64(longest*float64(scale)))
	out := [][]byte{mput("mvhd", mvhd)}
	for _, m := range mboxes(moov) {
		switch m.name {
		case "mvhd", "trak", "mvex", "free", "skip":
		case "udta", "meta", "iods", "uuid":
			out = append(out, m.raw)
		}
	}
	return v.write(mput("moov", slices.Concat(out...), slices.Concat(traks...)))
}

// setDur setzt die Dauer in mvhd, mdhd (Zeitmaß bei at) und tkhd. gap: Bytes dazwischen.
func setDur(b []byte, at, gap int, d uint64) {
	if len(b) == 0 {
		return
	}
	if b[0] == 1 {
		if at += 8 + gap; len(b) >= at+8 {
			be.PutUint64(b[at:], d)
		}
	} else if at += gap; len(b) >= at+4 {
		be.PutUint32(b[at:], uint32(min(d, math.MaxUint32)))
	}
}

// build baut den trak neu. secs ist seine Länge, of die ursprüngliche.
func (t *mtrack) build(scale uint32) (b []byte, secs, of float64) {
	slices.SortStableFunc(t.out, func(a, b mchunk) int { return a.first - b.first })
	run := func(l *[]byte, n *uint32, val uint32) { // gleiche Werte zusammenfassen
		if k := len(*l); k >= 8 && be.Uint32((*l)[k-4:]) == val {
			be.PutUint32((*l)[k-8:], be.Uint32((*l)[k-8:])+1)
			return
		}
		*l = append(*l, u32s(1, val)...)
		*n++
	}
	var total, whole, gap uint64
	var tabs [][]byte
	n := 0
	if t.fix != 0 {
		for _, c := range t.out {
			n += c.n
		}
		total, whole = uint64(n)*uint64(t.rate), uint64(t.n)*uint64(t.rate)
		tabs = append(tabs, mput("stts", u32s(0, 1, uint32(n), t.rate)), mput("stsz", u32s(0, t.fix, uint32(n))))
	} else {
		var durs []uint32
		var sizes, cts, sync, stts []byte
		var nc, ns, nt uint32
		for i, k := range t.keep {
			if whole += uint64(t.durs[i]); !k { // das Bild davor bleibt so lange stehen
				if len(durs) == 0 {
					gap += uint64(t.durs[i])
				} else {
					durs[len(durs)-1] += t.durs[i]
				}
				continue
			}
			durs = append(durs, t.durs[i])
			sizes = be.AppendUint32(sizes, t.sizes[i])
			if t.cts != nil {
				run(&cts, &nc, t.cts[i])
			}
			if t.sync != nil && t.sync[i] {
				sync = be.AppendUint32(sync, uint32(len(durs)))
				ns++
			}
		}
		// Fehlt das Ende, soll das letzte Bild nicht so lange stehen bleiben.
		last := len(t.keep) - 1
		for ; !t.keep[last]; last-- {
			durs[len(durs)-1] -= t.durs[last]
		}
		for _, d := range durs {
			total += uint64(d)
			run(&stts, &nt, d)
		}
		n = len(durs)
		tabs = append(tabs, mput("stts", u32s(0, nt), stts), mput("stsz", u32s(0, 0, uint32(n)), sizes))
		if t.cts != nil {
			ver := uint32(0)
			if c := mfind(t.raw, "mdia", "minf", "stbl", "ctts"); len(c) > 0 && c[0] == 1 || t.signed {
				ver = 1 << 24
			}
			tabs = append(tabs, mput("ctts", u32s(ver, nc), cts))
		}
		if t.sync != nil {
			tabs = append(tabs, mput("stss", u32s(0, ns), sync))
		}
	}
	// In einem Stück mit Lücken stehen die guten Teile lückenlos.
	var sc, co []byte
	var nsc uint32
	wide := len(t.out) > 0 && t.out[len(t.out)-1].off > math.MaxUint32-256<<20
	for i, c := range t.out {
		if k := len(sc); k < 12 || be.Uint32(sc[k-8:]) != uint32(c.n) || be.Uint32(sc[k-4:]) != c.desc {
			sc = append(sc, u32s(uint32(i+1), uint32(c.n), c.desc)...)
			nsc++
		}
		if wide {
			co = be.AppendUint64(co, uint64(c.off))
		} else {
			co = be.AppendUint32(co, uint32(c.off))
		}
	}
	tabs = append(tabs, mput("stsc", u32s(0, nsc), sc), mput(map[bool]string{false: "stco", true: "co64"}[wide], u32s(0, uint32(len(t.out))), co))
	full := n == t.n
	secs, of = float64(total+gap)/float64(t.scale), float64(whole)/float64(t.scale)

	var stbl []byte
	for _, m := range mboxes(mfind(t.raw, "mdia", "minf", "stbl")) {
		switch m.name {
		case "stts", "stsz", "stz2", "ctts", "stss", "stsc", "stco", "co64", "free", "skip":
		case "sbgp", "sdtp", "subs", "stps", "saiz", "saio", "senc", "stdp", "padb": // je Bild, passt nur, wenn alle da sind
			if full && m.name != "saio" {
				stbl = append(stbl, m.raw...)
			}
		default:
			stbl = append(stbl, m.raw...)
		}
	}
	stbl = append(stbl, slices.Concat(tabs...)...)
	swap := func(b []byte, name string, with []byte) (out []byte) {
		for _, m := range mboxes(b) {
			if m.name == name {
				out = append(out, with...)
			} else if m.name != "free" && m.name != "skip" {
				out = append(out, m.raw...)
			}
		}
		return out
	}
	mdia := mfind(t.raw, "mdia")
	mdhd := slices.Clone(mfind(mdia, "mdhd"))
	setDur(mdhd, 12, 4, total)
	mdia = swap(swap(mdia, "mdhd", mput("mdhd", mdhd)), "minf", mput("minf", swap(mfind(mdia, "minf"), "stbl", mput("stbl", stbl))))
	inMovie := func(d uint64) uint64 { return uint64(float64(d) / float64(t.scale) * float64(scale)) }
	tkhd := slices.Clone(mfind(t.raw, "tkhd"))
	setDur(tkhd, 12, 8, inMovie(total+gap))
	b = swap(swap(t.raw, "tkhd", mput("tkhd", tkhd)), "mdia", mput("mdia", mdia))
	elst := slices.Clone(mfind(t.raw, "edts", "elst"))
	if len(elst) == 20 && elst[0] == 0 && be.Uint32(elst[8:]) == 0 { // „bis zum Ende“
		be.PutUint32(elst[8:], uint32(inMovie(total)))
		b = swap(b, "edts", mput("edts", mput("elst", elst)))
	} else if len(elst) >= 8 && (!full || gap > 0) {
		b = swap(b, "edts", mput("edts", mput("elst", cutEdits(elst, inMovie(gap), inMovie(total)))))
	} else if gap > 0 {
		b = append(b, mput("edts", mput("elst", u32s(0, 2, uint32(inMovie(gap)), math.MaxUint32, 1<<16, uint32(inMovie(total)), 0, 1<<16)))...)
	}
	return b, secs, of
}

// cutEdits passt die Schnittliste an: Am Anfang fehlt gap, insgesamt bleiben total übrig.
func cutEdits(b []byte, gap, total uint64) []byte {
	n, ver := int(be.Uint32(b[4:])), b[0]
	step := map[byte]int{0: 12, 1: 20}[ver]
	if step == 0 {
		return b
	}
	var out []byte
	k := uint32(0)
	add := func(d, at uint64, rate []byte) {
		out = append(be.AppendUint64(be.AppendUint64(out, d), at), rate...)
		k++
	}
	if gap > 0 {
		add(gap, math.MaxUint64, u32s(1<<16))
	}
	for b = b[8:]; len(b) >= step && n > 0; b, n = b[step:], n-1 {
		d, at, rate := uint64(be.Uint32(b)), uint64(int64(int32(be.Uint32(b[4:])))), b[8:12]
		if ver == 1 && step == 20 {
			d, at, rate = be.Uint64(b), be.Uint64(b[8:]), b[16:20]
		}
		if at != math.MaxUint64 {
			d = min(d, total)
			total -= d
		}
		add(d, at, rate)
	}
	return append(u32s(1<<24, k), out...)
}

// mp4Frags: Die Datei besteht aus Abschnitten (moof + mdat), jeder mit eigenem Verzeichnis.
// Hier entsteht daraus ein gemeinsames.
func (v *vidFix) mp4Frags(l []matom, moov []byte, tracks []*mtrack) error {
	byID, defs := map[uint32]*mtrack{}, map[uint32][]byte{}
	for _, t := range tracks {
		if h := mfind(t.raw, "tkhd"); len(h) >= 24 {
			byID[be.Uint32(h[map[bool]int{false: 12, true: 20}[h[0] == 1]:])] = t
		}
		if t.fix != 0 || t.n != len(t.sizes) { // was schon in moov steht, bleibt
			t.n, t.sizes, t.chunks = 0, nil, nil
		}
		t.fix, t.num, t.den = 0, 1, 1
		if t.sync == nil {
			t.sync = slices.Repeat([]bool{true}, t.n)
		}
	}
	for _, m := range mboxes(mfind(moov, "mvex")) {
		if m.name == "trex" && len(m.body) >= 24 {
			defs[be.Uint32(m.body[4:])] = m.body[8:]
		}
	}
	clocks := map[*mtrack]uint64{}
	for _, a := range l {
		if a.name != "moof" || a.cut || a.size > 64<<20 {
			continue
		}
		b, err := v.part(a.off+a.head, int(a.size-a.head))
		if err != nil {
			return err
		}
		next := a.off
		for _, m := range mboxes(b) {
			h := mfind(m.body, "tfhd")
			if m.name != "traf" || len(h) < 8 {
				continue
			}
			t, id := byID[be.Uint32(h[4:])], be.Uint32(h[4:])
			if t == nil {
				continue
			}
			var def [4]uint32 // Beschreibung, Dauer, Größe, Merkmale
			for i := range def {
				if d := defs[id]; len(d) >= 16 {
					def[i] = be.Uint32(d[4*i:])
				}
			}
			fl, r := be.Uint32(h), h[8:]
			base := a.off
			if fl&1 != 0 && len(r) >= 8 {
				base, r = int64(be.Uint64(r)), r[8:]
			} else if fl&0x20000 == 0 {
				base = next
			}
			for i, bit := range []uint32{2, 8, 16, 32} {
				if fl&bit != 0 && len(r) >= 4 {
					def[i], r = be.Uint32(r), r[4:]
				}
			}
			if d := mfind(m.body, "tfdt"); len(d) >= 8 && len(t.durs) > 0 { // Lücke in der Zeit
				at := uint64(be.Uint32(d[4:]))
				if d[0] == 1 && len(d) >= 12 {
					at = be.Uint64(d[4:])
				}
				if gap := at - clocks[t]; at > clocks[t] && gap < uint64(t.scale)*3600 {
					t.durs[len(t.durs)-1] += uint32(gap)
				}
				clocks[t] = at
			} else if len(d) >= 12 && d[0] == 1 {
				clocks[t] = be.Uint64(d[4:])
			} else if len(d) >= 8 {
				clocks[t] = uint64(be.Uint32(d[4:]))
			}
			pos := base
			for _, x := range mboxes(m.body) {
				if x.name != "trun" || len(x.body) < 8 {
					continue
				}
				fl, n, r := be.Uint32(x.body), int(be.Uint32(x.body[4:])), x.body[8:]
				if fl&1 != 0 && len(r) >= 4 {
					pos, r = base+int64(int32(be.Uint32(r))), r[4:]
				}
				first, special := uint32(0), fl&4 != 0 && len(r) >= 4
				if special {
					first, r = be.Uint32(r), r[4:]
				}
				c := mchunk{t.n, 0, pos, max(def[0], 1)}
				for i := range min(n, 10e6-t.n) {
					val := [4]uint32{def[1], def[2], def[3], 0}
					if i == 0 && special {
						val[2] = first
					}
					short := false
					for k := range val {
						if fl>>(8+k)&1 != 0 {
							if len(r) < 4 {
								short = true
								break
							}
							val[k], r = be.Uint32(r), r[4:]
						}
					}
					if short || val[1] > 256<<20 {
						break
					}
					t.durs, t.sizes, t.cts = append(t.durs, val[0]), append(t.sizes, val[1]), append(t.cts, val[3])
					t.sync = append(t.sync, val[2]&0x10000 == 0)
					clocks[t] += uint64(val[0])
					pos += int64(val[1])
					c.n++
					t.n++
				}
				if t.signed = t.signed || x.body[0] == 1; c.n > 0 {
					t.chunks = append(t.chunks, c)
				}
			}
			next = pos
		}
	}
	for _, t := range tracks {
		if t.kind != "vide" || !slices.Contains(t.sync, false) {
			t.sync = nil
		}
		if len(t.cts) != t.n || !slices.ContainsFunc(t.cts, func(c uint32) bool { return c != 0 }) {
			t.cts = nil
		}
	}
	return v.mp4Copy(moov, tracks)
}

// slip: Fehlt mitten in der Datei ein Stück (oder ist eins zu viel), stimmen dahinter alle
// Angaben um denselben Betrag nicht mehr. Medusa sucht die Stelle und rechnet ihn heraus.
func (v *vidFix) slip(l []matom, tracks []*mtrack) error {
	by := int64(0)
	for i, m := range l {
		if m.name != "mdat" || m.want == 0 {
			continue
		}
		if i+1 < len(l) {
			by = l[i+1].off - m.off - m.want
		} else {
			by = v.size - m.off - m.want
		}
	}
	if by == 0 {
		return nil
	}
	var t *mtrack
	for _, x := range tracks {
		if x.nal > 0 && x.fix == 0 && len(x.chunks) > 0 {
			t = x
		}
	}
	if t == nil {
		return nil
	}
	fits := func(i int, by int64) bool { // stimmt das erste Bild von Stück i?
		c := t.chunks[i]
		n := int(t.sizes[c.first])
		if n < 8 || n > 32<<20 || c.off+by < 0 || c.off+by+int64(n) > v.size {
			return false
		}
		b, err := v.part(c.off+by, n)
		return err == nil && !allZero(b[:8]) && t.nalOK(b)
	}
	k := len(t.chunks)
	ok := 0
	for i := max(k-9, 0); i < k; i++ {
		if fits(i, by) && !fits(i, 0) {
			ok++
		}
	}
	if ok*2 <= min(k, 9) {
		return nil
	}
	lo, hi := 0, k-1 // das erste Stück, das nur verschoben passt
	for lo < hi {
		if m := (lo + hi) / 2; fits(m, 0) {
			lo = m + 1
		} else {
			hi = m
		}
	}
	from := t.chunks[lo].off
	for lo > 0 && !fits(lo-1, 0) { // davor liegt die kaputte Stelle
		lo--
	}
	hole := from
	if lo > 0 {
		hole = t.chunks[lo-1].off
	}
	for _, x := range tracks {
		var out []mchunk
		for _, c := range x.chunks {
			if c.off >= from {
				c.off += by
				out = append(out, c)
			} else if c.off <= hole {
				out = append(out, c)
			} else if x.fix == 0 { // unklar: Stück für Stück prüfen lassen
				out = append(out, c)
			}
		}
		x.chunks = out
	}
	v.slid = true
	return nil
}
