//go:build !windows

package xray

import (
	"os/exec"
	"syscall"
)

// Run xray in its own process group so terminal signals don't hit it directly.
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
