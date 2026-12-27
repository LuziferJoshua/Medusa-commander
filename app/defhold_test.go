package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDef spielt die Ausnahmeliste von Windows nach und zählt jedes Umschalten.
type fakeDef struct {
	paths, procs []string
	turns        int
	deny         bool
}

func (f *fakeDef) add(paths, procs []string) (np, nq, miss []string, err error) {
	if f.deny {
		return paths, procs, slices.Concat(paths, procs), nil
	}
	for _, p := range paths {
		if !slices.Contains(f.paths, p) {
			np = append(np, p)
		}
	}
	for _, p := range procs {
		if !slices.Contains(f.procs, p) {
			nq = append(nq, p)
		}
	}
	if len(np)+len(nq) > 0 {
		f.turns++
	}
	f.paths, f.procs = append(f.paths, np...), append(f.procs, nq...)
	return np, nq, nil, nil
}

func (f *fakeDef) remove(paths, procs []string) error {
	f.turns++
	f.paths = slices.DeleteFunc(f.paths, func(s string) bool { return slices.Contains(paths, s) })
	f.procs = slices.DeleteFunc(f.procs, func(s string) bool { return slices.Contains(procs, s) })
	return nil
}

func defHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	os.MkdirAll(appDir(), 0o777)
	defOpenNow = defOpen{}
	t.Cleanup(func() { defOpenNow = defOpen{} })
}

// Eine Gesamtkopie aus vielen Aufträgen schaltet genau einmal aus und einmal ein.
// Medusa selbst bleibt dauerhaft ausgenommen, fremde Ausnahmen bleiben stehen.
func TestDefHold(t *testing.T) {
	defHome(t)
	a, b, c := filepath.Clean("/x/Redmi 9C"), filepath.Clean("/x/Fotos"), filepath.Clean("/x/fremd")
	f := &fakeDef{paths: []string{c}}
	h := &defHolder{wait: 150 * time.Millisecond, add: f.add, remove: f.remove}
	for range 5 {
		if ok, err := h.take([]string{a, b, a + "/Bilder"}); !ok || err != nil {
			t.Fatal(ok, err)
		}
		h.release()
		time.Sleep(20 * time.Millisecond)
	}
	h.take([]string{b + "/2026"})
	time.Sleep(300 * time.Millisecond) // läuft noch: die alten Enden dürfen nichts zurücknehmen
	if !slices.Contains(f.paths, b) || f.turns != 1 {
		t.Fatal("zu früh oder zu oft", f.paths, f.turns)
	}
	h.flush() // dito: Es wird noch kopiert
	h.release()
	h.take([]string{c})
	h.release()
	for i := 0; i < 100 && h.has([]string{a}); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if f.turns != 2 || !slices.Equal(f.paths, []string{c}) || !slices.Equal(f.procs, []string{defExe()}) {
		t.Error("am Ende", f.turns, f.paths, f.procs)
	}
	if exe, own := defOwn(); !own || exe != defExe() {
		t.Error("eigene Ausnahme nicht gemerkt")
	}
	// Nächster Start: nachsehen, aber nichts umschalten.
	defOpenNow = defOpen{}
	defCleanup(f.remove)
	if ok, err := defEnsure(f.add); !ok || err != nil || f.turns != 2 {
		t.Error("Start schaltet um", ok, err, f.turns)
	}
	if defLetGo(f.remove); len(f.procs) != 0 {
		t.Error("Ausschalten", f.procs)
	}
	if _, err := os.Stat(defOpenFile()); err == nil {
		t.Error("Merkdatei bleibt liegen")
	}
}

func TestDefHoldDenied(t *testing.T) {
	defHome(t)
	f := &fakeDef{deny: true}
	h := &defHolder{wait: time.Millisecond, add: f.add, remove: f.remove}
	if ok, _ := h.take([]string{"/x/a"}); ok || h.has([]string{"/x/a"}) {
		t.Error("abgelehnt, gilt aber als ausgenommen")
	}
	h.release()
	if ok, _ := defEnsure(f.add); ok {
		t.Error("ensure")
	}
	h = &defHolder{add: func(_, _ []string) (_, _, _ []string, err error) { return nil, nil, nil, errors.New("weg") }, remove: f.remove}
	if ok, err := h.take([]string{"/x/a"}); ok || err == nil {
		t.Error("Fehler verschluckt")
	}
	h.release()
}

// Die Befehle selbst, mit nachgestellten Defender-Befehlen in echter PowerShell.
func TestDefScripts(t *testing.T) {
	ps := os.Getenv("MEDUSA_PWSH")
	if ps == "" {
		t.Skip("MEDUSA_PWSH")
	}
	const fake = `$global:FP=@('C:\fremd'); $global:FQ=@(); $global:FT=0
function Get-MpPreference { [pscustomobject]@{ExclusionPath=$global:FP; ExclusionProcess=$global:FQ} }
function Add-MpPreference([string[]]$ExclusionPath,[string[]]$ExclusionProcess) { $global:FT++; if("$ExclusionPath" -notlike '*gesperrt*'){$global:FP+=@($ExclusionPath|?{$_})}; $global:FQ+=@($ExclusionProcess|?{$_}) }
function Remove-MpPreference([string[]]$ExclusionPath,[string[]]$ExclusionProcess) { $global:FP=@($global:FP|?{$_ -notin $ExclusionPath}); $global:FQ=@($global:FQ|?{$_ -notin $ExclusionProcess}) }
`
	exe, dir := `C:\Programme\O'Neill\medusa2.exe`, `F:\Redmi 9C`
	out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", fake+
		addScript([]string{dir, `C:\fremd`}, []string{exe})+"\n'---'\n"+
		addScript(nil, []string{exe})+"\n'---'\n"+
		addScript([]string{`D:\gesperrt`}, nil)+"\n'---'\n"+
		removeScript([]string{dir}, nil)+"\n\"$global:FP / $global:FQ / $global:FT\"").CombinedOutput()
	p := strings.Split(string(out), "---")
	if err != nil || len(p) != 4 {
		t.Fatal(err, string(out))
	}
	show := func(s string) string { a, b, c := parseExclusions(s); return fmt.Sprintf("%q %q %q", a, b, c) }
	for i, want := range []string{
		fmt.Sprintf("%q %q []", []string{dir}, []string{exe}),
		"[] [] []",
		`["D:\\gesperrt"] [] ["D:\\gesperrt"]`,
	} {
		if g := show(p[i]); g != want {
			t.Errorf("%d: %s statt %s", i, g, want)
		}
	}
	if g := strings.TrimSpace(p[3]); g != `C:\fremd / `+exe+` / 3` {
		t.Error(g)
	}
}

func TestJobDirs(t *testing.T) {
	jobs := []adbJob{{dst: "/x/777"}, {dst: "/y/Musik", sort: &sorter{dst: "/x/777", stage: "/z/Neu"}}, {}}
	got := dedupeRoots(jobDirs(jobs, func(j adbJob) (string, *sorter) { return j.dst, j.sort }))
	for i := range got {
		got[i] = filepath.ToSlash(got[i])
	}
	if !slices.Equal(got, []string{"/x/777", "/y/Musik", "/z/Neu"}) {
		t.Error(got)
	}
}
