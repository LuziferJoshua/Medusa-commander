//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	netapi            = windows.NewLazySystemDLL("netapi32.dll")
	pNetShareEnum     = netapi.NewProc("NetShareEnum")
	pNetApiBufferFree = netapi.NewProc("NetApiBufferFree")
	pWNetCancel       = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetCancelConnection2W")
)

// netShares listet die Ordnerfreigaben eines Computers.
func netShares(host string) ([]netShare, error) {
	srv, err := windows.UTF16PtrFromString(`\\` + host)
	if err != nil {
		return nil, err
	}
	type info1 struct {
		name   *uint16
		typ    uint32
		remark *uint16
	}
	var buf *info1
	var read, total, resume uint32
	r, _, _ := pNetShareEnum.Call(uintptr(unsafe.Pointer(srv)), 1, uintptr(unsafe.Pointer(&buf)), 0xffffffff,
		uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&resume)))
	if buf != nil {
		defer pNetApiBufferFree.Call(uintptr(unsafe.Pointer(buf)))
	}
	if r != 0 {
		return nil, netErr(syscall.Errno(r), host)
	}
	var out, admin []netShare
	for _, s := range unsafe.Slice(buf, read) {
		n := windows.UTF16PtrToString(s.name)
		if s.typ&0xff != 0 { // nur Ordner (keine Drucker, kein IPC$)
			continue
		}
		if strings.HasSuffix(n, "$") { // C$, D$: ganze Laufwerke, nur mit Adminkonto
			if len(n) == 2 {
				admin = append(admin, netShare{n, "ganzes Laufwerk " + n[:1] + ": (nur mit Administratorkonto)"})
			}
			continue
		}
		out = append(out, netShare{n, windows.UTF16PtrToString(s.remark)})
	}
	return append(out, admin...), nil
}

// netTry: lässt sich die Freigabe öffnen?
func netTry(path string) error {
	_, err := os.ReadDir(lp(path + `\`))
	var no syscall.Errno
	if errors.As(err, &no) {
		return netErr(no, path)
	}
	return err
}

// netConnect meldet an einer Freigabe an.
func netConnect(path, user, pass string) error {
	type netResource struct {
		scope, typ, display, usage       uint32
		local, remote, comment, provider *uint16
	}
	rem, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	u, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return err
	}
	pw, err := windows.UTF16PtrFromString(pass)
	if err != nil {
		return err
	}
	nr := netResource{remote: rem}
	call := func() syscall.Errno {
		r, _, _ := pWNetAddConnection.Call(uintptr(unsafe.Pointer(&nr)), uintptr(unsafe.Pointer(pw)), uintptr(unsafe.Pointer(u)), 4) // nur für diese Sitzung
		return syscall.Errno(r)
	}
	e := call()
	if e == 1219 { // schon mit anderem Namen verbunden: alte Anmeldung lösen
		host := strings.SplitN(strings.TrimPrefix(path, `\\`), `\`, 2)[0]
		for _, s := range []string{path, `\\` + host + `\IPC$`, `\\` + host} {
			p, _ := windows.UTF16PtrFromString(s)
			pWNetCancel.Call(uintptr(unsafe.Pointer(p)), 0, 1)
		}
		e = call()
	}
	if e == 0 {
		return nil
	}
	if err := netErr(e, path); !errors.Is(err, errNetLogin) {
		return err
	}
	return errors.New("Anmeldung abgelehnt: Benutzername oder Kennwort stimmt nicht,\noder dieses Konto darf hier nicht zugreifen.")
}

func netErr(e syscall.Errno, where string) error {
	switch e {
	case 5, 86, 1326, 1331, 1907, 2202:
		return errNetLogin
	case 1272:
		return errNetLogin // Windows verbietet Gastzugriff ohne Kennwort
	case 1327:
		return errors.New("Dieses Konto hat kein Kennwort. Windows lässt es übers Netzwerk dann nicht zu.\nBitte auf dem anderen Computer ein Kennwort vergeben.")
	case 1219:
		return errors.New("Windows ist mit diesem Computer schon unter einem anderen Namen verbunden.\nBitte die Verbindung im Explorer trennen und noch einmal versuchen.")
	case 384:
		return errors.New("Dieses Gerät spricht nur das alte, unsichere SMB 1. Windows hat das abgeschaltet.")
	case 53, 64, 67, 121, 1231:
		return fmt.Errorf("„%s“ ist nicht erreichbar.", where)
	}
	return fmt.Errorf("%s: %w (%d)", where, e, uint32(e))
}

func simRanges() []netRange { return nil }

func netEnterPath(path string) string { return path + `\` }

// Anmeldungen liegen in der Windows-Anmeldeinformationsverwaltung (verschlüsselt,
// nur für dieses Windows-Konto): Systemsteuerung › Anmeldeinformationsverwaltung ›
// Windows-Anmeldeinformationen › „MedusaCommander/…“.
const credPrefix = "MedusaCommander/"

var (
	pCredWrite     = advapi.NewProc("CredWriteW")
	pCredRead      = advapi.NewProc("CredReadW")
	pCredDelete    = advapi.NewProc("CredDeleteW")
	pCredEnumerate = advapi.NewProc("CredEnumerateW")
	pCredFree      = advapi.NewProc("CredFree")
)

type credential struct {
	flags, typ      uint32
	target, comment *uint16
	written         windows.Filetime
	size            uint32
	blob            *byte
	persist, nattr  uint32
	attr            uintptr
	alias, user     *uint16
}

const credGeneric, credLocalMachine = 1, 2

func credSave(key, user, pass string) error {
	t, err := windows.UTF16PtrFromString(credPrefix + key)
	if err != nil {
		return err
	}
	u, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return err
	}
	c := credential{typ: credGeneric, target: t, user: u, persist: credLocalMachine}
	if b := []byte(pass); len(b) > 0 {
		c.blob, c.size = &b[0], uint32(len(b))
	}
	if r, _, e := pCredWrite.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return e
	}
	return nil
}

func credLoad(key string) (user, pass string, ok bool) {
	t, err := windows.UTF16PtrFromString(credPrefix + key)
	if err != nil {
		return "", "", false
	}
	var c *credential
	if r, _, _ := pCredRead.Call(uintptr(unsafe.Pointer(t)), credGeneric, 0, uintptr(unsafe.Pointer(&c))); r == 0 {
		return "", "", false
	}
	defer pCredFree.Call(uintptr(unsafe.Pointer(c)))
	if c.blob != nil {
		pass = string(unsafe.Slice(c.blob, c.size))
	}
	return windows.UTF16PtrToString(c.user), pass, true
}

func credDelete(key string) {
	if t, err := windows.UTF16PtrFromString(credPrefix + key); err == nil {
		pCredDelete.Call(uintptr(unsafe.Pointer(t)), credGeneric, 0)
	}
}

// PurgeLogins löscht alle gespeicherten Netzwerk-Anmeldungen (Deinstallation).
func PurgeLogins() {
	f, _ := windows.UTF16PtrFromString(credPrefix + "*")
	var n uint32
	var list **credential
	if r, _, _ := pCredEnumerate.Call(uintptr(unsafe.Pointer(f)), 0, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&list))); r == 0 {
		return
	}
	defer pCredFree.Call(uintptr(unsafe.Pointer(list)))
	for _, c := range unsafe.Slice(list, n) {
		pCredDelete.Call(uintptr(unsafe.Pointer(c.target)), credGeneric, 0)
	}
}
