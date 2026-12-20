package core

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/netfile"
	"advancedwg/internal/wg"
)

func newApplyEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return NewOffline(st), dir
}

func stateBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// exampleNetwork parses examples/network.yaml (without the config fetch,
// which would try to reach the documentation address).
func exampleNetwork(t *testing.T) *ctl.Network {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "network.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	if err := os.WriteFile(filepath.Join(dir, "secrets", "office.token"), []byte("EXAMPLE-office-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := netfile.Parse(b, dir, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	for i := range n.Clients {
		n.Clients[i].Fetch = nil
	}
	return n
}

func mustApply(t *testing.T, e *Engine, n *ctl.Network, o ctl.ApplyOptions) *ctl.ApplyResult {
	t.Helper()
	res, err := e.Apply(context.Background(), n, o)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return res
}

func changeList(cs []ctl.Change) []string {
	var out []string
	for _, c := range cs {
		s := c.Action + " " + c.Kind + " " + c.Name
		if len(c.Fields) > 0 {
			s += " [" + strings.Join(c.Fields, ",") + "]"
		}
		out = append(out, s)
	}
	return out
}

func expectChanges(t *testing.T, got []ctl.Change, want ...string) {
	t.Helper()
	g := changeList(got)
	if len(want) == 0 && len(g) == 0 {
		return
	}
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("changes:\n got  %q\n want %q", g, want)
	}
}

