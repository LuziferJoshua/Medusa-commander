package app

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procJob beendet alle zugeordneten Kopierprozesse, sobald Medusa endet, auch
// bei einem Absturz oder über den Taskmanager. Sonst kopierte Windows unsichtbar
// weiter, und die nächste Kopie liefe gleichzeitig dazu.
var procJob = sync.OnceValues(func() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var in windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	in.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&in)), uint32(unsafe.Sizeof(in)))
	return h, err
})

func bindProc(pid int) {
	job, err := procJob()
	if err == nil {
		var p windows.Handle
		if p, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
			err = windows.AssignProcessToJobObject(job, p)
			windows.CloseHandle(p)
		}
	}
	if err != nil {
		devLog("Kopierprozess nicht an Medusa gebunden: %v", err)
	}
}
