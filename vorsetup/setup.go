// Vorsetup: gibt einer Setup-Datei von Medusa ihr eigenes Passwort. Nur für den Vertreiber.
// Datei auswählen, Empfänger eintragen, Passwort zweimal eingeben, fertig.
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"medusa2/frei"
)

// known: Dieses Setup kann ein eigenes Passwort (Kommentar in den Dateieigenschaften,
// setup/medusa.nsi). Ältere würden es still übergehen.
func known(exe []byte) bool {
	var u []byte
	for _, c := range utf16.Encode([]rune("MEDUSA-PW1")) {
		u = append(u, byte(c), byte(c>>8))
	}
	return bytes.HasPrefix(exe, []byte("MZ")) && bytes.Contains(exe, u)
}

func stamp(exe []byte, hash string) ([]byte, error) {
	if !known(exe) {
		return nil, errors.New("Das ist kein Medusa-Setup, oder es ist zu alt.\nEigene Passwörter gehen ab Stand 27.12.2026, 21:20 Uhr.")
	}
	return frei.Stamp(exe, hash), nil
}

// stampZip ändert das Setup in einer ZIP-Datei, alles andere darin bleibt.
func stampZip(b []byte, hash string) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("Die ZIP-Datei ist beschädigt.")
	}
	isExe := func(f *zip.File) bool { return strings.HasSuffix(strings.ToLower(f.Name), ".exe") }
	if !slices.ContainsFunc(z.File, isExe) {
		return nil, errors.New("In dieser ZIP-Datei ist kein Setup.")
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range z.File {
		if !isExe(f) {
			if err := w.Copy(f); err != nil {
				return nil, err
			}
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		exe, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		if exe, err = stamp(exe, hash); err != nil {
			return nil, err
		}
		o, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: f.Modified})
		if err == nil {
			_, err = o.Write(exe)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// person ist der Empfänger eines Setups.
type person struct{ first, last, city string }

// listName liegt neben dem Vorsetup: wer welches Passwort hat. Ins Setup kommt davon nichts.
const listName = "Medusa-Empfaenger.txt"

// plain macht aus einem Namen etwas, das in jeden Dateinamen passt.
func plain(s string) string {
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue").Replace(s)
	f := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return strings.Join(f, "-")
}

// change macht aus dem Setup eine eigene Datei für den Empfänger, mit seinem Passwort. Die
// ausgewählte Datei bleibt, wie sie ist. list ist der Pfad der Liste.
func change(path, list string, to person, pw, again string) (string, error) {
	clean := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "|", "/")), " ") }
	to = person{clean(to.first), clean(to.last), clean(to.city)}
	pw, again = strings.TrimSpace(pw), strings.TrimSpace(again)
	name := plain(to.first + " " + to.last)
	switch {
	case path == "":
		return "", errors.New("Bitte zuerst eine Setup-Datei auswählen.")
	case plain(to.first) == "":
		return "", errors.New("Bitte den Vornamen des Empfängers eintragen.")
	case len([]rune(pw)) < 4:
		return "", errors.New("Das Passwort braucht mindestens 4 Zeichen.")
	case pw != again:
		return "", errors.New("Die beiden Passwörter sind nicht gleich.")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("Die Datei lässt sich nicht lesen.")
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".zip" {
		b, err = stampZip(b, frei.Hash(pw))
	} else {
		b, err = stamp(b, frei.Hash(pw))
	}
	if err != nil {
		return "", err
	}
	out := filepath.Join(filepath.Dir(path), "Medusa-Setup-"+name+ext)
	tmp := out + ".neu"
	if err = os.WriteFile(tmp, b, 0o644); err == nil {
		err = os.Rename(tmp, out)
	}
	if err != nil {
		os.Remove(tmp)
		return "", errors.New("Die Datei lässt sich nicht speichern.\nIst sie gerade geöffnet oder die Platte voll?")
	}
	if note(list, to, pw, filepath.Base(out)) != nil {
		return out, errors.New("Das Setup ist fertig, aber die Liste lässt sich nicht\nschreiben. Bitte notier dir das Passwort selbst.")
	}
	return out, nil
}

// note trägt den Empfänger in die Liste ein. Steht dieselbe Zeile schon am Ende, bleibt es dabei.
func note(list string, to person, pw, file string) error {
	old, err := os.ReadFile(list)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	row := func(c ...string) string {
		s := ""
		for i, w := range []int{16, 16, 16, 18, 24} {
			s += c[i] + strings.Repeat(" ", max(0, w-len([]rune(c[i])))) + " | "
		}
		return s + c[5] + "\r\n"
	}
	line := row(time.Now().Format("02.01.2006 15:04"), to.first, to.last, to.city, pw, file)
	if strings.HasSuffix(string(old), line[16:]) {
		return nil
	}
	f, err := os.OpenFile(list, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if len(old) == 0 {
		line = "\ufeffMEDUSA: WER HAT WELCHES PASSWORT (nicht weitergeben)\r\n\r\n" +
			row("Datum", "Vorname", "Nachname", "Stadt", "Passwort", "Setup-Datei") + line
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}
