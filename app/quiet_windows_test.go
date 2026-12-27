package app

import "testing"

func TestQuietWindows(t *testing.T) {
	a, b := listDrives(), quietDrives()
	if len(a) == 0 || len(a) != len(b) {
		t.Fatal(a, b)
	}
	for i := range a {
		if a[i].root != b[i].root || a[i].kind != b[i].kind || a[i].total != b[i].total {
			t.Error(a[i], b[i])
		}
	}
	if n := testing.AllocsPerRun(1, func() { lxDevices() }); lxDevices() == "" || n > 1000 {
		t.Error("Plattenliste")
	}
}
