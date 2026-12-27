package app

import (
	"os"
	"strings"
	"unicode/utf16"
)

// psMax: Windows nimmt für einen Programmaufruf höchstens 32.767 Zeichen an,
// dazu kommen Anführungszeichen, die maskiert werden müssen.
const psMax = 30000

// psShort: Ist das Skript (letztes Argument) dafür zu lang, liest PowerShell es
// aus einer Datei. tidy räumt sie danach weg.
func psShort(args []string) (short []string, tidy func()) {
	tidy = func() {}
	if len(args) == 0 {
		return args, tidy
	}
	script := args[len(args)-1]
	if len(utf16.Encode([]rune(script)))+strings.Count(script, `"`)+strings.Count(script, `\`) < psMax {
		return args, tidy
	}
	f, err := os.CreateTemp("", "medusa-skript-*.txt")
	if err != nil {
		return args, tidy
	}
	_, err = f.WriteString(script)
	if e := f.Close(); err != nil || e != nil {
		os.Remove(f.Name())
		return args, tidy
	}
	short = append(append([]string{}, args[:len(args)-1]...), "Invoke-Expression ([IO.File]::ReadAllText("+psQuote(f.Name())+",[Text.Encoding]::UTF8))")
	return short, func() { os.Remove(f.Name()) }
}
