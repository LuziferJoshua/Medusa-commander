package app

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// mtpBatch: ein Ordner, dessen Dateien Windows am Stück kopiert (wie der
// Explorer). Das Skript kann dabei nichts melden, darum schaut Medusa selbst in
// den Zielordner. Es zählen nur Dateien, die vorher nicht da waren.
type mtpBatch struct {
	dir    string
	first  string
	want   map[string]string // Name (klein) -> Zielpfad
	have   map[string]int64  // schon aufgetauchte: Größe
	newest []string          // beim letzten Zuwachs aufgetaucht: die laufende Datei ist darunter
	fin    map[string]int64  // vom Skript als fertig gemeldet
	start  time.Time
}

func newMtpBatch(dir string, paths []string) *mtpBatch {
	b := &mtpBatch{dir: dir, want: map[string]string{}, have: map[string]int64{}, fin: map[string]int64{}, start: time.Now()}
	for i, p := range paths {
		if i == 0 {
			b.first = p
		}
		b.want[batchName(p)] = p
	}
	return b
}

func batchName(p string) string {
	return strings.ToLower(filepath.Base(p))
}

// scan liest die Größen der erwarteten Dateien im Zielordner. Für offene Dateien
// stimmt die Größe im Verzeichnis unter Windows nicht, darum werden die jüngsten
// einzeln abgefragt.
func (b *mtpBatch) scan() map[string]int64 {
	found := map[string]int64{}
	es, _ := os.ReadDir(lp(b.dir))
	for _, e := range es {
		n := strings.ToLower(e.Name())
		p, ok := b.want[n]
		if !ok {
			continue
		}
		old, known := b.have[n]
		if known && old > 0 && !contains(b.newest, n) {
			found[n] = old
			continue
		}
		if st, err := os.Stat(lp(p)); err == nil {
			found[n] = st.Size()
		}
	}
	return found
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// batchApply übernimmt einen scan (r.mu gehalten) und liefert die Summe.
func (r *mtpRun) batchApply(now time.Time, found map[string]int64) (sum int64) {
	b := r.bat
	var fresh []string
	before := int64(0) // Summe ohne die neuen
	for n, size := range found {
		if _, ok := b.have[n]; !ok {
			fresh = append(fresh, n)
		} else {
			before += size
		}
		sum += size
	}
	b.have = found
	if len(fresh) > 0 {
		b.newest = fresh
		r.cur, r.curAt, r.steps, r.act = b.want[fresh[0]], now, 0, now
		r.curBase = before
	}
	r.packed, r.packedSum = max(len(b.have)-len(b.newest), 0), r.curBase
	return sum
}

func removeTry(name string) {
	for i := 0; i < 10; i++ {
		if err := os.Remove(lp(name)); err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// knownFile schreibt auf, was in diesem Vorgang schon fertig ist, damit das
// Skript nach einem Neustart sofort dort weitermacht und nicht jede Datei noch
// einmal beim Handy abfragt. "" = nichts.
func (r *mtpRun) knownFile() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.known) == 0 && (r.sort == nil || len(r.sort.aims) == 0) {
		return ""
	}
	var b strings.Builder
	for _, d := range r.full {
		b.WriteString("D" + d + "\r\n")
	}
	for p := range r.known {
		if p != "" {
			b.WriteString("F" + p + "\r\n")
		}
	}
	r.sort.lines(&b)
	f, err := os.CreateTemp("", "medusa-fertig-*.txt")
	if err != nil {
		return ""
	}
	_, err = f.WriteString(b.String())
	if e := f.Close(); err != nil || e != nil {
		os.Remove(f.Name())
		return ""
	}
	return f.Name()
}

func (r *mtpRun) readLink() {
	link := usbLinkOf(mtpNow(r.dev))
	r.set(func() { r.usb = link })
	devLog("USB jetzt %s", link)
}

// psB64List: „$name=@('…','…')“ für das Skript.
func psB64List(name string, l []string) string {
	if len(l) == 0 {
		return ""
	}
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = "'" + base64.StdEncoding.EncodeToString([]byte(s)) + "'"
	}
	return "$" + name + "=@(" + strings.Join(q, ",") + ")\n"
}
