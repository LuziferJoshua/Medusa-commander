package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestSortDrivers(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	inf := "[Version]\r\nSignature=\"$WINDOWS NT$\"\r\nClass=Net ; Karte\r\nProvider=%Mfg%\r\nDriverVer=05/03/2019,12.18.9.6\r\n[Manufacturer]\r\n%Mfg% = Intel, NTamd64\r\n[Intel.NTamd64]\r\n%D1% = I, PCI\\VEN_8086\r\n\"Zweites Gerät\" = I, PCI\\VEN_8087\r\n[Strings]\r\nMfg=\"Intel\"\r\nD1 = \"Intel(R) I219-V für alle\"\r\n"
	wide := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(inf)) {
		wide = append(wide, byte(u), byte(u>>8))
	}
	store := "Windows/System32/DriverStore/FileRepository/"
	for n, b := range map[string][]byte{
		"Treiber alt/Drucker/Setup.exe": nil, "Treiber alt/Drucker/x64/hp.inf": []byte(inf), "Treiber alt/Drucker/x64/hp.cat": nil, "Treiber alt/Drucker/x86/hp.inf": []byte(inf),
		"Treiber alt/WLAN/wl.inf": []byte(inf), "Treiber alt/WLAN/wl.sys": nil, "Treiber alt/WLAN/logo.jpg": nil,
		"Lade/audio_treiber_win10.exe": nil, "Lade/spiel-setup.exe": nil, "Lade/screwdriver.zip": nil, "Lade/driver.mp4": nil, "Musik/autorun.inf": nil, "Musik/x.cat": nil,
		store + "e1d.inf_amd64_12/e1d.inf": wide, store + "e1d.inf_amd64_12/e1d.sys": []byte("sys"), store + "usb.inf_amd64_34/usb.inf": []byte(inf), store + "usb.inf_amd64_34/usb.sys": nil,
		"Windows/INF/usb.inf": []byte(inf), "Windows/INF/oem1.inf": wide} {
		p := filepath.Join(src, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if b == nil { // leere Dateien bleiben liegen
			b = []byte("x")
		}
		os.WriteFile(p, b, 0o644)
	}
	run := func(on bool) *plan {
		off := (&config{}).sortOffNow()
		if !off["Treiber"] {
			t.Error("anfangs aus")
		}
		off["Treiber"], off["Videos"] = !on, true
		j := &sortJob{src: []source{{path: src}}, target: dst, levels: []string{"art"}, cat: catNone, off: sortOffKinds(off)}
		p, _, err := j.plan(func() bool { return false }, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	list := func(p *plan) string {
		var l []string
		for _, f := range p.files {
			r, _ := filepath.Rel(dst, f.dst)
			l = append(l, filepath.ToSlash(r))
		}
		slices.Sort(l)
		return strings.Join(l, "\n")
	}
	home := "Treiber/Windows von " + filepath.Base(src) + "/"
	want := []string{"Archive/screwdriver.zip", "Treiber/audio_treiber_win10.exe", "Treiber/Drucker/Setup.exe", "Treiber/Drucker/x64/hp.inf", "Treiber/Drucker/x64/hp.cat", "Treiber/Drucker/x86/hp.inf",
		"Treiber/WLAN/wl.inf", "Treiber/WLAN/wl.sys", "Treiber/WLAN/logo.jpg", home + "Netzwerk/Intel e1d 12.18.9.6/e1d.inf", home + "Netzwerk/Intel e1d 12.18.9.6/e1d.sys"}
	slices.Sort(want)
	p := run(true)
	if g := list(p); g != strings.Join(want, "\n") {
		t.Error(g)
	}
	if g := list(run(false)); strings.Contains(g, "Treiber") {
		t.Error("aus", g)
	}

	// Der Installer liegt bei allen Treibern und noch einmal bei jedem Rechner.
	if err := putDrvTool(dst, p); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"Treiber", home} {
		b, _ := os.ReadFile(filepath.Join(dst, d, drvPS))
		c, err := os.ReadFile(filepath.Join(dst, d, drvTool))
		if err != nil || !strings.HasPrefix(string(b), "\uFEFF#") || strings.Contains(strings.ReplaceAll(string(b), "\r\n", ""), "\n") || !strings.Contains(string(c), drvPS) {
			t.Error(d, err)
		}
	}
	pw := os.Getenv("MEDUSA_PWSH") // nur von Hand: PowerShell liest dieselben Treiber
	if pw == "" {
		return
	}
	for _, f := range p.files {
		b, _ := os.ReadFile(f.src)
		os.MkdirAll(filepath.Dir(f.dst), 0o755)
		os.WriteFile(f.dst, b, 0o644)
	}
	b, err := exec.Command(pw, "-NoProfile", "-File", filepath.Join(dst, "Treiber", drvPS), "-Liste").CombinedOutput()
	t.Logf("%s", b)
	if g := string(b); err != nil || strings.Count(g, "Netzwerk: Intel(R) I219-V für alle und 1 weitere  (Intel 12.18.9.6)") != 4 || strings.Count(g, "Setup-Programm") != 1 {
		t.Error(err)
	}
}
