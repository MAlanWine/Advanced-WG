package wg

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// PeerConf is one [Peer] section.
type PeerConf struct {
	Comment      string
	PublicKey    string
	PresharedKey string
	AllowedIPs   string
	Endpoint     string
	Keepalive    int
}

// Conf is a WireGuard config in wg-quick format.
type Conf struct {
	PrivateKey string
	Address    []string
	ListenPort int
	MTU        int
	Peers      []PeerConf
}

// Render produces the config text. With stripped=true only fields understood by
// wg(8) are written, for use with `wg syncconf`.
func (c *Conf) Render(stripped bool) string {
	var b strings.Builder
	b.WriteString("# Generated and maintained by Advanced-WG. Do not edit by hand.\n[Interface]\n")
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

// WriteFile writes a config file with mode 0600.
func WriteFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

var ifaceRe = regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}$`)

// ValidInterfaceName validates an interface name (Linux allows at most 15 chars).
func ValidInterfaceName(s string) bool { return ifaceRe.MatchString(s) }
