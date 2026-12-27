package app

import "testing"

func TestShareDev(t *testing.T) {
	a := &app{}
	if a.devSeen.Load() != nil {
		t.Fatal("vor dem Start")
	}
	a.p = [2]*panel{{path: "adb://X/sdcard"}, {path: `mtp:\Redmi 9C`}}
	a.shareDev()
	v := a.devSeen.Load()
	if v[0] != (devView{"adb://X/sdcard", false}) || v[1] != (devView{`mtp:\Redmi 9C`, true}) {
		t.Error(*v)
	}
	if a.shareDev(); a.devSeen.Load() != v {
		t.Error("unnötig neu")
	}
	a.p[1].path = "x"
	if a.shareDev(); a.devSeen.Load()[1].path != "x" || v[1].path == "x" {
		t.Error("nicht getrennt")
	}
}
