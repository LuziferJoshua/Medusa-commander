package app

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Beim Sortieren zusammenbleiben: Ein CloneCD-Image sind drei Dateien (.ccd .img .sub),
// ein CUE-Blatt nennt seine .bin beim Namen, eine virtuelle Maschine ist ein ganzer
// Ordner. Einzeln einsortiert oder umbenannt wären sie unbrauchbar. Darum bekommt jeder
// solche Satz einen eigenen Ordner, und die Namen darin bleiben, wie sie sind.

const (
	kindDisc = "Disk-Images"
	kindVM   = "Virtuelle Rechner"
)

// discExts gehören sicher zu einem Image. .bin, .cue und .sub sagen allein nichts: Das
// kann auch eine Firmware, ein Musikalbum oder ein Untertitel sein.
var discExts = setOf(".iso", ".img", ".nrg", ".dmg", ".wim", ".esd", ".swm", ".ffu", ".toast", ".udf",
	".ccd", ".mds", ".mdf", ".mdx", ".cdi", ".bwt", ".bwi", ".bws", ".bwa", ".b5t", ".b5i", ".b6t", ".b6i",
	".cif", ".c2d", ".pdi", ".gi", ".daa", ".uif", ".isz", ".ashdisc", ".vcd", ".fcd", ".vc4", ".dvd",
	".ecm", ".chd", ".cso", ".gcm", ".wbfs", ".ima", ".vfd", ".flp", ".adf",
	".gho", ".ghs", ".tib", ".tibx", ".mrimg", ".sparseimage")

var vmExts = setOf(".vhd", ".vhdx", ".avhd", ".avhdx", ".vmdk", ".vdi", ".qcow", ".qcow2", ".qed", ".hdd",
	".ova", ".ovf", ".vmx", ".vmxf", ".vmsd", ".vmsn", ".vmss", ".vmem", ".nvram", ".vbox", ".vbox-prev")

// setMore zählt nur zusammen mit einem der anderen.
var setMore = setOf(".bin", ".cue", ".sub", ".i00", ".i01", ".i02", ".i03", ".i04", ".md0", ".md1", ".md2", ".md3", ".md4")

func inSet(ext string) bool { return discExts[ext] || vmExts[ext] || setMore[ext] }

// vmTail: was VMware an den Namen hängt (Win98-flat.vmdk, Win98-s001.vmdk, Win98-000002.vmdk).
var vmTail = regexp.MustCompile(`(?i)(-(flat|delta|ctk|sesparse|disk\d+|snapshot\d+|[sf]\d{3}|\d{6}))+$`)

type sortPart struct {
	path, root string
	d          fs.DirEntry
	in         fs.FileInfo
	to         string // Name im Ordner des Satzes
}

type sortSet struct {
	name   string // so heißt der Ordner
	sub    string // Unterordner in der Art
	kind   string // "" = doch keiner, jede Datei für sich
	whole  bool   // ein ganzer Ordner
	ollama bool   // der Name jeder Datei nennt schon ihren Inhalt
	parts  []sortPart
}

func (s *sortSet) has(ext string) bool {
	return slices.ContainsFunc(s.parts, func(p sortPart) bool { return strings.EqualFold(filepath.Ext(p.path), ext) })
}

func (s *sortSet) allowed(exts map[string]bool) bool {
	if s.whole {
		return len(exts) == 0 || exts["vbox"]
	}
	return slices.ContainsFunc(s.parts, func(p sortPart) bool { return extAllowed(p.path, exts) })
}

// main ist die größte Datei, sie bestimmt das Datum.
func (s *sortSet) main() sortPart {
	return slices.MaxFunc(s.parts, func(a, b sortPart) int { return int(min(max(a.in.Size()-b.in.Size(), -1), 1)) })
}

