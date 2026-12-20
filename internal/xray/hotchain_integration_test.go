package xray

// Hot update of the relay chain through `xray api` while a UDP "WireGuard"
// flow keeps running (needs XRAY_BIN).
//
// Observed with xray 26.11.9: dokodemo-door keeps one UDP session per source
// address, and that session stays bound to the outbound that was chosen when
// it started. Removing that outbound (rmo) does not close the session: it
// keeps running through the old relay for as long as packets keep flowing
// (WireGuard keepalives keep it alive forever). Only a flow from a new source
// port is routed through the new outbound, which is why the engine rotates the
// WireGuard listen port after a hot chain change.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"advancedwg/internal/config"
)

// udpFlow sends a packet every interval from one UDP socket to the target
// and records when echoes come back. Switch replaces the socket (a new
// source port, like a WireGuard listen-port rotation).
type udpFlow struct {
	target string
	mu     sync.Mutex
	conn   net.Conn
	last   time.Time // last echo
	maxGap time.Duration
	got    int
	stop   chan struct{}
	done   chan struct{}
}

func startUDPFlow(t *testing.T, port int, interval time.Duration) *udpFlow {
	t.Helper()
	f := &udpFlow{target: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), stop: make(chan struct{}), done: make(chan struct{})}
	if err := f.Switch(); err != nil {
		t.Fatal(err)
	}
	go f.send(interval)
	t.Cleanup(f.Stop)
	return f
}

// Switch moves the flow to a new socket (new source port).
func (f *udpFlow) Switch() error {
	c, err := net.Dial("udp", f.target)
	if err != nil {
		return err
	}
	f.mu.Lock()
	old := f.conn
	f.conn = c
	f.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go f.read(c)
	return nil
}

// LocalPort is the current source port.
func (f *udpFlow) LocalPort() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn.LocalAddr().(*net.UDPAddr).Port
}

func (f *udpFlow) send(interval time.Duration) {
	defer close(f.done)
	t := time.NewTicker(interval)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-f.stop:
			return
		case <-t.C:
		}
		f.mu.Lock()
		c := f.conn
		f.mu.Unlock()
		_, _ = c.Write([]byte(fmt.Sprintf("wg-packet-%d", i)))
	}
}

func (f *udpFlow) read(c net.Conn) {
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
		if !f.last.IsZero() {
			if g := now.Sub(f.last); g > f.maxGap {
				f.maxGap = g
			}
		}
		f.last = now
		f.got++
		f.mu.Unlock()
	}
}

// Stats returns the number of echoes and the longest gap between two echoes
// (including the time since the last one).
func (f *udpFlow) Stats() (int, time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.maxGap
	if !f.last.IsZero() {
		if s := time.Since(f.last); s > g {
			g = s
		}
	}
	return f.got, g
}

// ResetGap restarts the gap measurement.
func (f *udpFlow) ResetGap() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maxGap = 0
}

