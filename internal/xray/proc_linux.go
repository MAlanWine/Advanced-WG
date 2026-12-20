//go:build linux

package xray

import (
	"os/exec"
	"syscall"
)

// Run xray in its own process group, and have the kernel kill it if this
// process dies (Pdeathsig), so a crashed service never leaves xray behind.
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

func postStart(*exec.Cmd) {}
