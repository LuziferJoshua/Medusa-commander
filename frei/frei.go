// Package frei: der Prüfwert eines Passworts und wie er an einer Setup-Datei hängt.
// Medusa, das Setup und das Vorsetup halten sich daran.
package frei

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	rounds = 300_000
	salt   = "Medusa Commander Beta"

	// Hinten an der Setup-Datei: Marke, 64 Zeichen Prüfwert, Zeilenende. Das Setup legt
	// die Zeile als File neben das Programm (medusa.nsi liest genau Size Byte).
	Mark = "MEDUSA-PW1:"
	Size = len(Mark) + 64 + 1
	File = "freigabe.dat"
)

// Hash ist der Prüfwert. Aus ihm lässt sich das Passwort nicht ablesen.
func Hash(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "ψ", "Ψ")
	h := sha256.Sum256([]byte(salt + s))
	for range rounds {
		h = sha256.Sum256(append(h[:], salt...))
	}
	return fmt.Sprintf("%x", h)
}

// Parse liest die Zeile, "" = keine gültige.
func Parse(b []byte) string {
	s, ok := strings.CutPrefix(strings.TrimSpace(string(b)), Mark)
	if _, err := hex.DecodeString(s); !ok || err != nil || len(s) != 64 {
		return ""
	}
	return s
}

// Stamp hängt den Prüfwert an ein Setup, ein früherer wird ersetzt.
func Stamp(setup []byte, hash string) []byte {
	if n := len(setup) - Size; n > 0 && Parse(setup[n:]) != "" {
		setup = setup[:n]
	}
	return append(bytes.Clone(setup), Mark+hash+"\n"...)
}
