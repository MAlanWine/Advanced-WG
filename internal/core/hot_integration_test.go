package core

// End-to-end hot-update tests with real xray processes (skipped unless
// XRAY_BIN points at an xray executable):
//
//	test UDP flow -> client dokodemo-door 127.0.0.1:LocalPort -> client xray
//	  -> relay chain (local SOCKS xray processes with access logs)
//	  -> server xray (VLESS, security none, loopback) -> UDP echo (= WireGuard)
//
// The engine runs in service mode with FakeWG; when the engine rotates the
// WireGuard listen port, the test flow moves to a new UDP socket, which is
// what WireGuard does.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/xray"
)

func xrayBinOrSkip(t *testing.T) string {
	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		t.Skip("XRAY_BIN not set: skipping the real-xray tests")
	}
	return bin
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// relayNode starts a local SOCKS5 xray with access logging (a relay node).
func relayNode(t *testing.T, bin string) (int, *lockedBuf) {
	t.Helper()
	port, _ := freePort()
	cfg := fmt.Sprintf(`{"log":{"loglevel":"info"},
"inbounds":[{"tag":"socks-in","listen":"127.0.0.1","port":%d,"protocol":"socks","settings":{"auth":"noauth"}}],
"outbounds":[{"tag":"direct","protocol":"freedom"}]}`, port)
	path := filepath.Join(t.TempDir(), "relay.json")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuf{}
	p, err := xray.Start(bin, path, logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return port, logs
}

// udpEchoServer emulates the server's WireGuard port.
func udpEchoServer(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteTo(append([]byte("echo:"), buf[:n]...), addr)
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// wgFlow emulates WireGuard traffic: a packet every interval from one UDP
// socket; Switch moves to a new socket (listen-port rotation).
type wgFlow struct {
	target string
	mu     sync.Mutex
	conn   net.Conn
	last   time.Time
	maxGap time.Duration
	got    int
	ports  []int
	stop   chan struct{}
	done   chan struct{}
}

func newWGFlow(t *testing.T, port int) *wgFlow {
	t.Helper()
	f := &wgFlow{target: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), stop: make(chan struct{}), done: make(chan struct{})}
	if err := f.Switch(); err != nil {
		t.Fatal(err)
	}
	go f.send(50 * time.Millisecond)
	t.Cleanup(f.Stop)
	return f
}

func (f *wgFlow) Switch() error {
	c, err := net.Dial("udp", f.target)
	if err != nil {
		return err
	}
	f.mu.Lock()
	old := f.conn
	f.conn = c
	f.ports = append(f.ports, c.LocalAddr().(*net.UDPAddr).Port)
	f.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go f.read(c)
	return nil
}

func (f *wgFlow) send(interval time.Duration) {
	defer close(f.done)
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for i := 0; ; i++ {
		select {
		case <-f.stop:
			return
		case <-tk.C:
		}
		f.mu.Lock()
		c := f.conn
		f.mu.Unlock()
		_, _ = c.Write([]byte(fmt.Sprintf("wg-packet-%d", i)))
	}
}

func (f *wgFlow) read(c net.Conn) {
	buf := make([]byte, 2048)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		if !strings.HasPrefix(string(buf[:n]), "echo:wg-packet-") {
			continue
		}
		now := time.Now()
		f.mu.Lock()
		if !f.last.IsZero() && now.Sub(f.last) > f.maxGap {
			f.maxGap = now.Sub(f.last)
		}
		f.last, f.got = now, f.got+1
		f.mu.Unlock()
	}
}

// Stats: echoes so far, longest gap since ResetGap (including the current one).
func (f *wgFlow) Stats() (int, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.maxGap
	if !f.last.IsZero() && time.Since(f.last) > g {
		g = time.Since(f.last)
	}
	return f.got, g
}

func (f *wgFlow) ResetGap() {
	f.mu.Lock()
	f.maxGap = 0
	f.mu.Unlock()
}

func (f *wgFlow) WaitEchoes(n int, d time.Duration) bool {
	start, _ := f.Stats()
	return waitUntil(d, func() bool { got, _ := f.Stats(); return got >= start+n })
}

