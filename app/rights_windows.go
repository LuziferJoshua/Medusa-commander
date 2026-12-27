//go:build windows

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// enableReadAll schaltet das Sicherungsrecht ein, das Administratoren haben:
// Damit darf Medusa alles lesen, ohne an den Dateien etwas zu ändern.
func enableReadAll() {
	var tok windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok) != nil {
		return
	}
	defer tok.Close()
	name, _ := windows.UTF16PtrFromString("SeBackupPrivilege")
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	if windows.LookupPrivilegeValue(nil, name, &tp.Privileges[0].Luid) != nil {
		return
	}
	tp.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
}

// lacksRead: Fehlt das normale Leserecht (ohne Sicherungsrecht)? Das ist, was
// andere Programme sehen.
func lacksRead(path string) bool {
	p, err := windows.UTF16PtrFromString(lp(path))
	if err != nil {
		return false
	}
	var flags uint32
	if st, e := os.Lstat(lp(path)); e == nil && st.IsDir() {
		// Ordner lassen sich nur mit diesem Merkmal öffnen, dann greift aber auch
		// das Sicherungsrecht – darum hier die Rechte selbst befragen.
		return !effectiveRead(path)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
	if err == nil {
		windows.CloseHandle(h)
		return false
	}
	return err == windows.ERROR_ACCESS_DENIED
}

var (
	advapi             = windows.NewLazySystemDLL("advapi32.dll")
	pAccessCheck       = advapi.NewProc("AccessCheck")
	pMapGenericMask    = advapi.NewProc("MapGenericMask")
	pWNetAddConnection = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetAddConnection2W")
)

// effectiveRead: erlaubt die Rechteliste des Ordners dem Konto das Auflisten?
func effectiveRead(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(lp(path), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err != windows.ERROR_ACCESS_DENIED
	}
	var tok, imp windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &tok) != nil {
		return true
	}
	defer tok.Close()
	if windows.DuplicateTokenEx(tok, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &imp) != nil {
		return true
	}
	defer imp.Close()
	mapping := [4]uint32{windows.FILE_GENERIC_READ, windows.FILE_GENERIC_WRITE, windows.FILE_GENERIC_EXECUTE, 0x1f01ff}
	want := uint32(windows.FILE_LIST_DIRECTORY)
	var privs [256]byte
	privLen := uint32(len(privs))
	var granted, ok uint32
	r, _, _ := pAccessCheck.Call(uintptr(unsafe.Pointer(sd)), uintptr(imp), uintptr(want), uintptr(unsafe.Pointer(&mapping)),
		uintptr(unsafe.Pointer(&privs)), uintptr(unsafe.Pointer(&privLen)), uintptr(unsafe.Pointer(&granted)), uintptr(unsafe.Pointer(&ok)))
	return r == 0 || ok != 0
}

// grantRead trägt das Leserecht für Administratoren und das eigene Konto ein.
// Klappt das nicht direkt, übernimmt Medusa vorher den Besitz der Datei.
func grantRead(path string) error {
	run := func(exe string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", exe), args...)
		hideCmd(c)
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %s", exe, firstLine(strings.TrimSpace(string(out))))
		}
		return nil
	}
	grant := []string{path, "/grant", "*S-1-5-32-544:(RX)"}
	if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
		grant = append(grant, "*"+u.User.Sid.String()+":(RX)")
	}
	if run("icacls.exe", grant...) == nil && !lacksRead(path) {
		return nil
	}
	if err := run("takeown.exe", "/F", path, "/A"); err != nil {
		return err
	}
	if err := run("icacls.exe", grant...); err != nil {
		return err
	}
	if lacksRead(path) {
		return errors.New("Zugriff weiterhin verweigert (evtl. verschlüsselt)")
	}
	return nil
}

// restoreNetDrives: Windows zeigt im Administrator-Modus die verbundenen
// Netzlaufwerke des Benutzers nicht. Sie stehen in der Registry und werden für
// diese Sitzung noch einmal verbunden (die gespeicherten Einstellungen bleiben).
func restoreNetDrives() {
	if !isAdmin() {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, "Network", registry.READ)
	if err != nil {
		return
	}
	defer k.Close()
	letters, _ := k.ReadSubKeyNames(-1)
	for _, l := range letters {
		root, _ := windows.UTF16PtrFromString(l + `:\`)
		if len(l) != 1 || windows.GetDriveType(root) != windows.DRIVE_NO_ROOT_DIR {
			continue
		}
		s, err := registry.OpenKey(k, l, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		remote, _, err := s.GetStringValue("RemotePath")
		s.Close()
		if err != nil || remote == "" {
			continue
		}
		type netResource struct {
			scope, typ, display, usage       uint32
			local, remote, comment, provider *uint16
		}
		nr := netResource{typ: 1} // RESOURCETYPE_DISK
		nr.local, _ = windows.UTF16PtrFromString(l + ":")
		nr.remote, _ = windows.UTF16PtrFromString(remote)
		pWNetAddConnection.Call(uintptr(unsafe.Pointer(&nr)), 0, 0, 4) // CONNECT_TEMPORARY
	}
}

func runProgram(exe, file string) error {
	e, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(`"` + file + `"`)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, e, args, nil, windows.SW_SHOWNORMAL)
}

// IsAdmin/RelaunchAsAdmin: für den Programmstart (Paket main).
func IsAdmin() bool                    { return isAdmin() }
func RelaunchAsAdmin(args string) bool { return relaunchAsAdmin(args) }

// vlcSearch sucht vlc.exe: Registry (64 und 32 Bit), dann die Programm-
// verzeichnisse (Programme, Programme (x86), Benutzerprogramme).
func vlcSearch() string {
	var dirs []string
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			if k, err := registry.OpenKey(root, `SOFTWARE\VideoLAN\VLC`, registry.QUERY_VALUE|view); err == nil {
				if d, _, err := k.GetStringValue("InstallDir"); err == nil && d != "" {
					dirs = append(dirs, d)
				}
				k.Close()
			}
		}
	}
	var progs []string
	for _, env := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if d := os.Getenv(env); d != "" {
			progs = append(progs, d)
		}
	}
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		progs = append(progs, filepath.Join(d, "Programs"))
	}
	return vlcIn(dirs, progs, "vlc.exe")
}

// runAsUser startet ein Programm mit normalen Rechten: Der Explorer läuft ohne
// Adminrechte und öffnet es wie bei einem Doppelklick. Braucht es mehr, fragt
// Windows nach. false = hier nicht möglich (Netzwerk), dann direkt starten.
func runAsUser(path string) bool {
	if !isAdmin() || !isLocalDisk(volumeRoot(path)) {
		return false
	}
	return runProgram(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), path) == nil
}
