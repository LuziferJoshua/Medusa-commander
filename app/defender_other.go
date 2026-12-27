//go:build !windows

package app

import "errors"

func isAdmin() bool               { return false }
func relaunchAsAdmin(string) bool { return false }
func defenderPresent() bool       { return false }
func addExclusions(paths, procs []string) (_, _, _ []string, err error) {
	return nil, nil, nil, errors.New("nur unter Windows")
}

func defenderStatus() defenderInfo { return defenderInfo{} }
