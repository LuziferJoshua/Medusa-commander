package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Defender-Ausnahmen, ohne ständig umzuschalten:
//   - Medusa selbst steht dauerhaft drin, solange die Beschleunigung eingeschaltet
//     ist. Was Medusa öffnet, prüft Defender dann nicht mit.
//   - Quelle und Ziel stehen einmal für den ganzen Kopiervorgang drin, auch über
//     mehrere Aufträge hinweg. Erst wenn eine Weile nichts mehr läuft, prüft
//     Defender dort wieder.

const defHoldWait = time.Minute

func defExe() string {
	exe, _ := os.Executable()
	return exe
}

type defHolder struct {
	mu     sync.Mutex
	users  int
	turn   int      // zählt mit, damit ein altes Ende nicht mitten in die nächste Kopie fällt
	held   []string // ausgenommen, von wem auch immer
	mine   []string // davon von Medusa eingetragen
	wait   time.Duration
	add    func(paths, procs []string) (newPaths, newProcs, missing []string, err error)
	remove func(paths, procs []string) error
}

var defHeld = &defHolder{wait: defHoldWait, add: addExclusions, remove: removeExclusions}

// has: Sind alle Ordner schon ausgenommen?
func (h *defHolder) has(paths []string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.lacks(paths)) == 0
}

func (h *defHolder) lacks(paths []string) (l []string) { // mu gehalten
	for _, p := range dedupeRoots(paths) {
		in := false
		for _, r := range h.held {
			in = in || samePath(p, r) || isInside(p, r)
		}
		if !in {
			l = append(l, p)
		}
	}
	return l
}

// take nimmt die Ordner aus der Prüfung, höchstens mit einem einzigen Umschalten.
// Zu jedem take gehört ein release, auch wenn es nicht geklappt hat.
func (h *defHolder) take(paths []string) (ok bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users++
	h.turn++
	need := h.lacks(paths)
	if len(need) == 0 {
		return true, nil
	}
	added, procs, missing, err := h.add(need, []string{defExe()})
	if err != nil {
		return false, err
	}
	defOpenAdd(added, nil)
	if len(procs) > 0 && len(missing) == 0 {
		defOwnSet(procs[0])
	}
	h.mine = append(h.mine, added...)
	for _, p := range need {
		gone := false
		for _, m := range missing {
			gone = gone || samePath(p, m)
		}
		if !gone {
			h.held = append(h.held, p)
		}
	}
	devLog("Defender: ausgenommen %v, neu %v %v, abgelehnt %v", need, added, procs, missing)
	return len(missing) == 0, nil
}

func (h *defHolder) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.users--; h.users > 0 || len(h.held) == 0 {
		return
	}
	turn := h.turn
	time.AfterFunc(h.wait, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.turn == turn {
			h.drop()
		}
	})
}

// flush trägt die Ordner sofort wieder ein, wenn gerade nichts kopiert.
func (h *defHolder) flush() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.users <= 0 {
		h.drop()
	}
}

func (h *defHolder) drop() { // mu gehalten
	h.held = nil
	if len(h.mine) == 0 {
		return
	}
	err := h.remove(h.mine, nil)
	if err == nil {
		defOpenDone(h.mine, nil)
	}
	devLog("Defender: prüft wieder %v (%v)", h.mine, err)
	h.mine = nil
}

// defEnsure sorgt dafür, dass Medusa selbst dauerhaft ausgenommen ist. Steht es schon
// drin, wird nichts verändert.
func defEnsure(add func(paths, procs []string) (newPaths, newProcs, missing []string, err error)) (ok bool, err error) {
	exe := defExe()
	_, procs, missing, err := add(nil, []string{exe})
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		devLog("Defender: Medusa ließ sich nicht ausnehmen")
		return false, nil
	}
	if len(procs) > 0 {
		defOwnSet(exe)
		devLog("Defender: Medusa ist jetzt dauerhaft ausgenommen")
	}
	return true, nil
}

// defLetGo nimmt die dauerhafte Ausnahme zurück, wenn sie von Medusa stammt.
func defLetGo(remove func(paths, procs []string) error) error {
	exe, own := defOwn()
	if !own {
		return nil
	}
	err := remove(nil, []string{exe})
	if err == nil {
		defOwnSet("")
	}
	devLog("Defender: dauerhafte Ausnahme für Medusa entfernt (%v)", err)
	return err
}

