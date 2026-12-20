package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/netfile"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// fullNetwork fills an engine with entries that use every field, with
// non-default values and with zero values where zero is a real setting
// (alter_id 0, autostart false, empty chain, pin_cert false, port and
// connect_port 0, empty optional strings ...).
func fullNetwork(t *testing.T, e *Engine) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := func(n string) string {
		p := filepath.Join(dir, n)
		must(os.WriteFile(p, []byte("x"), 0o600))
		return p
	}
	_, err := e.UpdateSettings(ctx, ctl.SettingsOptions{XrayPath: ctl.Ptr(path("xray.exe")), WGQuickPath: ctl.Ptr(path("wg-quick")),
		WGPath: ctl.Ptr(path("wg")), XrayLogLevel: ctl.Ptr("debug"), Language: ctl.Ptr("zh")})
	must(err)

	_, rpub, _ := xray.RealityKeyPair()
	nodes := []*config.Node{
		{Name: "vm0", Protocol: "vmess", Address: "vm0.example", Port: 443, UUID: xray.NewUUID(), AlterID: 0, Network: "ws",
			Path: "/ws", Host: "h.example", Security: "tls", SNI: "sni.example", ALPN: "h2,http/1.1", Fingerprint: "chrome"},
		{Name: "vm4", Protocol: "vmess", Address: "vm4.example", Port: 8443, UUID: xray.NewUUID(), AlterID: 4, Method: "aes-128-gcm",
			Network: "tcp", Security: "tls", PinCertSHA256: testPin},
		{Name: "vl", Protocol: "vless", Address: "2001:db8::1", Port: 443, UUID: xray.NewUUID(), Flow: "xtls-rprx-vision",
			Network: "tcp", Security: "reality", SNI: "www.example.com", Fingerprint: "firefox", PublicKey: rpub, ShortID: "ab12", SpiderX: "/x"},
		{Name: "tj", Protocol: "trojan", Address: "tj.example", Port: 443, Password: "pa:ss@w#rd", Network: "grpc", Path: "svc",
			Security: "tls"},
		{Name: "ss", Protocol: "shadowsocks", Address: "ss.example", Port: 8388, Method: "aes-256-gcm", Password: "secret",
			Network: "tcp", Security: "none"},
		{Name: "so", Protocol: "socks", Address: "127.0.0.1", Port: 1080, Username: "u", Password: "p", Network: "tcp", Security: "none"},
		{Name: "hp", Protocol: "http", Address: "127.0.0.1", Port: 3128, Network: "tcp", Security: "none"},
		{Name: "hs", Protocol: "http", Address: "proxy.example", Port: 443, Network: "tcp", Security: "tls", SNI: "sni.example"},
		{Name: "vm-hdr", Protocol: "vmess", Address: "10.0.0.9", Port: 80, UUID: xray.NewUUID(), Network: "tcp", HeaderType: "http",
			Host: "a.example,b.example", Path: "/a", Security: "none"},
	}
	for _, n := range nodes {
		_, err := e.SaveNode(ctx, n)
		must(err)
	}

	cert, key := writeCert(t)
	inbounds := []*config.InboundProfile{
		{Name: "ws-tls", InboundSpec: config.InboundSpec{Protocol: "vless", Port: 9443, Network: "ws", Path: "/p", Host: "cdn.example",
			Security: "tls", CertFile: cert, KeyFile: key, ALPN: "http/1.1", PinCert: true, ConnectAddress: "cdn.example",
			ConnectPort: 443, SNI: "cdn.example", Fingerprint: "safari"}},
		{Name: "vm-xhttp", InboundSpec: config.InboundSpec{Protocol: "vmess", Network: "xhttp", Security: "tls", CertFile: cert, KeyFile: key}},
		{Name: "reality", InboundSpec: config.InboundSpec{Protocol: "vless", Network: "grpc", Security: "reality",
			RealityDest: "www.example.com:443", RealityServerNames: "www.example.com,example.com", SNI: "example.com"}},
		{Name: "trojan", InboundSpec: config.InboundSpec{Protocol: "trojan", Network: "tcp", Security: "tls", CertFile: cert, KeyFile: key}},
		{Name: "ss22", InboundSpec: config.InboundSpec{Protocol: "shadowsocks", Method: "2022-blake3-aes-256-gcm"}},
	}
	for _, p := range inbounds {
		_, err := e.SaveInbound(ctx, p)
		must(err)
	}

	_, err = e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s-auto"), Interface: ctl.Ptr("wgs0"), APIPort: ctl.Ptr(7701),
		WGPort: ctl.Ptr(51901), Subnet: ctl.Ptr("10.70.0.0/24"), MTU: ctl.Ptr(1380), XrayPort: ctl.Ptr(9701),
		RealityDest: ctl.Ptr("www.example.com:443"), RealitySNI: ctl.Ptr("www.example.com"), AutoStart: ctl.Ptr(true)})
	must(err)
	_, err = e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s-none"), APIPort: ctl.Ptr(7702), WGPort: ctl.Ptr(51902),
		XrayPort: ctl.Ptr(9702), XraySecurity: ctl.Ptr("none"), AutoStart: ctl.Ptr(false)})
	must(err)
	_, err = e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s-copy"), APIPort: ctl.Ptr(7703), WGPort: ctl.Ptr(51903),
		Inbound: ctl.Ptr("ws-tls")})
	must(err)
	_, err = e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s-off"), APIPort: ctl.Ptr(7704), WGPort: ctl.Ptr(51904),
		XrayPort: ctl.Ptr(9704), XrayEnabled: ctl.Ptr(false), Inbound: ctl.Ptr("vm-xhttp")})
	must(err)
	_, pub, _ := wg.GenerateKeyPair()
	must(e.Store.Update(func(d *config.Data) error {
		for _, in := range d.Instances {
			if in.Name == "s-auto" {
				in.Server.Peers = []config.Peer{{Name: "p1", PublicKey: pub, IP: "10.70.0.2",
					CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), LastSeen: time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)}}
			}
		}
		return nil
	}))

	_, err = e.CreateClient(ctx, ctl.ClientOptions{Name: ctl.Ptr("c-xray"), Interface: ctl.Ptr("wgc0"), ServerHost: ctl.Ptr("srv.example"),
		APIPort: ctl.Ptr(7701), Token: ctl.Ptr("tok-1"), Fingerprint: ctl.Ptr(strings.Repeat("ab", 32)), Mode: ctl.Ptr("xray"),
		LocalPort: ctl.Ptr(51841), Chain: &[]string{"vl", "so"}, AutoStart: ctl.Ptr(true)})
	must(err)
	_, err = e.CreateClient(ctx, ctl.ClientOptions{Name: ctl.Ptr("c-direct"), ServerHost: ctl.Ptr("2001:db8::2"),
		Token: ctl.Ptr("tok-2"), AutoStart: ctl.Ptr(false)})
	must(err)
	_, err = e.CreateClient(ctx, ctl.ClientOptions{Name: ctl.Ptr("c-nochain"), ServerHost: ctl.Ptr("srv.example"), APIPort: ctl.Ptr(7702),
		Token: ctl.Ptr("tok-3"), Mode: ctl.Ptr("xray"), LocalPort: ctl.Ptr(51842), Chain: &[]string{}})
	must(err)
}

