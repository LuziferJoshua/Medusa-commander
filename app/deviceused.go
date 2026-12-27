package app

import (
	"strconv"
	"strings"
)

// deviceUsedBytes liefert den belegten Speicher eines Geräts SCHNELL aus der
// Laufwerksinfo (Kapazität − frei bzw. df „Belegt"), OHNE die Dateien
// aufzusummieren. ok=false, wenn die Info nicht lesbar ist – dann wird ohne
// Gesamtwert kopiert (statt ewig zu rechnen oder zu scheitern).
func deviceUsedBytes(path string) (int64, bool) {
	switch {
	case adbIsPath(path):
		return adbUsedBytes(adbSerial(path), adbUnixPath(path))
	case mtpIsPath(path):
		return mtpUsedBytes(path)
	}
	return 0, false // Apple/AFC: noch keine zuverlässige Laufwerksinfo
}

// adbUsedBytes liest `df` am Storage-Pfad: belegte 1K-Blöcke → Bytes.
func adbUsedBytes(serial, unixPath string) (int64, bool) {
	if unixPath == "" || unixPath == "/" {
		unixPath = "/sdcard"
	}
	out, err := adbRun("-s", serial, "shell", "df", unixPath)
	if err != nil {
		return 0, false
	}
	return parseDfUsedBytes(out)
}

// parseDfUsedBytes nimmt aus einer df-Ausgabe die belegten 1K-Blöcke (× 1024).
// Robust gegen umgebrochene Zeilen (langer Dateisystemname) und die Use%-Spalte.
func parseDfUsedBytes(out string) (int64, bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, ln := range lines {
		if i == 0 {
			continue // Kopfzeile überspringen
		}
		var nums []int64
		for _, tok := range strings.Fields(ln) {
			if n, e := strconv.ParseInt(tok, 10, 64); e == nil {
				nums = append(nums, n)
			}
		}
		// df-Zahlen in Reihenfolge: 1K-Blöcke, Belegt, Verfügbar (Use% hat '%').
		if len(nums) >= 3 && nums[1] >= 0 {
			return nums[1] * 1024, true
		}
	}
	return 0, false
}
