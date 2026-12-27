//go:build !windows

package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// mtpDevicesReal: nur für Tests, aus der nachgebauten USB-Liste.
func mtpDevicesReal() (out []driveInfo) {
	if fakeMtp() != "" {
		l, _ := mtpSeenNow()
		mtpRemember(l)
		for _, d := range l {
			st, _ := mtpListReal(mtpPrefix + d.name)
			for _, s := range st {
				out = append(out, driveInfo{root: mtpPrefix + d.name + `\` + s.name, label: d.name + " · " + s.name, kind: "MTP"})
			}
		}
		return out
	}
	for _, n := range usbNodes() {
		if n.mtp && n.problem == 0 {
			out = append(out, driveInfo{root: mtpPrefix + n.name, label: n.name, kind: "MTP"})
		}
	}
	return out
}

// fakeMtp: Ordner, dessen Unterordner für die Tests angesteckte Handys sind.
func fakeMtp() string { return os.Getenv("MEDUSA_FAKEMTP") }

func init() { // nur für Tests: kürzere Wartezeit
	if n, _ := strconv.Atoi(os.Getenv("MEDUSA_FAKEBACK")); n > 0 {
		mtpBackWait = time.Duration(n) * time.Second
	}
}

func fakeHook(what string) error { return exec.Command(os.Getenv("MEDUSA_FAKEHOOK"), what).Run() }

func mtpSeenNow() (out []mtpSeen, err error) {
	l, _ := os.ReadDir(fakeMtp())
	for _, e := range l {
		out = append(out, mtpSeen{e.Name(), `::{20D}\\\?\usb#vid_2717&pid_ff40#abc123#{6ac}`})
	}
	return out, nil
}

func mtpListReal(path string) (out []mtpEntry, err error) {
	if fakeMtp() == "" {
		return nil, errors.New("MTP nur unter Windows")
	}
	l, _ := os.ReadDir(filepath.Join(append([]string{fakeMtp(), mtpNow(mtpDeviceName(path))}, mtpSegments(path)...)...))
	for _, e := range l {
		m := mtpEntry{name: e.Name(), dir: e.IsDir()}
		if in, err := e.Info(); err == nil && !m.dir {
			m.size = in.Size()
		}
		out = append(out, m)
	}
	return out, nil
}
func mtpListQuick(path string) ([]mtpEntry, error)  { return mtpListReal(path) }
func mtpInvalidate(path string)                     {}
func mtpForget(dev string)                          {}
func usbRescan()                                    {}
func mtpSpaceReal(path string) (int64, int64, bool) { return 0, 0, false }
func usbLinkOf(dev string) usbLink                  { return usbLinkName(2, 2) }
func usbConnOf(id string) usbLink {
	if id == "" {
		return usbLink{}
	}
	return usbLinkName(2, 2)
}
func procWritten(pid int) (n int64) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
	for _, l := range strings.Split(string(b), "\n") {
		fmt.Sscanf(l, "wchar: %d", &n)
	}
	return n
}

func usbReenumerate(deviceName string) error {
	if fakeMtp() != "" {
		return fakeHook("reset")
	}
	return errors.New("nur unter Windows")
}

func mtpCached(string) bool { return true }

func mtpListBack(path string) ([]mtpEntry, error) { return mtpListReal(path) }

func mtpEnumNow() (int, error) { return len(mtpDevices()), nil }

func usbOffNoted() string { return "" }

// usbNodes: nur für Tests, Zeilen „Kennung|Klasse|Name|Problem“ aus einer Datei.
func adbNodes() []usbNode { return nil } // unter Linux adb immer fragen

func usbNodes() (out []usbNode) {
	b, _ := os.ReadFile(os.Getenv("MEDUSA_FAKEUSB"))
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if f := strings.Split(l, "|"); len(f) == 4 {
			n := usbNode{id: f[0], class: f[1], name: f[2], mtp: usbIsMtp(f[1], nil)}
			fmt.Sscan(f[3], &n.problem)
			out = append(out, n)
		}
	}
	return out
}

func usbEnable(id string) error {
	p := os.Getenv("MEDUSA_FAKEUSB")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "|22", "|0")), 0o644)
}

func usbBounce(id string) error {
	if fakeMtp() != "" {
		return fakeHook("neustart")
	}
	return usbEnable(id)
}

func usbReinstall(id string) error {
	if fakeMtp() != "" {
		return fakeHook("treiber")
	}
	// Test: Code 10 verschwindet nur durch neues Einrichten
	p := os.Getenv("MEDUSA_FAKEUSB")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	time.Sleep(4 * time.Second)
	return os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "|10", "|0")), 0o644)
}

func adbCrashLog() {}

func adbBoost() {}

func adbWatch(<-chan struct{}) {}

// Nachbau der Windows-Fehlermeldung für Tests: Die Datei ist die Meldung.
func copyDialog(pid int) (h uintptr, text string) {
	b, err := os.ReadFile(os.Getenv("MEDUSA_FAKEDLG"))
	if err != nil {
		return 0, ""
	}
	return 1, strings.TrimSpace(string(b))
}

func hideCopyWindows(int, <-chan struct{}) {}

func closeDialog(uintptr) { os.Remove(os.Getenv("MEDUSA_FAKEDLG")) }
