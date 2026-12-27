package app

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Endet Medusa hart, muss auch der Kopierprozess enden.
func TestBindProc(t *testing.T) {
	switch os.Getenv("MEDUSA_JOBTEST") {
	case "kind":
		time.Sleep(time.Minute)
		return
	case "medusa", "ohne":
		c := exec.Command(os.Args[0], "-test.run", "TestBindProc$")
		c.Env = append(os.Environ(), "MEDUSA_JOBTEST=kind")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("MEDUSA_JOBTEST") == "medusa" {
			bindProc(c.Process.Pid)
		}
		fmt.Printf("KIND %d\n", c.Process.Pid)
		time.Sleep(time.Minute)
		return
	}
	for mode, want := range map[string]bool{"medusa": false, "ohne": true} {
		c := exec.Command(os.Args[0], "-test.run", "TestBindProc$")
		c.Env = append(os.Environ(), "MEDUSA_JOBTEST="+mode)
		out, _ := c.StdoutPipe()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		pid := 0
		for sc := bufio.NewScanner(out); pid == 0 && sc.Scan(); {
			if s, ok := strings.CutPrefix(sc.Text(), "KIND "); ok {
				fmt.Sscan(s, &pid)
			}
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			t.Fatal(err)
		}
		c.Process.Kill()
		r, _ := windows.WaitForSingleObject(h, 3000)
		if alive := r != windows.WAIT_OBJECT_0; alive != want {
			t.Errorf("%s: läuft weiter = %v", mode, alive)
		}
		windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
}
