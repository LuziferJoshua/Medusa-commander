package app

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/quotedprintable"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Telefonnummern des Handys als Excel-Tabelle.
//
// Das Telefonbuch liegt in einer geschützten Datenbank, die ein Handy über das
// normale Laufwerk (MTP) nie herausgibt. Zwei Wege gibt es: mit USB-Debugging
// fragt Medusa Android direkt, sonst liest es eine vom Handy exportierte
// Kontaktdatei (.vcf).

type phoneEntry struct{ name, number, kind, from string }

const phoneDir = "Telefonnummern"

var phoneKinds = map[string]string{"1": "Privat", "2": "Mobil", "3": "Arbeit", "4": "Fax Arbeit", "5": "Fax privat", "6": "Pager", "7": "Sonstige", "12": "Zentrale", "17": "Mobil Arbeit"}

// parsePhones wertet „content query“ aus. Der Name steht zuletzt, weil er
// Kommas enthalten darf.
func parsePhones(out, from string) (l []phoneEntry) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "Row: ") {
			continue
		}
		cut := func(key, next string) string {
			i := strings.Index(line, key+"=")
			if i < 0 {
				return ""
			}
			v := line[i+len(key)+1:]
			if next != "" {
				if j := strings.Index(v, ", "+next+"="); j >= 0 {
					v = v[:j]
				}
			}
			if v == "NULL" {
				return ""
			}
			return strings.TrimSpace(v)
		}
		e := phoneEntry{from: from}
		if from == "SIM-Karte" {
			e.number, e.name, e.kind = cut("number", "name"), cut(", name", ""), "Mobil"
		} else {
			kind, label := cut("data2", "data3"), cut("data3", "data1")
			e.number, e.name, e.kind = cut("data1", "display_name"), cut("display_name", ""), phoneKinds[kind]
			if kind == "0" && label != "" {
				e.kind = label
			}
		}
		if e.number != "" {
			l = append(l, e)
		}
	}
	return l
}

// adbPhones fragt das Telefonbuch über USB-Debugging ab.
func adbPhones(serial string) ([]phoneEntry, error) {
	out, err := adbRunT(60*time.Second, "-s", serial, "shell", "content query --uri content://com.android.contacts/data/phones --projection data2:data3:data1:display_name 2>&1")
	l := parsePhones(out, "Telefonbuch")
	if sim, e := adbRunT(20*time.Second, "-s", serial, "shell", "content query --uri content://icc/adn --projection number:name 2>&1"); e == nil {
		l = append(l, parsePhones(sim, "SIM-Karte")...)
	}
	devLog("Telefonnummern über USB-Debugging: %d (%v)", len(l), err)
	if len(l) == 0 {
		if strings.Contains(out, "Permission Denial") || strings.Contains(out, "SecurityException") {
			return nil, errors.New("Android erlaubt den Zugriff auf die Kontakte nicht")
		}
		return nil, err
	}
	return l, nil
}

