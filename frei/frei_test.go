package frei

import "testing"

func TestStamp(t *testing.T) {
	setup := []byte("MZ setup")
	a := Stamp(setup, Hash("Anna"))
	b := Stamp(a, Hash(" Bernd "))
	if len(a) != len(setup)+Size || len(b) != len(a) || string(b[:len(setup)]) != string(setup) {
		t.Fatal("Länge", len(a), len(b))
	}
	if Parse(a[len(setup):]) != Hash("Anna") || Parse(b[len(setup):]) != Hash("Bernd") {
		t.Error("Prüfwert")
	}
	for _, s := range []string{"", Mark, Mark + "xyz", Hash("Anna")} {
		if Parse([]byte(s)) != "" {
			t.Errorf("%q gilt", s)
		}
	}
}
