package app

import "testing"

// Nur lesend; ohne Administratorrechte kommt „nicht messbar“ heraus.
func TestMeasureAccess(t *testing.T) {
	ms, ok := measureAccess(`C:\`)
	t.Log(ms, ok)
	if _, ok := measureAccess(`\\server\freigabe`); ok {
		t.Error("Netzlaufwerk gemessen")
	}
}
