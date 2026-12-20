//go:build !windows

package upgrade

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// SpawnHelper starts the helper detached from the service (see HelperArgv).
// With systemd-run it waits until the transient unit was started.
func SpawnHelper(argv []string) error {
	if filepath.Base(argv[0]) == "systemd-run" {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemd-run: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap it if it ends while the service still runs
	return nil
}
