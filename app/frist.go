package app

import (
	"crypto/subtle"

	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"medusa2/frei"
)

// Die Beta läuft fristDays Tage ab dem ersten Start auf diesem PC. Danach fragt Medusa
// beim Start nach einem Passwort. Stimmt es einmal, ist sie dort für immer frei. Nach
// fristTries falschen Eingaben zählt nur noch das Master-Passwort, ebenso, wenn einer der
// beiden Merker (Datei und Registry) fehlt oder vom anderen abweicht.
//
// Geprüft wird nur beim Start: Eine laufende Kopie wird nie unterbrochen. Im Programm
// stehen nur Prüfwerte, nicht die Passwörter.
const (
	fristDays  = 365
	fristTries = 10
)

var (
	fristUser   = "85b8eff199f5e5471184d704fc77828503798c3cb18a96e9cbcc16d7a0fe4406"
	fristMaster = "909693fd2ee5cd34450eb6e12c54d38ab4016de8014eb4f308a99286149fb16c"
	fristBegin  = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC) // vorher gab es die Frist nicht: Die Uhr ging falsch
)

type fristState struct {
	Start int64 // erster Start, Unix-Sekunden
	Fails int   // falsche Eingaben
	Open  bool  // freigeschaltet
	Last  int64 // letzter Start, damit eine zurückgestellte Uhr auffällt
}

func fristHash(s string) string { return frei.Hash(s) }

func fristOK(in, want string) bool {
	return subtle.ConstantTimeCompare([]byte(fristHash(in)), []byte(want)) == 1
}

// fristOwn: Kam dieses Setup mit einem eigenen Passwort (Vorsetup), gilt nur das.
func fristOwn(dir string) {
	if b, err := os.ReadFile(filepath.Join(dir, frei.File)); err == nil {
		if h := frei.Parse(b); h != "" {
			fristUser = h
		}
	}
}

// back: Die Uhr steht früher als beim letzten Start (oder vor der ersten Fassung mit
// Frist). Zwei Tage Spielraum, für Zeitzonen und kleine Korrekturen.
func (s fristState) back(now time.Time) bool {
	return !s.Open && now.Unix() < max(s.Last, fristBegin.Unix())-2*24*3600
}

// due liefert den Stand für jetzt und ob die Frist um ist.
func (s fristState) due(now time.Time) (fristState, bool) {
	if s.Open || s.back(now) {
		return s, false
	}
	if s.Start == 0 {
		s.Start = max(now.Unix(), fristBegin.Unix())
	}
	s.Last = max(s.Last, now.Unix())
	return s, s.Last-s.Start >= fristDays*24*3600
}

// try prüft eine Eingabe.
func (s fristState) try(in string) fristState {
	want := fristUser
	if s.locked() {
		want = fristMaster
	}
	if fristOK(in, want) {
		return fristState{Start: s.Start, Open: true}
	}
	s.Fails++
	return s
}

// FristFile heißt der Merker im Einstellungsverzeichnis.
const FristFile = "frist.json"

func fristFile() string { return filepath.Join(appDir(), FristFile) }

// fristJoin vergleicht die beiden Ablagen (nil = fehlt). Fehlen beide, ist es der erste
// Start. Fehlt nur eine oder weichen sie ab, hat jemand daran gedreht: gesperrt, bis das
// Master-Passwort kommt.
func fristJoin(file, reg *fristState) (s fristState, forged bool) {
	switch {
	case file == nil && reg == nil:
		return fristState{}, false
	case file != nil && reg != nil && file.Start > 0 && file.Start == reg.Start && file.Fails == reg.Fails && file.Open == reg.Open:
		// Last ändert sich bei jedem Start: Ein Stromausfall zwischen beiden darf nicht sperren.
		s = *file
		s.Last = max(s.Last, reg.Last)
		return s, false
	}
	for _, o := range []*fristState{file, reg} {
		if o != nil && o.Start > 0 && (s.Start == 0 || o.Start < s.Start) {
			s.Start = o.Start
		}
	}
	return fristState{Start: s.Start, Fails: fristTries}, true
}

// locked: Jetzt zählt nur noch das Master-Passwort.
func (s fristState) locked() bool { return !s.Open && s.Fails >= fristTries }

// fristLoad liest Datei und Registry.
func fristLoad() (fristState, bool) {
	var file *fristState
	b, err := os.ReadFile(fristFile())
	if err == nil {
		file = &fristState{}
		if json.Unmarshal(b, file) != nil {
			*file = fristState{}
		}
	} else if !os.IsNotExist(err) { // gerade nicht lesbar, etwa vom Virenscanner belegt: kein Beweis
		for range 20 {
			time.Sleep(100 * time.Millisecond)
			if b, err = os.ReadFile(fristFile()); err == nil {
				return fristLoad()
			}
		}
	}
	reg, ok := fristRegLoad()
	if !ok { // hier gibt es keine Registry
		reg = file
	}
	return fristJoin(file, reg)
}