// WaitEchoes waits until at least n more echoes arrived.
func (f *udpFlow) WaitEchoes(n int, d time.Duration) bool {
	start, _ := f.Stats()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if got, _ := f.Stats(); got >= start+n {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func (f *udpFlow) Stop() {
	select {
	case <-f.stop:
		return
	default:
	}
	close(f.stop)
	<-f.done
	f.mu.Lock()
	if f.conn != nil {
		f.conn.Close()
	}
	f.mu.Unlock()
}

func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}

func applyLayout(t *testing.T, c *APIClient, want *Layout) *Ops {
	t.Helper()
	ctx := context.Background()
	act, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ops := Reconcile(want, act)
	raws := func(items []Item) []json.RawMessage {
		var r []json.RawMessage
		for _, it := range items {
			r = append(r, it.Raw)
		}
		return r
	}
	if err := c.AddOutbounds(ctx, raws(ops.AddOutbounds)); err != nil {
		t.Fatal(err)
	}
	if err := c.AddRules(ctx, raws(ops.AddRules)); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveRules(ctx, ops.RemoveRules); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveOutbounds(ctx, ops.RemoveOutbounds); err != nil {
		t.Fatal(err)
	}
	after, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rest := Reconcile(want, after); !rest.Empty() {
		t.Fatalf("running xray differs from the desired layout after the update: %+v", rest)
	}
	return ops
}

// TestIntegrationHotChainChange changes the relay chain relay1 -> relay2 of a
// running client xray with ado/adrules/rmrules/rmo during a continuous UDP
// flow, and documents what happens to the existing UDP session.
func TestIntegrationHotChainChange(t *testing.T) {
	bin := xrayBin(t)
	wgPort := udpEcho(t)
	srvPort := tcpPort(t)
	uuid := NewUUID()
	srvCfg, err := BuildServerConfig(ServerParams{Port: srvPort, WGPort: wgPort, UUID: uuid, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	startXray(t, bin, srvCfg, &syncBuf{})
	r1Port, r1Log := socksNodeServer(t, bin)
	r2Port, r2Log := socksNodeServer(t, bin)
	relay1 := &config.Node{Name: "relay1", Protocol: "socks", Address: "127.0.0.1", Port: r1Port}
	relay2 := &config.Node{Name: "relay2", Protocol: "socks", Address: "127.0.0.1", Port: r2Port}

	localPort, apiPort := tcpPort(t), tcpPort(t)
	build := func(chain ...*config.Node) []byte {
		b, err := BuildClientConfig(ClientParams{LocalPort: localPort, WGPort: wgPort, ServerHost: "127.0.0.1",
			Server: config.XrayParams{Port: srvPort, UUID: uuid, Security: "none"}, Chain: chain, APIPort: apiPort})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cfg1 := build(relay1)
	cliLog := &syncBuf{}
	startXray(t, bin, cfg1, cliLog)
	api := NewAPIClient(bin, apiPort)
	srvAddr := "127.0.0.1:" + strconv.Itoa(srvPort)

	flow := startUDPFlow(t, localPort, 50*time.Millisecond)
	if !flow.WaitEchoes(3, 20*time.Second) {
		t.Fatalf("no UDP round trip through relay1\nclient log:\n%s", cliLog.String())
	}
	if !strings.Contains(r1Log.String(), srvAddr) || strings.Contains(r2Log.String(), srvAddr) {
		t.Fatalf("expected the flow on relay1 only\nrelay1:\n%s\nrelay2:\n%s", r1Log.String(), r2Log.String())
	}

	l2, err := ParseLayout(build(relay2))
	if err != nil {
		t.Fatal(err)
	}
	flow.ResetGap()
	ops := applyLayout(t, api, l2)
	t.Logf("hot update: +%d/-%d outbounds, +%d/-%d rules", len(ops.AddOutbounds), len(ops.RemoveOutbounds), len(ops.AddRules), len(ops.RemoveRules))

	// the existing session (same source port) keeps working ...
	if !flow.WaitEchoes(20, 10*time.Second) {
		t.Fatalf("the existing UDP session broke after the hot update")
	}
	_, gap := flow.Stats()
	t.Logf("existing session: max gap %v during the update", gap)
	// ... but it stays on the old relay
	time.Sleep(2 * time.Second)
	sticky := !strings.Contains(r2Log.String(), srvAddr)
	t.Logf("existing UDP session still on relay1 after rmo: %v", sticky)

	// a new source port (= WireGuard listen-port rotation) uses the new chain
	flow.ResetGap()
	if err := flow.Switch(); err != nil {
		t.Fatal(err)
	}
	if !flow.WaitEchoes(20, 20*time.Second) {
		t.Fatalf("no UDP round trip from a new source port after the hot update\nclient log:\n%s", cliLog.String())
	}
	if !waitFor(5*time.Second, func() bool { return strings.Contains(r2Log.String(), srvAddr) }) {
		t.Fatalf("traffic from a new source port did not go through relay2\nrelay2:\n%s\nclient log:\n%s", r2Log.String(), cliLog.String())
	}
	_, gap = flow.Stats()
	t.Logf("after switching the source port: max gap %v", gap)
	if gap > 2*time.Second {
		t.Fatalf("gap %v after switching the source port", gap)
	}
}
