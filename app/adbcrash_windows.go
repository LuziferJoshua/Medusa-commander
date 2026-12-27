package app

import (
	"context"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

var adbCrashLogs atomic.Int32

// adbCrashLog schreibt, was Windows über den Absturz von adb.exe weiß (Modul und
// Fehlercode), ins Protokoll. Höchstens dreimal je Programmstart.
func adbCrashLog() {
	if adbCrashLogs.Add(1) > 3 {
		return
	}
	time.Sleep(4 * time.Second) // Windows trägt es etwas später ein
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Get-WinEvent -FilterHashtable @{LogName='Application';ProviderName='Application Error';StartTime=(Get-Date).AddMinutes(-10)} -MaxEvents 20 -ErrorAction SilentlyContinue | Where-Object { $_.Properties[0].Value -eq 'adb.exe' } | Select-Object -First 1 | ForEach-Object { ($_.Properties | Select-Object -First 11 | ForEach-Object { $_.Value }) -join ' | ' }")
	hideCmd(cmd)
	out, _ := cmd.Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		devLog("Windows zum Absturz (Programm, Fassung, Zeit, Modul, Fassung, Zeit, Fehlercode, Stelle, Prozess): %.600s", s)
	}
}
