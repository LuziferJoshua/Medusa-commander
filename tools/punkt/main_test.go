package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	d := filepath.Join(t.TempDir(), "777")
	sub := d + sep + "Sonstiges" + sep + "Ordner."
	if err := os.MkdirAll(raw(sub), 0o777); err != nil {
		t.Fatal(err)
	}
	for n, b := range map[string]string{
		"AUD-20240101-WA0236.": "OggS\x00\x02..OpusHead", "AUD-20240101-WA0237.": "\x00\x00\x00\x18ftypmp42", "AUD-20240101-WA0237.m4a": "schon da",
		"AUD-20240101-WA0236": "", "nichts. . ": "?", "aux.txt": "a", "Lied.mp3": "gut", "Foto.jpg.": "\xff\xd8\xff", "Grüße 🎉.": "x",
	} {
		if err := os.WriteFile(raw(sub+sep+n), []byte(b), 0o666); err != nil {
			t.Fatal(n, err)
		}
	}
	f := run(d)
	var got []string
	es, err := os.ReadDir(raw(d + sep + "Sonstiges" + sep + "Ordner"))
	for _, e := range es {
		got = append(got, e.Name())
		if bad(e.Name()) || !plainOK(d+sep+"Sonstiges"+sep+"Ordner"+sep+e.Name()) {
			t.Error("noch schlecht:", e.Name())
		}
	}
	sort.Strings(got)
	want := "AUD-20240101-WA0236|AUD-20240101-WA0236.opus|AUD-20240101-WA0237 (2).m4a|AUD-20240101-WA0237.m4a|Foto.jpg|Grüße 🎉|Lied.mp3|_aux.txt|nichts"
	if strings.Join(got, "|") != want || err != nil || f.fixed != 7 || f.failed+f.broken != 0 {
		t.Errorf("%q %v %+v", got, err, f)
	}
	if b, _ := os.ReadFile(d + sep + "Sonstiges" + sep + "Ordner" + sep + "AUD-20240101-WA0237.m4a"); string(b) != "schon da" {
		t.Error("überschrieben")
	}
	if f := run(d); f.fixed+f.failed+f.broken != 0 {
		t.Errorf("zweites Mal: %+v", f)
	}
}

func TestWipe(t *testing.T) {
	top := t.TempDir()
	d := top + sep + "777"
	sub := d + sep + "Sonstiges." + sep + "2024"
	os.MkdirAll(raw(sub), 0o777)
	os.MkdirAll(raw(top+sep+"bleibt."), 0o777)
	for _, n := range []string{"AUD-20240101-WA0236.", "AUD-20240101-WA0236", "aux", "Lied.mp3", "Leer "} {
		if err := os.WriteFile(raw(sub+sep+n), []byte("abc"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(raw(sub+sep+"Lied.mp3"), 0o444) // schreibgeschützt
	if w := wipeAsk(d, func(string) string { return "nein" }); w != nil || len(listed(sub)) != 5 {
		t.Error("ohne Ja gelöscht")
	}
	w := wipeAsk(d, func(string) string { return "ja" })
	if w == nil || w.files != 5 || w.gone != 5 || w.bytes != 15 || len(w.left) != 0 {
		t.Errorf("%+v", w)
	}
	if l := listed(top); len(l) != 1 || !l["bleibt."] {
		t.Error(l)
	}
}

func TestKeep(t *testing.T) {
	t.Setenv("USERPROFILE", filepath.FromSlash("/users/x"))
	t.Setenv("SystemRoot", filepath.FromSlash("/windows"))
	for p, no := range map[string]bool{"/": true, "/users": true, "/users/x": true, "/users/x/Documents": true, "/users/x/Documents/777": false, "/windows/temp": true, "/platte/777": false} {
		if (keep(filepath.FromSlash(p)) != "") != no {
			t.Error(p, keep(filepath.FromSlash(p)))
		}
	}
}

// Der direkte Weg versagt, erst nach dem Überschreiben geht es. Und eine bleibt.
func TestWipeTrick(t *testing.T) {
	d := t.TempDir() + sep + "777"
	os.MkdirAll(raw(d), 0o777)
	for _, n := range []string{"a.", "b.", "c.txt", "fest."} {
		os.WriteFile(raw(d+sep+n), []byte("abc"), 0o666)
	}
	eraseFn = func(p string) error {
		if st, err := os.Lstat(p); err == nil && st.Size() > 0 && !strings.HasSuffix(p, ".txt") || strings.Contains(p, "fest") {
			return os.ErrNotExist
		}
		return erase(p)
	}
	defer func() { eraseFn = erase }()
	w := wipeAsk(d, func(string) string { return "ja" })
	if w.gone != 3 || w.trick != 2 || len(w.left) != 1 || !strings.Contains(w.left[0], "fest.") {
		t.Errorf("%d %d %q", w.gone, w.trick, w.left)
	}
}
