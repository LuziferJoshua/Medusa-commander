//go:build !windows

package app

func fristRegLoad() (*fristState, bool) { return nil, false }
func fristRegSave(fristState) error     { return nil }
func fristRegDrop()                     {}
