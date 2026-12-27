package app

import (
	"os"
	"testing"
	"time"
)

func TestProcSee(t *testing.T) {
	me := uint32(os.Getpid())
	l, ok := procList()
	found := false
	for _, p := range l {
		found = found || p.pid == me && p.name != ""
	}
	if !ok || !found {
		t.Fatal("eigener Prozess fehlt", l)
	}
	b := make([]byte, 300<<20)
	for i := range b {
		b[i] = 1
	}
	if m := procMem(me); m < 300<<20 || m > 3<<30 {
		t.Error("Speicher", m)
	}
	for at := time.Now(); time.Since(at) < 300*time.Millisecond; {
	}
	if c := procCPU(me); c < 100*time.Millisecond || c > time.Minute {
		t.Error("Rechenzeit", c)
	}
	for range 5 {
		near, far, ok := procGPU()
		t.Log(near, far, ok, b[7])
	}
}
