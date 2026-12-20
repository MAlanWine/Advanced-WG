//go:build windows

package upgrade

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// SpawnHelper starts the helper detached from the service: no console, a
// new process group and, if the service itself runs inside a job object,
// outside that job. The helper is never assigned to the kill-on-close job of
// the xray children (that happens explicitly per xray process). If breaking
// away is refused, it starts inside the job only when that job does not
// kill it with the service (see CheckDetachable).
func SpawnHelper(argv []string) error {
	start := func(flags uint32) error {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	base := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	err := start(base | windows.CREATE_BREAKAWAY_FROM_JOB)
	if err == nil {
		return nil
	}
	if derr := CheckDetachable(); derr != nil {
		return derr
	}
	return start(base)
}
