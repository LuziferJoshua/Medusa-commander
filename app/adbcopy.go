package app

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	gopath "path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// maybeDeviceCopy fängt das Kopieren ab, wenn Quelle oder Ziel ein Gerät ist.
// ADB: ganze Ordner rekursiv und zuverlässig (adb pull/push). MTP: folgt später.
func (a *app) maybeDeviceCopy(src []source, target string, move bool) bool {
	if len(src) == 0 {
		return false
	}
	if isDevicePath(src[0].path) || isDevicePath(target) {
		if isVirtual(target) {
			a.message("Kopieren", "Das Ziel ist eine Sammelansicht und kein echter Ordner am Handy.\nBitte in der anderen Spalte einen echten Ordner öffnen.")
			return true
		}
		if src = realSources(src); len(src) == 0 {
			a.message("Kopieren", "Sammelansichten (★) sind keine echten Ordner und werden nicht kopiert.\nBitte mit Enter öffnen und dort die Dateien markieren.")
			return true
		}
	}
	srcAdb, dstAdb := adbIsPath(src[0].path), adbIsPath(target)
	srcMtp, dstMtp := mtpIsPath(src[0].path), mtpIsPath(target)
	srcIdev, dstIdev := idevIsPath(src[0].path), idevIsPath(target)
	switch {
	case isDisc(target):
		a.message("Image", "In ein Image kann nicht kopiert werden.\nBitte in der anderen Spalte einen Ordner auf dem PC öffnen.")
	case lxIs(target) && (srcAdb || srcMtp || srcIdev || inImage(src[0].path)):
		a.message("Linux-Partition", "Direkt vom Handy oder aus einem Image geht das noch nicht.\nBitte erst auf den PC kopieren und von dort mit F5 auf die Linux-Partition.")
	case inDisc(src[0].path) && (dstAdb || dstMtp || dstIdev):
		a.message("Kopieren", "Direkt auf ein Handy geht das nicht.\nBitte erst auf den PC kopieren.")
	case inImage(src[0].path):
		a.discPull(src, target, move)
	case lxIs(target), lxIs(src[0].path):
		return false // geht über das normale Kopieren
	case (srcAdb || srcMtp || srcIdev) && (dstAdb || dstMtp || dstIdev):
		a.message("Gerät", "Gerät-zu-Gerät direkt geht nicht. Bitte zuerst auf den PC sichern.")
	case srcAdb:
		a.adbPull(src, target)
	case dstAdb:
		a.adbPush(src, target)
	case srcMtp:
		a.mtpPull(src, target)
	case dstMtp:
		a.mtpPush(src, target)
	case srcIdev:
		a.idevPull(src, target)
	case dstIdev:
		a.message("Apple", "Aufs iPhone/iPad schreiben geht über AFC nur sehr eingeschränkt –\nkommt in einer späteren Stufe (iPod-Medien laden ist separat geplant).")
	default:
		return false
	}
	return true
}

// adbPull sichert Dateien/Ordner vom Gerät auf den PC (rekursiv).
func (a *app) adbPull(src []source, target string) {
	serial := adbSerial(src[0].path)
	dst := a.abs(target)
	if !a.cfg.AutoCopy {
		in, ok := a.input("Sichern vom Gerät (ADB)", fmt.Sprintf("%d Einträge sichern nach:", len(src)), dst)
		if !ok {
			return
		}
		dst = a.abs(in)
	}
	if !a.phoneTo(dst) {
		return
	}
	jobs := make([]adbJob, 0, len(src))
	for _, x := range src {
		rem := adbUnixPath(x.path)
		jobs = append(jobs, adbJob{remote: rem, local: filepath.Join(dst, adbLocalName(rem)), dst: dst})
	}
	a.adbCopy("Sichern vom Gerät (USB-Debugging)", serial, len(src) == 1 && adbIsStorageRoot(src[0].path), jobs)
}

