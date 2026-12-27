//go:build !windows

package main

// Stubs für Nicht-Windows (Entwicklung/Tests auf Linux).
func winInit(title string)        {}
func winShow(title string)        {}
func winHide(title string) bool   { return true }
func winCloseToTray() bool        { return false }
func winInstallClose(string) bool { return true }

func winStartHidden() bool { return false }
func winIsHidden() bool    { return false }

func maybeRunSetupCLI() bool { return false }

func winSingleInstance(title string) {}

func winElevate(title string) {}
func winStayHidden(string)    {}
func winMarkHidden()          {}
