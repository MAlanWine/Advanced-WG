//go:build windows

package upgrade

import (
	"io/fs"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// CheckFileTrust is the owner/mode check of the new binary. Windows: none
// (best effort): only elevated Administrators and SYSTEM can request an
// upgrade, see ipc's peer check.
func CheckFileTrust(fs.FileInfo) error { return nil }

// CheckDirTrust: Windows: none (Program Files is writable by Administrators only).
func CheckDirTrust(string) error { return nil }

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// jobKillsHelper reports whether a job with these limit flags would take
// the helper down with the service: it kills its processes when it closes
// and does not let children break away.
func jobKillsHelper(flags uint32) bool {
	return flags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0 &&
		flags&(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK) == 0
}

// currentJobFlags returns the limit flags of the job this process is in
// (inJob false if it is in none).
func currentJobFlags() (flags uint32, inJob bool, err error) {
	var in int32
	if r, _, e := procIsProcessInJob.Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&in))); r == 0 {
		return 0, false, e
	}
	if in == 0 {
		return 0, false, nil
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return 0, true, err
	}
	return info.BasicLimitInformation.LimitFlags, true, nil
}

// CheckDetachable refuses an upgrade when the service runs inside a job
// object that would kill the helper together with the service (kill on
// close, no breakaway allowed): the service would stop and nothing would
// start it again.
func CheckDetachable() error {
	flags, inJob, err := currentJobFlags()
	if err != nil {
		return ctl.Errorf(ctl.CodeGeneral, i18n.T("cannot inspect the job object of the service: %v", "无法检查服务所在的作业对象：%v"), err)
	}
	if inJob && jobKillsHelper(flags) {
		return ctl.New(ctl.CodeUsage, i18n.T(
			"the service runs inside a job object that kills all its processes when the service stops and allows no breakaway, so the upgrade helper would not survive the restart: stop the service and replace the binary by hand",
			"服务运行在一个作业对象中：服务停止时会结束其中所有进程且不允许脱离，升级辅助进程无法在重启后存活：请停止服务后手动替换程序"))
	}
	return nil
}
