package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Schreiben auf Linux-Partitionen (extwrite.go), wie auf ein Laufwerk. Ab Werk aus:
// Erst nach einer ausdrücklichen Rückfrage und nur, bis Medusa beendet wird.

var errLxRO = errors.New("Auf dieser Linux-Partition ist das Schreiben nicht freigegeben")

var lxAllow = map[string]bool{} // lx.mu: hier darf geschrieben werden

func (p *lxPart) id() string {
	if p.fs == nil {
		return ""
	}
	return fmt.Sprintf("%s-%d-%d", p.fs.uuid, p.disk.number, p.no)
}

func (p *lxPart) allowed() bool {
	lx.mu.Lock()
	defer lx.mu.Unlock()
	return lxAllow[p.id()]
}

func (p *lxPart) allow(on bool) {
	lx.mu.Lock()
	defer lx.mu.Unlock()
	lxAllow[p.id()] = on
}

// lxCanWrite: Liegt path auf einer freigegebenen Linux-Partition?
func lxCanWrite(path string) bool {
	p := lxOf(path)
	return p != nil && p.err == nil && p.allowed()
}

// lxUnlock fragt vor dem ersten Schreiben, ob es wirklich sein soll.
func (a *app) lxUnlock(path string) bool {
	const title = "Linux-Partition"
	p, _, err := lxFind(path)
	if err != nil {
		a.message(title, err.Error())
		return false
	}
	if err := p.fs.canWrite(); err != nil {
		a.message(title, "Auf „"+p.name+"“ kann Medusa nicht schreiben:\n"+err.Error()+".\n\nLesen und mit F5 herauskopieren geht weiterhin.")
		return false
	}
	if p.allowed() {
		return true
	}
	if a.choose(title, "Auf die Linux-Partition „"+p.name+"“ ("+p.kind+", "+human(p.size)+") schreiben?\n\n"+
		"⚠ Windows kennt dieses Dateisystem nicht, Medusa schreibt selbst direkt auf die Platte.\n"+
		"Das ist neu. Geht dabei etwas schief, können die Partition und alle Daten darauf\n"+
		"zerstört werden. Bitte nur, wenn du von allem Wichtigen eine Kopie hast.\n\n"+
		"Platte erst abziehen, wenn Medusa fertig ist.\n"+
		"Die Freigabe gilt nur für diese Partition und nur, bis du Medusa beendest.",
		true, "Nein, nur lesen", "Ja, schreiben") != 1 {
		return false
	}
	p.allow(true)
	return true
}

// lxAt sucht zum Schreiben: die Partition, den Ordner und den Namen darin.
func lxAt(path string) (p *lxPart, dir uint32, name string, err error) {
	p, parts, err := lxFind(path)
	if err != nil {
		return nil, 0, "", err
	}
	if !p.allowed() {
		return nil, 0, "", errLxRO
	}
	if len(parts) == 0 {
		return nil, 0, "", errors.New("das geht nicht mit der ganzen Partition")
	}
	in, err := p.fs.find(parts[:len(parts)-1], true)
	if err != nil {
		return nil, 0, "", &fs.PathError{Op: "schreiben", Path: path, Err: err}
	}
	return p, in.no, parts[len(parts)-1], nil
}

// lxEnt sucht einen vorhandenen Eintrag.
func lxEnt(path string) (p *lxPart, dir uint32, x extEnt, err error) {
	p, dir, name, err := lxAt(path)
	if err != nil {
		return nil, 0, x, err
	}
	in, err := p.fs.inode(dir)
	if err != nil {
		return nil, 0, x, err
	}
	x, ok, err := p.fs.dirFind(in, name, false)
	if err == nil && !ok {
		err = &fs.PathError{Op: "suchen", Path: path, Err: fs.ErrNotExist}
	}
	return p, dir, x, err
}

func lxCreate(path string, size int64) (*extFile, error) {
	p, dir, name, err := lxAt(path)
	if err != nil {
		return nil, err
	}
	return p.fs.create(dir, name, size)
}

