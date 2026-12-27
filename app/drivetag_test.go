package app

import (
	"medusa2/tcl"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDriveNames(t *testing.T) {
	disks := map[string]diskInfo{
		`C:\`: {key: "n1", bus: "SATA", model: "Samsung SSD 850 EVO 500GB"},
		`D:\`: {key: "n2", bus: "NVMe", model: "Samsung SSD 980"},
		`F:\`: {key: "n3", bus: "SATA", model: "ST8000DM004-2CX188", bytes: 8e12, rotating: true},
		`G:\`: {key: "n4", bus: "RAID", model: "ST10000DM0004", bytes: 10e12, rotating: true},
	}
	in := []driveInfo{{root: `C:\`, label: "System", kind: "Fest"}, {root: `D:\`, kind: "Fest"}, {root: `F:\`, label: "Daten 8 TB", kind: "Fest"},
		{root: `G:\`, label: "Archiv", kind: "Fest"}, {root: `E:\`, kind: "CD/DVD"}, {root: "adb://X", label: "Redmi", kind: "ADB"}}
	got := driveNames(in, func(r string) diskInfo { return disks[r] })
	want := []string{
		`C:\  System       SSD`,
		`D:\               SSD NVMe`,
		`F:\  Daten 8 TB   HDD SMR`,
		`G:\  Archiv       HDD`,
		`E:\               CD/DVD`,
		"",
	}
	if !slices.Equal(got, want) {
		t.Errorf("\n%s", strings.Join(got, "\n"))
	}
}

func TestNvme(t *testing.T) {
	for i, c := range []struct {
		bus, model string
		read, rnd  float64
		want       string
	}{
		{"NVMe", "WD_BLACK SN850X", 0, 0, "SSD NVMe"},
		{"USB", "Realtek RTL9210B-CG", 1010e6, 30e6, "SSD NVMe"}, // im USB-Gehäuse, am Tempo erkannt
		{"USB", "NVMe Enclosure", 420e6, 20e6, "SSD NVMe"},       // am langsamen USB, am Namen erkannt
		{"USB", "SABRENT", 430e6, 20e6, "SSD"},
		{"SATA", "Samsung SSD 850 EVO 500GB", 550e6, 35e6, "SSD"},
		{"RAID", "Volume1", 1100e6, 30e6, "SSD"}, // eher zwei SATA-SSDs im Verbund
		{"RAID", "Volume1", 6500e6, 60e6, "SSD NVMe"},
		{"USB", "NVMe Dock", 255e6, 674e3, "HDD"}, // Name täuscht, gemessen ist es eine Festplatte
	} {
		k := "nvme" + string(rune('a'+i))
		if c.read > 0 {
			noteProfile(k, profile{SeqRead: c.read, RndRead: c.rnd, RndWide: true})
		}
		if g := (diskInfo{key: k, bus: c.bus, model: c.model}).media(); g != c.want {
			t.Error(c, g)
		}
	}
}

// Die Laufwerksübersicht: Bauart, Anschluss und Tempo ungekürzt, auch für Handys.
func TestComputerView(t *testing.T) {
	a := &app{s: tcl.New(180, 30), w: 180, h: 30, queueRow: -1, p: [2]*panel{{}, {}}, diskByRoot: map[string]diskInfo{
		`F:\`: {key: "cvF", bus: "SATA", model: "ST8000DM004", bytes: 8e12, rotating: true},
		`C:\`: {key: "cvC", bus: "SATA", model: "Samsung SSD 850 EVO 500GB"},
		`D:\`: {key: "cvD", bus: "NVMe", model: "Samsung SSD 980"},
		`G:\`: {key: "cvG", bus: "USB", conn: "USB 3.0", model: "ST10000DM0004", rotating: true},
	}}
	if filepath.VolumeName(`F:\`) != "" { // unter Windows ist der Schlüssel nur der Buchstabe
		for k, v := range a.diskByRoot {
			delete(a.diskByRoot, k)
			a.diskByRoot[k[:2]] = v
		}
	}
	a.cfg.Runs = map[string][]copyRun{"adb X1": {{Bytes: 9 << 30, Took: time.Hour, Q75: 21 << 20}, {Bytes: 1 << 20, Took: time.Second, Q75: 99 << 20}}}
	a.p[0].disks, a.p[0].facts = a.driveDisk, a.driveFacts
	noteProfile("cvF", profile{SeqRead: 190 << 20, ReadPeak: 210 << 20, RndRead: 674e3, RndWide: true, SingleRate: 150 << 20, BurstRate: 180 << 20})
	a.p[0].loadComputer([]driveInfo{
		{root: `C:\`, label: "System", kind: "Fest", free: 90 << 30, total: 465 << 30},
		{root: `D:\`, kind: "Fest"},
		{root: `F:\`, label: "Daten 8 TB", kind: "Fest", free: 2 << 40, total: 7 << 40},
		{root: `G:\`, label: "Archiv", kind: "Fest"},
		{root: `E:\`, kind: "CD/DVD"},
		{root: "adb://X1/sdcard", label: "Redmi 9C · Intern (ADB)", kind: "ADB", free: 20 << 30, total: 64 << 30},
		{root: "adb://192.168.1.5:5555/sdcard", label: "Tablet (ADB)", kind: "ADB"},
	}, `F:\`)
	got := strings.TrimRight(a.p[0].head, " ") + "\n"
	for _, e := range a.p[0].entries {
		got += strings.TrimRight(e.name, " ") + "\n"
	}
	want := `Laufwerk             Bauart    Anschluss      Lesen  Schreiben     frei   gesamt
C:\  System          SSD       SATA               –          –  90,0 GB   465 GB
D:\                  SSD NVMe  PCIe               –          –
F:\  Daten 8 TB      HDD SMR   SATA        210 MB/s   180 MB/s   2,0 TB   7,0 TB
G:\  Archiv          HDD       USB 3.0            –          –
E:\                  CD/DVD
» Redmi 9C · Intern  Debug                21,0 MB/s          –  20,0 GB  64,0 GB
» Tablet             Debug     WLAN               –          –
`
	if got != want || a.p[0].cur != 2 || a.columns(0) != nil {
		t.Errorf("\n%s\n%s", got, want)
	}
	a.drawPanel(0)
	if z := a.drvZone[0]; z[1] <= z[0] || z[0] <= a.netZone[0][1] {
		t.Error("Knopf", z)
	}
}

func TestPaceQ(t *testing.T) {
	var q paceQ
	at, sum := time.Now(), int64(0)
	for i := range 200 { // alle 0,5 s: meist 20 MB/s, ein Viertel stockt, eine kurze Spitze
		if i%40 < 30 {
			sum += 10 << 20
		}
		if i == 100 {
			sum += 800 << 20
		}
		q.add(at.Add(time.Duration(i)*500*time.Millisecond), sum)
	}
	if v := q.q75() / (1 << 20); v < 19 || v > 21 {
		t.Error(v, q.v)
	}
	n := len(q.v)
	q.add(at.Add(10*time.Minute), sum+1<<30) // nach einer Pause neu ansetzen
	if len(q.v) != n {
		t.Error("Pause gezählt")
	}
	if (&paceQ{}).q75() != 0 || phoneSpeed(nil) != 0 {
		t.Error("ohne Werte")
	}
	if v := phoneSpeed([]copyRun{{Bytes: 100 << 20, Took: 20 * time.Second, Prep: 10 * time.Second}}); v != 10<<20 {
		t.Error("ältere Kopie", v)
	}
}

func TestIfaceID(t *testing.T) {
	if s := ifaceID(`\\?\usbstor#disk&ven_wd&prod_x&rev_1#575844#{53f56307-b6bf-11d0-94f2-00a0c91efb8b}`); s != `usbstor\disk&ven_wd&prod_x&rev_1\575844` {
		t.Error(s)
	}
}
