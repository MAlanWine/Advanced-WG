package wg

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Manager 通过系统安装的 WireGuard 工具管理接口：
//   - Linux/macOS：wg-quick + wg
//   - Windows：wireguard.exe（隧道服务）+ wg.exe
type Manager struct {
	QuickPath string // 为空时自动查找 wg-quick / wireguard.exe
	WGPath    string // 为空时自动查找 wg / wg.exe
}

// PeerStatus wg show dump 中单个 peer 的运行状态。
type PeerStatus struct {
	PublicKey       string
	Endpoint        string
	LatestHandshake time.Time
	RxBytes         int64
	TxBytes         int64
}

// QuickTool 返回解析后的 wg-quick / wireguard.exe 路径。
func (m *Manager) QuickTool() string {
	if m.QuickPath != "" {
		return m.QuickPath
	}
	return lookup(quickToolName)
}

// WGTool 返回解析后的 wg 路径。
func (m *Manager) WGTool() string {
	if m.WGPath != "" {
		return m.WGPath
	}
	return lookup(wgToolName)
}

// Check 检查工具是否可用。
func (m *Manager) Check() error {
	for _, p := range []string{m.QuickTool(), m.WGTool()} {
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf("未找到 WireGuard 工具 %s，请先安装 WireGuard（%s）", filepath.Base(p), installHint)
		}
	}
	return nil
}

// IsUp 接口是否存在并运行。
func (m *Manager) IsUp(iface string) bool {
	_, err := run(m.WGTool(), "show", m.realName(iface), "public-key")
	return err == nil
}

// Show 返回接口下各 peer 状态。
func (m *Manager) Show(iface string) (map[string]PeerStatus, error) {
	out, err := run(m.WGTool(), "show", m.realName(iface), "dump")
	if err != nil {
		return nil, err
	}
	res := map[string]PeerStatus{}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, l := range lines {
		if i == 0 { // 接口行
			continue
		}
		f := strings.Split(strings.TrimSpace(l), "\t")
		if len(f) < 8 {
			continue
		}
		ps := PeerStatus{PublicKey: f[0]}
		if f[2] != "(none)" {
			ps.Endpoint = f[2]
		}
		if ts, _ := strconv.ParseInt(f[4], 10, 64); ts > 0 {
			ps.LatestHandshake = time.Unix(ts, 0)
		}
		ps.RxBytes, _ = strconv.ParseInt(f[5], 10, 64)
		ps.TxBytes, _ = strconv.ParseInt(f[6], 10, 64)
		res[ps.PublicKey] = ps
	}
	return res, nil
}

// SyncConf 将精简配置（无 Address/MTU）同步到运行中的接口，不中断现有连接。
func (m *Manager) SyncConf(iface, strippedPath string) error {
	_, err := run(m.WGTool(), "syncconf", m.realName(iface), strippedPath)
	return err
}

func run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = childEnv()
	prepareCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		return string(out), fmt.Errorf("%s %s 失败: %v %s", filepath.Base(name), strings.Join(args, " "), err, msg)
	}
	return string(out), nil
}
