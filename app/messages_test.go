package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMessages(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Anhänge")
	run := func(cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, "content://sms'"):
			return "Row: 0 _id=1, address=+491701234567, date=1700000000000, type=1, body=Hallo, Mama\r\nRow: 7 ist, body=egal\r\n\r\nEnde\r\nRow: 1 _id=2, address=NULL, date=1700000100000, type=2, body=NULL\r\n", nil
		case strings.Contains(cmd, "content://mms'"):
			return "Row: 0 _id=5, thread_id=3, date=1690000000, msg_box=2, sub=NULL\nRow: 1 _id=6, thread_id=4, date=1690000001, msg_box=1, sub=Betreff\n", nil
		case strings.Contains(cmd, "canonical"):
			return "Row: 0 _id=7, address=0170 1234567\nRow: 1 _id=8, address=0800\n", nil
		case strings.Contains(cmd, "simple=true"):
			return "Row: 0 _id=3, recipient_ids=7 8\n", nil
		case strings.Contains(cmd, "mms/part"):
			return "Row: 0 _id=11, mid=5, ct=application/smil, text=<smil/>\nRow: 1 _id=12, mid=5, ct=image/jpeg, text=NULL\nRow: 2 _id=13, mid=5, ct=text/plain, text=Urlaub\nRow: 3 _id=14, mid=5, ct=video/3gpp, text=NULL\n", nil
		}
		return "", nil
	}
	reads := 0
	raw := func(cmd string) ([]byte, error) {
		reads++
		if strings.Contains(cmd, "part/12 ") {
			return []byte("bild"), nil
		}
		return nil, nil
	}
	no := func() bool { return false }
	l, files, lost, err := phoneMessages(run, raw, dir, no, func(string) {})
	if len(l) != 4 || files != 1 || lost != 1 || err != nil {
		t.Fatalf("%+v %d %d %v", l, files, lost, err)
	}
	if l[0].text != "Hallo, Mama\nRow: 7 ist, body=egal\n\nEnde" || l[0].dir != "empfangen" || l[0].at.Unix() != 1700000000 || l[1].text != "" || l[1].number != "" {
		t.Errorf("%+v", l[:2])
	}
	m := l[2]
	if m.text != "Urlaub" || m.number != "0170 1234567, 0800" || m.dir != "gesendet" || !strings.HasSuffix(m.files, " MMS 12.jpg") || l[3].text != "Betreff" {
		t.Errorf("%+v", l[2:])
	}
	if b, _ := os.ReadFile(filepath.Join(dir, m.files)); string(b) != "bild" {
		t.Errorf("%q", b)
	}
	reads = 0 // beim zweiten Mal wird Vorhandenes nicht noch einmal geholt
	if _, files, _, _ = phoneMessages(run, raw, dir, no, func(string) {}); reads != 1 || files != 1 {
		t.Error(reads, files)
	}
	x := parseSmsXml([]byte(`<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><smses count="2"><sms protocol="0" address="0170 1234567" date="1700000000000" type="1" subject="null" body="Hallo, Mama&#10;Row: 7 ist, body=egal&#10;&#10;Ende" contact_name="Kind" /><sms address="123" date="1" type="2" body="x" contact_name="(Unknown)" /><mms date="1"><parts/></mms></smses>`))
	if len(x) != 2 || x[0].name != "Kind" || x[1].name != "" {
		t.Fatalf("%+v", x)
	}
	o := msgTidy(append(l, x...), []phoneEntry{{"Mama", "0049 170 1234567", "", ""}})
	if len(o) != 5 || o[0].text != "x" || o[1].name != "Mama" || o[3].name != "Mama" {
		t.Errorf("%+v", o)
	}
	p := filepath.Join(t.TempDir(), "a", "n.xlsx")
	if err := writeMessages(p, o); err != nil || !exists(p) {
		t.Error(err)
	}
	// Vom Handy verweigert.
	deny := func(string) (string, error) {
		return "Error while accessing provider:sms\njava.lang.SecurityException: Permission Denial", errors.New("exit 1")
	}
	if l, _, _, err := phoneMessages(deny, raw, dir, no, func(string) {}); len(l) != 0 || err == nil || !strings.Contains(err.Error(), "erlaubt") {
		t.Error(l, err)
	}
	if !mediaIsOff(nil, "sms") || mediaIsOff(map[string]bool{"sms": false}, "sms") || mediaIsOff(nil, "tel") || !mediaIsOff(map[string]bool{"tel": true}, "tel") {
		t.Error("Vorgabe")
	}
	for ct, want := range map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "application/smil": "", "text/plain; charset=utf-8": "", "application/vnd.wap.multipart": ".dat", "video/mp4": ".mp4"} {
		if g := mmsExt(ct); g != want {
			t.Error(ct, g)
		}
	}
}
