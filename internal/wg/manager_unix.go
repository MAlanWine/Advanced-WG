//go:build !windows

package wg

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const (
	quickToolName = "wg-quick"
	wgToolName    = "wg"
)

func installHint() string {
	return "Linux: apt/dnf install wireguard-tools; macOS: brew install wireguard-tools"
}

var extraDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/usr/sbin", "/sbin", "/bin"}

func lookup(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range extraDirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return name
}

// childEnv puts Homebrew directories first in PATH on macOS: wg-quick needs bash >= 4.
func childEnv() []string {
	env := os.Environ()
	if runtime.GOOS != "darwin" {
		return env
	}
	for i, e := range env {
		if strings.HasPrefix(e, "PATH=") {
			env[i] = "PATH=/opt/homebrew/bin:/usr/local/bin:" + strings.TrimPrefix(e, "PATH=")
			return env
		}
	}
	return append(env, "PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin")
}

// prepareCmd: on macOS the tools (and the wireguard-go that wg-quick starts,
// which daemonizes and keeps the process group) run in their own process
// group. launchd kills the job's process group when the service exits; this
// way the interfaces survive the service process, so that an upgrade can
// hand them over to the new one (a normal stop brings them down itself).
func prepareCmd(cmd *exec.Cmd) {
	if runtime.GOOS == "darwin" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
}

// realName: on macOS wg-quick uses utunN; the real name is in /var/run/wireguard/<iface>.name.
func (m *Manager) realName(iface string) string {
	if runtime.GOOS == "darwin" {
		if b, err := os.ReadFile("/var/run/wireguard/" + iface + ".name"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return iface
}

// Up brings the interface up with wg-quick (the config file name is the interface name).
func (m *Manager) Up(iface, confPath string) error {
	if m.IsUp(iface) {
		_, _ = run(m.QuickTool(), "down", confPath)
	}
	_, err := run(m.QuickTool(), "up", confPath)
	return err
}

// Down brings the interface down with wg-quick.
func (m *Manager) Down(iface, confPath string) error {
	if !m.IsUp(iface) {
		return nil
	}
	_, err := run(m.QuickTool(), "down", confPath)
	return err
}

// IsAdmin reports whether the process runs as root.
func IsAdmin() bool { return os.Geteuid() == 0 }
