package app

import (
	"testing"
	"unsafe"
)

// Größe und Lage wie in ntddscsi.h (64 Bit).
func TestPowerLayout(t *testing.T) {
	var c ataPassThrough
	if unsafe.Sizeof(c) != 48 || unsafe.Offsetof(c.DataBufferOffset) != 24 || unsafe.Offsetof(c.Current) != 40 {
		t.Error(unsafe.Sizeof(c), unsafe.Offsetof(c.DataBufferOffset), unsafe.Offsetof(c.Current))
	}
}

// Stimmt die Größe nicht, scheitert schon das Übersetzen.
var (
	_ [48]byte = [unsafe.Sizeof(ataPassThrough{})]byte{}
	_ [40]byte = [unsafe.Offsetof(ataPassThrough{}.Current)]byte{}
	_ [88]byte = [unsafe.Sizeof(diskPerformance{})]byte{}
	_ [64]byte = [unsafe.Offsetof(diskPerformance{}.StorageDeviceNumber)]byte{}
)
