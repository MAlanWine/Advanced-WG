package wg

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"advancedwg/internal/i18n"
)

// ctrlClient is the part of *wgctrl.Client used here (tests substitute it).
type ctrlClient interface {
	Device(name string) (*wgtypes.Device, error)
	ConfigureDevice(name string, cfg wgtypes.Config) error
	Close() error
}

// openCtrl opens a wgctrl client (a variable so tests can replace it).
var openCtrl = func() (ctrlClient, error) {
	c, err := wgctrl.New()
	if err != nil {
		return nil, err
	}
	return c, nil
}

// withDevice runs fn when wgctrl can see the interface. ok=false means
// wgctrl is unavailable on this system or cannot reach this device (not
// found, not supported, no permission): the caller falls back to the wg
// command, which reports a meaningful error if it fails as well.
func (m *Manager) withDevice(iface string, fn func(c ctrlClient, name string, dev *wgtypes.Device) error) (ok bool, err error) {
	if m.NoCtrl {
		return false, nil
	}
	c, err := openCtrl()
	if err != nil {
		return false, nil
	}
	defer c.Close()
	name := m.realName(iface)
	dev, err := c.Device(name)
	if err != nil || dev == nil {
		return false, nil
	}
	return true, fn(c, name, dev)
}

// Name identifies the backend used for runtime changes: "wgctrl" when the
// wgctrl library can be used on this system, otherwise "wg" (the command).
// Individual devices wgctrl cannot reach still fall back to the command.
func (m *Manager) Name() string {
	if m.NoCtrl {
		return "wg"
	}
	c, err := openCtrl()
	if err != nil {
		return "wg"
	}
	c.Close()
	return "wgctrl"
}

// IsUp reports whether the interface exists and is running.
func (m *Manager) IsUp(iface string) bool {
	if ok, _ := m.withDevice(iface, func(ctrlClient, string, *wgtypes.Device) error { return nil }); ok {
		return true
	}
	return m.isUpCmd(iface)
}

// Show returns the state of every peer on the interface.
func (m *Manager) Show(iface string) (map[string]PeerStatus, error) {
	var res map[string]PeerStatus
	ok, err := m.withDevice(iface, func(_ ctrlClient, _ string, dev *wgtypes.Device) error {
		res = peerStatuses(dev)
		return nil
	})
	if ok {
		return res, err
	}
	return m.showCmd(iface)
}

func peerStatuses(dev *wgtypes.Device) map[string]PeerStatus {
	res := map[string]PeerStatus{}
	for _, p := range dev.Peers {
		ps := PeerStatus{PublicKey: p.PublicKey.String(), RxBytes: p.ReceiveBytes, TxBytes: p.TransmitBytes}
		if p.Endpoint != nil {
			ps.Endpoint = p.Endpoint.String()
		}
		if !p.LastHandshakeTime.IsZero() && p.LastHandshakeTime.Unix() > 0 {
			ps.LatestHandshake = p.LastHandshakeTime
		}
		res[ps.PublicKey] = ps
	}
	return res
}

// SyncPeers makes the running interface's peers match c without disturbing
// the sessions of unchanged peers. With wgctrl only the difference is
// configured: peers that are no longer wanted are removed, new or changed
// peers are added/updated (their allowed IPs replaced). ReplacePeers is not
// used because it would drop every session. An endpoint is only set for
// peers that have one in c (a client's server peer); server-side peers keep
// the endpoint they roamed to.
func (m *Manager) SyncPeers(iface string, c *Conf) error {
	ok, err := m.withDevice(iface, func(cl ctrlClient, name string, dev *wgtypes.Device) error {
		cfg, err := peerDiff(dev.Peers, c, resolveUDP)
		if err != nil {
			return err
		}
		if len(cfg.Peers) == 0 {
			return nil
		}
		return cl.ConfigureDevice(name, cfg)
	})
	if ok {
		return err
	}
	return m.syncPeersCmd(iface, c)
}

// SetPeerEndpoint changes one peer's endpoint on a running interface.
func (m *Manager) SetPeerEndpoint(iface, pubKey, endpoint string) error {
	ok, err := m.withDevice(iface, func(cl ctrlClient, name string, dev *wgtypes.Device) error {
		key, err := wgtypes.ParseKey(pubKey)
		if err != nil {
			return err
		}
		if !hasPeer(dev, key) {
			return fmt.Errorf(i18n.T("peer %s is not configured on %s", "peer %s 未配置在接口 %s 上"), shortKey(pubKey), iface)
		}
		addr, err := resolveUDP(endpoint)
		if err != nil {
			return err
		}
		return cl.ConfigureDevice(name, wgtypes.Config{Peers: []wgtypes.PeerConfig{{PublicKey: key, UpdateOnly: true, Endpoint: addr}}})
	})
	if ok {
		return err
	}
	return m.setPeerEndpointCmd(iface, pubKey, endpoint)
}

