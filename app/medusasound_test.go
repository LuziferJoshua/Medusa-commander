package app

import (
	"encoding/binary"
	"fmt"
	"os"
	"testing"
)

func TestMedusaPCM(t *testing.T) {
	for kind := range tones {
		b := medusaPCM(kind)
		if p := os.Getenv("MEDUSA_PCMOUT"); p != "" {
			os.WriteFile(fmt.Sprint(p, kind), b, 0o644)
		}
		peak, sum := 0, 0.0
		for i := 0; i+1 < len(b); i += 2 {
			v := int(int16(binary.LittleEndian.Uint16(b[i:])))
			peak = max(peak, v, -v)
			sum += float64(v) * float64(v)
		}
		if peak < 15000 || peak > 32000 || !(sum/float64(len(b)/2) > 1e6) || len(b)%4 != 0 {
			t.Error(peak, sum/float64(len(b)/2))
		}
		if n := len(b); b[n-1] != 0 && b[n-1] != 255 || b[1] > 2 && b[1] < 254 {
			t.Error("knackt am Rand", kind)
		}
	}
}

func TestCallSound(t *testing.T) {
	toneBusy.Store(true) // nichts wirklich abspielen
	defer toneBusy.Store(false)
	callSound(true)
	at := callAt.Load()
	if callSound(true); at == 0 || callAt.Load() != at {
		t.Error("ruft zu oft")
	}
	if callSound(false); callAt.Load() != 0 {
		t.Error("nicht zurückgesetzt")
	}
}