// adbPush überträgt Dateien/Ordner vom PC aufs Gerät (rekursiv).
func (a *app) adbPush(src []source, target string) {
	serial := adbSerial(target)
	rem := adbUnixPath(target)
	if !a.cfg.AutoCopy {
		if a.choose("Aufs Gerät übertragen (ADB)", fmt.Sprintf("%d Einträge nach %s übertragen?", len(src), rem), false, "Übertragen", "Abbrechen") != 0 {
			return
		}
	}
	adbCopying.Store(true)
	defer adbCopying.Store(false)
	defer a.powerCopy(sourcePaths(src), nil)()
	err := a.busyWarn("Aufs Gerät übertragen (ADB) ...", "⚠ Gerät jetzt NICHT im Explorer oder anderswo öffnen!", func(stop func() bool, show func(string)) error {
		adbRun("-s", serial, "shell", "mkdir", "-p", shq(rem)) // Zielordner anlegen
		for i, s := range src {
			if stop() {
				return errCancelled
			}
			show(fmt.Sprintf("%d/%d  %s", i+1, len(src), gopath.Base(strings.ReplaceAll(s.path, "\\", "/"))))
			if e := a.adbStream(stop, show, "-s", serial, "push", s.path, rem); e != nil {
				return fmt.Errorf("adb push: %w", e)
			}
		}
		return nil
	})
	mtpInvalidate(target)
	adbInvalidate(target)
	adbTreeDrop()
	a.reload()
	a.fault(err)
}

func (a *app) adbStream(stop func() bool, show func(string), args ...string) error {
	return a.streamCmd(stop, show, adbBin(), args...)
}

// streamCmd startet ein Kommando, zeigt dessen Ausgabe (Fortschritt) laufend an
// und bricht bei stop() ab.
func (a *app) streamCmd(stop func() bool, show func(string), name string, args ...string) error {
	return a.streamCmdPid(stop, show, nil, name, args...)
}

// streamCmdPid meldet zusätzlich die Prozessnummer (onStart), sobald er läuft.
func (a *app) streamCmdPid(stop func() bool, show func(string), onStart func(pid int), name string, args ...string) error {
	if name == psExe() { // alle Handy-Skripte laufen hier durch
		mtpDrain()
	}
	return a.streamHeld(stop, show, onStart, name, args...)
}

// streamHeld wartet nicht auf laufende Handy-Abfragen: für den, der mtpMu selbst hält.
func (a *app) streamHeld(stop func() bool, show func(string), onStart func(pid int), name string, args ...string) error {
	if name == psExe() {
		var tidy func()
		args, tidy = psShort(args)
		defer tidy()
	}
	cmd := exec.Command(name, args...)
	hideCmd(cmd)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return err
	}
	if name == psExe() {
		bindProc(cmd.Process.Pid)
	}
	if name == adbBin() {
		over := make(chan struct{})
		defer close(over)
		go adbWatch(over)
	}
	if onStart != nil {
		onStart(cmd.Process.Pid)
	}
	done := make(chan struct{})
	if name == psExe() {
		go hideCopyWindows(cmd.Process.Pid, done)
	}
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				if stop() && cmd.Process != nil {
					cmd.Process.Kill()
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}()
	scan := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" {
				show(strings.TrimSpace(line)) // Rohzeile; Anzeige kürzt selbst
			}
		}
	}
	outDone := make(chan struct{})
	go func() { scan(stdout); close(outDone) }()
	scan(stderr)
	<-outDone // erst alle Zeilen lesen, dann warten (sonst gehen die letzten verloren)
	err := cmd.Wait()
	close(done)
	if stop() {
		return errCancelled
	}
	return err
}

func adbInvalidate(path string) {
	adbMu.Lock()
	delete(adbListCache, path)
	adbMu.Unlock()
}

