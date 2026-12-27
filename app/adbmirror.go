package app

import "regexp"

// Android blendet denselben Speicher unter vielen Pfaden ein (/sdcard,
// /storage/emulated/0, /mnt/runtime/…, /mnt/user/0/…). Im Stammverzeichnis käme
// deshalb jede Datei mehrfach an.
var adbMirrors = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`^/mnt/(?:runtime/[^/]+|user/\d+|pass_through/\d+|installer/\d+|androidwritable/\d+|media_rw)/`), "/storage/"},
	{regexp.MustCompile(`^/data/media/`), "/storage/emulated/"},
	{regexp.MustCompile(`^/(?:sdcard|mnt/sdcard|storage/self/primary|storage/primary|storage/emulated/legacy)/`), "/storage/emulated/0/"},
	{regexp.MustCompile(`^/apex/([^/@]+)@[^/]+/`), "/apex/$1/"},
}

// adbHome: der Hauptort einer Datei.
func adbHome(p string) string {
	for _, m := range adbMirrors {
		p = m.re.ReplaceAllString(p, m.to)
	}
	return p
}

// dropMirrors lässt weg, was in derselben Liste schon unter einem anderen Pfad
// steht. Bevorzugt bleibt der Hauptort. Fehlt er, bleibt der erste Fund – es geht
// also keine Datei verloren.
func dropMirrors(files []adbFile) (keep []adbFile, dropped int, bytes int64) {
	at := make(map[string]int, len(files)) // Hauptort -> Stelle in files
	for i, f := range files {
		h := adbHome(f.remote)
		if _, ok := at[h]; !ok || f.remote == h {
			at[h] = i
		}
	}
	for i, f := range files {
		if at[adbHome(f.remote)] == i {
			keep = append(keep, f)
			continue
		}
		dropped++
		bytes += f.size
	}
	return keep, dropped, bytes
}
