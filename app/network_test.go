package app

import (
	"net"
	"testing"
)

func TestNetRange(t *testing.T) {
	r := netRange{net.ParseIP("192.168.178.20"), net.CIDRMask(24, 32)}
	h := r.hosts()
	if len(h) != 253 || h[0] != "192.168.178.1" || h[252] != "192.168.178.254" {
		t.Errorf("/24: %d %s..%s", len(h), h[0], h[len(h)-1])
	}
	r = netRange{net.ParseIP("10.1.2.3"), net.CIDRMask(8, 32)} // riesig: nur der Bereich um die eigene Adresse
	if h = r.hosts(); len(h) != 253 || h[0] != "10.1.2.1" {
		t.Errorf("/8: %d %s", len(h), h[0])
	}
	r = netRange{net.ParseIP("192.168.1.9"), net.CIDRMask(23, 32)}
	if h = r.hosts(); len(h) != 509 || h[0] != "192.168.0.1" {
		t.Errorf("/23: %d %s", len(h), h[0])
	}
}

func TestNetScan(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.7:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	ips := netRange{net.ParseIP("127.0.0.1"), net.CIDRMask(24, 32)}.hosts()
	got := netScan(ips, port, func() bool { return false }, func(int, int) {})
	if len(got) != 1 || got[0].ip != "127.0.0.7" {
		t.Errorf("gefunden: %v", got)
	}
}

func TestNbstat(t *testing.T) {
	b := make([]byte, 57)
	b[56] = 2
	b = append(b, append([]byte("ARBEITSGRUPPE  \x00"), 0x84, 0)...)
	b = append(b, append([]byte("BUERO-PC       \x00"), 0x04, 0)...)
	if n := parseNbstat(b); n != "BUERO-PC" {
		t.Errorf("Name %q", n)
	}
}

func TestUncParts(t *testing.T) {
	for _, c := range []struct {
		in, host, share string
		ok              bool
	}{
		{`\\192.168.1.20\Filme\alt`, "192.168.1.20", "Filme", true},
		{`\\PC\C$\`, "PC", "C$", true},
		{`\\?\C:\x`, "", "", false},
		{`\\PC`, "", "", false},
		{`C:\x`, "", "", false},
	} {
		if h, s, ok := uncParts(c.in); h != c.host || s != c.share || ok != c.ok {
			t.Errorf("%s: %q %q %v", c.in, h, s, ok)
		}
	}
}
