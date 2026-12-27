package app

import "golang.org/x/sys/windows/registry"

var fristKey = `Software\MedusaCommander`

// fristRegLoad: der zweite Merker, nil = keiner da.
func fristRegLoad() (*fristState, bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, fristKey, registry.QUERY_VALUE)
	if err != nil {
		return nil, true
	}
	defer k.Close()
	start, _, e1 := k.GetIntegerValue("Start")
	fails, _, e2 := k.GetIntegerValue("Fails")
	open, _, e3 := k.GetIntegerValue("Open")
	if e1 == registry.ErrNotExist && e2 == registry.ErrNotExist && e3 == registry.ErrNotExist {
		return nil, true
	}
	if e1 != nil || e2 != nil || e3 != nil {
		return &fristState{}, true
	}
	last, _, _ := k.GetIntegerValue("Last") // fehlt er, zählt der in der Datei
	return &fristState{Start: int64(start), Fails: int(fails), Open: open == 1, Last: int64(last)}, true
}

func fristRegSave(s fristState) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, fristKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	open := uint64(0)
	if s.Open {
		open = 1
	}
	for _, v := range []struct {
		name string
		val  uint64
	}{{"Last", uint64(s.Last)}, {"Fails", uint64(s.Fails)}, {"Open", open}, {"Start", uint64(s.Start)}} {
		if err := k.SetQWordValue(v.name, v.val); err != nil {
			return err
		}
	}
	return nil
}

func fristRegDrop() {
	if k, err := registry.OpenKey(registry.CURRENT_USER, fristKey, registry.SET_VALUE); err == nil {
		defer k.Close()
		for _, n := range []string{"Start", "Fails", "Open", "Last"} {
			k.DeleteValue(n)
		}
	}
}
