package app

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Der direkte Weg zum Handy: Medusa redet selbst mit dem ADB-Dienst, der auf dem
// PC läuft, statt für jedes Paket eine adb.exe zu starten.
//
// Grund: Reißt die Verbindung zum Handy kurz ab, bricht adb.exe beim Kopieren
// absichtlich hart ab („protocol fault: failed to read stat response“), Windows
// meldet das als Absturz. Hier ist es nur ein Lesefehler, Medusa macht weiter.
// Außerdem fällt der Programmstart je Paket weg. „n auf einmal“ heißt: So viele
// Dateien werden im Voraus angefordert.
//
// Klappt der direkte Weg nicht, kopiert wie bisher adb.exe.

type adbSync struct {
	c    net.Conn
	r    *bufio.Reader
	fail int          // Fehlversuche nacheinander
	off  bool         // geht hier nicht
	away time.Time    // seit wann der Dienst das Handy nicht erreicht
	rd   atomic.Int64 // Nanosekunden: auf Daten gewartet
	wr   atomic.Int64 // Nanosekunden: am PC geschrieben
}

// errAway: Der Dienst läuft, erreicht das Handy aber gerade nicht.
type errAway struct{ error }

// adbAwayMax: So lange darf das dauern, obwohl das Handy in der Liste steht. Danach
// ist adb.exe dran.
const adbAwayMax = time.Minute

// errDisk: Das Ziel nimmt nichts mehr an.
type errDisk struct{ error }

const adbSyncTry = 3

func adbPort() string {
	for _, k := range []string{"MEDUSA_ADBPORT", "ANDROID_ADB_SERVER_PORT"} {
		if p := os.Getenv(k); p != "" {
			return p
		}
	}
	if os.Getenv("MEDUSA_ADBBIN") != "" { // Tests mit nachgemachtem adb haben keinen Dienst
		return ""
	}
	return "5037"
}

func (s *adbSync) close() {
	if s.c != nil {
		s.c.Close()
	}
	s.c, s.r = nil, nil
}

// open verbindet mit dem Dienst und dem Handy. there: Der Dienst läuft.
func (s *adbSync) open(serial string) (there bool, err error) {
	port := adbPort()
	if port == "" {
		return false, errors.New("kein Dienst")
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 3*time.Second)
	if err != nil {
		return false, err
	}
	c.SetDeadline(time.Now().Add(adbQuick))
	for _, q := range []string{"host:transport:" + serial, "sync:"} {
		b := make([]byte, 4)
		if _, err = fmt.Fprintf(c, "%04x%s", len(q), q); err == nil {
			_, err = io.ReadFull(c, b)
		}
		if err == nil && string(b) != "OKAY" {
			t, _ := io.ReadAll(io.LimitReader(c, 300))
			err = fmt.Errorf("%s%s", b, t)
		}
		if err != nil {
			c.Close()
			return true, err
		}
	}
	c.SetDeadline(time.Time{})
	s.c, s.r = c, bufio.NewReaderSize(timedReader{c, &s.rd}, 256<<10)
	adbBoost()
	return true, nil
}

// pull holt die Dateien nacheinander, alle auf einmal angefordert. used = false:
// Der direkte Weg geht nicht, adb.exe ist dran. err: Verbindung abgerissen oder
// Ziel voll. Was ankam, zeigt sich am Ziel. got zählt die Bytes mit.
func (s *adbSync) pull(serial string, files []adbFile, halt func() bool, got *atomic.Int64, cut *atomic.Bool) (used bool, err error) {
	if s.off {
		return false, nil
	}
	if s.c == nil {
		there, e := s.open(serial)
		if e != nil {
			if t := e.Error(); there && (strings.Contains(t, "offline") || strings.Contains(t, "not found") || strings.Contains(t, "no devices")) {
				if s.away.IsZero() {
					s.away = time.Now()
				}
				if time.Since(s.away) < adbAwayMax {
					return true, errAway{e}
				}
			}
			if s.fail++; s.fail >= adbSyncTry {
				s.off = true
				devLog("ADB direkt: geht nicht (%v), ab jetzt mit adb.exe", e)
			}
			return there && !s.off, e
		}
		s.fail, s.away = 0, time.Time{}
	}
	c := s.c
	quit := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // Abbrechen
		defer wg.Done()
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				if halt() {
					c.Close()
					return
				}
			}
		}
	}()
	go func() { // Anfordern
		defer wg.Done()
		w := bufio.NewWriterSize(c, 32<<10)
		for _, f := range files {
			for _, id := range []string{"STAT", "RECV"} {
				w.WriteString(id)
				binary.Write(w, binary.LittleEndian, uint32(len(f.remote)))
				w.WriteString(f.remote)
			}
		}
		w.Flush()
	}()
	for i, f := range files {
		if err = s.one(f, got); err != nil {
			err = fmt.Errorf("%s: %w", f.remote, err)
			break
		}
		if cut != nil && cut.Load() && i < len(files)-1 {
			err = errCut
			break
		}
	}
	if err != nil {
		s.close()
	}
	close(quit)
	wg.Wait()
	if err == nil && halt() { // vielleicht schon geschlossen
		s.close()
	}
	return true, err
}