func instByName(t *testing.T, e *Engine, name string) *config.Instance {
	t.Helper()
	in, err := findInstance(e.Store.Snapshot(), name)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// roundTrip exports, marshals and parses again.
func roundTrip(t *testing.T, e *Engine, secrets bool) *ctl.Network {
	t.Helper()
	n, err := e.Export(context.Background(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	b, err := netfile.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	back, err := netfile.Parse(b, ".", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return back
}

func addPeer(t *testing.T, e *Engine, server string) {
	t.Helper()
	_, pub, _ := wg.GenerateKeyPair()
	psk, _ := wg.GeneratePSK()
	in := instByName(t, e, server)
	err := e.Store.Update(func(d *config.Data) error {
		s := d.Instance(in.ID).Server
		s.Peers = append(s.Peers, config.Peer{Name: "phone", PublicKey: pub, PresharedKey: psk, IP: "10.66.0.2",
			RemoteAddr: "198.51.100.7", CreatedAt: time.Now().Add(-time.Hour), LastSeen: time.Now()})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestApplyCreateAndIdempotent(t *testing.T) {
	e, dir := newApplyEngine(t)
	res := mustApply(t, e, exampleNetwork(t), ctl.ApplyOptions{})
	expectChanges(t, res.Changes,
		"create node hop-link", "create node hop-socks",
		"create inbound reality-xhttp", "create inbound cdn-ws", "create inbound ss2022",
		"create server edge-server", "create client laptop", "create client office")

	d := e.Store.Snapshot()
	srv := instByName(t, e, "edge-server")
	if srv.Interface != "awg0" || !srv.AutoStart || srv.Server.XraySecurity != "reality" || srv.Server.RealitySNI != "www.example.com" || srv.XrayAPIPort == 0 {
		t.Fatalf("server: %+v %+v", srv, srv.Server)
	}
	laptop := instByName(t, e, "laptop").Client
	if laptop.ServerHost != "203.0.113.1" || laptop.Token != "EXAMPLE-join-token-not-real" || len(laptop.Fingerprint) != 64 {
		t.Fatalf("join not expanded: %+v", laptop)
	}
	office := instByName(t, e, "office").Client
	link, _ := findNode(d, "hop-link")
	socks, _ := findNode(d, "hop-socks")
	if office.Mode != config.ModeXray || office.Token != "EXAMPLE-office-token" || !reflect.DeepEqual(office.Chain, []string{link.ID, socks.ID}) {
		t.Fatalf("office: %+v", office)
	}
	if link.Name != "hop-link" || link.Protocol != "vless" || link.Security != "reality" || socks.Password != "example-password-not-real" {
		t.Fatalf("nodes: %+v %+v", link, socks)
	}

	before := stateBytes(t, dir)
	res = mustApply(t, e, exampleNetwork(t), ctl.ApplyOptions{})
	expectChanges(t, res.Changes)
	if !bytes.Equal(before, stateBytes(t, dir)) {
		t.Fatal("second apply rewrote state.json")
	}
}

func TestExportRoundTripSameState(t *testing.T) {
	e, dir := newApplyEngine(t)
	mustApply(t, e, exampleNetwork(t), ctl.ApplyOptions{})
	addPeer(t, e, "edge-server")
	for _, secrets := range []bool{false, true} {
		before := stateBytes(t, dir)
		n := roundTrip(t, e, secrets)
		if !secrets {
			if s := n.Servers[0]; s.Token != nil || s.PrivateKey != nil || s.TLSKey != nil || s.Peers != nil || s.RealityPrivateKey != nil {
				t.Fatalf("secrets exported: %+v", s)
			}
			if n.Clients[1].Token != nil || n.Nodes[1].Password != nil || n.Nodes[0].UUID != nil {
				t.Fatal("client/node secrets exported")
			}
		}
		if got := *n.Clients[1].Chain; !reflect.DeepEqual(got, []string{"hop-link", "hop-socks"}) {
			t.Fatalf("chain exported as %v", got)
		}
		res := mustApply(t, e, n, ctl.ApplyOptions{})
		expectChanges(t, res.Changes)
		if !bytes.Equal(before, stateBytes(t, dir)) {
			t.Fatalf("secrets=%v: apply(export) rewrote state.json", secrets)
		}
		// --prune with the full export deletes nothing either.
		res = mustApply(t, e, n, ctl.ApplyOptions{Prune: true, DryRun: true})
		expectChanges(t, res.Changes)
	}
}

func TestExportSecretsRecreatesIdentity(t *testing.T) {
	src, _ := newApplyEngine(t)
	mustApply(t, src, exampleNetwork(t), ctl.ApplyOptions{})
	addPeer(t, src, "edge-server")
	n := roundTrip(t, src, true)

	dst, dir := newApplyEngine(t)
	res := mustApply(t, dst, n, ctl.ApplyOptions{})
	if len(res.Changes) != 8 { // 2 nodes, 3 inbounds, 1 server, 2 clients
		t.Fatalf("changes: %q", changeList(res.Changes))
	}
	a, b := instByName(t, src, "edge-server").Server, instByName(t, dst, "edge-server").Server
	if a.PublicKey != b.PublicKey || a.PrivateKey != b.PrivateKey || a.Fingerprint != b.Fingerprint || a.TLSCert != b.TLSCert ||
		a.Token != b.Token || a.RealityPublicKey != b.RealityPublicKey || a.RealityPrivateKey != b.RealityPrivateKey ||
		a.RealityShortID != b.RealityShortID || a.XrayUUID != b.XrayUUID {
		t.Fatalf("server identity differs:\n%+v\n%+v", a, b)
	}
	ja, _ := json.Marshal(a.Peers)
	jb, _ := json.Marshal(b.Peers)
	if string(ja) != string(jb) || len(b.Peers) != 1 {
		t.Fatalf("peers differ:\n%s\n%s", ja, jb)
	}
	for _, name := range []string{"laptop", "office"} {
		ca, cb := instByName(t, src, name).Client, instByName(t, dst, name).Client
		if ca.PrivateKey != cb.PrivateKey || ca.PublicKey != cb.PublicKey || ca.Token != cb.Token || ca.Fingerprint != cb.Fingerprint {
			t.Fatalf("client %s differs", name)
		}
	}
	nd, _ := findNode(dst.Store.Snapshot(), "hop-link")
	if nd.UUID != "00000000-0000-4000-8000-000000000001" {
		t.Fatalf("node uuid: %q", nd.UUID)
	}
	before := stateBytes(t, dir)
	expectChanges(t, mustApply(t, dst, n, ctl.ApplyOptions{}).Changes)
	if !bytes.Equal(before, stateBytes(t, dir)) {
		t.Fatal("state rewritten")
	}
}

func TestApplyDryRunUpdatePrune(t *testing.T) {
	e, dir := newApplyEngine(t)
	mustApply(t, e, exampleNetwork(t), ctl.ApplyOptions{})

	n := exampleNetwork(t)
	n.Servers[0].MTU = ctl.Ptr(1400)
	n.Servers[0].Xray.Port = ctl.Ptr(9443)
	n.Clients[1].Chain = &[]string{"hop-socks", "hop-new"}
	n.Clients[0].Fetch = ctl.Ptr(true)
	n.Nodes = append(n.Nodes, ctl.NetNode{Name: "hop-new", Protocol: ctl.Ptr("http"), Address: ctl.Ptr("198.51.100.30"), Port: ctl.Ptr(3128)})
	n.Settings.XrayLogLevel = ctl.Ptr("info")
	want := []string{
		"update settings settings [xray_log_level]",
		"create node hop-new",
		"update server edge-server [mtu,xray.port]",
		"update client office [chain]",
	}

	before := stateBytes(t, dir)
	res := mustApply(t, e, n, ctl.ApplyOptions{DryRun: true})
	if !res.DryRun {
		t.Fatal("DryRun not reported")
	}
	expectChanges(t, res.Changes, append(want, "fetch client laptop")...)
	if !bytes.Equal(before, stateBytes(t, dir)) {
		t.Fatal("dry run wrote state.json")
	}

	n.Clients[0].Fetch = nil
	res = mustApply(t, e, n, ctl.ApplyOptions{})
	expectChanges(t, res.Changes, want...)
	if s := instByName(t, e, "edge-server").Server; s.MTU != 1400 || s.XrayPort != 9443 {
		t.Fatalf("not applied: %+v", s)
	}
	if e.Store.Settings().XrayLogLevel != "info" {
		t.Fatal("settings not applied")
	}

	// Secret update: a new WireGuard key; the public key is derived.
	priv, pub, _ := wg.GenerateKeyPair()
	n2 := &ctl.Network{Servers: []ctl.NetServer{{Name: "EDGE-server", PrivateKey: &priv}}}
	expectChanges(t, mustApply(t, e, n2, ctl.ApplyOptions{}).Changes, "update server EDGE-server [name,private_key]")
	if s := instByName(t, e, "edge-server").Server; s.PublicKey != pub {
		t.Fatal("public key not derived")
	}

	// Prune: keep one server and one node.
	n3 := &ctl.Network{
		Servers: []ctl.NetServer{{Name: "EDGE-server"}},
		Nodes:   []ctl.NetNode{{Name: "hop-socks"}},
	}
	expectChanges(t, mustApply(t, e, n3, ctl.ApplyOptions{}).Changes) // without --prune: nothing
	res = mustApply(t, e, n3, ctl.ApplyOptions{Prune: true})
	expectChanges(t, res.Changes,
		"delete node hop-link", "delete node hop-new",
		"delete inbound reality-xhttp", "delete inbound cdn-ws", "delete inbound ss2022",
		"delete client laptop", "delete client office")
	d := e.Store.Snapshot()
	if len(d.Instances) != 1 || len(d.Nodes) != 1 || d.Nodes[0].Name != "hop-socks" {
		t.Fatalf("after prune: %d instances, %d nodes", len(d.Instances), len(d.Nodes))
	}
}

func TestApplyValidationAbortsEverything(t *testing.T) {
	e, dir := newApplyEngine(t)
	ok := exampleNetwork(t)
	cases := []struct {
		name string
		edit func(n *ctl.Network)
		code ctl.Code
	}{
		{"bad mode", func(n *ctl.Network) { n.Clients[1].Mode = ctl.Ptr("bogus") }, ctl.CodeUsage},
		{"bad private key", func(n *ctl.Network) { n.Servers[0].PrivateKey = ctl.Ptr("nope") }, ctl.CodeUsage},
		{"bad reality key", func(n *ctl.Network) { n.Servers[0].RealityPrivateKey = ctl.Ptr("nope") }, ctl.CodeUsage},
		{"bad tls", func(n *ctl.Network) { n.Servers[0].TLSCert = ctl.Ptr("junk") }, ctl.CodeUsage},
		{"bad peer", func(n *ctl.Network) {
			n.Servers[0].Peers = &[]config.Peer{{Name: "x", PublicKey: "bad", IP: "10.66.0.2"}}
		}, ctl.CodeUsage},
		{"unknown chain node", func(n *ctl.Network) { n.Clients[1].Chain = &[]string{"missing"} }, ctl.CodeNotFound},
		{"port conflict", func(n *ctl.Network) {
			n.Servers = append(n.Servers, ctl.NetServer{Name: "second", WGPort: ctl.Ptr(51820)})
		}, ctl.CodeConflict},
		{"duplicate name", func(n *ctl.Network) { n.Clients[1].Name = "Laptop" }, ctl.CodeUsage},
		{"bad node", func(n *ctl.Network) { n.Nodes[1].Protocol = ctl.Ptr("gopher") }, ctl.CodeUsage},
		{"bad join", func(n *ctl.Network) { n.Clients[0].Join = ctl.Ptr("awg://x@h:1") }, ctl.CodeUsage},
		{"unresolved token_file", func(n *ctl.Network) { n.Clients[1].TokenFile = ctl.Ptr("x") }, ctl.CodeUsage},
	}
	before := stateBytes(t, dir)
	for _, c := range cases {
		n := exampleNetwork(t)
		c.edit(n)
		_, err := e.Apply(context.Background(), n, ctl.ApplyOptions{})
		if err == nil || ctl.CodeOf(err) != c.code {
			t.Fatalf("%s: got %v (%s), want %s", c.name, err, ctl.CodeOf(err), c.code)
		}
		if !bytes.Equal(before, stateBytes(t, dir)) {
			t.Fatalf("%s: state.json changed", c.name)
		}
	}
	// A client of the same name as an existing server is a conflict.
	mustApply(t, e, ok, ctl.ApplyOptions{})
	bad := &ctl.Network{Clients: []ctl.NetClient{{Name: "edge-server", Server: ctl.Ptr("203.0.113.1"), Token: ctl.Ptr("t")}}}
	if _, err := e.Apply(context.Background(), bad, ctl.ApplyOptions{}); ctl.CodeOf(err) != ctl.CodeConflict {
		t.Fatalf("kind mismatch: %v", err)
	}
}

func TestApplyFetchFailureIsWarning(t *testing.T) {
	e, _ := newApplyEngine(t)
	port, err := freePort() // nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	n := &ctl.Network{Clients: []ctl.NetClient{{Name: "c1", Server: ctl.Ptr("127.0.0.1"), APIPort: &port,
		Token: ctl.Ptr("tok"), Fetch: ctl.Ptr(true)}}}
	res := mustApply(t, e, n, ctl.ApplyOptions{})
	expectChanges(t, res.Changes, "create client c1")
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "c1") {
		t.Fatalf("warnings: %q", res.Warnings)
	}
}

func TestExportDuplicateNodeNames(t *testing.T) {
	e, _ := newApplyEngine(t)
	err := e.Store.Update(func(d *config.Data) error {
		for i := 0; i < 2; i++ {
			d.Nodes = append(d.Nodes, &config.Node{ID: config.NewID(), Name: "Dup", Protocol: "socks", Address: "198.51.100.1", Port: 1080})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Export(context.Background(), false)
	if ctl.CodeOf(err) != ctl.CodeConflict || !strings.Contains(err.Error(), `"Dup"`) {
		t.Fatalf("got %v", err)
	}
}
