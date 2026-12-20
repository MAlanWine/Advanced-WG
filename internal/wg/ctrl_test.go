package wg

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func mustKey(t *testing.T) wgtypes.Key {
	t.Helper()
	k, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k.PublicKey()
}

func cidrs(t *testing.T, s ...string) []net.IPNet {
	t.Helper()
	var out []net.IPNet
	for _, c := range s {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, *n)
	}
	return out
}

func noResolve(s string) (*net.UDPAddr, error) { return net.ResolveUDPAddr("udp", s) }

func TestPeerDiffUnchanged(t *testing.T) {
	a, b := mustKey(t), mustKey(t)
	psk := mustKey(t)
	cur := []wgtypes.Peer{
		{PublicKey: a, PresharedKey: psk, AllowedIPs: cidrs(t, "10.66.0.2/32"),
			Endpoint: &net.UDPAddr{IP: net.ParseIP("203.0.113.9"), Port: 40000}}, // roamed
		{PublicKey: b, AllowedIPs: cidrs(t, "10.66.0.3/32")},
	}
	c := &Conf{Peers: []PeerConf{
		{PublicKey: a.String(), PresharedKey: psk.String(), AllowedIPs: "10.66.0.2/32"},
		{PublicKey: b.String(), AllowedIPs: "10.66.0.3/32"},
	}}
	cfg, err := peerDiff(cur, c, noResolve)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Peers) != 0 || cfg.ReplacePeers {
		t.Fatalf("unchanged peers must not be reconfigured: %+v", cfg)
	}
}

func TestPeerDiffAddRemoveUpdate(t *testing.T) {
	keep, gone, changed, added := mustKey(t), mustKey(t), mustKey(t), mustKey(t)
	cur := []wgtypes.Peer{
		{PublicKey: keep, AllowedIPs: cidrs(t, "10.66.0.2/32"), Endpoint: &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 1}},
		{PublicKey: gone, AllowedIPs: cidrs(t, "10.66.0.3/32")},
		{PublicKey: changed, AllowedIPs: cidrs(t, "10.66.0.4/32")},
	}
	c := &Conf{Peers: []PeerConf{
		{PublicKey: keep.String(), AllowedIPs: "10.66.0.2/32"},
		{PublicKey: changed.String(), AllowedIPs: "10.66.0.4/32, 10.66.1.0/24"},
		{PublicKey: added.String(), AllowedIPs: "10.66.0.3/32", Keepalive: 25},
	}}
	cfg, err := peerDiff(cur, c, noResolve)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReplacePeers || cfg.ListenPort != nil || cfg.PrivateKey != nil {
		t.Fatalf("only peers may change: %+v", cfg)
	}
	if len(cfg.Peers) != 3 {
		t.Fatalf("want remove+update+add, got %+v", cfg.Peers)
	}
	if p := cfg.Peers[0]; p.PublicKey != gone || !p.Remove {
		t.Fatalf("first op must remove the old peer: %+v", p)
	}
	byKey := map[wgtypes.Key]wgtypes.PeerConfig{}
	for _, p := range cfg.Peers[1:] {
		byKey[p.PublicKey] = p
		if p.Remove || !p.ReplaceAllowedIPs || p.Endpoint != nil {
			t.Fatalf("server peers: replace allowed IPs, never set an endpoint: %+v", p)
		}
	}
	if p, ok := byKey[changed]; !ok || len(p.AllowedIPs) != 2 {
		t.Fatalf("changed peer: %+v", p)
	}
	if p, ok := byKey[added]; !ok || *p.PersistentKeepaliveInterval != 25*time.Second || *p.PresharedKey != (wgtypes.Key{}) {
		t.Fatalf("added peer: %+v", p)
	}
	if _, ok := byKey[keep]; ok {
		t.Fatal("the unchanged peer was reconfigured (its roamed endpoint would be lost)")
	}
}

func TestPeerDiffClientEndpoint(t *testing.T) {
	srv := mustKey(t)
	cur := []wgtypes.Peer{{PublicKey: srv, AllowedIPs: cidrs(t, "10.66.0.0/24"), PersistentKeepaliveInterval: 25 * time.Second,
		Endpoint: &net.UDPAddr{IP: net.ParseIP("192.0.2.1"), Port: 51820}}}
	c := &Conf{Peers: []PeerConf{{PublicKey: srv.String(), AllowedIPs: "10.66.0.0/24", Keepalive: 25, Endpoint: "192.0.2.1:51820"}}}
	cfg, err := peerDiff(cur, c, noResolve)
	if err != nil || len(cfg.Peers) != 0 {
		t.Fatalf("same endpoint: %+v %v", cfg, err)
	}
	c.Peers[0].Endpoint = "127.0.0.1:51821"
	cfg, err = peerDiff(cur, c, noResolve)
	if err != nil || len(cfg.Peers) != 1 || cfg.Peers[0].Endpoint == nil || cfg.Peers[0].Endpoint.String() != "127.0.0.1:51821" {
		t.Fatalf("client endpoint must be set: %+v %v", cfg, err)
	}
}

func TestPeerDiffErrors(t *testing.T) {
	if _, err := peerDiff(nil, &Conf{Peers: []PeerConf{{PublicKey: "bad"}}}, noResolve); err == nil {
		t.Fatal("bad key accepted")
	}
	k := mustKey(t)
	if _, err := peerDiff(nil, &Conf{Peers: []PeerConf{{PublicKey: k.String(), AllowedIPs: "nope"}}}, noResolve); err == nil {
		t.Fatal("bad allowed IPs accepted")
	}
}

