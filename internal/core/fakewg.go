package core

import (
	"fmt"
	"strings"
	"sync"

	"advancedwg/internal/config"
	"advancedwg/internal/wg"
)

// FakeWG is an in-memory WireGuard backend for tests: it needs no
// privileges and records every call.
type FakeWG struct {
	mu        sync.Mutex
	up        map[string]bool
	peers     map[string][]wg.PeerConf
	Calls     []string
	FailSync  bool // make SyncPeers fail
	FailSetEP bool // make SetPeerEndpoint fail
	// FailListenPort makes SetListenPort fail.
	FailListenPort bool
	// OnListenPort is called (outside the lock) after SetListenPort; tests
	// use it to emulate WireGuard moving to the new source port.
	OnListenPort func(iface string, port int)

	ports map[string]int
}

// NewFakeWG returns an empty fake.
func NewFakeWG() *FakeWG {
	return &FakeWG{up: map[string]bool{}, peers: map[string][]wg.PeerConf{}}
}

// Factory returns an Options.WG function that always returns f.
func (f *FakeWG) Factory() func(config.Settings) WGBackend {
	return func(config.Settings) WGBackend { return f }
}

func (f *FakeWG) call(s string, a ...any) {
	f.Calls = append(f.Calls, fmt.Sprintf(s, a...))
}

// Name implements WGBackend.
func (f *FakeWG) Name() string { return "fake" }

// Tools implements WGBackend.
func (f *FakeWG) Tools() (string, string) { return "fake-quick", "fake-wg" }

// Check implements WGBackend.
func (f *FakeWG) Check() error { return nil }

// Up implements WGBackend.
func (f *FakeWG) Up(iface, conf string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.call("up %s", iface)
	f.up[iface] = true
	return nil
}

// Down implements WGBackend.
func (f *FakeWG) Down(iface, conf string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.call("down %s", iface)
	delete(f.up, iface)
	return nil
}

// IsUp implements WGBackend.
func (f *FakeWG) IsUp(iface string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.up[iface]
}

// SetUp marks an interface as up (simulates a leftover interface).
func (f *FakeWG) SetUp(iface string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up[iface] = true
}

// Show implements WGBackend.
func (f *FakeWG) Show(iface string) (map[string]wg.PeerStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]wg.PeerStatus{}
	for _, p := range f.peers[iface] {
		out[p.PublicKey] = wg.PeerStatus{PublicKey: p.PublicKey, Endpoint: p.Endpoint}
	}
	return out, nil
}

// SyncPeers implements WGBackend.
func (f *FakeWG) SyncPeers(iface string, c *wg.Conf) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.call("sync %s %d", iface, len(c.Peers))
	if f.FailSync {
		return fmt.Errorf("fake sync failure")
	}
	f.peers[iface] = append([]wg.PeerConf(nil), c.Peers...)
	return nil
}

// SetPeerEndpoint implements WGBackend.
func (f *FakeWG) SetPeerEndpoint(iface, pub, ep string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.call("endpoint %s %s", iface, ep)
	if f.FailSetEP {
		return fmt.Errorf("fake endpoint failure")
	}
	ps := f.peers[iface]
	for i := range ps {
		if ps[i].PublicKey == pub {
			ps[i].Endpoint = ep
		}
	}
	return nil
}

// CallLog returns a copy of the recorded calls.
func (f *FakeWG) CallLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// SetListenPort implements WGBackend.
func (f *FakeWG) SetListenPort(iface string, port int) error {
	f.mu.Lock()
	f.call("listen-port %s %d", iface, port)
	if f.FailListenPort {
		f.mu.Unlock()
		return fmt.Errorf("fake listen-port failure")
	}
	if f.ports == nil {
		f.ports = map[string]int{}
	}
	f.ports[iface] = port
	hook := f.OnListenPort
	f.mu.Unlock()
	if hook != nil {
		hook(iface, port)
	}
	return nil
}

// ListenPort returns the last listen port set with SetListenPort (0 = none).
func (f *FakeWG) ListenPort(iface string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ports[iface]
}

// CountCalls returns how many recorded calls start with prefix.
func (f *FakeWG) CountCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}