func (f *wgFlow) Stop() {
	select {
	case <-f.stop:
		return
	default:
	}
	close(f.stop)
	<-f.done
	f.mu.Lock()
	f.conn.Close()
	f.mu.Unlock()
}

func waitUntil(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}

// apiHook wraps the real xray API client: it records changes and can make
// rmo fail.
type apiHook struct {
	mu      sync.Mutex
	failRmo bool
	calls   []string
}

func (h *apiHook) setFailRmo(v bool) {
	h.mu.Lock()
	h.failRmo = v
	h.mu.Unlock()
}

func (h *apiHook) record(s string) {
	h.mu.Lock()
	h.calls = append(h.calls, s)
	h.mu.Unlock()
}

func (h *apiHook) changes() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

type hookedAPI struct {
	XrayAPI
	h *apiHook
}

func (a hookedAPI) AddOutbounds(ctx context.Context, items []json.RawMessage) error {
	if len(items) > 0 {
		a.h.record(fmt.Sprintf("ado %d", len(items)))
	}
	return a.XrayAPI.AddOutbounds(ctx, items)
}

func (a hookedAPI) RemoveOutbounds(ctx context.Context, tags []string) error {
	if len(tags) > 0 {
		a.h.record("rmo " + strings.Join(tags, ","))
		a.h.mu.Lock()
		fail := a.h.failRmo
		a.h.mu.Unlock()
		if fail {
			return fmt.Errorf("injected rmo failure")
		}
	}
	return a.XrayAPI.RemoveOutbounds(ctx, tags)
}

// hotNet is a running server + client + relays.
type hotNet struct {
	*rtEnv
	bin       string
	hook      *apiHook
	srv, cli  string // instance IDs
	srvXray   string // server xray address (what relays connect to)
	relays    map[string]*lockedBuf
	relayAddr map[string]string
	flow      *wgFlow
	cliAPI    *xray.APIClient
	localPort int
	rotations int
	rotMu     sync.Mutex
}

func newHotNet(t *testing.T) *hotNet {
	bin := xrayBinOrSkip(t)
	hook := &apiHook{}
	env := newRTEnv(t, bin, func(o *Options) {
		o.XrayAPI = func(b string, port int) XrayAPI { return hookedAPI{XrayAPI: xray.NewAPIClient(b, port), h: hook} }
	})
	n := &hotNet{rtEnv: env, bin: bin, hook: hook, relays: map[string]*lockedBuf{}, relayAddr: map[string]string{}}
	ctx := context.Background()

	// server: Xray security none on loopback, real config service
	wgPort := udpEchoServer(t)
	srv, err := NewServerInstance()
	if err != nil {
		t.Fatal(err)
	}
	srv.Name, srv.Interface = "s1", "awg0"
	srv.Server.APIPort, _ = freePort()
	srv.Server.XrayPort, _ = freePort()
	srv.Server.WGPort = wgPort
	srv.Server.XraySecurity = "none"
	if err := env.st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, srv); return nil }); err != nil {
		t.Fatal(err)
	}
	n.srv, n.srvXray = srv.ID, "127.0.0.1:"+strconv.Itoa(srv.Server.XrayPort)
	env.start(srv.ID)

	// relay nodes
	if err := env.st.Update(func(d *config.Data) error {
		for _, name := range []string{"relay1", "relay2", "relay3"} {
			port, logs := relayNode(t, bin)
			n.relays[name], n.relayAddr[name] = logs, "127.0.0.1:"+strconv.Itoa(port)
			d.Nodes = append(d.Nodes, &config.Node{ID: config.NewID(), Name: name, Protocol: "socks", Address: "127.0.0.1", Port: port})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// client: fetch the config from the server, then Xray mode via relay1
	cli, err := NewClientInstance()
	if err != nil {
		t.Fatal(err)
	}
	cli.Name, cli.Interface = "c1", "awg1"
	cli.Client.ServerHost, cli.Client.APIPort, cli.Client.Token = "127.0.0.1", srv.Server.APIPort, srv.Server.Token
	cli.Client.LocalPort, _ = freePort()
	n.cli, n.localPort = cli.ID, cli.Client.LocalPort
	if err := env.st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, cli); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.FetchClientConfig(ctx, cli.ID, ctl.FetchOptions{}); err != nil {
		t.Fatalf("fetch: %v\n%s", err, n.logs(cli.ID))
	}
	if _, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Mode: strp("xray"), Chain: &[]string{"relay1"}}); err != nil {
		t.Fatal(err)
	}
	env.wg.OnListenPort = func(iface string, port int) {
		if iface != "awg1" {
			return
		}
		n.rotMu.Lock()
		n.rotations++
		n.rotMu.Unlock()
		if n.flow != nil {
			_ = n.flow.Switch() // WireGuard now sends from the new port
		}
	}
	env.start(cli.ID)
	in, _ := env.st.Instance(cli.ID)
	n.cliAPI = xray.NewAPIClient(bin, in.XrayAPIPort)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server log:\n%s\nclient log:\n%s", n.logs(n.srv), n.logs(n.cli))
		}
	})

	n.flow = newWGFlow(t, n.localPort)
	if !n.flow.WaitEchoes(3, 20*time.Second) {
		t.Fatal("no UDP round trip through the tunnel")
	}
	if !strings.Contains(n.relays["relay1"].String(), n.srvXray) {
		t.Fatalf("the tunnel does not go through relay1:\n%s", n.relays["relay1"].String())
	}
	return n
}

