//go:build windows

package core

import (
	"golang.org/x/sys/windows"
)

func openQuery(pid int) (windows.Handle, error) {
	return windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
}

// procStartTime is the process creation time (FILETIME, 100ns units).
func procStartTime(pid int) int64 {
	h, err := openQuery(pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c, x, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &x, &k, &u); err != nil {
		return 0
	}
	return c.Nanoseconds()
}

// verifyProcess checks the executable path and the creation time. (Reading
// another process's command line needs undocumented APIs; executable plus
// creation time already identifies the process unambiguously.)
func verifyProcess(rec pidRecord) bool {
	h, err := openQuery(rec.PID)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false
	}
	if !samePath(windows.UTF16ToString(buf[:n]), rec.Exe) {
		return false
	}
	return rec.Started == 0 || procStartTime(rec.PID) == rec.Started
}

func processAlive(pid int) bool {
	h, err := openQuery(pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}
