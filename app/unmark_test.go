package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Unter Linux ist „datei:Zone.Identifier“ eine normale Datei – der Ablauf ist
// derselbe wie beim Zusatzstrom unter Windows.
func TestUnmark(t *testing.T) {
	f := filepath.Join(t.TempDir(), "Setup (1).zip")
	old := time.Date(2020, 5, 1, 12, 0, 0, 0, time.Local)
	os.WriteFile(f, []byte("inhalt"), 0o444)
	os.WriteFile(f+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644)
	os.Chtimes(f, old, old)
	for i := 0; i < 2; i++ { // zweimal: ohne Markierung passiert nichts
		if err := unmark(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(f + ":Zone.Identifier"); err == nil {
		t.Error("Markierung noch da")
	}
	b, _ := os.ReadFile(f)
	st, _ := os.Stat(f)
	if string(b) != "inhalt" || !st.ModTime().Equal(old) || st.Mode().Perm()&0o200 != 0 {
		t.Errorf("Datei verändert: %q %v %v", b, st.ModTime(), st.Mode())
	}
}
