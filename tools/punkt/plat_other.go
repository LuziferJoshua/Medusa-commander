//go:build !windows

package main

import "os"

func raw(p string) string      { return p }
func plainOK(string) bool      { return true }
func pick() string             { return "" }
func move(a, b string) error   { return os.Rename(a, b) }
func plainErr(err error) error { return err }

func erase(p string) error    { return os.Remove(p) }
func eraseDir(p string) error { return os.Remove(p) }
func blank(p string) error    { return os.WriteFile(p, nil, 0o666) }
