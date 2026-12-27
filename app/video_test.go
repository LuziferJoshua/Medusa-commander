package app

import (
	"errors"
	"testing"
	"time"
)

func TestPlayTwice(t *testing.T) {
	bad := errors.New("belegt")
	n := 0
	stop := make(chan struct{})
	never := func() bool { return false }
	err := playTwice(stop, func() error {
		if n++; n == 1 {
			return bad
		}
		return nil
	}, never)
	if err != nil || n != 2 {
		t.Error("zweiter Versuch", err, n)
	}
	n = 0
	if err := playTwice(stop, func() error { n++; return bad }, func() bool { return true }); err != bad || n != 1 {
		t.Error("lief schon", err, n)
	}
	n = 0
	go func() { time.Sleep(50 * time.Millisecond); close(stop) }()
	if err := playTwice(stop, func() error { n++; return bad }, never); err != nil || n != 1 {
		t.Error("Maus ist weg", err, n)
	}
}

// Wer über ein Video hinwegfährt, während das vorige noch schließt, startet nichts.
func TestPlaySlot(t *testing.T) {
	playSlot <- struct{}{}
	p := &player{path: "x.mp4", stop: make(chan struct{})}
	done := make(chan struct{})
	go func() { p.run(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	p.mu.Lock()
	if p.err != nil || p.seq != 0 {
		t.Error("nicht gewartet", p.err)
	}
	p.mu.Unlock()
	close(p.stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("wartet weiter")
	}
	<-playSlot
}
