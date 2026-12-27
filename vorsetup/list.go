package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xuri/excelize/v2"
)

// readList liest die Liste, erste Zeile = Überschriften. Ein Passwort darf „ | “ enthalten.
func readList(list string) (rows [][]string) {
	b, _ := os.ReadFile(list)
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(strings.TrimRight(l, "\r"), " | ")
		n := len(f)
		if n < 6 {
			continue
		}
		r := append(f[:4:4], strings.Join(f[4:n-1], " | "), f[n-1])
		for i := range r {
			r[i] = strings.TrimSpace(r[i])
		}
		rows = append(rows, r)
	}
	return
}

// export schreibt die Liste als Excel (.xlsx), PDF oder Text. Mit lock lässt sich die
// Datei nur mit pw öffnen; Text kann das nicht.
func export(list, path string, lock bool, pw string) error {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case lock && ext != ".xlsx" && ext != ".pdf":
		return errors.New("Eine Textdatei kann kein Passwort haben.\nBitte Excel oder PDF wählen oder das Häkchen wegnehmen.")
	case lock && len([]rune(pw)) < 4:
		return errShort
	}
	b, err := os.ReadFile(list)
	if err != nil {
		return errors.New("Es ist noch kein Empfänger eingetragen.")
	}
	build, seal := excel, lockExcel
	if ext == ".pdf" {
		build, seal = pdf, lockPDF
	}
	if ext == ".xlsx" || ext == ".pdf" {
		if b, err = build(readList(list)); err == nil && lock {
			b, err = seal(b, pw)
		}
		if err != nil {
			return errors.New("Der Export hat nicht geklappt:\n" + err.Error())
		}
	}
	if os.WriteFile(path, b, 0o600) != nil {
		return errors.New("Die Datei lässt sich nicht schreiben.\nIst sie gerade geöffnet?")
	}
	return nil
}

var errShort = errors.New("Das Passwort für die Export-Datei braucht\nmindestens 4 Zeichen.")

// lockExcel verschlüsselt so, wie Excel es selbst tut (AES), und prüft das Ergebnis.
func lockExcel(b []byte, pw string) ([]byte, error) {
	o := &excelize.Options{Password: pw}
	out, err := excelize.Encrypt(b, o)
	if err != nil {
		return nil, err
	}
	if back, err := excelize.Decrypt(out, o); err != nil || !bytes.HasPrefix(back, b) {
		return nil, errors.New("Verschlüsselung fehlgeschlagen")
	}
	return out, nil
}

// excel baut die Tabelle. Alle Zellen sind Text: Aus 0123 wird nicht 123.
func excel(rows [][]string) ([]byte, error) {
	var s strings.Builder
	s.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cols>`)
	for i, w := range []int{17, 18, 18, 20, 26, 40} {
		fmt.Fprintf(&s, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, w)
	}
	s.WriteString(`</cols><sheetData>`)
	for y, r := range rows {
		style := 1
		if y == 0 {
			style = 2
		}
		fmt.Fprintf(&s, `<row r="%d">`, y+1)
		for x, c := range r {
			fmt.Fprintf(&s, `<c r="%c%d" s="%d" t="inlineStr"><is><t xml:space="preserve">`, 'A'+x, y+1, style)
			xml.EscapeText(&s, []byte(c))
			s.WriteString(`</t></is></c>`)
		}
		s.WriteString(`</row>`)
	}
	s.WriteString(`</sheetData></worksheet>`)
	s.WriteString(strings.Repeat(" ", 8192)) // excelize verschlüsselt Dateien unter 4 KB falsch

	const rel = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	const pkg = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	const typ = `application/vnd.openxmlformats-officedocument.spreadsheetml.`
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="` + typ + `sheet.main+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="` + typ + `styles+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="` + typ + `worksheet+xml"/></Types>`},
		{"_rels/.rels", pkg + `<Relationship Id="rId1" Type="` + rel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + rel + `">` +
			`<sheets><sheet name="Medusa" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", pkg + `<Relationship Id="rId1" Type="` + rel + `/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="` + rel + `/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
			`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
			`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
			`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
			`<cellXfs count="3"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
			`<xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
			`<xf numFmtId="49" fontId="1" fillId="0" borderId="0" xfId="0" applyNumberFormat="1" applyFont="1"/></cellXfs>` +
			`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
		{"xl/worksheets/sheet1.xml", s.String()},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f[0]}) // ungepackt
		if err != nil {
			return nil, err
		}
		if _, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + f[1])); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