// fakeCtrl is an in-memory wgctrl client.
type fakeCtrl struct {
	devs    map[string]*wgtypes.Device
	configs []wgtypes.Config
}

func (f *fakeCtrl) Device(name string) (*wgtypes.Device, error) {
	if d, ok := f.devs[name]; ok {
		return d, nil
	}
	return nil, os.ErrNotExist
}

func (f *fakeCtrl) ConfigureDevice(name string, cfg wgtypes.Config) error {
	if _, ok := f.devs[name]; !ok {
		return os.ErrNotExist
	}
	f.configs = append(f.configs, cfg)
	return nil
}

func (f *fakeCtrl) Close() error { return nil }

func withCtrl(t *testing.T, c ctrlClient, err error) {
	t.Helper()
	old := openCtrl
	openCtrl = func() (ctrlClient, error) { return c, err }
	t.Cleanup(func() { openCtrl = old })
}

// a manager whose wg command does not exist: a fallback shows up as an
// error naming that command
func noToolManager(t *testing.T) *Manager {
	return &Manager{QuickPath: "missing-wg-quick", WGPath: filepath.Join(t.TempDir(), "missing-wg-tool")}
}

func TestManagerUsesWgctrl(t *testing.T) {
	srv := mustKey(t)
	dev := &wgtypes.Device{Name: "awg1", Peers: []wgtypes.Peer{{PublicKey: srv, AllowedIPs: cidrs(t, "10.66.0.0/24"),
		ReceiveBytes: 10, TransmitBytes: 20, LastHandshakeTime: time.Unix(1700000000, 0)}}}
	fc := &fakeCtrl{devs: map[string]*wgtypes.Device{"awg1": dev}}
	withCtrl(t, fc, nil)
	m := noToolManager(t)
	if m.Name() != "wgctrl" || !m.IsUp("awg1") {
		t.Fatalf("name %s up %v", m.Name(), m.IsUp("awg1"))
	}
	st, err := m.Show("awg1")
	if err != nil || st[srv.String()].RxBytes != 10 || st[srv.String()].TxBytes != 20 || st[srv.String()].LatestHandshake.IsZero() {
		t.Fatalf("show: %+v %v", st, err)
	}
	if err := m.SetPeerEndpoint("awg1", srv.String(), "127.0.0.1:51821"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetListenPort("awg1", 40001); err != nil {
		t.Fatal(err)
	}
	c := &Conf{Peers: []PeerConf{{PublicKey: srv.String(), AllowedIPs: "10.66.0.0/24"}}}
	if err := m.SyncPeers("awg1", c); err != nil { // unchanged: no call
		t.Fatal(err)
	}
	if len(fc.configs) != 2 {
		t.Fatalf("configs: %+v", fc.configs)
	}
	ep := fc.configs[0].Peers[0]
	if !ep.UpdateOnly || ep.Endpoint.String() != "127.0.0.1:51821" || ep.ReplaceAllowedIPs || ep.Remove {
		t.Fatalf("endpoint change: %+v", ep)
	}
	if lp := fc.configs[1].ListenPort; lp == nil || *lp != 40001 || len(fc.configs[1].Peers) != 0 {
		t.Fatalf("listen port change: %+v", fc.configs[1])
	}
	// an unknown peer is an error (the engine then reconnects the interface)
	if err := m.SetPeerEndpoint("awg1", mustKey(t).String(), "127.0.0.1:1"); err == nil {
		t.Fatal("endpoint of an unknown peer accepted")
	}
}

func TestManagerFallsBackToCommand(t *testing.T) {
	k := mustKey(t).String()
	check := func(t *testing.T, m *Manager) {
		t.Helper()
		for name, err := range map[string]error{
			"set-endpoint": m.SetPeerEndpoint("awg9", k, "127.0.0.1:1"),
			"listen-port":  m.SetListenPort("awg9", 40000),
			"sync":         m.SyncPeers("awg9", &Conf{Peers: []PeerConf{{PublicKey: k, AllowedIPs: "10.0.0.0/24"}}}),
		} {
			if err == nil || !strings.Contains(err.Error(), "missing-wg-tool") {
				t.Fatalf("%s: expected the wg command fallback, got %v", name, err)
			}
		}
		if _, err := m.Show("awg9"); err == nil || !strings.Contains(err.Error(), "missing-wg-tool") {
			t.Fatalf("show: expected the wg command fallback, got %v", err)
		}
		if m.IsUp("awg9") {
			t.Fatal("unknown device reported up")
		}
	}
	t.Run("wgctrl unavailable", func(t *testing.T) {
		withCtrl(t, nil, errors.New("no wgctrl"))
		m := noToolManager(t)
		if m.Name() != "wg" {
			t.Fatalf("name %s", m.Name())
		}
		check(t, m)
	})
	t.Run("device not visible to wgctrl", func(t *testing.T) {
		withCtrl(t, &fakeCtrl{devs: map[string]*wgtypes.Device{}}, nil)
		check(t, noToolManager(t))
	})
	t.Run("disabled", func(t *testing.T) {
		withCtrl(t, &fakeCtrl{devs: map[string]*wgtypes.Device{"awg9": {Name: "awg9"}}}, nil)
		m := noToolManager(t)
		m.NoCtrl = true
		if m.Name() != "wg" {
			t.Fatalf("name %s", m.Name())
		}
		check(t, m)
	})
}

func TestParseAllowedIPs(t *testing.T) {
	ips, err := parseAllowedIPs("10.0.0.1, 10.1.0.0/16,fd00::1")
	if err != nil || len(ips) != 3 || ips[0].String() != "10.0.0.1/32" || ips[2].String() != "fd00::1/128" {
		t.Fatalf("%v %v", ips, err)
	}
}
