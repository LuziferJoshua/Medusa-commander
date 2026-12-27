//go:build !windows

package app

func procList() ([]procInfo, bool) { return nil, false }
func procMem(uint32) uint64        { return 0 }
