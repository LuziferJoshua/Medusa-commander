//go:build !windows

package app

import "os/exec"

func hideCmd(*exec.Cmd) {}

func bindProc(int) {}