// SetListenPort changes the interface's UDP listen port. WireGuard then
// sends from the new port; peers follow it (roaming), sessions stay up.
func (m *Manager) SetListenPort(iface string, port int) error {
	ok, err := m.withDevice(iface, func(cl ctrlClient, name string, _ *wgtypes.Device) error {
		return cl.ConfigureDevice(name, wgtypes.Config{ListenPort: &port})
	})
	if ok {
		return err
	}
	return m.setListenPortCmd(iface, port)
}

func hasPeer(dev *wgtypes.Device, key wgtypes.Key) bool {
	for _, p := range dev.Peers {
		if p.PublicKey == key {
			return true
		}
	}
	return false
}

func shortKey(k string) string {
	if len(k) > 8 {
		return k[:8] + "..."
	}
	return k
}

func resolveUDP(endpoint string) (*net.UDPAddr, error) {
	return net.ResolveUDPAddr("udp", endpoint)
}

// peerDiff computes the wgctrl configuration that turns the running peers
// cur into the peers of c. It is a pure function apart from resolve, which
// turns an endpoint into an address.
func peerDiff(cur []wgtypes.Peer, c *Conf, resolve func(string) (*net.UDPAddr, error)) (wgtypes.Config, error) {
	var cfg wgtypes.Config
	have := map[wgtypes.Key]wgtypes.Peer{}
	for _, p := range cur {
		have[p.PublicKey] = p
	}
	want := map[wgtypes.Key]bool{}
	for _, p := range c.Peers {
		key, err := wgtypes.ParseKey(strings.TrimSpace(p.PublicKey))
		if err != nil {
			return cfg, fmt.Errorf("peer %q: public key: %w", p.Comment, err)
		}
		if want[key] {
			continue
		}
		want[key] = true
		var psk wgtypes.Key // zero = no preshared key
		if s := strings.TrimSpace(p.PresharedKey); s != "" {
			if psk, err = wgtypes.ParseKey(s); err != nil {
				return cfg, fmt.Errorf("peer %q: preshared key: %w", p.Comment, err)
			}
		}
		ips, err := parseAllowedIPs(p.AllowedIPs)
		if err != nil {
			return cfg, fmt.Errorf("peer %q: %w", p.Comment, err)
		}
		ka := time.Duration(p.Keepalive) * time.Second
		var ep *net.UDPAddr
		if p.Endpoint != "" {
			if ep, err = resolve(p.Endpoint); err != nil {
				return cfg, fmt.Errorf("peer %q: endpoint %s: %w", p.Comment, p.Endpoint, err)
			}
		}
		if old, ok := have[key]; ok && old.PresharedKey == psk && old.PersistentKeepaliveInterval == ka &&
			sameIPs(old.AllowedIPs, ips) && (ep == nil || (old.Endpoint != nil && old.Endpoint.String() == ep.String())) {
			continue // unchanged
		}
		pc := wgtypes.PeerConfig{PublicKey: key, PresharedKey: &psk, PersistentKeepaliveInterval: &ka,
			ReplaceAllowedIPs: true, AllowedIPs: ips, Endpoint: ep}
		cfg.Peers = append(cfg.Peers, pc)
	}
	var rm []wgtypes.PeerConfig
	for _, p := range cur {
		if !want[p.PublicKey] {
			rm = append(rm, wgtypes.PeerConfig{PublicKey: p.PublicKey, Remove: true})
		}
	}
	// removals first: an allowed IP moving from a removed peer to a new one
	// then ends up on the new peer
	cfg.Peers = append(rm, cfg.Peers...)
	return cfg, nil
}

func parseAllowedIPs(s string) ([]net.IPNet, error) {
	var out []net.IPNet
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !strings.Contains(f, "/") {
			if ip := net.ParseIP(f); ip != nil && ip.To4() != nil {
				f += "/32"
			} else {
				f += "/128"
			}
		}
		_, n, err := net.ParseCIDR(f)
		if err != nil {
			return nil, errors.New("allowed IPs: " + err.Error())
		}
		out = append(out, *n)
	}
	return out, nil
}

func sameIPs(a, b []net.IPNet) bool {
	if len(a) != len(b) {
		return false
	}
	norm := func(l []net.IPNet) []string {
		s := make([]string, len(l))
		for i, n := range l {
			s[i] = n.String()
		}
		sort.Strings(s)
		return s
	}
	x, y := norm(a), norm(b)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