func lxMkdirAll(path string) error {
	if st, err := rdStat(path); err == nil {
		if !st.IsDir() {
			return &fs.PathError{Op: "anlegen", Path: path, Err: errors.New("dort liegt eine Datei mit diesem Namen")}
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) || lxIsRoot(path) {
		return err
	}
	if err := lxMkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	p, dir, name, err := lxAt(path)
	if err != nil {
		return err
	}
	_, err = p.fs.mkdir(dir, name, time.Now())
	return err
}

func lxRename(from, to string) error {
	p, dir, x, err := lxEnt(from)
	if err != nil {
		return err
	}
	q, dst, name, err := lxAt(to)
	if err != nil {
		return err
	}
	if p.fs != q.fs {
		return errors.New("andere Partition")
	}
	return p.fs.rename(dir, x, dst, name)
}

func lxRemove(path string) error {
	p, dir, x, err := lxEnt(path)
	if err != nil {
		return err
	}
	return p.fs.remove(dir, x)
}

func lxRemoveAll(path string) error {
	p, dir, x, err := lxEnt(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var walk func(dir uint32, x extEnt, path string) error
	walk = func(dir uint32, x extEnt, path string) error {
		in, err := p.fs.inode(x.ino)
		if err != nil {
			return err
		}
		if in.dir() {
			l, err := p.fs.readDir(in)
			if err != nil {
				return err
			}
			for _, y := range slices.Clone(l) {
				if err := walk(x.ino, y, filepath.Join(path, y.name)); err != nil {
					return err
				}
			}
		}
		if err := p.fs.remove(dir, x); err != nil {
			return &fs.PathError{Op: "löschen", Path: path, Err: err}
		}
		return nil
	}
	return walk(dir, x, path)
}

func lxSetTime(path string, t time.Time) error {
	p, in, err := lxInode(path, true)
	if err != nil {
		return err
	}
	if !p.allowed() {
		return errLxRO
	}
	return p.fs.setTime(in.no, t)
}

// lxSync: Danach steht alles auf den Linux-Partitionen, und die Platten sind frei.
func lxSync() error {
	lx.mu.Lock()
	l := slices.Clone(lx.parts)
	lx.mu.Unlock()
	var bad []error
	for _, p := range l {
		if p.fs != nil && p.allowed() && !p.fs.failed() { // was früher scheiterte, steht in lxLost
			if err := p.fs.Sync(); err != nil {
				bad = append(bad, fmt.Errorf("„%s“: %w", p.name, err))
			}
		}
	}
	lxLost.Lock() // auch, was Sync eben selbst dort eingetragen hat
	errs := lxLost.errs
	lxLost.errs = nil
	lxLost.Unlock()
	for _, b := range bad {
		if !slices.ContainsFunc(errs, func(e error) bool { return errors.Is(e, errors.Unwrap(b)) }) {
			errs = append(errs, b)
		}
	}
	return errors.Join(errs...)
}

// lxLost: Was nicht mehr auf die Platte ging, bis es jemand meldet.
var lxLost struct {
	sync.Mutex
	errs []error
}

// lxFailed: Das Schreiben ist gescheitert. Die Platte wird beim nächsten Nachsehen neu
// eingelesen, danach geht es wieder.
func lxFailed(number int, label string, err error, lost bool) {
	if lost {
		lxLost.Lock()
		lxLost.errs = append(lxLost.errs, fmt.Errorf("„%s“: %w", label, err))
		lxLost.Unlock()
	}
	go func() {
		lx.busy.Lock()
		delete(lx.sigs, number)
		lx.busy.Unlock()
	}()
}

// lxBound lässt nichts außerhalb der Partition zu.
type lxBound struct {
	dev       extDev
	off, size int64
}

func (b lxBound) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > b.size {
		return 0, errExtBad
	}
	return b.dev.ReadAt(p, b.off+off)
}

func (b lxBound) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > b.size {
		return 0, errExtBad
	}
	for done := 0; done < len(p); {
		k := min(len(p)-done, lxStep)
		if n, err := b.dev.WriteAt(p[done:done+k], b.off+off+int64(done)); err != nil {
			return done + n, err
		}
		done += k
	}
	return len(p), nil
}
func (b lxBound) Sync() error  { return b.dev.Sync() }
func (b lxBound) Close() error { return b.dev.Close() }

// ---- Ändern, egal wo: auf dem Laufwerk oder auf einer Linux-Partition ----

func fsMkdirAll(path string) error {
	if lxIs(path) {
		return lxMkdirAll(path)
	}
	return os.MkdirAll(lp(path), 0o777)
}

func fsRename(from, to string) error {
	if lxIs(from) != lxIs(to) {
		return errors.New("anderes Laufwerk")
	}
	if lxIs(from) {
		return lxRename(from, to)
	}
	return os.Rename(lp(from), lp(to))
}

func fsRemove(path string) error {
	if lxIs(path) {
		return lxRemove(path)
	}
	return os.Remove(lp(path))
}

func fsRemoveAll(path string) error {
	if lxIs(path) {
		return lxRemoveAll(path)
	}
	return os.RemoveAll(lp(path))
}

func fsChtimes(path string, t time.Time) error {
	if lxIs(path) {
		return lxSetTime(path, t)
	}
	return os.Chtimes(lp(path), time.Time{}, t)
}

// sameVol: Liegen beide auf demselben Laufwerk?
func sameVol(a, b string) bool {
	if lxIs(a) || lxIs(b) {
		return lxIs(a) && lxIs(b) && strings.EqualFold(lxRoot(a), lxRoot(b))
	}
	return strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}
