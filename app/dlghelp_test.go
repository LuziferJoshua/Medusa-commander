package app

import (
	"go/ast"
	"go/parser"
	gotok "go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// firstText: der erste feste Text in einem Ausdruck, auch aus Sprintf oder „a+b“.
func firstText(e ast.Expr) string {
	s := ""
	ast.Inspect(e, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind == gotok.STRING && s == "" {
			s, _ = strconv.Unquote(l.Value)
		}
		return s == ""
	})
	return s
}

// Jedes Feld, jeder Knopf, jede Eingabe und jede Liste im Programm hat eine
// Erklärung. Geprüft wird am Quelltext, damit auch neue Fenster dabei sind.
func TestDialogHelpAll(t *testing.T) {
	fset := gotok.NewFileSet()
	files, _ := filepath.Glob("*.go")
	if len(files) < 50 {
		t.Skip("kein Quelltext da")
	}
	nField, nBtn, nInput, nList := 0, 0, 0, 0
	used := map[string]bool{"Name ändern": true, "Alle automatisch kürzen": true, "Alle kopieren": true, "Auslassen": true, "Doch nehmen": true} // Knöpfe unter der Liste langer Namen
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		consts := map[string]string{}
		ast.Inspect(tree, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok && len(v.Values) == 1 {
				consts[v.Names[0].Name] = firstText(v.Values[0])
			}
			if v, ok := n.(*ast.AssignStmt); ok && len(v.Lhs) == 1 && len(v.Rhs) == 1 {
				if id, ok := v.Lhs[0].(*ast.Ident); ok && id.Name == "title" {
					consts["title"] = firstText(v.Rhs[0])
				}
			}
			return true
		})
		field := func(c *ast.CompositeLit) {
			if len(c.Elts) == 4 {
				nField++
				if _, lit := c.Elts[3].(*ast.BasicLit); lit && !strings.HasSuffix(firstText(c.Elts[3]), ".") && !strings.Contains(firstText(c.Elts[3]), "Beispiel: ") {
					t.Errorf("%v: Feld ohne richtige Erklärung: %q", fset.Position(c.Pos()), firstText(c.Elts[0]))
				}
			}
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch c := n.(type) {
			case *ast.CompositeLit:
				if id, ok := c.Type.(*ast.Ident); ok && id.Name == "field" {
					field(c)
				}
				if a, ok := c.Type.(*ast.ArrayType); ok {
					if id, ok := a.Elt.(*ast.Ident); ok && id.Name == "field" {
						for _, e := range c.Elts {
							if l, ok := e.(*ast.CompositeLit); ok && l.Type == nil {
								field(l)
							}
						}
					}
				}
			case *ast.CallExpr:
				s, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || len(c.Args) < 2 {
					return true
				}
				title := firstText(c.Args[0])
				if id, ok := c.Args[0].(*ast.Ident); ok && title == "" {
					title = consts[id.Name]
				}
				at := fset.Position(c.Pos())
				switch s.Sel.Name {
				case "choose":
					if len(c.Args) < 5 {
						return true
					}
					for _, b := range c.Args[3:] {
						name := firstText(b)
						if i := strings.Index(name, "%"); i > 0 {
							name = name[:i] + "3)"
						}
						if name == "" {
							continue
						}
						nBtn++
						if btnHelp(title, name) == "" {
							t.Errorf("%v: Knopf ohne Erklärung: %q in %q", at, name, title)
						}
						used[name] = true
					}
				case "input", "inputOpt", "inputSecret", "inputNote":
					if l := firstText(c.Args[1]); l != "" && len(files) > 0 && f != "screen.go" {
						nInput++
						if inputHelp(l) == "" {
							t.Errorf("%v: Eingabe ohne Erklärung: %q", at, l)
						}
					}
				case "list", "listLive":
					nList++
					if title != "" && title != "Medusa" && listHelp(title, "x") == "" {
						t.Errorf("%v: Liste ohne Erklärung: %q", at, title)
					}
				}
			}
			return true
		})
	}
	if nField < 60 || nBtn < 60 || nInput < 15 || nList < 7 {
		t.Error("zu wenig gefunden:", nField, nBtn, nInput, nList)
	}
	for _, x := range []string{"Einzeln wählen", "Liste ansehen", "Alle nach Regel", "Weiter", "Protokoll", "Archiv anlegen", "Archiv aktualisieren", "Dateien zeigen", "START", salvBtn} { // stehen in Variablen
		used[x] = true
	}
	for k, h := range btnHelps {
		_, b, ok := strings.Cut(k, "|")
		if !ok {
			b = k
		}
		hit := false
		for u := range used {
			hit = hit || strings.HasPrefix(u, b)
		}
		if !hit {
			t.Errorf("Erklärung ohne Knopf: %q", k)
		}
		if !strings.HasSuffix(h, ".") || strings.Count(h, "⚠") > 1 {
			t.Errorf("Text zu %q: %q", k, h)
		}
	}
}

func TestBtnHelp(t *testing.T) {
	for _, c := range [][3]string{
		{"Sortieren (verschieben)", "START", "⚠ Am alten"}, {"Sortieren (kopieren)", "START", "Beginnt"},
		{"Medusa Commander", "Nein", "bleibt offen"}, {"Dateiübertragung automatisch? Galaxy", "Ja, ist eingestellt", "von selbst"},
		{"Selbsttest", "Übernehmen (30)", "so viele"}, {"⚠ Windows-Defender bremst", "Abbrechen", "nichts kopiert"},
		{"Windows-Defender beschleunigen", "Einschalten", "Ausnahme"}, {"Abbrechen", "Abbrechen", "angefangene"}, {"Leserechte", "Abbrechen", "ändert sich nichts"},
	} {
		if h := btnHelp(c[0], c[1]); !strings.Contains(h, c[2]) {
			t.Errorf("%q %q: %q", c[0], c[1], h)
		}
	}
	if btnHelp("x", "gibt es nicht") != "" {
		t.Error("Erklärung erfunden")
	}
}