func exportYAML(t *testing.T, e *Engine, secrets bool) []byte {
	t.Helper()
	n, err := e.Export(context.Background(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	b, err := netfile.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parseYAML(t *testing.T, b []byte) *ctl.Network {
	t.Helper()
	n, err := netfile.Parse(b, ".", func(string) string { return "" })
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return n
}

// TestExportApplyRoundTripEveryField: export -> apply into an empty data
// directory -> export gives the same bytes (with and without secrets), and a
// repeat apply changes nothing.
func TestExportApplyRoundTripEveryField(t *testing.T) {
	src, _ := newApplyEngine(t)
	fullNetwork(t, src)
	for _, secrets := range []bool{true, false} {
		y := exportYAML(t, src, secrets)
		n := parseYAML(t, y)
		if !secrets {
			// Without secrets a new client needs its token from elsewhere
			// (token_env, token_file) and a new node its credentials.
			for i := range n.Clients {
				n.Clients[i].Token = ctl.Ptr("tok")
			}
			for i := range n.Nodes {
				nd, err := src.Node(context.Background(), n.Nodes[i].Name)
				if err != nil {
					t.Fatal(err)
				}
				n.Nodes[i].UUID, n.Nodes[i].Password = optStr(nd.UUID), optStr(nd.Password)
			}
		}
		dst, dir := newApplyEngine(t)
		mustApply(t, dst, n, ctl.ApplyOptions{})
		if got := exportYAML(t, dst, secrets); !bytes.Equal(got, y) {
			t.Errorf("secrets=%v: export after apply differs:\n--- source\n%s\n--- applied\n%s", secrets, y, got)
		}
		before := stateBytes(t, dir)
		expectChanges(t, mustApply(t, dst, n, ctl.ApplyOptions{}).Changes)
		if !bytes.Equal(before, stateBytes(t, dir)) {
			t.Errorf("secrets=%v: repeat apply rewrote state.json", secrets)
		}
		// and the source is unchanged by its own export
		expectChanges(t, mustApply(t, src, parseYAML(t, exportYAML(t, src, secrets)), ctl.ApplyOptions{DryRun: true}).Changes)
	}
}

// TestExportRestoresZeroValues: an export applied to a state where values
// were changed since brings back the exported values, also where the
// exported value is a zero value (alter_id 0, empty chain, pin_cert false,
// port 0 ...).
func TestExportRestoresZeroValues(t *testing.T) {
	e, _ := newApplyEngine(t)
	fullNetwork(t, e)
	ctx := context.Background()
	want := exportYAML(t, e, true)

	// change every value that has a meaningful zero to a non-zero value
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	nd, err := e.Node(ctx, "vm0")
	must(err)
	nd.AlterID, nd.Method, nd.PinCertSHA256 = 7, "aes-128-gcm", testPin
	_, err = e.SaveNode(ctx, nd)
	must(err)
	nd, err = e.Node(ctx, "vm4") // empty strings that apply to a TLS node
	must(err)
	nd.SNI, nd.ALPN, nd.Fingerprint = "s.example", "h2", "chrome"
	_, err = e.SaveNode(ctx, nd)
	must(err)
	p, err := e.Inbound(ctx, "vm-xhttp")
	must(err)
	p.Port, p.ConnectPort, p.PinCert = 9999, 8443, true
	p.Host, p.ALPN, p.ConnectAddress, p.SNI, p.Fingerprint = "h.example", "h2", "c.example", "s.example", "firefox"
	_, err = e.SaveInbound(ctx, p)
	must(err)
	_, err = e.UpdateClient(ctx, "c-nochain", ctl.ClientOptions{Chain: &[]string{"vl"}, AutoStart: ctl.Ptr(true)})
	must(err)
	_, err = e.UpdateClient(ctx, "c-direct", ctl.ClientOptions{Chain: &[]string{"so"}})
	must(err)
	_, err = e.UpdateServer(ctx, "s-none", ctl.ServerOptions{AutoStart: ctl.Ptr(true)})
	must(err)
	_, err = e.UpdateServer(ctx, "s-off", ctl.ServerOptions{XrayEnabled: ctl.Ptr(true)})
	must(err)
	must(e.Store.Update(func(d *config.Data) error {
		for _, in := range d.Instances {
			if in.Name == "s-copy" {
				in.Server.XrayInbound.PinCert = false
				in.Server.XrayInbound.ConnectPort = 0
				in.Server.XrayInbound.ALPN = ""
			}
			if in.Name == "s-off" {
				in.Server.XrayInbound.ConnectPort = 1234
				in.Server.XrayInbound.PinCert = true
			}
		}
		return nil
	}))

	mustApply(t, e, parseYAML(t, want), ctl.ApplyOptions{})
	if got := exportYAML(t, e, true); !bytes.Equal(got, want) {
		t.Errorf("applying the export did not restore the exported state:\n--- export\n%s\n--- after apply\n%s", want, got)
	}
}

// TestExportWritesApplicableFields: export writes every field that applies to
// a node's or inbound's variant (also when empty) and leaves out the rest.
func TestExportWritesApplicableFields(t *testing.T) {
	e, _ := newApplyEngine(t)
	fullNetwork(t, e)
	n, err := e.Export(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[string]ctl.NetNode{}
	for _, nd := range n.Nodes {
		nodes[nd.Name] = nd
	}
	set := func(p *string) bool { return p != nil }
	vm4, so, vl := nodes["vm4"], nodes["so"], nodes["vl"]
	if !set(vm4.SNI) || !set(vm4.ALPN) || !set(vm4.Fingerprint) || !set(vm4.HeaderType) || set(vm4.Flow) || set(vm4.Path) || set(vm4.Host) ||
		set(vm4.PublicKey) || vm4.AllowInsecure != nil || vm4.UUID != nil {
		t.Errorf("vm4 (vmess tcp tls): %+v", vm4)
	}
	if !set(so.Username) || set(so.SNI) || set(so.Method) || set(so.Flow) || so.AlterID != nil {
		t.Errorf("so (socks): %+v", so)
	}
	if !set(vl.Flow) || !set(vl.SpiderX) || !set(vl.ShortID) || set(vl.ALPN) || set(vl.PinCertSHA256) || set(vl.Method) {
		t.Errorf("vl (vless reality): %+v", vl)
	}
	ins := map[string]ctl.NetInbound{}
	for _, p := range n.Inbounds {
		ins[p.Name] = p
	}
	if x := ins["vm-xhttp"]; !set(x.Host) || !set(x.ALPN) || !set(x.SNI) || !set(x.ConnectAddress) || set(x.RealityDest) || set(x.Method) || x.PinCert == nil {
		t.Errorf("vm-xhttp (vmess xhttp tls): %+v", x)
	}
	if x := ins["ss22"]; !set(x.Method) || set(x.Path) || set(x.SNI) || set(x.CertFile) || x.PinCert != nil || x.UUID != nil {
		t.Errorf("ss22: %+v", x)
	}
}
