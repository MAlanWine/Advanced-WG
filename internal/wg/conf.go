package wg

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// PeerConf 配置文件中的一个 [Peer] 段。
type PeerConf struct {
	Comment      string
	PublicKey    string
	PresharedKey string
	AllowedIPs   string
	Endpoint     string
	Keepalive    int
}

// Conf WireGuard (wg-quick 格式) 配置。
type Conf struct {
	PrivateKey string
	Address    []string
	ListenPort int
	MTU        int
	Peers      []PeerConf
}

// Render 生成配置文本。stripped=true 时只输出 wg(8) 能识别的字段，用于 wg syncconf。
func (c *Conf) Render(stripped bool) string {
	var b strings.Builder
	b.WriteString("# 由 Advanced-WG 自动生成并维护，请勿手动修改\n[Interface]\n")
	fmt.Fprintf(&b, "PrivateKey = %s\n", c.PrivateKey)
	if !stripped {
		if len(c.Address) > 0 {
			fmt.Fprintf(&b, "Address = %s\n", strings.Join(c.Address, ", "))
		}
		if c.MTU > 0 {
			fmt.Fprintf(&b, "MTU = %d\n", c.MTU)
		}
	}
	if c.ListenPort > 0 {
		fmt.Fprintf(&b, "ListenPort = %d\n", c.ListenPort)
	}
	for _, p := range c.Peers {
		b.WriteString("\n[Peer]\n")
		if p.Comment != "" {
			fmt.Fprintf(&b, "# %s\n", strings.ReplaceAll(p.Comment, "\n", " "))
		}
		fmt.Fprintf(&b, "PublicKey = %s\n", p.PublicKey)
		if p.PresharedKey != "" {
			fmt.Fprintf(&b, "PresharedKey = %s\n", p.PresharedKey)
		}
		if p.AllowedIPs != "" {
			fmt.Fprintf(&b, "AllowedIPs = %s\n", p.AllowedIPs)
		}
		if p.Endpoint != "" {
			fmt.Fprintf(&b, "Endpoint = %s\n", p.Endpoint)
		}
		if p.Keepalive > 0 {
			fmt.Fprintf(&b, "PersistentKeepalive = %d\n", p.Keepalive)
		}
	}
	return b.String()
}

// WriteFile 以 0600 权限写入配置文件。
func WriteFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

var ifaceRe = regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}$`)

// ValidInterfaceName 校验接口名（Linux 限制 15 字符）。
func ValidInterfaceName(s string) bool { return ifaceRe.MatchString(s) }