// makeSets fasst zusammen, was im selben Ordner zusammengehört. extra: weitere Dateien,
// die ein CUE-Blatt nennt (Tonspuren einer Spiele-CD).
func makeSets(parts []sortPart) (out []*sortSet, extra map[string]*sortSet) {
	extra = map[string]*sortSet{}
	key := func(path string) (string, string) {
		x := strings.ToLower(filepath.Ext(path))
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		what := "\x00d"
		if vmExts[x] {
			what = "\x00v"
		}
		if strings.HasPrefix(x, ".vm") {
			if s := vmTail.ReplaceAllString(base, ""); s != "" {
				base = s
			}
		}
		return strings.ToLower(filepath.Dir(path) + what + base), base
	}
	have := map[string]bool{}
	parts = slices.DeleteFunc(parts, func(p sortPart) bool { // doppelt ausgewählt
		k := strings.ToLower(p.path)
		twice := have[k]
		have[k] = true
		return twice
	})
	same := map[string]string{} // Satz → der des CUE-Blatts, das ihn nennt
	refs := map[string][]string{}
	for _, p := range parts {
		if !strings.EqualFold(filepath.Ext(p.path), ".cue") {
			continue
		}
		own, _ := key(p.path)
		var more []string
		image := false
		for _, n := range cueFiles(p.path) {
			f := filepath.Join(filepath.Dir(p.path), n)
			if !have[strings.ToLower(f)] {
				more = append(more, f)
			} else if k, _ := key(f); same[k] == "" {
				if image = true; k != own {
					same[k] = own
				}
			}
		}
		if image {
			refs[own] = append(refs[own], more...)
		}
	}
	at := map[string]*sortSet{}
	for _, p := range parts {
		k, name := key(p.path)
		for n := 0; same[k] != "" && n < 100; n++ {
			k = same[k]
		}
		p.to = filepath.Base(p.path)
		s := at[k]
		if s == nil {
			s = &sortSet{name: name}
			at[k] = s
			out = append(out, s)
		}
		if strings.EqualFold(filepath.Ext(p.path), ".cue") {
			s.name = name
		}
		s.parts = append(s.parts, p)
	}
	for k, s := range at {
		for _, p := range s.parts {
			switch x := strings.ToLower(filepath.Ext(p.path)); {
			case vmExts[x]:
				s.kind = kindVM
			case discExts[x]:
				s.kind = kindDisc
			}
		}
		if s.kind == "" && s.has(".bin") && (s.has(".cue") || slices.ContainsFunc(s.parts, func(p sortPart) bool { return rawImage(p.path, p.in.Size()) })) {
			s.kind = kindDisc
		}
		for _, f := range refs[k] {
			if s.kind != "" {
				extra[f] = s
			}
		}
	}
	return out, extra
}

// rawImage: Sieht die .bin von innen wie eine CD oder DVD aus?
func rawImage(path string, size int64) bool {
	if size < 300<<10 || !strings.EqualFold(filepath.Ext(path), ".bin") {
		return false
	}
	f, err := rdOpen(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 12)
	if n, _ := f.ReadAt(b, 0); n == 12 && string(b) == cdSync {
		return true
	}
	n, _ := f.ReadAt(b[:6], 16*2048)
	return n == 6 && (string(b[:6]) == "\x01CD001" || string(b[:6]) == "\x00BEA01")
}

// wholeDir sammelt alles aus einem Ordner, der zusammenbleibt.
func wholeDir(kind, root, path string, stop func() bool, bad func(string)) (*sortSet, error) {
	s := &sortSet{name: filepath.Base(path), kind: kind, whole: true}
	base := path
	if !lxIs(path) {
		base = lp(path)
	}
	err := rdWalk(path, func(fp string, d fs.DirEntry, err error) error {
		if stop() {
			return errCancelled
		}
		rel, e := filepath.Rel(base, fp)
		if e != nil || err != nil {
			bad(filepath.Join(path, rel))
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := d.Info()
		if err != nil {
			bad(filepath.Join(path, rel))
			return nil
		}
		s.parts = append(s.parts, sortPart{path: filepath.Join(path, rel), root: root, d: d, in: in, to: rel})
		return nil
	})
	return s, err
}

// Wie steht es am Ziel um eine Datei des Satzes?
const (
	setFree  = iota // Platz ist frei
	setHere         // liegt schon genau da
	setTwin         // dort liegt derselbe Inhalt
	setClash        // dort liegt etwas anderes
)

// putSet sucht den Ordner für einen Satz in dir: einen freien, oder den, in dem er
// schon liegt. what sagt zu jeder Datei, wie es dort aussieht.
func putSet(s *sortSet, dir string, look func(p sortPart, dst string) (int, error), stop func() bool) (to string, what []int, n int, err error) {
	name := sanitizeName(s.name)
	for i := 0; ; i++ {
		if stop() {
			return "", nil, 0, errCancelled
		}
		switch to = filepath.Join(dir, name); {
		case i == 0: // früher ohne eigenen Ordner einsortiert?
			if s.whole {
				continue
			}
			to = dir
		case i > 1:
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)", name, i))
		}
		what = what[:0]
		known, clash := false, false
		for _, p := range s.parts {
			w, err := look(p, filepath.Join(to, p.to))
			if err != nil {
				return "", nil, 0, err
			}
			what = append(what, w)
			known = known || w == setHere || w == setTwin
			if clash = w == setClash; clash {
				break
			}
		}
		if !clash && (i > 0 || known) {
			return to, what, i, nil
		}
	}
}

func notThere(err error) bool { return errors.Is(err, fs.ErrNotExist) }