// parseVcf liest Namen und Nummern aus einer Kontaktdatei (vCard 2.1 bis 4.0).
func parseVcf(b []byte) (l []phoneEntry) {
	text := strings.ReplaceAll(string(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))), "\r\n", "\n")
	var lines []string
	for _, s := range strings.Split(text, "\n") {
		if n := len(lines); n > 0 && s != "" {
			if s[0] == ' ' || s[0] == '\t' { // umbrochene Zeile
				lines[n-1] += s[1:]
				continue
			}
			if strings.HasSuffix(lines[n-1], "=") && strings.Contains(strings.ToUpper(lines[n-1]), "QUOTED-PRINTABLE") {
				lines[n-1] = strings.TrimSuffix(lines[n-1], "=") + s
				continue
			}
		}
		lines = append(lines, s)
	}
	unesc := strings.NewReplacer(`\n`, " ", `\N`, " ", `\,`, ",", `\;`, ";", `\\`, `\`)
	var fn, n string
	var tel []phoneEntry
	for _, s := range lines {
		head, val, ok := strings.Cut(s, ":")
		if !ok {
			continue
		}
		up := strings.ToUpper(head)
		if strings.Contains(up, "QUOTED-PRINTABLE") {
			if d, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(val))); err == nil {
				val = string(d)
			}
		}
		if !strings.Contains(up, "UTF-8") && strings.ToValidUTF8(val, "") != val { // alte Handys: Latin-1
			r := make([]rune, 0, len(val))
			for i := range len(val) {
				r = append(r, rune(val[i]))
			}
			val = string(r)
		}
		key, _, _ := strings.Cut(up, ";")
		if i := strings.LastIndexByte(key, '.'); i >= 0 { // „item1.TEL“
			key = key[i+1:]
		}
		switch key {
		case "BEGIN":
			fn, n, tel = "", "", nil
		case "FN":
			fn = strings.TrimSpace(unesc.Replace(val))
		case "N":
			p := strings.Split(val, ";")
			for len(p) < 3 {
				p = append(p, "")
			}
			n = strings.Join(strings.Fields(unesc.Replace(p[1]+" "+p[2]+" "+p[0])), " ")
		case "TEL":
			kind := "Sonstige"
			switch {
			case strings.Contains(up, "FAX"):
				kind = "Fax"
			case strings.Contains(up, "CELL"):
				kind = "Mobil"
			case strings.Contains(up, "WORK"):
				kind = "Arbeit"
			case strings.Contains(up, "HOME"):
				kind = "Privat"
			}
			if v := strings.TrimSpace(strings.TrimPrefix(unesc.Replace(val), "tel:")); v != "" {
				tel = append(tel, phoneEntry{number: v, kind: kind})
			}
		case "END":
			if fn == "" {
				fn = n
			}
			for _, t := range tel {
				t.name = fn
				l = append(l, t)
			}
			tel = nil
		}
	}
	return l
}

// vcfPhones liest alle Kontaktdateien unterhalb der Ordner.
func vcfPhones(dirs []string, stop func() bool) (l []phoneEntry, files int) {
	for _, dir := range dirs {
		filepath.WalkDir(lp(dir), func(p string, d fs.DirEntry, err error) error {
			if stop() {
				return filepath.SkipAll
			}
			ext := strings.ToLower(filepath.Ext(p))
			if err != nil || d.IsDir() || ext != ".vcf" && ext != ".vcard" {
				return nil
			}
			if st, e := d.Info(); e != nil || st.Size() > 200<<20 {
				return nil
			}
			if b, e := os.ReadFile(p); e == nil {
				if x := parseVcf(b); len(x) > 0 {
					for i := range x {
						x[i].from = d.Name()
					}
					l, files = append(l, x...), files+1
				}
			}
			return nil
		})
	}
	return l, files
}

// vcfOnPhone liest Kontaktdateien aus Speichern, die gerade nicht kopiert wurden, etwa
// von der SD-Karte. Am PC bleibt davon nur die Tabelle. Eine Datei nach der anderen.
func vcfOnPhone(sts []adbStorage, run func(cmd string) (string, error), stop func() bool) (l []phoneEntry) {
	for _, st := range sts {
		if stop() {
			return l
		}
		out, err := run("find " + shq(st.path+"/") + ` -type f \( -iname '*.vcf' -o -iname '*.vcard' \) 2>/dev/null | head -n 500; true`)
		n := 0
		for _, p := range strings.Split(out, "\n") {
			if p = strings.TrimRight(p, "\r"); !strings.HasPrefix(p, st.path+"/") {
				continue
			}
			if stop() {
				return l
			}
			b, e := run("cat " + shq(p) + " 2>/dev/null; true")
			if e != nil {
				continue
			}
			x := parseVcf([]byte(b))
			for i := range x {
				x[i].from = p[strings.LastIndexByte(p, '/')+1:]
			}
			l, n = append(l, x...), n+1
		}
		devLog("Telefonnummern: %d Kontaktdateien auf „%s“ (%v)", n, st.name, err)
	}
	return l
}

// otherStorages: die Speicher des Handys, die nicht ganz mitkopiert wurden.
func otherStorages(all []adbStorage, copied []string) (out []adbStorage) {
	for _, st := range all {
		if !slices.Contains(copied, st.path) {
			out = append(out, st)
		}
	}
	return out
}

// phoneTidy sortiert nach Namen und lässt doppelte Nummern derselben Person weg.
func phoneTidy(l []phoneEntry) (out []phoneEntry) {
	seen := map[string]bool{}
	for _, e := range l {
		num := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r == '+' || r == '*' || r == '#' {
				return r
			}
			return -1
		}, e.number)
		if strings.HasPrefix(num, "00") {
			num = "+" + num[2:]
		}
		k := strings.ToLower(e.name) + "|" + num
		if !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].name) < strings.ToLower(out[j].name) })
	return out
}

func writePhones(path string, l []phoneEntry) error {
	var rows [][]string
	for _, e := range l {
		rows = append(rows, []string{e.name, e.number, e.kind, e.from})
	}
	return writeTable(path, phoneDir, []tableCol{{"Name", 34}, {"Telefonnummer", 24}, {"Art", 16}, {"Herkunft", 26}}, rows)
}

type tableCol struct {
	name  string
	width int
}

// writeTable schreibt eine Excel-Tabelle. Alles steht als Text darin, damit Excel bei
// Nummern weder die führende 0 noch das Plus verschluckt.
func writeTable(path, sheet string, cols []tableCol, data [][]string) error {
	esc := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r < 32 && r != '\n' || r == 0xFFFE || r == 0xFFFF {
				return -1
			}
			return r
		}, s)
		if n := []rune(s); len(n) > 32000 { // mehr nimmt eine Zelle nicht
			s = string(n[:32000]) + " ..."
		}
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var rows strings.Builder
	row := func(n, style int, cells ...string) {
		fmt.Fprintf(&rows, `<row r="%d">`, n)
		for i, c := range cells {
			fmt.Fprintf(&rows, `<c r="%c%d" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, 'A'+i, n, style, esc(c))
		}
		rows.WriteString("</row>")
	}
	var heads []string
	widths := ""
	for i, c := range cols {
		heads = append(heads, c.name)
		widths += fmt.Sprintf(`<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, c.width)
	}
	row(1, 1, heads...)
	for i, c := range data {
		row(i+2, 2, c...)
	}
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	const ss = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	parts := []struct{ name, text string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + rel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + ss + `" xmlns:r="` + rel + `"><sheets><sheet name="` + sheet + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + rel + `/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="` + rel + `/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet xmlns="` + ss + `"><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="3"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="49" fontId="1" fillId="0" borderId="0" xfId="0" applyNumberFormat="1" applyFont="1"/><xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs><cellStyles count="1"><cellStyle name="Standard" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
		{"xl/worksheets/sheet1.xml", `<worksheet xmlns="` + ss + `"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>` + widths + `</cols><sheetData>` + rows.String() + fmt.Sprintf(`</sheetData><autoFilter ref="A1:%c%d"/></worksheet>`, 'A'+len(cols)-1, len(data)+1)},
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := z.Create(p.name)
		if err != nil {
			return err
		}
		io.WriteString(w, head+p.text)
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(lp(filepath.Dir(path)), 0o777); err != nil {
		return err
	}
	return os.WriteFile(lp(path), buf.Bytes(), 0o644)
}

// saveTable: Ist die Tabelle gerade in Excel geöffnet, kommt eine zweite daneben.
func saveTable(p string, write func(string) error) (string, error) {
	err := write(p)
	if err != nil {
		p = strings.TrimSuffix(p, ".xlsx") + time.Now().Format(" 2006-01-02 1504") + ".xlsx"
		err = write(p)
	}
	return p, err
}

// adbRoots: die Speicher des Handys, mindestens der interne.
func adbRoots(serial string) []adbStorage {
	if st := adbStorages(serial); len(st) > 0 {
		return st
	}
	return []adbStorage{{"Interner Speicher", "/sdcard"}}
}

const phoneHowto = "So geht es: am Handy die App „Kontakte“ öffnen, „Importieren/Exportieren“,\n" +
	"dann „In Speicher exportieren“ (.vcf-Datei). Danach „Nur Medien“ noch einmal\n" +
	"starten, Medusa macht daraus die Excel-Tabelle. Vorhandenes wird übersprungen."

// savePhones schreibt die Tabelle des Handys name und sagt, was herauskam.
// serial "" = USB-Debugging nicht verfügbar. copied: ganz kopierte Speicher.
func savePhones(serial, name, dst string, dirs, copied []string, stop func() bool) string {
	var l []phoneEntry
	var err error
	if serial != "" {
		l, err = adbPhones(serial)
	}
	v, _ := vcfPhones(dirs, stop)
	l = append(l, v...)
	where := ""
	if serial != "" {
		all := adbRoots(serial)
		l = append(l, vcfOnPhone(otherStorages(all, copied), func(cmd string) (string, error) {
			return adbRunT(60*time.Second, "-s", serial, "shell", cmd)
		}, stop)...)
		where = "\nDurchsucht: Telefonbuch, SIM-Karte"
		for _, st := range all {
			where += ", " + st.name
		}
	}
	l = phoneTidy(l)
	if len(l) == 0 {
		s := "Telefonnummern: nicht dabei. Über das normale Laufwerk gibt kein Handy\nsein Telefonbuch heraus."
		if err != nil {
			s = "Telefonnummern: nicht dabei. " + firstLine(err.Error()) + "."
		}
		return s + where + "\n" + phoneHowto
	}
	p, e := saveTable(filepath.Join(dst, phoneDir, "Telefonnummern "+safeName(name)+".xlsx"), func(p string) error { return writePhones(p, l) })
	if e != nil {
		return "Telefonnummern: Tabelle ließ sich nicht schreiben (" + firstLine(e.Error()) + ")."
	}
	return fmt.Sprintf("Telefonnummern: %d in %s", len(l), filepath.Join(phoneDir, filepath.Base(p))) + where
}
