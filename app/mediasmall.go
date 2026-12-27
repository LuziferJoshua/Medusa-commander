package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Kleines kommt beim Ordnen nach Medienkategorie in eigene Ordner: Bilder und
// Videos mit weniger Bildpunkten als 320 × 240, Audio unter einer Minute. Bei
// Videos zählt die Länge nicht.

const (
	smallPixels = 320 * 240
	smallSecs   = 60.0
)

var smallDir = map[string]string{"Bilder": "Kleine Bilder", "Videos": "Kleine Videos", "Audio": "Kleine Audios"}

// maybeSmall: Lohnt der Blick in die Datei? Große Dateien können es nicht sein.
func maybeSmall(kind, ext string, size int64) bool {
	switch kind {
	case "Bilder":
		switch ext {
		case ".jpg", ".jpeg", ".png", ".webp", ".bmp":
			return size <= 320<<10
		case ".gif": // mehrere Bilder in einer Datei
			return size <= 4<<20
		}
	case "Videos":
		switch ext {
		case ".mp4", ".m4v", ".mov", ".3gp", ".3g2", ".3gpp":
			return size <= 100<<20
		}
	case "Audio":
		switch ext {
		case ".wav":
			return size <= 24<<20
		case ".flac":
			return size <= 12<<20
		case ".mp3", ".mp2", ".m4a", ".m4b", ".m4r", ".3ga", ".aac", ".ogg", ".oga", ".opus", ".spx", ".amr", ".awb":
			return size <= 4<<20
		}
	}
	return false
}

func isSmall(kind, path string) bool {
	switch kind {
	case "Bilder":
		f, err := os.Open(lp(path))
		if err != nil {
			return false
		}
		defer f.Close()
		c, _, err := image.DecodeConfig(f)
		return err == nil && c.Width > 0 && c.Height > 0 && c.Width*c.Height < smallPixels
	case "Videos":
		_, w, h := mp4Info(path)
		return w > 0 && h > 0 && w*h < smallPixels
	case "Audio":
		s := audioSecs(path)
		return s > 0 && s < smallSecs
	}
	return false
}

// mp4Info: Länge in Sekunden und Bildgröße, 0 = steht nicht drin.
func mp4Info(path string) (secs float64, w, h int) {
	f, err := os.Open(lp(path))
	if err != nil {
		return
	}
	defer f.Close()
	b := make([]byte, 16)
	at := int64(0)
	for range 400 {
		if _, e := f.ReadAt(b[:8], at); e != nil {
			return
		}
		size, head, name := int64(binary.BigEndian.Uint32(b)), int64(8), string(b[4:8])
		if size == 1 {
			if _, e := f.ReadAt(b, at); e != nil {
				return
			}
			size, head = int64(binary.BigEndian.Uint64(b[8:])), 16
		}
		switch name {
		case "moov", "trak":
			at += head
			continue
		case "mvhd", "tkhd":
			d := make([]byte, 100)
			n, _ := f.ReadAt(d, at+head)
			if d = d[:n]; n < 84 {
				return
			}
			long := d[0] == 1 // 64-Bit-Zeiten
			if name == "mvhd" {
				scale, dur := binary.BigEndian.Uint32(d[12:]), uint64(binary.BigEndian.Uint32(d[16:]))
				if long {
					scale, dur = binary.BigEndian.Uint32(d[20:]), binary.BigEndian.Uint64(d[24:])
				}
				if scale > 0 {
					secs = float64(dur) / float64(scale)
				}
			} else {
				p := 76
				if long {
					p = 88
				}
				if p+8 <= len(d) {
					x, y := int(binary.BigEndian.Uint32(d[p:])>>16), int(binary.BigEndian.Uint32(d[p+4:])>>16)
					if x*y > w*h {
						w, h = x, y
					}
				}
			}
		}
		if size < head {
			return
		}
		at += size
	}
	return
}

