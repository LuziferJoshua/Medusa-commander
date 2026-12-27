package app

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// KI-Modelle beim Sortieren: einzelne Dateien (GGUF ...), Modellordner von Hugging Face und
// LM Studio als Ganzes, und die Sammlung von Ollama, jedes Modell in einem eigenen Ordner.

const kindAI = "KI-Modelle"

var aiExt = setOf(".gguf", ".ggml", ".safetensors", ".onnx", ".tflite", ".pt", ".pth", ".ckpt", ".mlmodel", ".lora")

// isModelDir: Besteht ein Modell aus dem ganzen Ordner? Sammelordner mit vielen einzelnen
// Modellen (ComfyUI, Downloads) sind es nicht.
func isModelDir(names []string) bool {
	weight, conf, part, vision, gguf := false, false, false, false, false
	for _, n := range names {
		n = strings.ToLower(n)
		x := filepath.Ext(n)
		switch {
		case n == "model_index.json": // Bildmodelle, die Teile liegen in Unterordnern
			return true
		case n == "config.json" || n == "tokenizer.json":
			conf = true
		case aiExt[x] || x == ".bin" && strings.HasPrefix(n, "pytorch_model"):
			weight, part = true, part || strings.Contains(n, "-of-")
			if vision = vision || strings.HasPrefix(n, "mmproj"); x == ".gguf" && !strings.HasPrefix(n, "mmproj") {
				gguf = true
			}
		}
	}
	return weight && (conf || part) || vision && gguf
}

// isOllama: der Ordner „models“ von Ollama.
func isOllama(names []string) bool {
	return slices.Contains(names, "blobs") && slices.Contains(names, "manifests")
}

// ollamaHome: So heißt der versteckte Ordner im Benutzerordner.
func ollamaHome(name string) bool { return strings.EqualFold(name, ".ollama") }

// ollamaFar: Auf Linux legt der Dienst die Modelle zwischen die Systemordner, die beim
// Sortieren sonst liegen bleiben. Gesucht wird nur, wo etwas ausgewählt ist.
func ollamaFar(src []source) (out []string) {
	for _, s := range src {
		root := filepath.Clean(s.path)
		if up := filepath.Dir(root); !lxTree(root) && up != root && lxTree(up) {
			root = up
		}
		for _, d := range []string{"usr/share/ollama/.ollama/models", "var/lib/ollama/models", "var/lib/ollama"} {
			p := filepath.Join(root, filepath.FromSlash(d))
			if isInside(p, s.path) && !slices.Contains(out, p) && lxTree(root) && exists(filepath.Join(p, "manifests")) {
				out = append(out, p)
			}
		}
	}
	return out
}

// ollamaModels liest die Sammlung in dir. Jedes Modell bekommt einen Ordner mit derselben
// Einteilung wie bei Ollama (blobs, manifests): So lässt es sich jederzeit zurückkopieren.
// dir darf auch ein übrig gebliebener Ordner „blobs“ ohne Listen sein.
func ollamaModels(dir string, stop func() bool, bad func(string)) (out []*sortSet, err error) {
	blobs := map[string]fs.DirEntry{} // Ollama schrieb früher sha256:…, heute sha256-…
	real := map[string]string{}
	store, lists := filepath.Join(dir, "blobs"), exists(filepath.Join(dir, "manifests"))
	if !lists {
		store = dir
	}
	list, err := rdDir(store)
	if err != nil {
		bad(store)
		return nil, nil
	}
	used := map[string]bool{}
	for _, d := range list {
		n := strings.Replace(d.Name(), ":", "-", 1)
		blobs[n], real[n] = d, d.Name()
	}
	if !lists {
		return ollamaRest(store, blobs, real, used), nil
	}
	root := filepath.Join(dir, "manifests")
	base := root
	if !lxIs(root) {
		base = lp(root)
	}
	err = rdWalk(root, func(fp string, d fs.DirEntry, err error) error {
		if stop() {
			return errCancelled
		}
		rel, e := filepath.Rel(base, fp)
		if e != nil || err != nil {
			bad(filepath.Join(root, rel))
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		path := filepath.Join(root, rel)
		in, err := d.Info()
		if err != nil || in.Size() > 4<<20 {
			bad(path)
			return nil
		}
		type layer struct{ Digest string }
		var m struct {
			Config layer
			Layers []layer
		}
		var b []byte
		f, err := rdOpen(path)
		if err == nil {
			b, err = io.ReadAll(io.NewSectionReader(f, 0, in.Size()))
			f.Close()
		}
		if err != nil || json.Unmarshal(b, &m) != nil || len(m.Layers) == 0 {
			bad(path)
			return nil
		}
		p := strings.Split(filepath.ToSlash(rel), "/") // registry.ollama.ai/library/llama3.1/8b
		name := p[len(p)-1]
		if len(p) > 1 {
			name = p[len(p)-2] + " " + name
		}
		if len(p) > 2 && p[len(p)-3] != "library" { // von anderen: mit dem Namen davor
			name = p[len(p)-3] + " " + name
		}
		s := &sortSet{name: name, kind: kindAI, whole: true, ollama: true}
		s.parts = append(s.parts, sortPart{path: path, root: dir, d: d, in: in, to: filepath.Join("manifests", rel)})
		for _, l := range append(m.Layers, m.Config) {
			used[strings.Replace(l.Digest, ":", "-", 1)] = true
		}
		have := map[string]bool{}
		for _, l := range append(m.Layers, m.Config) {
			n := strings.Replace(l.Digest, ":", "-", 1)
			if n == "" || have[n] {
				continue
			}
			have[n] = true
			var in fs.FileInfo
			if blobs[n] != nil {
				in, _ = blobs[n].Info()
			}
			if in == nil { // unvollständig geladen
				bad(path)
				return nil
			}
			s.parts = append(s.parts, sortPart{path: filepath.Join(dir, "blobs", real[n]), root: dir, d: blobs[n], in: in, to: filepath.Join("blobs", n)})
		}
		out = append(out, s)
		return nil
	})
	if err == nil {
		out = append(out, ollamaRest(store, blobs, real, used)...)
	}
	return out, err
}

// isBlobs: der Ordner, in dem Ollama alles durcheinander ablegt.
func isBlobs(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		return len(n) == 7+64 && (strings.HasPrefix(n, "sha256-") || strings.HasPrefix(n, "sha256:"))
	})
}