// defTrial nimmt für eine Messung einen Testordner und Medusa aus.
func defTrial(dir string) (undo func(), blocked bool, err error) {
	paths, procs, missing, err := addExclusions([]string{dir}, []string{defExe()})
	if err != nil {
		return func() {}, false, err
	}
	if defPaused.Load() && len(procs) > 0 { // stand vorher dauerhaft drin und bleibt gleich so
		defOwnSet(procs[0])
		procs = nil
	}
	defOpenAdd(paths, procs)
	return func() {
		if removeExclusions(paths, procs) == nil {
			defOpenDone(paths, procs)
		}
	}, len(missing) > 0, nil
}

var defPaused atomic.Bool // siehe defPause

// defPause: Für eine Messung „mit Prüfung" darf Medusa nicht ausgenommen sein. back
// stellt die dauerhafte Ausnahme wieder her.
func defPause() (back func()) {
	defHeld.flush()
	if _, own := defOwn(); !own || defLetGo(removeExclusions) != nil {
		return func() {}
	}
	defPaused.Store(true)
	return func() {
		defPaused.Store(false)
		if _, own := defOwn(); !own { // abgebrochen, bevor es wieder eingetragen war
			defEnsure(addExclusions)
		}
	}
}

func addScript(paths, procs []string) string {
	return fmt.Sprintf(`$ErrorActionPreference='SilentlyContinue'
$p=@(%s); $pr=@(%s); $m=Get-MpPreference
$ap=@($p|?{$_ -notin @($m.ExclusionPath)}); $aq=@($pr|?{$_ -notin @($m.ExclusionProcess)})
try{ if($ap.Count){Add-MpPreference -ExclusionPath $ap} }catch{}
try{ if($aq.Count){Add-MpPreference -ExclusionProcess $aq} }catch{}
if($ap.Count+$aq.Count){$m=Get-MpPreference}
'ADDED='+($ap -join '|')
'PROC='+($aq -join '|')
'MISSING='+((@($p|?{$_ -notin @($m.ExclusionPath)})+@($pr|?{$_ -notin @($m.ExclusionProcess)})) -join '|')`, psList(paths), psList(procs))
}

func removeScript(paths, procs []string) string {
	return fmt.Sprintf(`$ErrorActionPreference='SilentlyContinue'
$p=@(%s); $pr=@(%s)
if($p){Remove-MpPreference -ExclusionPath $p}
if($pr){Remove-MpPreference -ExclusionProcess $pr}
$m=Get-MpPreference; $l=@($m.ExclusionPath)+@($m.ExclusionProcess)
if(@($p+$pr|?{$_ -in $l}).Count){ 'Ausnahme steht noch'; exit 1 }`, psList(paths), psList(procs))
}

func psList(paths []string) string {
	q := make([]string, len(paths))
	for i, p := range paths {
		q[i] = "'" + strings.ReplaceAll(p, "'", "''") + "'"
	}
	return strings.Join(q, ",")
}

func parseExclusions(out string) (newPaths, newProcs, missing []string) {
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		for _, x := range []struct {
			head string
			to   *[]string
		}{{"ADDED=", &newPaths}, {"PROC=", &newProcs}, {"MISSING=", &missing}} {
			if v, ok := strings.CutPrefix(ln, x.head); ok {
				*x.to = nonEmpty(strings.Split(v, "|"))
			}
		}
	}
	return
}

func nonEmpty(s []string) []string {
	out := s[:0]
	for _, v := range s {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// dedupeRoots fasst Pfade auf ihre obersten gemeinsamen Ordner zusammen.
func dedupeRoots(paths []string) []string {
	var roots []string
	for _, p := range paths {
		p = filepath.Clean(p)
		covered := false
		keep := roots[:0]
		for _, r := range roots {
			if isInside(p, r) || samePath(p, r) {
				covered = true
			}
			if !isInside(r, p) {
				keep = append(keep, r)
			}
		}
		roots = keep
		if !covered {
			roots = append(roots, p)
		}
	}
	return roots
}
