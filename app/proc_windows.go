//go:build windows

package app

import (
	"os/exec"
	"syscall"
)

// hideCmd verhindert, dass beim Start eines Hilfsprogramms (adb, PowerShell …)
// kurz ein Konsolenfenster aufblitzt. Medusa ist ein GUI-Programm ohne eigene
// Konsole, sonst poppt bei jedem Child-Prozess ein Fenster auf.
//
// WICHTIG: nur HideWindow (das Fenster wird versteckt erzeugt) – NICHT
// CREATE_NO_WINDOW. Ohne Konsole/Fenster-Station findet die Windows-Shell die
// tragbaren Geräte (MTP-Handys, WPD) NICHT mehr; es erscheinen dann nur normale
// Laufwerke. HideWindow unterdrückt das Aufblitzen, erhält aber den Kontext.
func hideCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
