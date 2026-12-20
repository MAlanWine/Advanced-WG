package wg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"advancedwg/internal/i18n"
)

// Manager drives WireGuard:
//   - interfaces are brought up and down with the system tools: wg-quick on
//     Linux/macOS, wireguard.exe (tunnel service) on Windows;
//   - runtime state and peer changes use wgctrl (netlink on Linux, the
//     wireguard-go UAPI socket on macOS, WireGuardNT on Windows) and fall
//     back to the wg / wg.exe command when wgctrl cannot reach the device.
type Manager struct {
	QuickPath string // empty = auto-detect wg-quick / wireguard.exe
	WGPath    string // empty = auto-detect wg / wg.exe
	NoCtrl    bool   // never use wgctrl (always the wg command)
}

// PeerStatus is the runtime state of one peer from `wg show dump`.
type PeerStatus struct {
	PublicKey       string    `json:"public_key"`
	Endpoint        string    `json:"endpoint,omitempty"`
	LatestHandshake time.Time `json:"latest_handshake,omitzero"`
	RxBytes         int64     `json:"rx_bytes"`
	TxBytes         int64     `json:"tx_bytes"`
}

// QuickTool returns the resolved wg-quick / wireguard.exe path.
func (m *Manager) QuickTool() string {
	if m.QuickPath != "" {
		return m.QuickPath
	}
	return lookup(quickToolName)
}

// WGTool returns the resolved wg path.
func (m *Manager) WGTool() string {
	if m.WGPath != "" {
		return m.WGPath
	}
	return lookup(wgToolName)
}

// Check verifies that the tools are available.
func (m *Manager) Check() error {
	for _, p := range []string{m.QuickTool(), m.WGTool()} {
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf(i18n.T("WireGuard tool %s not found; please install WireGuard (%s)",
				"未找到 WireGuard 工具 %s，请先安装 WireGuard（%s）"), filepath.Base(p), installHint())
		}
	}
	return nil
}

// isUpCmd reports whether `wg show` knows the interface.
func (m *Manager) isUpCmd(iface string) bool {
	_, err := run(m.WGTool(), "show", m.realName(iface), "public-key")
	return err == nil
}

// showCmd returns the state of every peer from `wg show dump`.
func (m *Manager) showCmd(iface string) (map[string]PeerStatus, error) {
	out, err := run(m.WGTool(), "show", m.realName(iface), "dump")
	if err != nil {
		return nil, err
	}
	res := map[string]PeerStatus{}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, l := range lines {
		if i == 0 { // interface line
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

// SyncConf applies a stripped config (no Address/MTU) to a running interface
// without disrupting existing sessions.
func (m *Manager) SyncConf(iface, strippedPath string) error {
	_, err := run(m.WGTool(), "syncconf", m.realName(iface), strippedPath)
	return err
}

// NewManager returns a manager using the given tool paths (empty = auto-detect).
func NewManager(quick, wgPath string) *Manager {
	return &Manager{QuickPath: quick, WGPath: wgPath}
}

// syncPeersCmd makes the interface's peers match c with `wg syncconf`,
// which keeps the sessions of unchanged peers.
func (m *Manager) syncPeersCmd(iface string, c *Conf) error {
	f, err := os.CreateTemp("", "advwg-sync-*.conf")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	defer os.Remove(name)
	if err := WriteFile(name, c.Render(true)); err != nil {
		return err
	}
	return m.SyncConf(iface, name)
}

// setPeerEndpointCmd changes one peer's endpoint with `wg set`.
func (m *Manager) setPeerEndpointCmd(iface, pubKey, endpoint string) error {
	_, err := run(m.WGTool(), "set", m.realName(iface), "peer", pubKey, "endpoint", endpoint)
	return err
}

// setListenPortCmd changes the listen port with `wg set`.
func (m *Manager) setListenPortCmd(iface string, port int) error {
	_, err := run(m.WGTool(), "set", m.realName(iface), "listen-port", strconv.Itoa(port))
	return err
}

// Tools returns the resolved tool paths.
func (m *Manager) Tools() (quick, wgTool string) { return m.QuickTool(), m.WGTool() }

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
		return string(out), fmt.Errorf(i18n.T("%s %s failed: %v %s", "%s %s 失败: %v %s"),
			filepath.Base(name), strings.Join(args, " "), err, msg)
	}
	return string(out), nil
}
