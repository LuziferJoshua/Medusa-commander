package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

// Absturzbericht: Stürzt Medusa ab, schreibt Go die Ursache in absturz-log.txt.
// Ein Fensterprogramm hat sonst keinen Ort dafür. Die Zeilen „Schritt“ zeigen,
// wie weit der Start kam, falls es ohne Meldung endet.

const (
	crashBegin = "=== Start "
	crashEnd   = "=== Ende"
)

var (
	crashFile *os.File
	crashLast string // Bericht vom letzten Mal, "" = kein Absturz
)

func crashPath() string { return filepath.Join(appDir(), "absturz-log.txt") }

// CrashLog schaltet den Bericht ein (nach der Prüfung auf eine zweite Instanz).
func CrashLog() {
	p := crashPath()
	b, _ := os.ReadFile(p)
	crashLast = crashOf(string(b))
	if len(b) > 512<<10 { // nur das Letzte aufheben
		b = b[len(b)-128<<10:]
		os.WriteFile(p, b, 0o644)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	crashFile = f
	fmt.Fprintf(f, "%s%s, Medusa %s, Stand %s\n", crashBegin, time.Now().Format("02.01.2006 15:04:05"), version, BuildStamp())
	debug.SetCrashOutput(f, debug.CrashOptions{})
}

// CrashStep merkt, wie weit der Start ist.
func CrashStep(s string) {
	if crashFile != nil {
		fmt.Fprintf(crashFile, "Schritt %s %s\n", time.Now().Format("15:04:05.000"), s)
	}
}

// CrashDone: ordentlich beendet.
func CrashDone() {
	if crashFile != nil {
		fmt.Fprintln(crashFile, crashEnd, time.Now().Format("02.01.2006 15:04:05"))
	}
}

// crashOf: der letzte Abschnitt, wenn darin ein Absturz steht. Ein Ende ohne
// Meldung (Strom weg, vom Setup beendet) zählt nicht.
func crashOf(log string) string {
	i := strings.LastIndex(log, crashBegin)
	if i < 0 {
		return ""
	}
	log = log[i:]
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, "panic: ") || strings.HasPrefix(l, "fatal error: ") || strings.HasPrefix(l, "Exception 0x") || strings.HasPrefix(l, "runtime: ") || strings.HasPrefix(l, "SIG") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// crashNote zeigt nach einem Absturz einmal, wo der Bericht liegt.
func (a *app) crashNote() {
	if crashLast == "" {
		return
	}
	a.message("Medusa ist beim letzten Mal abgestürzt", tail(crashLast, 200)+"\n\nDer genaue Bericht steht in dieser Datei:\n"+crashPath()+"\n\nMit ihr lässt sich die Ursache finden.")
	crashLast = ""
}
