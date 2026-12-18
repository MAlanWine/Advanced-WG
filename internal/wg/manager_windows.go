//go:build windows

package wg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"advancedwg/internal/i18n"
)

const (
	quickToolName = "wireguard.exe"
	wgToolName    = "wg.exe"
)

func installHint() string {
	return i18n.T("install WireGuard for Windows from https://www.wireguard.com/install/",
		"从 https://www.wireguard.com/install/ 安装 WireGuard for Windows")
}

func lookup(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, base := range []string{os.Getenv("ProgramFiles"), `C:\Program Files`} {
		if base == "" {
			continue
		}
		p := filepath.Join(base, "WireGuard", name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return name
}

func childEnv() []string { return os.Environ() }

func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func (m *Manager) realName(iface string) string { return iface }

func (m *Manager) waitState(iface string, up bool, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if m.IsUp(iface) == up {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return m.IsUp(iface) == up
}

// Up installs and starts a tunnel service via `wireguard.exe /installtunnelservice`.
// The tunnel name is taken from the config file name (<iface>.conf).
func (m *Manager) Up(iface, confPath string) error {
	abs, err := filepath.Abs(confPath)
	if err != nil {
		return err
	}
	// Remove a leftover tunnel service of the same name first.
	_, _ = run(m.QuickTool(), "/uninstalltunnelservice", iface)
	m.waitState(iface, false, 5*time.Second)

	var lastErr error
	for i := 0; i < 3; i++ {
		if _, lastErr = run(m.QuickTool(), "/installtunnelservice", abs); lastErr == nil {
			break
		}
		time.Sleep(time.Second) // the old service may still be "marked for deletion"
	}
	if lastErr != nil {
		return lastErr
	}
	if !m.waitState(iface, true, 10*time.Second) {
		return fmt.Errorf(i18n.T("tunnel service installed, but interface %s was not ready within 10s",
			"隧道服务已安装，但接口 %s 未在 10 秒内就绪"), iface)
	}
	return nil
}

// Down uninstalls the tunnel service.
func (m *Manager) Down(iface, confPath string) error {
	_, err := run(m.QuickTool(), "/uninstalltunnelservice", iface)
	if m.waitState(iface, false, 5*time.Second) {
		return nil
	}
	return err
}

// IsAdmin reports whether the process is elevated.
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
