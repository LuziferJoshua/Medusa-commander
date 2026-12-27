package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"medusa2/frei"
)

func TestChange(t *testing.T) {
	d := t.TempDir()
	exe := []byte("MZ....M\x00E\x00D\x00U\x00S\x00A\x00-\x00P\x00W\x001\x00....Ende")
	p := filepath.Join(d, "a.exe")
	os.WriteFile(p, exe, 0o644)
	want := func(got []byte, pw string) {
		t.Helper()
		if !bytes.Equal(got, frei.Stamp(exe, frei.Hash(pw))) {
			t.Error(pw, len(got))
		}
	}
	list := filepath.Join(d, listName)
	anna := person{"Anna", "Müller", "Köln"}
	for _, c := range []struct {
		path    string
		to      person
		pw, pw2 string
	}{{"", anna, "Anna123", "Anna123"}, {p, person{" ", "Müller", ""}, "Anna123", "Anna123"}, {p, anna, "abc", "abc"},
		{p, anna, "Anna123", "Anna124"}, {p + "x", anna, "Anna123", "Anna123"}} {
		if _, err := change(c.path, list, c.to, c.pw, c.pw2); err == nil {
			t.Error("angenommen", c)
		}
	}
	if _, err := os.Stat(list); err == nil {
		t.Error("Liste trotz Fehler")
	}
	for _, pw := range []string{"Anna123", "Anna123", "Neu12345"} { // doppelt geklickt, dann geändert
		out, err := change(p, list, anna, pw, pw)
		if err != nil || filepath.Base(out) != "Medusa-Setup-Anna-Mueller.exe" {
			t.Fatal(out, err)
		}
		b, _ := os.ReadFile(out)
		want(b, pw)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, exe) {
		t.Error("Original verändert")
	}
	b, _ := os.ReadFile(list)
	if l := string(b); strings.Count(l, "Müller") != 2 || strings.Count(l, "Köln") != 2 || strings.Count(l, "Anna123") != 1 || strings.Count(l, "Neu12345") != 1 {
		t.Error(l)
	}

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for n, b := range map[string][]byte{"Setup.exe": exe, "lies.txt": []byte("hallo")} {
		o, _ := w.Create(n)
		o.Write(b)
	}
	w.Close()
	z := filepath.Join(d, "a.zip")
	os.WriteFile(z, buf.Bytes(), 0o644)
	out, err := change(z, list, person{"Bernd", "", ""}, "Bernd123", "Bernd123")
	if err != nil || filepath.Base(out) != "Medusa-Setup-Bernd.zip" {
		t.Fatal(out, err)
	}
	r, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	read := func(n string) []byte {
		f, err := r.Open(n)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		return b
	}
	want(read("Setup.exe"), "Bernd123")
	if string(read("lies.txt")) != "hallo" {
		t.Error("andere Datei verändert")
	}

	old := filepath.Join(d, "alt.exe")
	os.WriteFile(old, []byte("MZ altes Setup"), 0o644)
	if _, err := change(old, list, anna, "Anna123", "Anna123"); err == nil {
		t.Error("altes Setup angenommen")
	}
	if l, _ := filepath.Glob(filepath.Join(d, "*.neu")); len(l) != 0 {
		t.Error("Rest", l)
	}
}

func TestExport(t *testing.T) {
	d := t.TempDir()
	list, x, txt := filepath.Join(d, listName), filepath.Join(d, "a.xlsx"), filepath.Join(d, "a.txt")
	if export(list, x, false, "") == nil {
		t.Error("ohne Liste")
	}
	for _, r := range [][2]string{{"Anna", "0123"}, {"Jörg", "a <&> | b"}} {
		if err := note(list, person{r[0], "Groß", "Köln"}, r[1], "Setup.zip"); err != nil {
			t.Fatal(err)
		}
	}
	l := readList(list)
	if len(l) != 3 || l[0][4] != "Passwort" || l[1][4] != "0123" || l[2][1] != "Jörg" || l[2][4] != "a <&> | b" || l[2][5] != "Setup.zip" {
		t.Fatal(l)
	}
	if err := errors.Join(export(list, x, false, ""), export(list, txt, false, "")); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(list)
	if b, _ := os.ReadFile(txt); !bytes.Equal(a, b) {
		t.Error("Text")
	}
	if export(list, txt, true, "geheim") == nil || export(list, x, true, "abc") == nil {
		t.Error("Passwort bei Text oder zu kurz")
	}
	if err := export(list, x, true, "Geheim ß 1"); err != nil {
		t.Fatal(err)
	}
	if f, err := excelize.OpenFile(x, excelize.Options{Password: "falsch"}); err == nil {
		f.Close()
		t.Error("falsches Passwort öffnet")
	}
	f, err := excelize.OpenFile(x, excelize.Options{Password: "Geheim ß 1"})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if v, _ := f.GetCellValue("Medusa", "E2"); v != "0123" {
		t.Error("Inhalt", v)
	}
	for n := range 60 { // jede Größe muss sich wieder öffnen lassen
		note(list, person{strings.Repeat("ab", n), "", ""}, "pass", "Setup.zip")
		if err := export(list, x, true, "Geheim ß 1"); err != nil {
			t.Fatal(n, err)
		}
	}
	p := filepath.Join(d, "a.pdf")
	if err := export(list, p, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := export(list, filepath.Join(d, "b.pdf"), true, "Geheim ß 1"); err != nil {
		t.Fatal(err)
	}
	if to := os.Getenv("OUT"); to != "" {
		for _, n := range []string{"a.xlsx", "a.pdf", "b.pdf"} {
			b, _ := os.ReadFile(filepath.Join(d, n))
			os.WriteFile(filepath.Join(to, n), b, 0o644)
		}
	}
}
