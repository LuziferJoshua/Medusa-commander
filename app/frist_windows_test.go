package app

import (
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// Beide Merker auf echtem Windows: speichern, aktualisieren, deinstallieren, eingreifen.
func TestFristWindows(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	defer func(k string) { fristKey = k }(fristKey)
	fristKey = `Software\MedusaCommanderTest`
	fristRegDrop()
	defer registry.DeleteKey(registry.CURRENT_USER, fristKey)
	if s, forged := fristLoad(); forged || s.Start != 0 {
		t.Fatal("erster Start", s, forged)
	}
	want := fristState{Start: fristBegin.Unix() + 5}
	want.save(true)
	check := func(what string, bad bool) {
		t.Helper()
		if s, forged := fristLoad(); forged != bad || !bad && s != want {
			t.Error(what, s, forged)
		}
	}
	check("nächster Start", false)
	want.Fails, want.Last = 3, want.Start+99
	want.save(false)
	check("nach falschen Eingaben", false)
	want = fristState{Start: want.Start, Open: true}
	want.save(false)
	check("freigeschaltet", false)

	b, _ := os.ReadFile(fristFile())
	os.Remove(fristFile())
	check("Datei gelöscht", true)
	os.WriteFile(fristFile(), b, 0o644)
	check("Datei zurück", false)
	os.WriteFile(fristFile(), nil, 0o644)
	check("Datei geleert", true)
	os.WriteFile(fristFile(), b, 0o644)
	k, err := registry.OpenKey(registry.CURRENT_USER, fristKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	k.SetQWordValue("Start", 1)
	check("Registry geändert", true)
	k.DeleteValue("Start")
	check("ein Wert fehlt", true)
	k.Close()
	fristRegDrop()
	check("Registry gelöscht", true)
}
