package app

import (
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// binOf liest die Einstellungen des Papierkorbs, wie sie der Explorer benutzt.
func binOf(path string) (b binInfo) {
	root := volumeRoot(path)
	r, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return b
	}
	if t := windows.GetDriveType(r); t == windows.DRIVE_REMOVABLE || t == windows.DRIVE_REMOTE || strings.HasPrefix(root, `\\`) {
		b.none = true
		return b
	}
	var buf [64]uint16
	if windows.GetVolumeNameForVolumeMountPoint(r, &buf[0], uint32(len(buf))) != nil {
		return b
	}
	id := strings.TrimSuffix(strings.TrimPrefix(windows.UTF16ToString(buf[:]), `\\?\Volume`), `\`) // {…}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\BitBucket\Volume\`+id, registry.QUERY_VALUE)
	if err != nil {
		return b
	}
	defer k.Close()
	if n, _, err := k.GetIntegerValue("NukeOnDelete"); err == nil {
		b.off = n != 0
	}
	if n, _, err := k.GetIntegerValue("MaxCapacity"); err == nil {
		b.max = int64(n) << 20
	}
	return b
}