// ollamaRest ordnet, was in keiner Liste von Ollama steht: Die großen Dateien nennen ihr
// Modell selbst. Vorlage, Lizenz und Einstellungen sind klein und deshalb kurz vor ihrem
// Modell fertig geladen, also gehören sie zum nächsten großen danach.
func ollamaRest(dir string, blobs map[string]fs.DirEntry, real map[string]string, used map[string]bool) (out []*sortSet) {
	type one struct {
		sortPart
		big bool
	}
	var l []one
	for n, d := range blobs {
		if used[n] || len(n) != 7+64 { // auch halb geladene (…-partial) bleiben liegen
			continue
		}
		if in, err := d.Info(); err == nil && in.Mode().IsRegular() {
			l = append(l, one{sortPart{path: filepath.Join(dir, real[n]), root: dir, d: d, in: in, to: n}, in.Size() >= 8<<20})
		}
	}
	slices.SortFunc(l, func(a, b one) int {
		return cmp.Or(a.in.ModTime().Compare(b.in.ModTime()), cmp.Compare(a.in.Size(), b.in.Size()), cmp.Compare(a.to, b.to))
	})
	var small []sortPart
	for _, x := range l {
		if !x.big {
			small = append(small, x.sortPart)
			continue
		}
		name := ggufName(x.path)
		x.to = sanitizeName(cmp.Or(name, "Modell"))
		if name != "" {
			x.to += ".gguf"
		}
		s := &sortSet{name: cmp.Or(name, "Unbekanntes Modell") + " " + x.in.ModTime().Format("2006-01-02 15.04"), kind: kindAI, whole: true, ollama: true}
		for i := len(small) - 1; i >= 0 && x.in.ModTime().Sub(small[i].in.ModTime()) < 12*time.Hour; i-- {
			s.parts = append(s.parts, small[i])
		}
		small = nil
		s.parts = append(s.parts, x.sortPart)
		out = append(out, s)
	}
	return out
}

// ggufName liest den Namen des Modells vom Anfang der Datei, "" = keine GGUF-Datei.
func ggufName(path string) string {
	f, err := rdOpen(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 64<<10)
	n, _ := f.ReadAt(b, 0)
	if b = b[:n]; n < 24 || string(b[:4]) != "GGUF" {
		return ""
	}
	le := binary.LittleEndian
	count := le.Uint64(b[16:])
	b = b[24:]
	text := func() (string, bool) {
		if len(b) < 8 {
			return "", false
		}
		n := le.Uint64(b)
		if n > uint64(len(b)-8) {
			return "", false
		}
		s := string(b[8 : 8+n])
		b = b[8+n:]
		return s, true
	}
	size := map[uint32]int{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}
	got := map[string]string{}
	for ; count > 0; count-- {
		key, ok := text()
		if !ok || len(b) < 4 {
			break
		}
		kind := le.Uint32(b)
		if b = b[4:]; kind == 8 {
			v, ok := text()
			if !ok {
				break
			}
			got[key] = v
		} else if n := size[kind]; n > 0 && n <= len(b) {
			b = b[n:]
		} else { // Listen: Der Name steht davor
			break
		}
	}
	name := strings.TrimSpace(cmp.Or(got["general.name"], got["general.basename"], got["general.architecture"], "Modell"))
	if l := got["general.size_label"]; l != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(l)) {
		name += " " + l
	}
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	return name
}
