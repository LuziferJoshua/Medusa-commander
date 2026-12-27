package app

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

// Mit einem laufenden adb.exe: MEDUSA_ADBEXE.
func TestAdbPrio(t *testing.T) {
	exe := os.Getenv("MEDUSA_ADBEXE")
	if exe == "" {
		t.Skip("nur von Hand")
	}
	c := exec.Command(exe, "-P", "5399", "nodaemon", "server")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_INFORMATION, false, uint32(c.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	for i, want := range []uint32{windows.REALTIME_PRIORITY_CLASS, windows.HIGH_PRIORITY_CLASS, windows.NORMAL_PRIORITY_CLASS, windows.REALTIME_PRIORITY_CLASS} {
		adbPrioWant.Store(int32(i % 3))
		adbBoost()
		if g, _ := windows.GetPriorityClass(h); g != want {
			t.Errorf("0x%X statt 0x%X", g, want)
		}
		t.Log((&config{AdbPrio: i % 3}).adbPrioText())
	}
	windows.SetPriorityClass(h, windows.IDLE_PRIORITY_CLASS) // jemand verstellt sie
	adbBoost()
	if g, _ := windows.GetPriorityClass(h); g != windows.REALTIME_PRIORITY_CLASS {
		t.Errorf("nicht nachgesetzt: 0x%X", g)
	}
}
