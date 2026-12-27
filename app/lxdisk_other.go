//go:build !windows

package app

import (
	"os"
	"strings"
)

// Zum Testen: MEDUSA_LINUXIMG nennt Image-Dateien (mit : getrennt), sie gelten als Platten.
func lxList() (out []lxDisk) {
	for i, n := range strings.Split(os.Getenv("MEDUSA_LINUXIMG"), ":") {
		if f, err := os.Open(n); err == nil {
			st, _ := f.Stat()
			d := lxDisk{number: i + 1, sig: n + st.ModTime().String(), size: st.Size(), sector: 512, dev: lxAligned{f, 512}}
			if lx.sigs[d.number] == d.sig {
				f.Close() // schon bekannt
			}
			out = append(out, d)
		}
	}
	return out
}

func lxInspect(p *lxPart) diskInfo {
	return diskInfo{number: 1000 + p.disk.number, key: "linux-" + p.name, bus: "USB", rotating: true, bytes: p.size}
}
