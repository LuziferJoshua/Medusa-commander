package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVolume(t *testing.T) {
	fat, udf, ntfs := newVolLimit("FAT", 255, 32<<10), newVolLimit("UDF", 254, 2048), newVolLimit("NTFS", 255, 4096)
	if fat.title() != "FAT16" || !fat.fat || fat.file != 4<<30-1 || ntfs.file != 0 || ntfs.fat || newVolLimit("exFAT", 255, 0).file != 0 || newVolLimit("", 0, 0).name != 255 {
		t.Error(fat, ntfs)
	}
	small12 := newVolLimit("FAT", 255, 4096)
	if small12.total = 15 << 20; small12.title() != "FAT12" {
		t.Error(small12.title())
	}
	if udf.nameMax("über.mp4") != 254 || udf.nameMax("日本.mp4") != 127 {
		t.Error("UDF")
	}
	key := func(p string) string { return volKey(p) }
	dir := t.TempDir()
	if key(dir) == "" {
		t.Fatal("kein Laufwerk")
	}
	vols.Lock()
	vols.m = map[string]volSeen{volKey(dir): {fat, time.Now().Add(time.Hour)}}
	vols.Unlock()
	defer func() { vols.Lock(); vols.m = nil; vols.Unlock() }()

	vols.Lock()
	vols.m[volKey(dir)] = volSeen{udf, time.Now().Add(time.Hour)}
	vols.Unlock()
	asia := &fileItem{src: filepath.Join(dir, "a"), dst: filepath.Join(dir, strings.Repeat("日", 130)+".mp4")}
	if s := asia.driveWhy(filepath.Base(asia.dst)); !strings.Contains(s, "UDF erlaubt höchstens 127 Zeichen") || strings.Contains(s, "Quelle") {
		t.Error(s)
	}
	vols.Lock()
	vols.m[volKey(dir)] = volSeen{fat, time.Now().Add(time.Hour)}
	vols.Unlock()

	at := time.Date(2026, 7, 1, 12, 0, 1, 0, time.UTC)
	it := &fileItem{src: filepath.Join(dir, "a"), dst: filepath.Join(dir, "b"), size: 5 << 30, mtime: at}
	for d, want := range map[time.Duration]bool{0: true, 2 * time.Second: true, time.Hour: true, -time.Hour - time.Second: true, 5 * time.Second: false, 2 * time.Hour: false, 24 * time.Hour: false} {
		if sameTime(it, at.Add(d)) != want {
			t.Error(d)
		}
	}
	if !sameTime(&fileItem{dst: it.dst, mtime: time.Unix(0, 0)}, fatEpoch.Add(24*time.Hour)) || sameTime(&fileItem{dst: it.dst, mtime: time.Unix(0, 0)}, at) {
		t.Error("vor 1980")
	}
	err := checkSize(it)
	if !errors.Is(err, errTooBig) || errState(err) != stBig || !strings.Contains(err.Error(), "FAT16") {
		t.Error(err)
	}
	small := fat
	small.total = 2 << 30
	vols.Lock()
	vols.m[volKey(dir)] = volSeen{small, time.Now().Add(time.Hour)}
	vols.Unlock()
	if err := checkSize(it); !errors.Is(err, errTooBig) || !strings.Contains(err.Error(), "ganze Partition hat nur 2,0 GB") {
		t.Error(err)
	}
	if i := strings.Join((&plan{files: []fileItem{*it}}).volumeInfo(dir), "\n"); !strings.Contains(i, "!Größer als die ganze Partition (2,0 GB): 1 Dateien") {
		t.Error(i)
	}
	vols.Lock()
	vols.m[volKey(dir)] = volSeen{fat, time.Now().Add(time.Hour)}
	vols.Unlock()
	// Sparse Datei über 4 GB: wird gleich abgelehnt, die kleine geht durch.
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	os.Mkdir(src, 0o777)
	os.WriteFile(filepath.Join(src, "klein.txt"), []byte("hallo"), 0o644)
	f, _ := os.Create(filepath.Join(src, "gross.bin"))
	if f.Truncate(4<<30) != nil {
		t.Skip("keine großen Dateien möglich")
	}
	f.Close()
	var sc scanner
	p, err := sc.run([]source{{src, true}}, dst)
	if err != nil {
		t.Fatal(err)
	}
	if i := strings.Join(p.volumeInfo(dst), "\n"); !strings.Contains(i, "!Zu groß für FAT16: 1 Dateien über 4 GB") {
		t.Error(i)
	}
	if p.onDisk(32<<10) != 4<<30+32<<10 {
		t.Error(p.onDisk(32 << 10))
	}
	j := newJob(p, options{Workers: 2, AutoMax: 2, BlockMB: 1})
	j.run()
	if len(j.errs) != 1 || j.filesOK.Load() != 1 || j.fatal != nil {
		t.Error(j.errs, j.filesOK.Load(), j.fatal)
	}
}

func TestRamName(t *testing.T) {
	for _, x := range []struct {
		dev, model, label string
		want              bool
	}{{`\Device\ImDisk0`, "", "", true}, {`\Device\RAMDriv001`, "", "", true}, {`\Device\HarddiskVolume3`, "", "Daten", false}, {`\??\C:\Programme\x`, "", "", false},
		{"", "AMD Radeon RAMDisk", "", true}, {"", "", "RAM-Disk", true}, {"", "Samsung SSD 850", "Programme", false}} {
		if isRamName(x.dev, x.model, x.label) != x.want {
			t.Error(x)
		}
	}
	if d := (diskInfo{ram: true, bus: "SATA", model: "x"}); d.kindTag() != ramDisk || !strings.HasPrefix(d.describe(), ramDisk) {
		t.Error(d.describe())
	}
}
