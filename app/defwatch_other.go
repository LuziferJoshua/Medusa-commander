//go:build !windows

package app

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

var cpuFake cpuRaw

// cpuTimes: unter Linux nur mit MEDUSA_FAKECPU, für Bilder und Tests.
func cpuTimes() (cpuRaw, bool) {
	if os.Getenv("MEDUSA_FAKECPU") == "" {
		return cpuRaw{}, false
	}
	c := &cpuFake
	c.def, c.own, c.adb, c.all, c.idle = c.def+50*time.Second, c.own+38*time.Second, c.adb+3*time.Second, c.all+100*time.Second, c.idle+4*time.Second
	return *c, true
}

func removeExclusions(paths, procs []string) error { return nil }

var (
	loadFake  cpuRaw
	loadStart = time.Now()
)

// cpuLoad: unter Linux nur mit MEDUSA_FAKELOAD, einer Datei mit der Last in Prozent.
// „kerne N“ darin rechnet die wirkliche Last von Medusa auf einen PC mit N Kernen um.
func cpuLoad() (cpuRaw, bool) {
	b, err := os.ReadFile(os.Getenv("MEDUSA_FAKELOAD"))
	if err != nil {
		return cpuRaw{}, false
	}
	load, c := 0, &loadFake
	if n := 0; strings.HasPrefix(string(b), "kerne") {
		fmt.Sscanf(string(b), "kerne %d", &n)
		var u syscall.Rusage
		syscall.Getrusage(syscall.RUSAGE_SELF, &u)
		own, all := time.Duration(u.Utime.Nano()+u.Stime.Nano()), time.Duration(n)*time.Since(loadStart)
		c.idle += max((all-c.all)-(own-c.own), 0)
		c.own, c.all = own, all
		return *c, true
	}
	fmt.Sscan(string(b), &load)
	c.idle += time.Duration(100-load) * time.Second
	c.all += 100 * time.Second
	return *c, true
}