// safeName macht aus einem Namen vom Handy einen, mit dem Windows umgehen kann.
// Punkt oder Leerzeichen am Ende und Namen wie AUX lassen sich zwar anlegen, aber
// Explorer und Papierkorb finden solche Dateien dann nicht mehr.
func safeName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`\/:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s))
	if t := strings.TrimRight(s, ". "); t != s || s == "" {
		s = t + "_"
	}
	base, _, _ := strings.Cut(s, ".")
	if winDevice[strings.ToUpper(strings.TrimSpace(base))] {
		s = "_" + s
	}
	return s
}

// safeFile: wie safeName, aber eine Datei mit Punkt am Ende bekommt „.dat“ dran.
func safeFile(s string) string {
	if t := strings.TrimSpace(s); strings.HasSuffix(t, ".") {
		if t = strings.TrimRight(t, ". "); t != "" {
			return safeName(t + ".dat")
		}
	}
	return safeName(s)
}

var winDevice = setOf("CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9")

// backupDevice sichert das ganze Gerät der aktiven Spalte mit einem Befehl.
func (a *app) backupDevice() {
	p := a.p[a.act]
	switch {
	case adbIsPath(p.path):
		a.backupAdb(adbSerial(p.path), a.p[1-a.act].path)
	case mtpIsPath(p.path):
		a.backupMtp(mtpDeviceName(p.path), a.p[1-a.act].path)
	case idevIsPath(p.path):
		a.idevBackup(idevUDID(p.path), a.p[1-a.act].path)
	default:
		a.message("Gerät komplett sichern", "Bitte zuerst in einer Spalte ein Gerät (ADB, MTP oder Apple) öffnen.")
	}
}

func (a *app) backupAdb(serial, target string) {
	base := a.abs(target)
	in, ok := a.input("Gerät komplett sichern (ADB)", "Alles sichern nach:", base)
	if !ok {
		return
	}
	base = a.abs(in)
	dst, _, ok := a.archiveTarget(adbModel(serial), base)
	if !ok {
		return
	}
	a.backupAdbRun(serial, dst)
}

func (a *app) backupAdbRun(serial, dst string) {
	storages := adbStorages(serial)
	if len(storages) == 0 {
		storages = []adbStorage{{"Interner Speicher", "/sdcard"}}
	}
	jobs := make([]adbJob, 0, len(storages))
	for _, st := range storages {
		jobs = append(jobs, adbJob{remote: st.path, local: filepath.Join(dst, safeFile(st.name)), dst: dst})
	}
	a.adbCopy("Komplett-Sicherung (USB-Debugging)", serial, true, jobs)
}

func (a *app) backupMtp(dev, target string) {
	base := a.abs(target)
	in, ok := a.input("Gerät komplett sichern (MTP)", "Alles sichern nach:", base)
	if !ok {
		return
	}
	base = a.abs(in)
	dst, _, ok := a.archiveTarget(dev, base)
	if !ok {
		return
	}
	a.backupMtpRun(dev, dst)
}

func (a *app) backupMtpRun(dev, dst string) {
	storages, err := mtpList(mtpPrefix + dev)
	if err != nil {
		a.fault(err)
		return
	}
	var jobs []mtpJob
	var src []source
	for _, st := range storages {
		if !st.dir {
			continue
		}
		sub := filepath.Join(dst, safeName(st.name))
		if e := os.MkdirAll(lp(sub), 0o777); e != nil {
			a.fault(e)
			return
		}
		src = append(src, source{path: mtpPrefix + dev + `\` + st.name})
		jobs = append(jobs, mtpItemJob(dst, mtpPrefix+dev+`\`+st.name, sub, "", ""))
	}
	a.mtpCopyJobs("Komplett-Sicherung (MTP)", dev, src, true, jobs)
}

// isVirtual: Der Pfad führt über eine Sammelansicht („★ Alle Videos“ usw.). Die
// gibt es am Handy nicht, sie zeigt nur Dateien aus anderen Ordnern.
func isVirtual(path string) bool {
	return isDevicePath(path) && slices.ContainsFunc(strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }),
		func(s string) bool { return aggIDof(s) != "" || strings.HasPrefix(s, "★ GANZES MEDIUM") })
}

// realSources lässt Sammelansichten weg und alles, was ein anderer Eintrag schon
// enthält: Jede Datei darf nur einmal in Auftrag gehen.
func realSources(src []source) (out []source) {
	key := func(p string) string { return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/") + "/" }
	for i, s := range src {
		dup := isVirtual(s.path)
		for j, o := range src {
			k, ok := key(s.path), key(o.path)
			if i != j && !isVirtual(o.path) && (k == ok && j < i || k != ok && strings.HasPrefix(k, ok)) {
				dup = true
			}
		}
		if !dup {
			out = append(out, s)
		}
	}
	return out
}
