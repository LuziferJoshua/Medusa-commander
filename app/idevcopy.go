package app

import (
	"fmt"
	"os"
	gopath "path"
	"path/filepath"
)

// a.idevPull sichert Apple-Medien (AFC) auf den PC. afcclient lädt Ordner
// rekursiv; bei einem Build ohne Rekursion wird hier später ein Walk ergänzt.
func (a *app) idevPull(src []source, target string) {
	udid := idevUDID(src[0].path)
	dst := a.abs(target)
	if !a.cfg.AutoCopy {
		if in, ok := a.input("Sichern vom iPhone/iPad (Apple)", fmt.Sprintf("%d Einträge sichern nach:", len(src)), dst); ok {
			dst = a.abs(in)
		} else {
			return
		}
	}
	rest := a.awakeCopying(dst)
	power := a.powerCopy(nil, []string{dst})
	err := a.busyWarn("Sichern vom Apple-Gerät ...", "⚠ Gerät jetzt NICHT im Explorer oder anderswo öffnen!", func(stop func() bool, show func(string)) error {
		if e := os.MkdirAll(lp(dst), 0o777); e != nil {
			return e
		}
		for i, s := range src {
			if stop() {
				return errCancelled
			}
			afc := idevAfcPath(s.path)
			show(fmt.Sprintf("%d/%d  %s", i+1, len(src), gopath.Base(afc)))
			local := filepath.Join(dst, gopath.Base(afc))
			if e := a.streamCmd(stop, show, idevExe("afcclient"), "-u", udid, "get", afc, local); e != nil {
				return fmt.Errorf("afcclient get %s: %w", afc, e)
			}
		}
		return nil
	})
	rest()
	power()
	a.reload()
	a.fault(err)
}

// a.idevBackup zieht ein komplettes Geräte-Backup (idevicebackup2, iTunes-Format).
func (a *app) idevBackup(udid, target string) {
	dst := a.abs(target)
	in, ok := a.input("iPhone/iPad komplett sichern", "Komplett-Backup (idevicebackup2) nach:", dst)
	if !ok {
		return
	}
	dst = a.abs(in)
	defer a.awakeCopying(dst)()
	defer a.powerCopy(nil, []string{dst})()
	err := a.busyWarn("Komplett-Backup (Apple) ...", "⚠ Gerät jetzt NICHT im Explorer oder anderswo öffnen!", func(stop func() bool, show func(string)) error {
		if e := os.MkdirAll(lp(dst), 0o777); e != nil {
			return e
		}
		show("Backup läuft (das kann dauern) ...")
		return a.streamCmd(stop, show, idevExe("idevicebackup2"), "-u", udid, "backup", "--full", dst)
	})
	a.reload()
	a.fault(err)
}
