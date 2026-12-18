//go:build !windows

package wg

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	quickToolName = "wg-quick"
	wgToolName    = "wg"
)

var installHint = "Linux: apt/dnf install wireguard-tools；macOS: brew install wireguard-tools"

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

// childEnv 在 macOS 上把 Homebrew 目录放到 PATH 前面：wg-quick 需要 bash ≥ 4。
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

func prepareCmd(*exec.Cmd) {}

// realName macOS 上 wg-quick 使用 utunN，真实名称记录在 /var/run/wireguard/<iface>.name。
func (m *Manager) realName(iface string) string {
	if runtime.GOOS == "darwin" {
		if b, err := os.ReadFile("/var/run/wireguard/" + iface + ".name"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return iface
}

// Up 使用 wg-quick 启动接口（配置文件名即接口名）。
func (m *Manager) Up(iface, confPath string) error {
	if m.IsUp(iface) {
		_, _ = run(m.QuickTool(), "down", confPath)
	}
	_, err := run(m.QuickTool(), "up", confPath)
	return err
}

// Down 使用 wg-quick 关闭接口。
func (m *Manager) Down(iface, confPath string) error {
	if !m.IsUp(iface) {
		return nil
	}
	_, err := run(m.QuickTool(), "down", confPath)
	return err
}

// IsAdmin 是否以 root 运行。
func IsAdmin() bool { return os.Geteuid() == 0 }
