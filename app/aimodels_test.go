package app

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSortAI(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	hash := regexp.MustCompile(`(sha256[-:])(\w\w)\b`)
	long := func(s string) string { // so lang wie echte Prüfsummen
		return hash.ReplaceAllStringFunc(s, func(m string) string { return m[:7] + strings.Repeat(m[7:], 32) })
	}
	w := func(n, text string) {
		n, text = long(n), long(text)
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	lib := "/manifests/registry.ollama.ai/library/"
	man := func(l ...string) string {
		return `{"config":{"digest":"sha256:cc"},"layers":[{"digest":"sha256:` + strings.Join(l, `"},{"digest":"sha256:`) + `"}]}`
	}
	fill := func() {
		for _, d := range []string{"D/ollama", "home/ich/.ollama/models", "usr/share/ollama/.ollama/models"} {
			w(d+"/blobs/sha256-cc", "conf")
			w(d+"/blobs/sha256-11", "gewicht eins "+d)
			w(d+"/blobs/sha256-99-partial", "halb")
		}
		w("D/ollama/blobs/sha256:22", "gewicht zwei") // alte Schreibweise
		w("D/ollama/blobs/sha256-aa", "lizenz")
		w("D/ollama"+lib+"llama3.1/8b", man("11", "aa"))
		w("D/ollama"+lib+"qwen3/latest", man("22", "aa")) // teilt sich die Lizenz
		w("D/ollama"+lib+"kaputt/1b", man("77"))
		w("D/ollama/manifests/hf.co/leute/bot/q4", man("22"))
		w("home/ich/.ollama/models"+lib+"gemma/2b", man("11"))
		w("usr/share/ollama/.ollama/models"+lib+"phi/3", man("11"))
		w("etc/x", "")
		w("var/x", "")
		w("D/Lade/a.gguf", "a")
		w("D/Lade/b.safetensors", "b")
		w("D/hf/Mistral-7B/config.json", "{}")
		w("D/hf/Mistral-7B/README.md", "x")
		w("D/hf/Mistral-7B/model-00001-of-00002.safetensors", "1")
		w("D/hf/Mistral-7B/model-00002-of-00002.safetensors", "2")
	}
	fill()
	run := func(on, move bool, src string) ([]string, sortFound) {
		off := (&config{}).sortOffNow()
		if !off["KI-Modelle (LLM)"] {
			t.Error("anfangs aus")
		}
		off["KI-Modelle (LLM)"] = !on
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: sortWays[0].presets[0].levels, cat: catNone, off: sortOffKinds(off), other: true, move: move}
		p, f, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			l = append(l, filepath.ToSlash(r))
		}
		slices.Sort(l)
		return l, f
	}
	k := "KI-Modelle/"
	want := []string{k + "a.gguf", k + "b.safetensors",
		k + "Mistral-7B/README.md", k + "Mistral-7B/config.json", k + "Mistral-7B/model-00001-of-00002.safetensors", k + "Mistral-7B/model-00002-of-00002.safetensors",
		k + "llama3.1 8b" + lib + "llama3.1/8b", k + "llama3.1 8b/blobs/sha256-11", k + "llama3.1 8b/blobs/sha256-aa", k + "llama3.1 8b/blobs/sha256-cc",
		k + "qwen3 latest" + lib + "qwen3/latest", k + "qwen3 latest/blobs/sha256-22", k + "qwen3 latest/blobs/sha256-aa", k + "qwen3 latest/blobs/sha256-cc",
		k + "leute bot q4/manifests/hf.co/leute/bot/q4", k + "leute bot q4/blobs/sha256-22", k + "leute bot q4/blobs/sha256-cc",
		k + "gemma 2b" + lib + "gemma/2b", k + "gemma 2b/blobs/sha256-11", k + "gemma 2b/blobs/sha256-cc",
		k + "phi 3" + lib + "phi/3", k + "phi 3/blobs/sha256-11", k + "phi 3/blobs/sha256-cc"}
	for i := range want {
		want[i] = long(want[i])
	}
	slices.Sort(want)
	g, f := run(true, false, src)
	if !slices.Equal(g, want) || len(f.problems) != 1 {
		t.Errorf("%v\n%s\n\n%s", f.problems, strings.Join(g, "\n"), strings.Join(want, "\n"))
	}
	if g, f := run(true, true, src); f.ollama != 5 || slices.ContainsFunc(g, func(s string) bool { return strings.Contains(s, "blobs") }) {
		t.Error("verschieben", f.ollama, g)
	}
	if g, _ := run(false, false, src); slices.ContainsFunc(g, func(s string) bool { return strings.Contains(s, "sha256") || strings.HasPrefix(s, k) }) {
		t.Error("aus", g)
	}
	for _, d := range []string{"D/ollama", "D/ollama/blobs"} { // direkt ausgewählt
		g, _ := run(true, false, filepath.Join(src, d))
		if len(g) != 11 {
			t.Error(d, g)
		}
	}
}

// Ohne die Listen von Ollama: Name aus der Datei, der Rest nach der Uhrzeit.
func TestOllamaRest(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	text := func(b []byte, s string) []byte {
		return append(binary.LittleEndian.AppendUint64(b, uint64(len(s))), s...)
	}
	gguf := func(name, label string) []byte {
		b := binary.LittleEndian.AppendUint64(append([]byte("GGUF\x03\x00\x00\x00"), make([]byte, 8)...), 4)
		b = append(text(b, "general.type_id"), 4, 0, 0, 0, 1, 2, 3, 4)
		b = text(append(text(b, "general.name"), 8, 0, 0, 0), name)
		b = text(append(text(b, "general.size_label"), 8, 0, 0, 0), label)
		b = append(text(b, "tokenizer"), 9, 0, 0, 0)
		return append(b, make([]byte, 8<<20)...)
	}
	day := time.Date(2025, 5, 3, 14, 0, 0, 0, time.Local)
	put := func(c string, b []byte, min int) string {
		n := "sha256-" + strings.Repeat(c, 64)
		p := filepath.Join(src, "blobs", n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, b, 0o644)
		at := day.Add(time.Duration(min) * time.Minute)
		os.Chtimes(p, at, at)
		return n
	}
	a, b := put("a", []byte("lizenz a"), 0), put("b", []byte("vorlage b"), 40)
	put("1", gguf("Llama 3", "8B"), 22)
	put("2", gguf("Qwen3 4B: Instruct", "4B"), 55)
	put("3", make([]byte, 9<<20), 90)
	os.WriteFile(filepath.Join(src, "blobs", "sha256-"+strings.Repeat("4", 64)+"-partial"), nil, 0o644)
	want := []string{"Llama 3 8B 2025-05-03 14.22/Llama 3 8B.gguf", "Llama 3 8B 2025-05-03 14.22/" + a,
		"Qwen3 4B_ Instruct 2025-05-03 14.55/Qwen3 4B_ Instruct.gguf", "Qwen3 4B_ Instruct 2025-05-03 14.55/" + b, "Unbekanntes Modell 2025-05-03 15.30/Modell"}
	for _, from := range []string{src, filepath.Join(src, "blobs")} {
		j := &sortJob{src: []source{{path: from}}, target: dst, levels: []string{"art", "jahr"}, cat: catNone, off: map[string]bool{}, other: true}
		p, _, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		var g []string
		for _, f := range p.files {
			r, _ := filepath.Rel(filepath.Join(dst, kindAI), f.dst)
			g = append(g, filepath.ToSlash(r))
		}
		slices.Sort(g)
		slices.Sort(want)
		if !slices.Equal(g, want) {
			t.Error(strings.Join(g, "\n"))
		}
	}
}
