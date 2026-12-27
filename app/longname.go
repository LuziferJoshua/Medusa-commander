package app

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Kein Dateisystem hier erlaubt längere Namen (ohne Ordner). Windows zählt
// UTF-16-Einheiten, Linux Bytes.
const maxName = 255

func nameLen(s string) int {
	if runtime.GOOS == "windows" {
		return len(utf16.Encode([]rune(s)))
	}
	return len(s)
}

func byteLen(s string) int { return len(s) }

// cutName kürzt hinten auf höchstens n, ohne Zeichen zu zerreißen.
func cutName(s string, n int, size func(string) int) string {
	for s != "" && size(s) > n {
		_, k := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-k]
	}
	return s
}

// addName hängt suffix an den Dateinamen. Wird er dadurch zu lang, wird er vorher
// gekürzt und bekommt eine Kennung, damit zwei lange Namen verschieden bleiben. Gezählt
// werden Bytes: So passt der Name auch auf ein Netzlaufwerk mit Linux.
func addName(path, suffix string) string {
	dir, name := filepath.Split(path)
	most := volOf(path).nameMax(name)
	if len(name+suffix) <= most {
		return path + suffix
	}
	h := fnv.New64a()
	h.Write([]byte(name))
	suffix = fmt.Sprintf("~%016x%s", h.Sum64(), suffix)
	return dir + cutName(name, most-len(suffix), byteLen) + suffix
}

// numbered macht aus „Name.ext“ „Name (2).ext“ und kürzt dafür den Namen, wenn nötig.
func numbered(dir, name string, n int) string {
	x := filepath.Ext(name)
	if nameLen(x) > 40 { // Punkt mitten im Text, keine Endung
		x = ""
	}
	tail := fmt.Sprintf(" (%d)%s", n, x)
	return cutName(strings.TrimSuffix(name, x), volOf(dir).nameMax(name)-nameLen(tail), nameLen) + tail
}
