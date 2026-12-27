//go:build !windows

package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Nur zum Testen der Oberfläche: MEDUSA_NETSIM=<Kennwort> spielt einen Computer
// mit Anmeldung nach.
var simLoggedIn bool

func simRanges() []netRange {
	if os.Getenv("MEDUSA_NETSIM") == "" {
		return nil
	}
	return []netRange{{net.ParseIP("127.0.0.1").To4(), net.CIDRMask(24, 32)}}
}

func netShares(host string) ([]netShare, error) {
	if os.Getenv("MEDUSA_NETSIM") == "" {
		return nil, errors.New("nur unter Windows")
	}
	if !simLoggedIn {
		return nil, errNetLogin
	}
	return []netShare{{"Filme", "Alle Filme"}, {"Austausch", ""}, {"C$", "ganzes Laufwerk C: (nur mit Administratorkonto)"}}, nil
}
func netTry(path string) error {
	if !simLoggedIn {
		return errNetLogin
	}
	return nil
}
func netEnterPath(path string) string { return "/usr" }

// Nur im Testbetrieb: Anmeldung in einer Datei statt im Windows-Speicher.
func credFile(key string) string { return filepath.Join(appDir(), "netsim-"+key) }
func credSave(key, user, pass string) error {
	return os.WriteFile(credFile(key), []byte(user+"\n"+pass), 0o600)
}
func credLoad(key string) (user, pass string, ok bool) {
	b, err := os.ReadFile(credFile(key))
	user, pass, _ = strings.Cut(string(b), "\n")
	return user, pass, err == nil
}
func credDelete(key string) { os.Remove(credFile(key)) }
func netConnect(path, user, pass string) error {
	if pass != os.Getenv("MEDUSA_NETSIM") || strings.TrimSpace(user) == "" {
		return errors.New("Anmeldung abgelehnt: Benutzername oder Kennwort stimmt nicht,\noder dieses Konto darf hier nicht zugreifen.")
	}
	simLoggedIn = true
	return nil
}