// save schreibt beide Ablagen. Klappt es beim ersten Mal nur halb, bleibt keine zurück,
// sonst hielte Medusa das beim nächsten Start für einen Eingriff.
func (s fristState) save(first bool) {
	b, _ := json.Marshal(s)
	tmp := fristFile() + ".neu"
	err := func() error { // erst ganz auf die Platte, dann tauschen: übersteht einen Stromausfall
		f, err := os.Create(tmp)
		if err != nil {
			return err
		}
		_, err = f.Write(b)
		if err == nil {
			err = f.Sync()
		}
		if e := f.Close(); err == nil {
			err = e
		}
		return err
	}()
	if err != nil {
		os.Remove(tmp)
		return
	}
	if fristRegSave(s) != nil {
		os.Remove(tmp)
		if first {
			fristRegDrop()
		}
		return
	}
	if os.Rename(tmp, fristFile()) != nil && first {
		os.Remove(tmp)
		fristRegDrop()
	}
}

// fristPlea steht in beiden Passwort-Fenstern, höchstens 66 Zeichen je Zeile.
const fristPlea = `

Ja, Cracken ist leicht. Aber denk daran, welche Arbeit
dahintersteckt: Medusa ist ein privates Projekt. Wenn es dir so
gefällt, wäre es schön, wenn du es wertschätzt.

Kontaktiere mich in den sozialen Medien, der Name korrekt
geschrieben: Luzifer Joshua. Dann werden wir uns einig.
`

// fristGate fragt nach dem Passwort, wenn die Frist um ist. false = Medusa beenden.
func (a *app) fristGate() bool {
	if exe, err := os.Executable(); err == nil {
		fristOwn(filepath.Dir(exe))
	}
	old, forged := fristLoad()
	now := time.Now()
	s, due := old.due(now)
	back := s.back(now) && !s.locked()
	if s != old || forged {
		s.save(old.Start == 0)
	}
	if back {
		seen := max(s.Last, fristBegin.Unix())
		a.message("Datum zurückgestellt", fmt.Sprintf("Die Uhr dieses PCs steht auf dem %s.\nRichtig wäre mindestens der %s.\n\n"+
			"Bitte stell Datum und Uhrzeit richtig und starte Medusa neu.", now.Format("02.01.2006"), time.Unix(seen, 0).Format("02.01.2006")))
		if old.Start == 0 {
			return false
		}
	}
	if old.Start == 0 && !forged { // erster Start nach dem Installieren
		a.message("Herzlichen Glückwunsch, du bist Betatester!", fmt.Sprintf("Diese Version ist zunächst auf %d Tage beschränkt.\n"+
			"Danach muss sie vom Vertreiber freigeschaltet werden:\nEr gibt dir ein Passwort, das du einmal eingibst.\n\n"+
			"Deine Dateien sind davon nicht betroffen.", fristDays))
	}
	if !due && !back && !s.locked() {
		return true
	}
	note := fmt.Sprintf("Die %d Tage sind um. Der Vertreiber schaltet Medusa frei.", fristDays)
	if back {
		note = "Datum zurückgestellt. Bitte richtig stellen oder freischalten."
	} else if forged {
		note = "Zeitmerker verändert. Gesperrt bis zum Master-Developer-Passwort."
	} else if s.locked() {
		note = "Gesperrt. Bitte Master-Developer-Passwort eingeben."
	}
	for !s.Open {
		var in string
		var ok bool
		if s.locked() {
			a.psi = true
			in, ok = a.inputSecret("Ψ  MASTER DEVELOPER  Ψ", note+fristPlea+"\nMaster-Developer-Passwort:")
			a.psi = false
		} else {
			in, ok = a.inputSecret("Medusa Commander Beta", note+fristPlea+"\nPasswort vom Vertreiber:")
		}
		if !ok || a.quit {
			return false
		}
		if strings.TrimSpace(in) == "" {
			continue
		}
		s = s.try(in)
		s.save(false)
		switch left := fristTries - s.Fails; {
		case left > 1:
			note = fmt.Sprintf("Falsches Passwort. Noch %d Versuche.", left)
		case left == 1:
			note = "Falsches Passwort. Noch 1 Versuch."
		case left == 0:
			note = fmt.Sprintf("%d-mal falsch. Bitte Master-Developer-Passwort eingeben.", fristTries)
		default:
			note = "Falsch. Bitte Master-Developer-Passwort eingeben."
		}
	}
	a.message("Medusa Commander", "Freigeschaltet. Danke fürs Testen!")
	return true
}
