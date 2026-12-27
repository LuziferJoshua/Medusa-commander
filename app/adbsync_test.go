package app

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Gegen einen echten ADB-Dienst: MEDUSA_ADBPORT, MEDUSA_ADBSER, MEDUSA_ADBSRC (Ordner).
func TestAdbSyncReal(t *testing.T) {
	src, ser := os.Getenv("MEDUSA_ADBSRC"), os.Getenv("MEDUSA_ADBSER")
	if src == "" {
		t.Skip("nur von Hand")
	}
	l, _ := os.ReadDir(src)
	no := func() bool { return false }
	for _, n := range []int{1, 10, 50, 400} {
		dst := t.TempDir()
		var fs []adbFile
		for _, e := range l {
			i, _ := e.Info()
			fs = append(fs, adbFile{src + "/" + e.Name(), filepath.Join(dst, e.Name()), i.Size(), time.Time{}})
		}
		var s adbSync
		var got atomic.Int64
		t0, tears, waits := time.Now(), 0, 0
		for todo := fs; len(todo) > 0; {
			b := todo[:min(n, len(todo))]
			used, err := s.pull(ser, b, no, &got, nil)
			if !used {
				t.Fatal(err)
			}
			if err != nil {
				tears++
				time.Sleep(50 * time.Millisecond)
				if strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "not found") {
					time.Sleep(200 * time.Millisecond)
					tears--
					if waits++; waits > 100 {
						t.Fatal(err)
					}
				}
			}
			var miss []adbFile
			for _, f := range b {
				a, _ := os.ReadFile(f.remote)
				b, e := os.ReadFile(f.local)
				if e != nil || string(a) != string(b) {
					miss = append(miss, f)
					if e == nil {
						t.Error("Rest liegt da", f.local)
					}
				}
			}
			if todo = append(miss, todo[len(b):]...); tears > 100 {
				t.Fatal(err)
			}
		}
		s.close()
		t.Logf("%d auf einmal: %d Dateien in %v (samt Vergleich), %d Abrisse", n, len(fs), time.Since(t0).Round(time.Millisecond), tears)
	}
}

// Nachgemachter Dienst: Datei 3 ist gesperrt, bei Datei 5 reißt die Verbindung
// zweimal ab, danach ist das Handy eine Weile „offline“.
func TestAdbSyncTorn(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	t.Setenv("MEDUSA_ADBPORT", strings.Split(l.Addr().String(), ":")[1])
	var tear, away atomic.Int32
	tear.Store(2)
	at := time.Date(2022, 5, 6, 7, 8, 9, 0, time.Local)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				q := func() string {
					b := make([]byte, 4)
					io.ReadFull(c, b)
					var n int
					fmt.Sscanf(string(b), "%04x", &n)
					b = make([]byte, n)
					io.ReadFull(c, b)
					return string(b)
				}
				if q() != "host:transport:S 1" {
					return
				}
				if away.Add(-1) >= 0 {
					io.WriteString(c, "FAIL000edevice offline")
					return
				}
				io.WriteString(c, "OKAY")
				q()
				io.WriteString(c, "OKAY")
				u := func(v int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
				for {
					h := make([]byte, 8)
					if _, err := io.ReadFull(c, h); err != nil {
						return
					}
					p := make([]byte, binary.LittleEndian.Uint32(h[4:]))
					io.ReadFull(c, p)
					name := string(p)
					switch {
					case string(h[:4]) == "STAT":
						c.Write(slices.Concat([]byte("STAT"), u(0o100644), u(5), u(int(at.Unix()))))
					case strings.HasSuffix(name, "3.jpg"):
						c.Write(slices.Concat([]byte("FAIL"), u(3), []byte("weg")))
					case strings.HasSuffix(name, "5.jpg") && tear.Add(-1) >= 0:
						c.Write(slices.Concat([]byte("DATA"), u(5), []byte("ab")))
						away.Store(1)
						return
					default:
						c.Write(slices.Concat([]byte("DATA"), u(3), []byte("abc"), []byte("DATA"), u(2), []byte("de"), []byte("DONE"), u(0)))
					}
				}
			}()
		}
	}()
	d := t.TempDir()
	if runtime.GOOS != "windows" {
		os.WriteFile(d+"/adb", []byte("#!/bin/sh\necho 'S 1' >/dev/null; printf 'List of devices attached\\nS_1 device\\n'\n"), 0o755)
		useAdb(t, d+"/adb")
	}
	var s adbSync
	defer s.close()
	var got atomic.Int64
	no := func() bool { return false }
	var todo []adbFile
	for i := range 9 {
		n := fmt.Sprintf("%d.jpg", i)
		todo = append(todo, adbFile{"/sdcard/ü " + n, filepath.Join(d, n), 5, time.Time{}})
	}
	tears, offline := 0, 0
	for range 10 {
		used, err := s.pull("S 1", todo, no, &got, nil)
		if !used {
			t.Fatal(err)
		}
		if e := (errAway{}); errors.As(err, &e) {
			offline++
		} else if err != nil {
			tears++
		}
		todo = slices.DeleteFunc(todo, func(f adbFile) bool {
			b, _ := os.ReadFile(f.local)
			st, e := os.Stat(f.local)
			if e == nil && (string(b) != "abcde" || !st.ModTime().Equal(at)) {
				t.Error(f.local, string(b), st.ModTime())
			}
			return e == nil
		})
		if err == nil {
			break
		}
	}
	if len(todo) != 1 || !strings.HasSuffix(todo[0].remote, "3.jpg") || tears != 2 || offline != 2 || s.off {
		t.Error(todo, tears, offline, s.off)
	}
	// Nach der laufenden Datei beenden: Der Rest wird gar nicht erst angefangen.
	var cut atomic.Bool
	cut.Store(true)
	more := []adbFile{{"/sdcard/a.jpg", filepath.Join(d, "a.jpg"), 5, at}, {"/sdcard/b.jpg", filepath.Join(d, "b.jpg"), 5, at}}
	if used, err := s.pull("S 1", more, no, &got, &cut); !used || err != errCut || !exists(more[0].local) || exists(more[1].local) || s.rd.Load() == 0 || s.wr.Load() == 0 {
		t.Error(used, err)
	}
	// Abbrechen und ein Dienst, den es nicht gibt.
	if used, _ := s.pull("S 1", []adbFile{{"/x", filepath.Join(d, "gibt", "es nicht"), 5, at}}, no, &got, nil); !used {
		t.Error("nicht benutzt")
	}
	s.close()
	l.Close()
	for i := range 4 {
		if used, _ := s.pull("S 1", todo, no, &got, nil); used || s.off != (i >= 2) {
			t.Error(i, used, s.off)
		}
	}
}
