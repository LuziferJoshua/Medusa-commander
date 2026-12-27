//go:build !windows

package app

import (
	"fmt"
	"os"
	"strings"
)

// Zum Testen: MEDUSA_LINUXIMG nennt Image-Dateien (mit : getrennt), sie gelten als Platten.
func lxList() (out []lxDisk) {
	for i, n := range strings.Split(os.Getenv("MEDUSA_LINUXIMG"), ":") {
		if f, err := os.Open(n); err == nil {
			st, _ := f.Stat()
			d := lxDisk{number: i + 1, sig: fmt.Sprint(n, st.Size()), size: st.Size(), sector: 512, dev: lxAligned{f, 512},
				rw: func() (extDev, error) { return os.OpenFile(n, os.O_RDWR, 0) }}
			if lx.sigs[d.number] == d.sig {
				f.Close() // schon bekannt
			}
			out = append(out, d)
		}
	}
	return out
}

func lxInspect(p *lxPart) diskInfo {
	return diskInfo{number: 1000 + p.disk.number, key: "linux-" + p.name, bus: "USB", rotating: true, bytes: p.size, whole: p.disk.size}
}

// lxDevices: hier nicht bekannt, dann wird jedes Mal nachgefragt.
func lxDevices() string { return "" }
