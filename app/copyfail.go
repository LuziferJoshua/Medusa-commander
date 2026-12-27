package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Dateien, die sich nicht kopieren lassen, dürfen die Kopie nicht aufhalten.

var dlgMu sync.Mutex

// isErrorBox unterscheidet eine Fehlermeldung vom Fortschrittsfenster.
func isErrorBox(class, title string, button, bar bool) bool {
	t := strings.ToLower(title)
	bad := strings.Contains(t, "fehler") || strings.Contains(t, "error") || strings.Contains(t, "unterbrochen") || strings.Contains(t, "interrupted")
	switch class {
	case "#32770":
		return bad || button && !bar
	case "OperationStatusWindow":
		return bad
	}
	return false
}

// isProgressBox erkennt das Fortschrittsfenster, das Windows beim Kopieren vom
// Handy trotz „kein Dialog“ zeigt, sobald eine Datei länger dauert. Rückfragen
// und Fehler gehören nicht dazu.
func isProgressBox(class, title string, button, bar bool) bool {
	if isErrorBox(class, title, button, bar) {
		return false
	}
	t := strings.ToLower(title)
	for _, w := range []string{"ersetz", "überspring", "verweiger", "verwendet", "bestätig", "löschen", "replace", "skip", "denied", "in use", "confirm", "delete"} {
		if strings.Contains(t, w) {
			return false
		}
	}
	return class == "OperationStatusWindow" || class == "#32770" && bar
}

// refuse merkt eine Datei als nicht kopierbar vor: Sie wird in diesem Vorgang
// nicht noch einmal versucht.
func (r *mtpRun) refuse(file, why string) {
	if r.reason == nil {
		r.reason = map[string]string{}
	}
	if _, ok := r.reason[file]; !ok {
		r.failed = append(r.failed, file)
		r.reason[file] = why
	}
	if !slices.Contains(r.refused, file) {
		r.refused = append(r.refused, file)
	}
}

// mayPass: Eine Datei, die keine Mediendatei ist und von der nichts ankommt, ist
// vermutlich geschützt und wird übergangen. Zwei hintereinander sprechen eher
// für ein hängendes Handy.
func (r *mtpRun) mayPass(file string) bool {
	if file == "" || r.passed >= 2 || r.live > 0 {
		return false
	}
	ext := strings.ToLower(filepath.Ext(file))
	for _, id := range []string{"img", "vid", "aud", "doc"} {
		if aggExt[id][ext] {
			return false
		}
	}
	return !arcExt[ext]
}

// writeFailed legt eine Textdatei mit allen Problemdateien in den Zielordner.
func (r *mtpRun) writeFailed(dst, title string) (name string) {
	var again []string
	for _, f := range slices.Sorted(maps.Keys(r.byFile)) {
		if _, ok := r.known[f]; ok && r.byFile[f] > 0 {
			again = append(again, f)
		}
	}
	if dst == "" || len(r.failed)+len(r.unread)+len(again) == 0 {
		return ""
	}
	rel := func(p string) string {
		if r.sort != nil {
			p = r.sort.rel(p)
		}
		if s, err := filepath.Rel(dst, p); err == nil && !strings.HasPrefix(s, "..") {
			return s
		}
		return p
	}
	var b strings.Builder
	p := func(f string, args ...any) { b.WriteString(fmt.Sprintf(f, args...) + "\r\n") }
	p("Medusa Commander – Problemdateien")
	p("%s, %s, Gerät: %s", time.Now().Format("02.01.2006 15:04"), title, r.dev)
	if len(r.failed) > 0 {
		p("\r\nNICHT KOPIERT (%d)", len(r.failed))
		for _, f := range r.failed {
			why := r.reason[f]
			if why == "" {
				why = "keine Daten vom Handy, auch nach mehreren Versuchen"
			}
			p("  %s\r\n      Grund: %s", rel(f), why)
		}
	}
	if len(r.unread) > 0 {
		p("\r\nORDNER, DIE SICH NICHT ÖFFNEN LIESSEN (%d)", len(r.unread))
		for _, f := range r.unread {
			p("  %s", f)
		}
	}
	if len(again) > 0 {
		p("\r\nNACH EINEM ABBRUCH DOCH NOCH KOPIERT (%d)", len(again))
		for _, f := range again {
			p("  %s   (%d Abbrüche)", rel(f), r.byFile[f])
		}
	}
	name = "Problemdateien " + time.Now().Format("2006-01-02 1504") + ".txt"
	os.MkdirAll(lp(dst), 0o777)
	if err := os.WriteFile(lp(filepath.Join(dst, name)), []byte("\xef\xbb\xbf"+b.String()), 0o644); err != nil {
		devLog("Problemliste: %v", err)
		return ""
	}
	return name
}
