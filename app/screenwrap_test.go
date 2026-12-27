package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func TestWordWrap(t *testing.T) {
	for in, want := range map[string][]string{
		"": {""}, "kurz": {"kurz"}, "genau zehn": {"genau zehn"}, "Defender prüft jede": {"Defender", "prüft jede"},
		"  zwei drei vier": {"  zwei", "drei vier"}, "abcdefghijklm": {"abcdefghij", "klm"}, "a bcdefghijklmn": {"a bcdefghi", "jklmn"},
	} {
		if g := wordWrap(in, 10); !slices.Equal(g, want) {
			t.Errorf("%q: %q", in, g)
		}
	}
	long := strings.Repeat("wort für wort ", 30)
	for _, l := range wordWrap(long, 40) {
		if runewidth.StringWidth(l) > 40 {
			t.Error(l)
		}
	}
}
