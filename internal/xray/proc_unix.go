//go:build !windows && !linux

package xray

import (
	"os/exec"
	"syscall"
)

// Run xray in its own process group so terminal signals don't hit it directly.
// macOS has no parent-death signal: orphans left by a crash are found through
// the PID files and cleaned up when the service starts again.
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func postStart(*exec.Cmd) {}
