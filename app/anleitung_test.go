package app

import (
	"encoding/json"
	"os"
	"testing"
)

// Schreibt die Erklärungen aus dem Programm heraus, für die Bedienungsanleitung
// (anleitung/bauen.sh setzt MEDUSA_ANLEITUNG).
func TestAnleitung(t *testing.T) {
	out := os.Getenv("MEDUSA_ANLEITUNG")
	if out == "" {
		t.Skip()
	}
	type row [3]string
	var o options
	var kopie, arten, menu, vermerke []row
	for _, f := range optionFields(&o) {
		kopie = append(kopie, row{f.label, "", f.help})
	}
	for _, p := range sortPicks {
		arten = append(arten, row{p.label, "", p.help})
	}
	a := &app{}
	for _, i := range a.medusaItems() {
		menu = append(menu, row{i.text, "", menuHelp(i.text)})
	}
	for s := range stText {
		if stText[s] != "" {
			vermerke = append(vermerke, row{stText[s], "", stWhy[s]})
		}
	}
	b, _ := json.Marshal(map[string]any{"kopie": kopie, "arten": arten, "menu": menu, "vermerke": vermerke, "hilfe": menuHelps})
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