func (s *adbSync) head() (id string, n uint32, err error) {
	var h [8]byte
	_, err = io.ReadFull(s.r, h[:])
	return string(h[:4]), binary.LittleEndian.Uint32(h[4:]), err
}

// one nimmt die Antwort für eine Datei entgegen. Gibt das Handy sie nicht frei,
// ist das kein Fehler der Verbindung.
func (s *adbSync) one(f adbFile, got *atomic.Int64) error {
	var st [16]byte
	if _, err := io.ReadFull(s.r, st[:]); err != nil {
		return err
	}
	if string(st[:4]) != "STAT" {
		return fmt.Errorf("unerwartete Antwort %q", st[:4])
	}
	when := f.mtime
	if t := binary.LittleEndian.Uint32(st[12:]); t > 0 {
		when = time.Unix(int64(t), 0)
	}
	var out *os.File
	var made error
	drop := func() {
		if out != nil {
			out.Close()
			os.Remove(lp(f.local))
		}
	}
	create := func() {
		if out == nil && made == nil {
			if out, made = os.Create(lp(f.local)); made != nil {
				devLog("ADB direkt: %s: %v", filepath.Base(f.local), made)
			}
		}
	}
	for {
		id, n, err := s.head()
		if err != nil {
			drop()
			return err
		}
		switch id {
		case "DATA":
			if n > 1<<20 {
				drop()
				return fmt.Errorf("unerwartete Länge %d", n)
			}
			create()
			if out == nil { // dieser Name geht am Ziel nicht: überspringen
				if _, err := io.CopyN(io.Discard, s.r, int64(n)); err != nil {
					return err
				}
				continue
			}
			w := &diskWriter{f: out, took: &s.wr}
			if _, err := io.CopyN(w, s.r, int64(n)); err != nil {
				drop()
				if w.err != nil {
					return errDisk{w.err}
				}
				return err
			}
			got.Add(int64(n))
		case "DONE":
			if create(); out == nil {
				return nil
			}
			t := time.Now()
			err := out.Close()
			if s.wr.Add(int64(time.Since(t))); err != nil {
				os.Remove(lp(f.local))
				return errDisk{err}
			}
			if !when.IsZero() {
				os.Chtimes(lp(f.local), when, when)
			}
			return nil
		case "FAIL":
			b := make([]byte, min(n, 4096))
			if _, err := io.ReadFull(s.r, b); err != nil {
				drop()
				return err
			}
			devLog("ADB direkt: %s: %s", f.remote, b)
			drop()
			return nil
		default:
			drop()
			return fmt.Errorf("unerwartete Antwort %q", id)
		}
	}
}

// diskWriter merkt sich, ob das Schreiben schuld war und nicht das Lesen.
type diskWriter struct {
	f    *os.File
	err  error
	took *atomic.Int64
}

type timedReader struct {
	r    io.Reader
	took *atomic.Int64
}

func (t timedReader) Read(p []byte) (int, error) {
	from := time.Now()
	n, err := t.r.Read(p)
	t.took.Add(int64(time.Since(from)))
	return n, err
}

func (d *diskWriter) Write(p []byte) (int, error) {
	t := time.Now()
	n, err := d.f.Write(p)
	d.took.Add(int64(time.Since(t)))
	d.err = err
	return n, err
}