// setChain changes the client's chain and waits until it is applied.
func (n *hotNet) setChain(chain ...string) ctl.Status {
	n.t.Helper()
	if _, err := n.e.UpdateClient(context.Background(), n.cli, ctl.ClientOptions{Chain: &chain}); err != nil {
		n.t.Fatal(err)
	}
	return n.waitSynced(n.cli)
}

// checkRunning verifies that the running client xray has exactly the
// applied layout's outbounds and rules.
func (n *hotNet) checkRunning() *xray.Actual {
	n.t.Helper()
	act, err := n.cliAPI.List(context.Background())
	if err != nil {
		n.t.Fatal(err)
	}
	want := n.rt(n.cli).applied.layout
	if ops := xray.Reconcile(want, act); !ops.Empty() {
		n.t.Fatalf("running xray differs from the desired layout: %+v", ops)
	}
	if !xray.InboundsMatch(want, act) {
		n.t.Fatalf("running inbounds %v differ from %v", act.Inbounds, want.Inbounds)
	}
	return act
}

func (n *hotNet) carried(relay, addr string) bool {
	return strings.Contains(n.relays[relay].String(), addr)
}

func managedTags(a *xray.Actual) []string {
	var out []string
	for _, it := range a.Outbounds {
		if xray.Managed(it.Tag) {
			out = append(out, it.Tag)
		}
	}
	sort.Strings(out)
	return out
}

