package app

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Mit Fahrplan muss genau derselbe Kopierplan herauskommen wie mit Einzelabfragen.
func TestDestPlan(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	saved := 0
	for round := range 25 {
		src, dst := filepath.Join(t.TempDir(), "Quelle"), t.TempDir()
		base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
		put := func(p string, n int, at time.Time) {
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
				t.Fatal(err)
			}
			os.Chtimes(p, at, at)
		}
		for i := range 150 {
			names := []string{"Bild %d.jpg", "Übung %d.txt", "KURZ~%d.TXT", "日本 %d", "µ %d"}
			d := filepath.Join(fmt.Sprintf("Ä%d", r.Intn(4)), fmt.Sprint("b", r.Intn(6)))
			if r.Intn(5) == 0 {
				d = ""
			}
			rel := filepath.Join(d, fmt.Sprintf(names[r.Intn(len(names))], i))
			put(filepath.Join(src, rel), i, base)
			to := filepath.Join(dst, "Quelle", rel)
			switch r.Intn(6) {
			case 0:
				put(to, i, base)
			case 1:
				put(to, i+1, base)
			case 2:
				put(to, i, base.Add(time.Hour))
			case 3:
				if i%7 == 0 {
					os.MkdirAll(to, 0o755)
				}
			}
		}
		for _, contents := range []bool{false, true} {
			to := dst
			if contents {
				to = filepath.Join(dst, "Quelle")
				if round%5 == 0 {
					to = filepath.Join(dst, "gibt es", "noch nicht")
				}
			}
			a, b := &scanner{}, &scanner{mech: true}
			pa, ea := a.run([]source{{src, contents}}, to)
			pb, eb := b.run([]source{{src, contents}}, to)
			if ea != nil || eb != nil || !reflect.DeepEqual(pa, pb) {
				t.Fatalf("Runde %d: %v %v, %d/%d Dateien, %d/%d gleich, %d/%d anders", round, ea, eb, len(pa.files), len(pb.files), pa.identical, pb.identical, pa.conflicts, pb.conflicts)
			}
			saved += b.saved
		}
	}
	if t.Logf("%d Einzelabfragen gespart", saved); saved == 0 {
		t.Fatal("Fahrplan wurde nie benutzt")
	}
}
