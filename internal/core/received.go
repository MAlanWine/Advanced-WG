package core

import (
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

// The config a client receives comes from another machine and ends up in a
// wg-quick file, where a line such as "PostUp = ..." is a command run as root.
// So it is checked in two steps: checkReceived refuses anything that is not
// exactly the expected kind of value (there is no way to accept such a config:
// the protocol has no field that carries commands), and diffReceived finds the
// changes the user has to confirm.

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// checkReceived validates a config sent by a server and normalizes its
// addresses. It must run before anything of the config is stored.
func checkReceived(rc *config.ReceivedConfig) error {
	bad := func(field, value string) error {
		if r := []rune(value); len(r) > 80 {
			value = string(r[:80]) + ".."
		}
		return ctl.Errorf(ctl.CodeGeneral, T(
			"the server sent an invalid config and it was refused: %s = %q is not a valid value. Nothing was changed. The server may be broken or compromised: check it before fetching again",
			"服务端下发的配置无效，已拒绝：%s = %q 不是合法的值。没有做任何更改。服务端可能出现故障或已被入侵，请先检查服务端，再重新获取"), field, value)
	}
	pfx, err := ValidateSubnet(rc.Subnet)
	if err != nil {
		return bad("subnet", rc.Subnet)
	}
	addr, err := netip.ParsePrefix(rc.Address)
	if err != nil || !pfx.Contains(addr.Addr()) || addr.Bits() < pfx.Bits() {
		return bad("address", rc.Address)
	}
	rc.Subnet, rc.Address = pfx.String(), addr.String()
	if rc.ServerIP != "" {
		ip, err := netip.ParseAddr(rc.ServerIP)
		if err != nil || !pfx.Contains(ip) {
			return bad("server_ip", rc.ServerIP)
		}
		rc.ServerIP = ip.String()
	}
	if !wg.ValidKey(rc.ServerPublicKey) {
		return bad("server_public_key", rc.ServerPublicKey)
	}
	if rc.PresharedKey != "" && !wg.ValidKey(rc.PresharedKey) {
		// (a credential: do not repeat it)
		return bad("preshared_key", "...")
	}
	inRange := func(field string, v, lo, hi int) error {
		if v < lo || v > hi {
			return bad(field, strconv.Itoa(v))
		}
		return nil
	}
	if err := inRange("wg_port", rc.WGPort, 1, 65535); err != nil {
		return err
	}
	if rc.MTU != 0 {
		if err := inRange("mtu", rc.MTU, 576, 65535); err != nil {
			return err
		}
	}
	if err := inRange("keepalive", rc.Keepalive, 0, 65535); err != nil {
		return err
	}
	if x := rc.Xray; x != nil {
		if err := inRange("xray.port", x.Port, 1, 65535); err != nil {
			return err
		}
		if err := inRange("xray.connect_port", x.ConnectPort, 0, 65535); err != nil {
			return err
		}
	}
	// Everything else is text that is only ever written as JSON, but it is
	// also shown on the terminal: no line breaks or escape sequences.
	for _, f := range receivedFields(rc) {
		if hasControl(f.value) {
			if f.secret {
				return bad(f.name, "...")
			}
			return bad(f.name, f.value)
		}
	}
	return nil
}

type receivedField struct {
	name, value string
	secret      bool
	minor       bool // applied without asking
}

// receivedFields flattens a received config. Values that older servers leave
// out are filled in, so that a server upgrade alone is not a change.
func receivedFields(rc *config.ReceivedConfig) []receivedField {
	num := func(v int) string {
		if v == 0 {
			return ""
		}
		return strconv.Itoa(v)
	}
	x, enabled := rc.Xray, "enabled"
	if x == nil {
		x, enabled = &config.XrayParams{}, "disabled"
	}
	protocol, network, security := x.Protocol, x.Network, x.Security
	if rc.Xray != nil {
		protocol, network, security = orDefault(protocol, "vless"), orDefault(network, "tcp"), orDefault(security, "none")
	}
	return []receivedField{
		{name: "address", value: rc.Address},
		{name: "server_ip", value: rc.ServerIP},
		{name: "subnet", value: rc.Subnet},
		{name: "server_public_key", value: rc.ServerPublicKey},
		{name: "preshared_key", value: rc.PresharedKey, secret: true},
		{name: "wg_port", value: num(rc.WGPort)},
		{name: "mtu", value: num(rc.MTU), minor: true},
		{name: "keepalive", value: num(rc.Keepalive), minor: true},
		{name: "xray", value: enabled},
		{name: "xray.protocol", value: protocol},
		{name: "xray.network", value: network},
		{name: "xray.security", value: security},
		{name: "xray.port", value: num(x.Port)},
		{name: "xray.connect_address", value: x.ConnectAddress},
		{name: "xray.connect_port", value: num(x.ConnectPort)},
		{name: "xray.uuid", value: x.UUID, secret: true},
		{name: "xray.password", value: x.Password, secret: true},
		{name: "xray.method", value: x.Method},
		{name: "xray.sni", value: x.SNI},
		{name: "xray.host", value: x.Host},
		{name: "xray.path", value: x.Path},
		{name: "xray.alpn", value: x.ALPN},
		{name: "xray.fingerprint", value: x.Fingerprint},
		{name: "xray.public_key", value: x.PublicKey},
		{name: "xray.short_id", value: x.ShortID, secret: true},
		{name: "xray.pinned_cert_sha256", value: x.PinnedCertSHA256},
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// diffReceived compares the saved config with a new one. significant reports
// whether a change needs the user's confirmation: everything that decides who
// the client talks to and what is routed there does, MTU and keepalive do not.
// There is nothing to compare on the first fetch (old == nil).
func diffReceived(old, rc *config.ReceivedConfig) (changes []ctl.ConfigChange, significant bool) {
	if old == nil {
		return nil, false
	}
	a, b := receivedFields(old), receivedFields(rc)
	for i, f := range a {
		if f.value == b[i].value {
			continue
		}
		c := ctl.ConfigChange{Field: f.name, Secret: f.secret, Significant: !f.minor}
		if !f.secret {
			c.Old, c.New = printable(f.value), b[i].value
		}
		changes = append(changes, c)
		significant = significant || c.Significant
	}
	return changes, significant
}

// printable replaces control characters (only a config saved by an older
// version, which did not check them, can have any).
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// receivedDigest identifies the content of a received config.
func receivedDigest(rc *config.ReceivedConfig) string {
	var parts []string
	for _, f := range receivedFields(rc) {
		parts = append(parts, f.name, f.value)
	}
	return hashOf(parts)
}