func TestHotChainChangeRealXray(t *testing.T) {
	n := newHotNet(t)

	t.Run("chain change during UDP flow", func(t *testing.T) {
		n.t = t
		n.flow.ResetGap()
		st := n.setChain("relay2")
		if st.ApplyMethod != ctl.ApplyHot || st.LastError != "" {
			t.Fatalf("status %+v", st)
		}
		if !waitUntil(10*time.Second, func() bool { return n.carried("relay2", n.srvXray) }) {
			t.Fatalf("traffic did not move to relay2\nrelay2:\n%s", n.relays["relay2"].String())
		}
		if !n.flow.WaitEchoes(20, 10*time.Second) {
			t.Fatal("the flow stopped after the chain change")
		}
		_, gap := n.flow.Stats()
		t.Logf("max gap between UDP echoes during the hot chain change: %v", gap)
		if gap > 2*time.Second {
			t.Fatalf("gap %v longer than 2s", gap)
		}
		if n.wg.CountCalls("listen-port awg1") != 1 || n.wg.CountCalls("down awg1") != 0 {
			t.Fatalf("WireGuard calls %v", n.wg.CallLog())
		}
		n.checkRunning()
	})

	t.Run("drift repaired by the periodic check", func(t *testing.T) {
		n.t = t
		ctx := context.Background()
		var tag string
		for _, it := range n.rt(n.cli).applied.layout.Outbounds {
			if xray.Logical(it.Tag) == "chain-1" {
				tag = it.Tag
			}
		}
		if err := n.cliAPI.RemoveOutbounds(ctx, []string{tag}); err != nil { // xray api rmo
			t.Fatal(err)
		}
		act, _ := n.cliAPI.List(ctx)
		for _, it := range act.Outbounds {
			if it.Tag == tag {
				t.Fatalf("rmo did not remove %s", tag)
			}
		}
		n.e.ReconcileNow(n.cli)
		n.checkRunning()
		if l := n.logs(n.cli); !strings.Contains(l, "repaired") {
			t.Fatalf("log does not mention the repair:\n%s", l)
		}
	})

	t.Run("first hop change rebuilds every downstream outbound", func(t *testing.T) {
		n.t = t
		n.setChain("relay1", "relay2")
		before := managedTags(n.checkRunning())
		n.flow.ResetGap()
		st := n.setChain("relay3", "relay2")
		if st.ApplyMethod != ctl.ApplyHot {
			t.Fatalf("status %+v", st)
		}
		after := managedTags(n.checkRunning())
		old := map[string]bool{}
		for _, tg := range before {
			old[tg] = true
		}
		changed := 0
		for _, tg := range after {
			if old[tg] {
				if l := xray.Logical(tg); l == "chain-1" || l == "chain-2" || l == "to-server" {
					t.Fatalf("outbound %s was not rebuilt (before %v, after %v)", tg, before, after)
				}
				continue
			}
			changed++
		}
		if changed != 3 {
			t.Fatalf("%d rebuilt outbounds, want 3 (before %v, after %v)", changed, before, after)
		}
		// first hop relay3 now dials the second hop relay2
		if !waitUntil(10*time.Second, func() bool { return n.carried("relay3", n.relayAddr["relay2"]) }) {
			t.Fatalf("traffic does not go through relay3\nrelay3:\n%s", n.relays["relay3"].String())
		}
		if !n.flow.WaitEchoes(10, 10*time.Second) {
			t.Fatal("the flow stopped")
		}
		_, gap := n.flow.Stats()
		t.Logf("max gap during the first-hop change: %v", gap)
	})

	t.Run("injected hot-update failure falls back to restart", func(t *testing.T) {
		n.t = t
		n.hook.setFailRmo(true)
		defer n.hook.setFailRmo(false)
		pid := n.rt(n.cli).xr.pid()
		st := n.setChain("relay1")
		if st.ApplyMethod != ctl.ApplyRestart || !strings.Contains(st.LastError, "hot update failed") {
			t.Fatalf("status %+v", st)
		}
		if np := n.rt(n.cli).xr.pid(); np == pid {
			t.Fatal("xray was not restarted")
		}
		n.checkRunning()
		if !n.flow.WaitEchoes(10, 20*time.Second) {
			t.Fatal("no traffic after the restart")
		}
	})

	t.Run("killed xray comes back with the new config", func(t *testing.T) {
		n.t = t
		st := n.setChain("relay2") // a hot update, then kill
		if st.ApplyMethod != ctl.ApplyHot {
			t.Fatalf("status %+v", st)
		}
		want := n.rt(n.cli).applied.layout
		pid := n.rt(n.cli).xr.pid()
		p, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Kill(); err != nil {
			t.Fatal(err)
		}
		if !waitUntil(20*time.Second, func() bool {
			x := n.rt(n.cli).xr
			return x.pid() != pid && x.running()
		}) {
			t.Fatalf("xray was not restarted after being killed\n%s", n.logs(n.cli))
		}
		var act *xray.Actual
		if !waitUntil(10*time.Second, func() bool { act, err = n.cliAPI.List(context.Background()); return err == nil }) {
			t.Fatalf("API of the restarted xray: %v", err)
		}
		if ops := xray.Reconcile(want, act); !ops.Empty() {
			t.Fatalf("the restarted xray does not run the new config: %+v", ops)
		}
		if !n.flow.WaitEchoes(10, 20*time.Second) {
			t.Fatal("no traffic after xray was restarted")
		}
	})
	n.t = t
}
