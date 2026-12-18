//go:build !windows

package xray

import (
	"os/exec"
	"syscall"
)

// 放到独立进程组，避免终端信号直接影响 xray。
func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
