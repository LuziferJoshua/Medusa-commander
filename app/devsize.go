package app

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Geräteordner haben keine fertige Größe – sie wird rekursiv aus den Dateien
// summiert und im Cache gehalten (fällt beim Spiegeln in die virtuelle
// Oberfläche ohnehin an).
type devStat struct {
	sum         int64
	files, dirs int
	at          time.Time
}

var (
	devSizeMu    sync.Mutex
	devSizeCache = map[string]devStat{}
)

func devSizeGet(path string) (devStat, bool) {
	devSizeMu.Lock()
	defer devSizeMu.Unlock()
	s, ok := devSizeCache[path]
	return s, ok && time.Since(s.at) < 5*time.Minute
}

func devSizePut(path string, s devStat) {
	s.at = time.Now()
	devSizeMu.Lock()
	if len(devSizeCache) > 500 {
		devSizeCache = map[string]devStat{}
	}
	devSizeCache[path] = s
	devSizeMu.Unlock()
}

// deviceDirStat liefert Größe/Anzahl eines Geräteordners (gecacht).
func deviceDirStat(path string, stop func() bool, show func(string)) (devStat, error) {
	if s, ok := devSizeGet(path); ok {
		return s, nil
	}
	var s devStat
	var err error
	switch {
	case adbIsPath(path):
		s, err = adbDirStat(path, stop, show)
	case idevIsPath(path):
		s, err = idevDirStat(path, stop, show)
	case mtpIsPath(path):
		s, err = mtpDirStat(path, stop, show)
	}
	if err == nil {
		devSizePut(path, s)
	}
	return s, err
}

// adbDirStat summiert über eine rekursive Auflistung (ls -AlR) – ein Aufruf.
func adbDirStat(path string, stop func() bool, show func(string)) (devStat, error) {
	serial, unix := adbSerial(path), adbUnixPath(path)
	out, err := adbRun("-s", serial, "shell", "ls", "-AlR", shq(unix))
	if err != nil {
		return devStat{}, err
	}
	var s devStat
	for _, line := range strings.Split(out, "\n") {
		if stop() {
			return s, errCancelled
		}
		l := strings.TrimRight(line, "\r")
		if strings.HasPrefix(l, "/") && strings.HasSuffix(l, ":") {
			continue // Ordner-Kopfzeile von ls -R
		}
		e, ok := parseLsEntry(l)
		if !ok {
			continue
		}
		if e.dir {
			s.dirs++
		} else {
			s.files++
			s.sum += e.size
		}
		show(fmt.Sprintf("%d Dateien, %s", s.files, human(s.sum)))
	}
	return s, nil
}

// idevDirStat läuft rekursiv über die AFC-Auflistung.
func idevDirStat(path string, stop func() bool, show func(string)) (devStat, error) {
	var s devStat
	var walk func(p string) error
	walk = func(p string) error {
		if stop() {
			return errCancelled
		}
		list, err := idevListReal(p)
		if err != nil {
			return err
		}
		for _, e := range list {
			if e.dir {
				s.dirs++
				if err := walk(idevJoin(p, e.name)); err != nil {
					return err
				}
			} else {
				s.files++
				s.sum += e.size
				show(fmt.Sprintf("%d Dateien, %s", s.files, human(s.sum)))
			}
		}
		return nil
	}
	err := walk(path)
	return s, err
}

// mtpDirStat summiert über eine rekursive Shell-Abfrage (nur Windows wirksam).
func mtpDirStat(path string, stop func() bool, show func(string)) (devStat, error) {
	script := psHead() + psNavigate(mtpDeviceName(path), mtpSegments(path)) +
		"$sum=[int64]0; $nf=0; $nd=0\n" +
		"function Walk($f){ foreach($i in $f.Items()){ if($i.IsFolder){ $script:nd++; Walk $i.GetFolder } else { $script:nf++; $script:sum += [int64]$i.Size } } }\n" +
		"Walk $f\n" +
		"$tab=[char]9; Write-Output ('RESULT' + $tab + $sum + $tab + $nf + $tab + $nd)\n"
	cmd := exec.Command(psExe(), append(psArgs(), script)...)
	hideCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return devStat{}, err
	}
	var s devStat
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) == 4 && f[0] == "RESULT" {
			s.sum, _ = strconv.ParseInt(f[1], 10, 64)
			s.files, _ = strconv.Atoi(f[2])
			s.dirs, _ = strconv.Atoi(f[3])
		}
	}
	_ = show
	return s, nil
}

// deviceCached: ist dieser Geräteordner schon gelesen (dann kein Splash)?
func deviceCached(path string) bool {
	switch {
	case adbIsPath(path):
		adbMu.Lock()
		c, ok := adbListCache[path]
		adbMu.Unlock()
		return ok && time.Since(c.at) < 15*time.Second
	case idevIsPath(path):
		idevMu.Lock()
		c, ok := idevListCache[path]
		idevMu.Unlock()
		return ok && time.Since(c.at) < 15*time.Second
	case mtpIsPath(path):
		if _, id := aggType(path); id != "" {
			return true // steht im Verzeichnis oder wird mit eigenem Fenster eingelesen
		}
		_, ok := phoneList(path)
		return ok || mtpCached(path)
	}
	return true // kein Gerät: kein Splash
}

func isDevicePath(p string) bool { return adbIsPath(p) || mtpIsPath(p) || idevIsPath(p) }

// deviceListing liest den aktuellen Inhalt eines Geräteordners (ohne Sammel-
// ordner – die sind abgeleitet).
func deviceListing(path string) ([]mtpEntry, error) {
	switch {
	case adbIsPath(path):
		if _, id := adbAggType(path); id != "" {
			return nil, errCancelled
		}
		return adbListReal(path)
	case idevIsPath(path):
		return idevListReal(path)
	case mtpIsPath(path):
		return mtpListBack(path)
	}
	return nil, errCancelled
}

// deviceInvalidate wirft den Cache-Eintrag eines Geräteordners weg.
func deviceInvalidate(path string) {
	switch {
	case adbIsPath(path):
		adbInvalidate(path)
	case idevIsPath(path):
		idevInvalidate(path)
	case mtpIsPath(path):
		mtpInvalidate(path)
	}
	devSizeMu.Lock()
	delete(devSizeCache, path)
	devSizeMu.Unlock()
}

// deviceSig: kompakte Signatur eines Listings (Name|Größe|Zeit), um Änderungen
// zu erkennen, ohne neu zu zeichnen, wenn nichts anders ist.
func deviceSig(l []mtpEntry) string {
	var b strings.Builder
	for _, e := range l {
		fmt.Fprintf(&b, "%s|%d|%d;", e.name, e.size, e.mtime.Unix())
	}
	return b.String()
}
