//go:build !windows

package app

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// procList: unter Linux nur mit MEDUSA_FAKEAI, einer Datei mit „Nummer Elternnummer Name“
// je Zeile, für Bilder und Tests.
func procList() (l []procInfo, ok bool) {
	b, err := os.ReadFile(os.Getenv("MEDUSA_FAKEAI"))
	if err != nil {
		return nil, false
	}
	for _, s := range strings.Split(string(b), "\n") {
		var p procInfo
		if n, _ := fmt.Sscan(s, &p.pid, &p.parent, &p.name); n == 3 {
			l = append(l, p)
		}
	}
	return l, true
}

func procMem(uint32) uint64                           { return 0 }
func procCPU(uint32) time.Duration                    { return 0 }
func procGPU() (near, far map[uint32]uint64, ok bool) { return nil, nil, false }