// audioSecs: Länge in Sekunden, 0 = unbekannt.
func audioSecs(path string) float64 {
	f, err := os.Open(lp(path))
	if err != nil {
		return 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	h := make([]byte, 4096)
	n, _ := io.ReadFull(f, h)
	h = h[:n]
	at := func(off int64, n int) []byte {
		b := make([]byte, n)
		k, _ := f.ReadAt(b, off)
		return b[:k]
	}
	switch {
	case len(h) < 32:
	case string(h[4:8]) == "ftyp":
		s, _, _ := mp4Info(path)
		return s
	case string(h[:4]) == "RIFF" && string(h[8:12]) == "WAVE":
		rate := 0.0
		for p := int64(12); ; {
			c := at(p, 20)
			if len(c) < 8 {
				return 0
			}
			size := int64(binary.LittleEndian.Uint32(c[4:]))
			switch string(c[:4]) {
			case "fmt ":
				if len(c) == 20 {
					rate = float64(binary.LittleEndian.Uint32(c[16:])) // Bytes je Sekunde
				}
			case "data":
				if rate > 0 {
					return float64(min(size, st.Size()-p-8)) / rate
				}
				return 0
			}
			p += 8 + size + size&1
		}
	case string(h[:4]) == "fLaC":
		x := binary.BigEndian.Uint64(h[18:]) // Abtastrate 20 Bit, Kanäle 3, Tiefe 5, Anzahl 36
		if r := x >> 44; r > 0 {
			return float64(x&(1<<36-1)) / float64(r)
		}
	case string(h[:4]) == "OggS":
		rate, skip := 0.0, 0.0
		if i := bytes.Index(h, []byte("OpusHead")); i >= 0 && i+12 <= len(h) {
			rate, skip = 48000, float64(binary.LittleEndian.Uint16(h[i+10:]))
		} else if i := bytes.Index(h, []byte("\x01vorbis")); i >= 0 && i+16 <= len(h) {
			rate = float64(binary.LittleEndian.Uint32(h[i+12:]))
		} else if i := bytes.Index(h, []byte("Speex   ")); i >= 0 && i+40 <= len(h) {
			rate = float64(binary.LittleEndian.Uint32(h[i+36:]))
		}
		end := at(max(st.Size()-(128<<10), 0), 128<<10)
		if i := bytes.LastIndex(end, []byte("OggS")); i >= 0 && i+14 <= len(end) && rate > 0 {
			return max(float64(int64(binary.LittleEndian.Uint64(end[i+6:])))-skip, 0) / rate
		}
	case bytes.HasPrefix(h, []byte("#!AMR-WB\n")):
		return amrSecs(at(9, int(min(st.Size(), 8<<20))), []int{17, 23, 32, 36, 40, 46, 50, 58, 60, 5})
	case bytes.HasPrefix(h, []byte("#!AMR\n")):
		return amrSecs(at(6, int(min(st.Size(), 8<<20))), []int{12, 13, 15, 17, 19, 20, 26, 31, 5})
	default:
		p := int64(0)
		if string(h[:3]) == "ID3" { // Titelangaben samt Bild überspringen
			p = 10 + (int64(h[6]&127)<<21 | int64(h[7]&127)<<14 | int64(h[8]&127)<<7 | int64(h[9]&127))
		}
		return mpegSecs(at(p, int(min(st.Size()-min(p, st.Size()), 4<<20))), st.Size()-p)
	}
	return 0
}

// amrSecs zählt die Rahmen zu 20 ms. sizes: Länge je Art.
func amrSecs(b []byte, sizes []int) float64 {
	n := 0
	for i := 0; i < len(b); n++ {
		if k := int(b[i] >> 3 & 15); k < len(sizes) {
			i += sizes[k] + 1
		} else {
			i++ // Pause
		}
	}
	return float64(n) * 0.02
}

// mpegSecs: MP3, MP2 oder rohes AAC. size: so lang ist der Ton in der Datei.
func mpegSecs(b []byte, size int64) float64 {
	i := 0
	for ; i+4 <= len(b) && i < 64<<10; i++ {
		if b[i] == 0xFF && b[i+1]&0xE0 == 0xE0 {
			break
		}
	}
	if i+40 > len(b) || i >= 64<<10 {
		return 0
	}
	if b[i+1]&0xF6 == 0xF0 { // ADTS: Rahmen zählen
		rates := []float64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
		r := int(b[i+2] >> 2 & 15)
		if r >= len(rates) {
			return 0
		}
		n := 0
		for i+7 <= len(b) && b[i] == 0xFF && b[i+1]&0xF6 == 0xF0 {
			l := int(b[i+3]&3)<<11 | int(b[i+4])<<3 | int(b[i+5]>>5)
			if l < 7 {
				break
			}
			i += l
			n++
		}
		return float64(n) * 1024 / rates[r]
	}
	ver, layer, br, sr := b[i+1]>>3&3, b[i+1]>>1&3, int(b[i+2]>>4), int(b[i+2]>>2&3)
	if ver == 1 || layer == 0 || layer == 3 || br == 0 || br == 15 || sr == 3 {
		return 0
	}
	rate := []float64{44100, 48000, 32000}[sr]
	kbit := []float64{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[br]
	if layer == 2 {
		kbit = []float64{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384}[br]
	}
	per := 1152.0
	if ver != 3 { // MPEG 2 und 2.5
		rate /= 2
		if ver == 0 {
			rate /= 2
		}
		kbit = []float64{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[br]
		if layer == 1 {
			per = 576
		}
	}
	first := b[i:min(i+200, len(b))]
	for _, tag := range []string{"Xing", "Info"} {
		if k := bytes.Index(first, []byte(tag)); k >= 0 && k+12 <= len(first) && first[k+7]&1 == 1 {
			return float64(binary.BigEndian.Uint32(first[k+8:])) * per / rate
		}
	}
	if k := bytes.Index(first, []byte("VBRI")); k >= 0 && k+18 <= len(first) {
		return float64(binary.BigEndian.Uint32(first[k+14:])) * per / rate
	}
	return float64(size-int64(i)) * 8 / (kbit * 1000)
}

// unsure: Die Kategorie zeigt sich vielleicht erst an der Datei selbst.
func (s *sorter) unsure(rel string, size int64) bool {
	if oddName(filepath.Base(rel)) {
		return true
	}
	if !s.cat {
		return false
	}
	kind, ext := sortKind(rel), strings.ToLower(filepath.Ext(rel))
	return maybeSmall(kind, ext, size) || maybeShot(rel, kind, ext)
}

func maybeShot(rel, kind, ext string) bool {
	return kind == "Bilder" && (ext == ".png" || ext == ".jpg" || ext == ".jpeg") && catOf(rel, kind) == catRest(kind)
}

// look: die Kategorie, die sich an der Datei selbst zeigt, "" = keine.
func (s *sorter) look(rel, path string, size int64) string {
	kind, ext := sortKind(rel), strings.ToLower(filepath.Ext(rel))
	switch {
	case !s.cat:
	case maybeSmall(kind, ext, size) && isSmall(kind, path):
		return smallDir[kind]
	case maybeShot(rel, kind, ext) && isShot(path):
		return catShots
	}
	return ""
}
