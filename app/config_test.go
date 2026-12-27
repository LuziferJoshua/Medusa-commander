package app

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Einstellungen eines anderen Standes: Jede Zeile darf fehlen, leer sein oder nicht passen,
// ohne dass andere Werte verloren gehen.
func TestConfigOld(t *testing.T) {
	full := defaultConfig()
	full.Left, full.Right, full.CPUMax, full.AccessRev = `D:\Fotos`, `E:\`, 70, accessRev
	full.Profiles["x"] = profile{Workers: 3}
	full.Archives, full.DiskAwake = map[string]string{"Handy": `D:\Handy`}, map[string]int{"k": awakeHeads}
	full.Options.Workers = 5
	b, _ := json.Marshal(full)
	var all map[string]json.RawMessage
	json.Unmarshal(b, &all)
	if len(all) != reflect.TypeFor[config]().NumField() {
		t.Fatal(len(all))
	}
	std := defaultConfig()
	std.AccessRev = accessRev
	field := func(c config, name string) any { return reflect.ValueOf(c).FieldByName(name).Interface() }
	for name, old := range all {
		for _, bad := range []string{"", "null", `{"a":[1,"b"]}`, `"falsch"`, "[[[1]]]"} {
			m := map[string]json.RawMessage{"GibtEsNichtMehr": json.RawMessage(`{"a":1}`)}
			for k, v := range all {
				m[k] = v
			}
			if delete(m, name); bad != "" {
				m[name] = json.RawMessage(bad)
			}
			b, _ := json.Marshal(m)
			c, broken := readConfig(b)
			if bad == "" && (broken || !reflect.DeepEqual(field(c, name), field(std, name))) {
				t.Errorf("%s fehlt: %v %v statt %s", name, broken, field(c, name), old)
			}
			for k := range all {
				if k != name && !reflect.DeepEqual(field(c, k), field(full, k)) {
					t.Errorf("%s = %s: %s verloren: %v", name, bad, k, field(c, k))
				}
			}
			if c.Profiles == nil || c.Options.Workers < 1 || c.Options.BlockMB < 1 || c.Options.AutoMax < 1 || c.PreviewZoom <= 0 {
				t.Errorf("%s = %s: %+v", name, bad, c.Options)
			}
		}
	}
	for _, s := range []string{"", "{", "\x00\x00\x00", "[]", "null", "{}"} {
		c, broken := readConfig([]byte(s))
		if broken != (s != "null" && s != "{}") || !reflect.DeepEqual(c, std) {
			t.Errorf("%q %v %+v", s, broken, c)
		}
	}
	if c, broken := readConfig(append([]byte("\xef\xbb\xbf"), b...)); broken || c.Left != full.Left {
		t.Error("Vorspann vom Editor")
	}
	// Verdächtig schnelle Zugriffszeiten vom alten Stand werden einmal neu gemessen.
	c, _ := readConfig([]byte(`{"Access":{"a":0.1,"b":12}}`))
	if len(c.Access) != 1 || c.Access["b"] != 12 {
		t.Error(c.Access)
	}
	c, _ = readConfig([]byte(`{"Access":{"a":0.1,"b":12},"AccessRev":1}`))
	if len(c.Access) != 2 {
		t.Error(c.Access)
	}
}
