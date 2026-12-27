//go:build !windows

package app

import "os"

// Nur für Tests und Bildschirmfotos.
func binOf(string) binInfo { return binInfo{none: os.Getenv("MEDUSA_NOBIN") != ""} }
