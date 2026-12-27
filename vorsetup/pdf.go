package main

import (
	"bytes"
	"context"

	"github.com/go-pdf/fpdf"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

// pdf setzt die Liste als Tabelle, A4 quer. Die Schrift steckt in der Datei.
func pdf(rows [][]string) ([]byte, error) {
	p := fpdf.New("L", "mm", "A4", "")
	p.AddUTF8FontFromBytes("go", "", goregular.TTF)
	p.AddUTF8FontFromBytes("go", "B", gobold.TTF)
	p.SetAutoPageBreak(false, 0)
	widths := []float64{34, 38, 38, 42, 48, 77}
	const lineH, bottom = 5.0, 195.0
	line := func(r []string, style string) {
		p.SetFont("go", style, 9)
		cells, n := make([][]string, len(r)), 1
		for i, c := range r { // Langes umbrechen, nie abschneiden: Ein Passwort muss ganz da stehen
			s := ""
			for _, ch := range c {
				if p.GetStringWidth(s+string(ch)) > widths[i]-3 {
					cells[i], s = append(cells[i], s), ""
				}
				s += string(ch)
			}
			cells[i] = append(cells[i], s)
			n = max(n, len(cells[i]))
		}
		h := float64(n)*lineH + 2
		if p.PageNo() == 0 || p.GetY()+h > bottom {
			p.AddPage()
		}
		x, y := 10.0, p.GetY()
		for i, c := range cells {
			p.Rect(x, y, widths[i], h, "D")
			for k, s := range c {
				p.SetXY(x+0.5, y+1+float64(k)*lineH)
				p.CellFormat(widths[i]-1, lineH, s, "", 0, "L", false, 0, "")
			}
			x += widths[i]
		}
		p.SetXY(10, y+h)
	}
	p.SetHeaderFunc(func() {
		p.SetXY(10, 10)
		p.SetFont("go", "B", 14)
		p.CellFormat(0, 8, "Medusa: Wer hat welches Passwort (nicht weitergeben)", "", 1, "L", false, 0, "")
		p.SetY(21)
	})
	for i, r := range rows {
		style := ""
		if i == 0 {
			style = "B"
		}
		line(r, style)
	}
	var b bytes.Buffer
	err := p.Output(&b)
	return b.Bytes(), err
}

// lockPDF verschlüsselt mit AES-256. Ohne pw geht die Datei nirgends auf.
func lockPDF(b []byte, pw string) ([]byte, error) {
	api.DisableConfigDir() // sonst legt pdfcpu einen Ordner beim Benutzer an
	var out bytes.Buffer
	err := api.Encrypt(context.Background(), bytes.NewReader(b), &out, model.NewAESConfiguration(pw, pw, 256))
	return out.Bytes(), err
}
