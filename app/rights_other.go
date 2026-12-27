//go:build !windows

package app

import (
	"errors"
	"os"
	"os/exec"
)

func enableReadAll()    {}
func restoreNetDrives() {}

func lacksRead(path string) bool {
	f, err := os.Open(path)
	if err == nil {
		f.Close()
	}
	return errors.Is(err, os.ErrPermission)
}
func grantRead(path string) error       { return os.Chmod(path, 0o644) }
func runProgram(exe, file string) error { return exec.Command(exe, file).Start() }
func vlcSearch() string                 { return os.Getenv("MEDUSA_VLC") } // nur für Tests

func runAsUser(string) bool { return false }
