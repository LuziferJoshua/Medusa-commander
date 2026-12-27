package app

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Ein Handy mit USB-Debugging zeigt Windows doppelt: als normales Laufwerk (MTP,
// die „Standard-Route“) und über adb. Beide Wege gleichzeitig stören sich.
// Medusa blendet die Standard-Route deshalb aus, solange adb das Handy liefert.

var adbShowMtp atomic.Bool // Einstellung: Standard-Route trotzdem anzeigen

// phoneDrives fügt beide Wege zur Laufwerksliste zusammen.
func phoneDrives(mtp, adb []driveInfo) []driveInfo {
	hide := mtpHidden(mtp, adb)
	var out []driveInfo
	for _, d := range mtp {
		if hide[mtpDeviceName(d.root)] == "" {
			out = append(out, d)
		}
	}
	return append(out, adb...)
}

var routeCache struct {
	sync.Mutex
	key string
	at  time.Time
	hit map[string]string
}

// mtpHidden: Handys, deren Standard-Route ausgeblendet ist, mit Seriennummer.
func mtpHidden(mtp, adb []driveInfo) map[string]string {
	if adbShowMtp.Load() || len(mtp) == 0 || len(adb) == 0 {
		return nil
	}
	var devs, serials []string
	for _, d := range mtp {
		if n := mtpDeviceName(d.root); !slices.Contains(devs, n) {
			devs = append(devs, n)
		}
	}
	for _, d := range adb { // noch nicht freigegebene Handys haben nur die Wurzel „/“
		if s := adbSerial(d.root); adbIsStorage(d) && !slices.Contains(serials, s) {
			serials = append(serials, s)
		}
	}
	if len(serials) == 0 {
		return nil
	}
	c := &routeCache
	c.Lock()
	defer c.Unlock()
	if key := strings.Join(devs, "|") + "||" + strings.Join(serials, "|"); key != c.key || time.Since(c.at) > 4*time.Second {
		c.key, c.at, c.hit = key, time.Now(), matchPhones(devs, serials, usbNodes(), mtpUsbID)
	}
	return c.hit
}

func adbIsStorage(d driveInfo) bool { return strings.Trim(adbUnixPath(d.root), "/") != "" }

// matchPhones ordnet jedem MTP-Gerät die Seriennummer desselben Handys zu.
// Nicht zuzuordnen: bleibt sichtbar.
func matchPhones(devs, serials []string, nodes []usbNode, idOf func(string) string) map[string]string {
	hit := map[string]string{}
	for _, s := range serials {
		known := slices.ContainsFunc(nodes, func(n usbNode) bool {
			return strings.HasSuffix(strings.ToUpper(n.id), `\`+strings.ToUpper(s))
		})
		parts, _ := usbMtpOf(nodes, s)
		var same []string
		for _, d := range devs {
			id := idOf(d)
			if !known || id == "" {
				if len(devs) == 1 && len(serials) == 1 {
					same = append(same, d)
				}
				continue
			}
			if slices.ContainsFunc(parts, func(n usbNode) bool { return strings.EqualFold(n.id, id) }) {
				same = append(same, d)
			}
		}
		if len(same) > 1 && len(serials) < len(devs) { // baugleiche Handys: nicht raten
			continue
		}
		for _, d := range same {
			hit[d] = s
		}
	}
	return hit
}

// adbRoute: derselbe Ordner über USB-Debugging, wenn die Standard-Route dieses
// Handys ausgeblendet ist. Zuerst der Ordner, dann der Speicher; nil = bleibt.
func adbRoute(path string, mtp, adb []driveInfo) []string {
	if !mtpIsPath(path) {
		return nil
	}
	dev := mtpDeviceName(path)
	serial := mtpHidden(mtp, adb)[dev]
	if serial == "" {
		return nil
	}
	var from, to []string
	for _, d := range mtp {
		if mtpDeviceName(d.root) == dev {
			from = append(from, d.root)
		}
	}
	for _, d := range adb {
		if adbSerial(d.root) == serial && adbIsStorage(d) {
			to = append(to, d.root)
		}
	}
	segs := mtpSegments(path)
	if len(segs) == 0 {
		return to[:1]
	}
	i := slices.IndexFunc(from, func(r string) bool { s := mtpSegments(r); return len(s) > 0 && strings.EqualFold(s[0], segs[0]) })
	if i < 0 || i >= len(to) || i > 0 && len(from) != len(to) {
		return to[:1]
	}
	if len(segs) == 1 {
		return to[i : i+1]
	}
	return []string{to[i] + "/" + strings.Join(segs[1:], "/"), to[i]}
}
