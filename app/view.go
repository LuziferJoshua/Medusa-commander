package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"medusa2/tcl"
)

const viewMax = 8 << 20

// onDevice: Vom Handy wird nichts direkt geöffnet, erst kopieren.
func (a *app) onDevice(path string) bool {
	if !isDevicePath(path) {
		return false
	}
	a.message("Datei auf dem Handy", "Ansehen und Öffnen geht nur für Dateien auf dem PC,\ndamit das Handy nicht nebenher gestört wird.\n\nErst mit F5 kopieren, dann in der anderen Spalte öffnen.")
	return true
}

func (a *app) viewOrEnter() {
	p := a.p[a.act]
	e := p.current()
	if e == nil || e.up {
		return
	}
	full := p.full(*e) // p.full behandelt Gerätepfade (adb/mtp/idev) korrekt
	if !e.dir {
		a.view(full)
		return
	}
	// Auf Ordnern: Größe ermitteln. Geräteordner werden rekursiv summiert (gecacht).
	var sum int64
	if adbIsPath(full) || mtpIsPath(full) || idevIsPath(full) {
		err := a.busy("Zähle "+e.name, func(stop func() bool, show func(string)) error {
			st, err := deviceDirStat(full, stop, show)
			if err == nil {
				sum = st.sum
			}
			return err
		})
		if err == nil {
			e.size = sum
		}
		return
	}
	err := a.busy("Zähle "+e.name, func(stop func() bool, show func(string)) error {
		return filepath.WalkDir(lp(full), func(_ string, d os.DirEntry, err error) error {
			if stop() {
				return errCancelled
			}
			if err == nil && d.Type().IsRegular() {
				if in, err := d.Info(); err == nil {
					sum += in.Size()
				}
				show(human(sum))
			}
			return nil
		})
	})
	if err == nil {
		e.size = sum
	}
}

// decode erkennt UTF-8 und UTF-16; alles andere gilt als Windows-Latin.
func decode(b []byte) string {
	if len(b) >= 2 && (b[0] == 0xFF && b[1] == 0xFE || b[0] == 0xFE && b[1] == 0xFF) {
		lo, hi := 0, 1
		if b[0] == 0xFE {
			lo, hi = 1, 0
		}
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i+lo])|uint16(b[i+hi])<<8)
		}
		return string(utf16.Decode(u))
	}
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	cut := b
	for i := 0; i < 3 && len(cut) > 0 && !utf8.Valid(cut); i++ { // abgeschnittenes Zeichen am Ende
		cut = cut[:len(cut)-1]
	}
	if utf8.Valid(cut) {
		return string(cut)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// viewText zeigt einen eingebetteten Text scrollbar an (wie der Datei-Betrachter,
// nur ohne Hex-Modus) – z. B. die Anleitung für defekte Geräte.
func (a *app) viewText(title, body string) {
	text := strings.Split(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\t", "    "), "\n")
	top, left := 0, 0
	for {
		n := len(text)
		rows := max(a.h-2, 1)
		top = clamp(top, 0, max(n-rows, 0))
		for y := range a.h {
			a.ghost(0, y, strings.Repeat(" ", a.w), colText)
		}
		a.solid(0, 0, fit(fmt.Sprintf(" %s   Zeile %d/%d", title, top+1, n), a.w), colBlack, colCursor)
		for y := 0; y < rows && top+y < n; y++ {
			l := ""
			if r := []rune(text[top+y]); left < len(r) {
				l = string(r[left:])
			}
			a.ghost(0, y+1, strings.TrimRight(fit(l, a.w), " "), colText)
		}
		a.solid(0, a.h-1, fit(" Pfeile, Bild auf/ab, Pos1, Ende   Esc zurück", a.w), colBlack, colCursor)
		k, ok := a.next().(*tcl.EventKey)
		if !ok {
			continue
		}
		switch k.Key() {
		case tcl.KeyEscape, tcl.KeyF3, tcl.KeyF10:
			return
		case tcl.KeyUp:
			top--
		case tcl.KeyDown, tcl.KeyEnter:
			top++
		case tcl.KeyPgUp:
			top -= rows
		case tcl.KeyPgDn:
			top += rows
		case tcl.KeyHome:
			top, left = 0, 0
		case tcl.KeyEnd:
			top = n
		case tcl.KeyLeft:
			left = max(left-8, 0)
		case tcl.KeyRight:
			left += 8
		}
	}
}

func (a *app) view(path string) {
	if a.onDevice(path) {
		return
	}
	f, err := openAny(path)
	if err != nil {
		a.fault(err)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, viewMax))
	f.Close()
	if err != nil {
		a.fault(err)
		return
	}
	hexMode := bytes.IndexByte(data[:min(len(data), 4096)], 0) >= 0 && !(len(data) > 1 && (data[0] == 0xFF || data[0] == 0xFE))
	text := strings.Split(strings.ReplaceAll(strings.ReplaceAll(decode(data), "\r\n", "\n"), "\t", "    "), "\n")
	top, left := 0, 0
	for {
		n := len(text)
		if hexMode {
			n = (len(data) + 15) / 16
		}
		rows := max(a.h-2, 1)
		top = clamp(top, 0, max(n-rows, 0))
		for y := range a.h {
			a.ghost(0, y, strings.Repeat(" ", a.w), colText)
		}
		note := ""
		if len(data) == viewMax {
			note = "  (nur die ersten 8 MB)"
		}
		a.solid(0, 0, fit(fmt.Sprintf(" %s   Zeile %d/%d%s", path, top+1, n, note), a.w), colBlack, colCursor)
		for y := 0; y < rows && top+y < n; y++ {
			l := ""
			if hexMode {
				o := (top + y) * 16
				row := data[o:min(o+16, len(data))]
				asc := make([]rune, len(row))
				for i, c := range row {
					asc[i] = printable(rune(c))
				}
				l = fmt.Sprintf("%08X  %-47s  %s", o, fmt.Sprintf("% X", row), string(asc))
			} else if r := []rune(text[top+y]); left < len(r) {
				l = string(r[left:])
			}
			a.ghost(0, y+1, strings.TrimRight(fit(l, a.w), " "), colText)
		}
		a.solid(0, a.h-1, fit(" F4 Hex/Text   Pfeile, Bild auf/ab, Pos1, Ende   Esc zurück", a.w), colBlack, colCursor)
		k, ok := a.next().(*tcl.EventKey)
		if !ok {
			continue
		}
		switch k.Key() {
		case tcl.KeyEscape, tcl.KeyF3, tcl.KeyF10:
			return
		case tcl.KeyF4:
			hexMode, top = !hexMode, 0
		case tcl.KeyUp:
			top--
		case tcl.KeyDown:
			top++
		case tcl.KeyPgUp:
			top -= rows
		case tcl.KeyPgDn, tcl.KeyEnter:
			top += rows
		case tcl.KeyHome:
			top, left = 0, 0
		case tcl.KeyEnd:
			top = n
		case tcl.KeyLeft:
			left = max(left-8, 0)
		case tcl.KeyRight:
			left += 8
		}
	}
}
