package core

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// writeCert writes a PEM certificate and key (the config service's own
// generator is good enough for an Xray TLS inbound).
func writeCert(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	cert, key, _, err := api.GenerateCert()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, []byte(cert), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func saveInbound(t *testing.T, e *Engine, p *config.InboundProfile) *ctl.InboundResult {
	t.Helper()
	res, err := e.SaveInbound(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestInboundLibraryCRUD(t *testing.T) {
	e, _ := newApplyEngine(t)
	ctx := context.Background()
	res := saveInbound(t, e, &config.InboundProfile{Name: " ss ", InboundSpec: config.InboundSpec{Protocol: "shadowsocks"}})
	p := res.Inbound
	if p.ID == "" || p.Name != "ss" || p.Method != xray.SS2022Methods[0] || p.Password == "" || p.Network != "tcp" || len(res.Warnings) != 0 {
		t.Fatalf("saved: %+v %v", p, res.Warnings)
	}
	for _, ref := range []string{"SS", p.ID} {
		if got, err := e.Inbound(ctx, ref); err != nil || got.ID != p.ID {
			t.Fatalf("lookup %q: %v", ref, err)
		}
	}
	if _, err := e.Inbound(ctx, "missing"); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Fatalf("missing: %v", err)
	}
	// names are unique; "auto" is reserved; invalid specs are usage errors
	if _, err := e.SaveInbound(ctx, &config.InboundProfile{Name: "SS", InboundSpec: config.InboundSpec{Protocol: "vmess"}}); ctl.CodeOf(err) != ctl.CodeConflict {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := e.SaveInbound(ctx, &config.InboundProfile{Name: "Auto", InboundSpec: config.InboundSpec{Protocol: "vmess"}}); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("reserved: %v", err)
	}
	if _, err := e.SaveInbound(ctx, &config.InboundProfile{Name: "x", InboundSpec: config.InboundSpec{Protocol: "vless", Network: "kcp"}}); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("kcp: %v", err)
	}
	// a TLS entry whose files cannot be read is saved with a warning
	res = saveInbound(t, e, &config.InboundProfile{Name: "tls", InboundSpec: config.InboundSpec{Protocol: "trojan", Security: "tls",
		CertFile: filepath.Join(t.TempDir(), "missing.pem"), KeyFile: filepath.Join(t.TempDir(), "missing.key")}})
	if len(res.Warnings) != 2 || !strings.Contains(res.Warnings[0], "missing.pem") {
		t.Fatalf("warnings: %q", res.Warnings)
	}
	// update keeps the ID and generated secrets
	upd := config.Clone(p)
	upd.Port = 8388
	res = saveInbound(t, e, upd)
	if res.Inbound.ID != p.ID || res.Inbound.Password != p.Password || res.Inbound.Port != 8388 {
		t.Fatalf("update: %+v", res.Inbound)
	}
	if all, _ := e.Inbounds(ctx); len(all) != 2 {
		t.Fatalf("inbounds: %d", len(all))
	}
	if err := e.DeleteInbound(ctx, "ss"); err != nil {
		t.Fatal(err)
	}
	if err := e.DeleteInbound(ctx, "ss"); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestServerCopiesInbound(t *testing.T) {
	e, _ := newApplyEngine(t)
	ctx := context.Background()
	cert, key := writeCert(t)
	lib := saveInbound(t, e, &config.InboundProfile{Name: "cdn-ws", InboundSpec: config.InboundSpec{Protocol: "vless",
		Security: "tls", Network: "ws", Port: 9443, CertFile: cert, KeyFile: key, Host: "cdn.example.com",
		ConnectAddress: "cdn.example.com", ConnectPort: 443}}).Inbound

	v, err := e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s1"), XrayEnabled: ctl.Ptr(false), Inbound: ctl.Ptr("CDN-WS")})
	if err != nil {
		t.Fatal(err)
	}
	sc := v.Instance.Server
	if sc.XrayInbound == nil || sc.XrayInboundFrom != "cdn-ws" || sc.XrayPort != 9443 || sc.XrayEnabled ||
		sc.XrayInbound.Port != 0 || sc.XrayInbound.UUID != lib.UUID || sc.XrayInbound.Path != lib.Path {
		t.Fatalf("copy: %+v %+v", sc, sc.XrayInbound)
	}
	// picking an entry enables Xray unless told otherwise; an explicit port wins over the entry's
	v, err = e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s2"), APIPort: ctl.Ptr(7601), WGPort: ctl.Ptr(51821),
		XrayPort: ctl.Ptr(9444), Inbound: ctl.Ptr(lib.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if s := v.Instance.Server; !s.XrayEnabled || s.XrayPort != 9444 {
		t.Fatalf("s2: enabled %v port %d", s.XrayEnabled, s.XrayPort)
	}
	// the copy is independent of the library entry
	changed := config.Clone(lib)
	changed.Path = "/other"
	saveInbound(t, e, changed)
	if err := e.DeleteInbound(ctx, "cdn-ws"); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.Instance(ctx, "s2")
	if cur.Instance.Server.XrayInbound == nil || cur.Instance.Server.XrayInbound.Path != lib.Path {
		t.Fatalf("copy followed the library: %+v", cur.Instance.Server.XrayInbound)
	}
	// the copy builds the server's xray config; auto REALITY is untouched
	nd, err := buildDesired(e.Store.Snapshot(), cur.Instance)
	if err != nil {
		t.Fatal(err)
	}
	certJSON, _ := json.Marshal(cert)
	if !strings.Contains(string(nd.xray), `"wsSettings"`) || !strings.Contains(string(nd.xray), `"certificateFile": `+string(certJSON)) ||
		!strings.Contains(nd.xrayDesc, "vless + ws + tls") {
		t.Fatalf("server config:\n%s", nd.xray)
	}
	if err := checkXrayFiles(nd); err != nil {
		t.Fatal(err)
	}
	// clients receive the copied parameters
	p := XrayClientParams(cur.Instance.Server)
	if p.Protocol != "vless" || p.Network != "ws" || p.ConnectAddress != "cdn.example.com" || p.ConnectPort != 443 || p.SNI != "cdn.example.com" {
		t.Fatalf("params: %+v", p)
	}
	// unknown entry: not found; back to auto
	if _, err := e.UpdateServer(ctx, "s2", ctl.ServerOptions{Inbound: ctl.Ptr("nope")}); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Fatalf("unknown inbound: %v", err)
	}
	before := cur.Instance.Server
	v, err = e.UpdateServer(ctx, "s2", ctl.ServerOptions{Inbound: ctl.Ptr("auto")})
	if err != nil {
		t.Fatal(err)
	}
	if v.Instance.Server.XrayInbound != nil || v.Instance.Server.XrayInboundFrom != "" {
		t.Fatal("auto did not drop the copy")
	}
	if !ClientParamsChanged(before, v.Instance.Server) || ClientParamsChanged(v.Instance.Server, v.Instance.Server) {
		t.Fatal("ClientParamsChanged")
	}
	if p := XrayClientParams(v.Instance.Server); p.Protocol != "vless" || p.Security != "reality" || p.Network != "" {
		t.Fatalf("auto params: %+v", p)
	}
	// port conflicts are checked for the copied port too
	saveInbound(t, e, &config.InboundProfile{Name: "clash", InboundSpec: config.InboundSpec{Protocol: "vmess", Port: 7601}})
	if _, err := e.UpdateServer(ctx, "s2", ctl.ServerOptions{Inbound: ctl.Ptr("clash")}); ctl.CodeOf(err) != ctl.CodeConflict {
		t.Fatalf("port conflict: %v", err)
	}
}

func TestOldStateUnchanged(t *testing.T) {
	// a server without a copied inbound and data without a library write no new keys
	in, err := NewServerInstance()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(&config.Data{Instances: []*config.Instance{in}})
	for _, k := range []string{"xray_inbound", `"inbounds"`} {
		if bytes.Contains(b, []byte(k)) {
			t.Fatalf("%s written for an old-style state:\n%s", k, b)
		}
	}
}

func TestCheckPlaintext(t *testing.T) {
	cases := []struct {
		p    config.XrayParams
		host string
		ok   bool
	}{
		{config.XrayParams{Security: "none"}, "203.0.113.1", false}, // pre-0.4 params: VLESS
		{config.XrayParams{Protocol: "vless", Security: "none"}, "192.168.1.2", true},
		{config.XrayParams{Protocol: "vless", Security: "reality"}, "203.0.113.1", true},
		{config.XrayParams{Protocol: "trojan", Security: "none"}, "203.0.113.1", false},
		{config.XrayParams{Protocol: "trojan", Security: "tls"}, "203.0.113.1", true},
		{config.XrayParams{Protocol: "vmess", Security: "none"}, "203.0.113.1", true},
		{config.XrayParams{Protocol: "shadowsocks", Security: "none"}, "203.0.113.1", true},
		// the connect address is what is dialed
		{config.XrayParams{Protocol: "vless", Security: "none", ConnectAddress: "10.0.0.1"}, "203.0.113.1", true},
		{config.XrayParams{Protocol: "vless", Security: "none", ConnectAddress: "cdn.example.com"}, "10.0.0.1", false},
	}
	for i, c := range cases {
		err := CheckPlaintext(&c.p, c.host)
		if (err == nil) != c.ok {
			t.Errorf("case %d %+v %s: %v", i, c.p, c.host, err)
		}
		if err != nil && ctl.CodeOf(err) != ctl.CodeUsage {
			t.Errorf("case %d: code %s", i, ctl.CodeOf(err))
		}
	}
}

// TestRegisterCopiedInbound: a client fetching from a server with a copied
// TLS inbound receives its parameters, including the certificate pin.
func TestRegisterCopiedInbound(t *testing.T) {
	e, _ := newApplyEngine(t)
	ctx := context.Background()
	cert, key := writeCert(t)
	saveInbound(t, e, &config.InboundProfile{Name: "t", InboundSpec: config.InboundSpec{Protocol: "trojan", Security: "tls",
		CertFile: cert, KeyFile: key, SNI: "vpn.example.com", PinCert: true}})
	v, err := e.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s"), Inbound: ctl.Ptr("t")})
	if err != nil {
		t.Fatal(err)
	}
	_, pub, _ := wg.GenerateKeyPair()
	r := &registrar{e: e, id: v.Instance.ID}
	rc, err := r.Register(api.RegisterRequest{Token: v.Instance.Server.Token, Name: "c", PublicKey: pub}, "198.51.100.9")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := xray.CertSHA256(cert)
	x := rc.Xray
	if x == nil || x.Protocol != "trojan" || x.Security != "tls" || x.Password != v.Instance.Server.XrayInbound.Password ||
		x.SNI != "vpn.example.com" || x.PinnedCertSHA256 != want || len(want) != 64 || x.Port != v.Instance.Server.XrayPort {
		t.Fatalf("params: %+v", x)
	}
	// a client builds a working config from them
	if _, err := xray.BuildClientConfig(xray.ClientParams{LocalPort: 51821, WGPort: rc.WGPort, ServerHost: "203.0.113.1", Server: *x}); err != nil {
		t.Fatal(err)
	}
	// a missing certificate fails the fetch (and the server's xray start) clearly
	if err := os.Remove(cert); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Register(api.RegisterRequest{Token: v.Instance.Server.Token, Name: "c", PublicKey: pub}, "198.51.100.9"); err == nil {
		t.Fatal("fetch with a missing certificate succeeded")
	}
	in, _ := e.Store.Instance(v.Instance.ID)
	nd, err := buildDesired(e.Store.Snapshot(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkXrayFiles(nd); err == nil || !strings.Contains(err.Error(), "cert.pem") {
		t.Fatalf("missing certificate: %v", err)
	}
}

// TestRuntimeInboundSwitchRestartsXray: changing a running server's inbound
// is a static-layout change (restart); a missing certificate fails clearly.
func TestRuntimeInboundSwitchRestartsXray(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	srv := env.addServer()
	if _, err := env.e.UpdateServer(ctx, srv.ID, ctl.ServerOptions{XrayEnabled: ctl.Ptr(true), XrayPort: ctl.Ptr(freeTCP(t))}); err != nil {
		t.Fatal(err)
	}
	env.fx.mu.Lock()
	env.fx.id = srv.ID
	env.fx.mu.Unlock()
	env.start(srv.ID)
	env.waitSynced(srv.ID)

	if _, err := env.e.SaveInbound(ctx, &config.InboundProfile{Name: "vm", InboundSpec: config.InboundSpec{Protocol: "vmess", Network: "ws"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.UpdateServer(ctx, srv.ID, ctl.ServerOptions{Inbound: ctl.Ptr("vm")}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(srv.ID)
	if st.ApplyMethod != ctl.ApplyRestart || st.LastError != "" {
		t.Fatalf("inbound switch: %+v", st)
	}
	if b, err := os.ReadFile(env.e.xrayConfPath(srv.ID, "")); err != nil || !strings.Contains(string(b), `"protocol": "vmess"`) {
		t.Fatalf("xray config not switched (%v):\n%s", err, b)
	}
	// a TLS inbound whose certificate does not exist fails clearly
	missing := filepath.Join(t.TempDir(), "gone.pem")
	if _, err := env.e.SaveInbound(ctx, &config.InboundProfile{Name: "tls", InboundSpec: config.InboundSpec{Protocol: "vless",
		Security: "tls", CertFile: missing, KeyFile: missing}}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.UpdateServer(ctx, srv.ID, ctl.ServerOptions{Inbound: ctl.Ptr("tls")}); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithTimeout(ctx, 30*1e9)
	defer cancel()
	st2, _ := env.e.WaitSynced(wctx, srv.ID)
	if st2 == nil || !strings.Contains(st2.LastError, "gone.pem") {
		t.Fatalf("missing certificate not reported: %+v", st2)
	}
}

func freeTCP(t *testing.T) int {
	t.Helper()
	p, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApplyInbounds(t *testing.T) {
	e, dir := newApplyEngine(t)
	n := &ctl.Network{
		Inbounds: []ctl.NetInbound{
			{Name: "vm-ws", NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("vmess"), Network: ctl.Ptr("ws"), Port: ctl.Ptr(9443)}},
			{Name: "ss", NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("shadowsocks")}},
		},
		Servers: []ctl.NetServer{
			{Name: "s1", Xray: &ctl.NetServerXray{Inbound: ctl.Ptr("vm-ws")}},
			{Name: "s2", APIPort: ctl.Ptr(7601), WGPort: ctl.Ptr(51821), Xray: &ctl.NetServerXray{Port: ctl.Ptr(9444)}},
		},
	}
	expectChanges(t, mustApply(t, e, n, ctl.ApplyOptions{}).Changes,
		"create inbound vm-ws", "create inbound ss", "create server s1", "create server s2")
	s1 := instByName(t, e, "s1").Server
	if s1.XrayInbound == nil || s1.XrayInbound.Protocol != "vmess" || s1.XrayPort != 9443 || s1.XrayInboundFrom != "vm-ws" {
		t.Fatalf("s1: %+v", s1)
	}
	// idempotent, also with the copy by name
	before := stateBytes(t, dir)
	expectChanges(t, mustApply(t, e, n, ctl.ApplyOptions{}).Changes)
	if !bytes.Equal(before, stateBytes(t, dir)) {
		t.Fatal("second apply rewrote state.json")
	}
	// export (both ways) round-trips: the copy is written inline
	for _, secrets := range []bool{false, true} {
		back := roundTrip(t, e, secrets)
		var x *ctl.NetServerXray
		for _, s := range back.Servers {
			if s.Name == "s1" {
				x = s.Xray
			}
		}
		if x == nil || x.Inbound != nil || x.InboundCopy == nil || x.InboundCopy.From == nil || *x.InboundCopy.From != "vm-ws" ||
			*x.InboundCopy.Network != "ws" || x.InboundCopy.Port != nil {
			t.Fatalf("export: %+v", x)
		}
		if (x.InboundCopy.UUID != nil) != secrets || (back.Inbounds[1].Password != nil) != secrets {
			t.Fatalf("secrets=%v: inbound secrets exported wrongly", secrets)
		}
		expectChanges(t, mustApply(t, e, back, ctl.ApplyOptions{}).Changes)
		expectChanges(t, mustApply(t, e, back, ctl.ApplyOptions{Prune: true, DryRun: true}).Changes)
		if !bytes.Equal(before, stateBytes(t, dir)) {
			t.Fatalf("secrets=%v: apply(export) rewrote state.json", secrets)
		}
	}
	// with secrets an empty data directory gets the same copy
	dst, _ := newApplyEngine(t)
	mustApply(t, dst, roundTrip(t, e, true), ctl.ApplyOptions{})
	a, b := instByName(t, e, "s1").Server.XrayInbound, instByName(t, dst, "s1").Server.XrayInbound
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("copy differs:\n%s\n%s", ja, jb)
	}
	// inline update of the copy; a library edit does not touch the copy
	n2 := &ctl.Network{
		Inbounds: []ctl.NetInbound{{Name: "vm-ws", NetInboundSpec: ctl.NetInboundSpec{Path: ctl.Ptr("/lib")}}},
		Servers: []ctl.NetServer{{Name: "s1", Xray: &ctl.NetServerXray{InboundCopy: &ctl.NetInboundCopy{
			NetInboundSpec: ctl.NetInboundSpec{Path: ctl.Ptr("/inline"), ConnectAddress: ctl.Ptr("cdn.example.com")}}}}},
	}
	expectChanges(t, mustApply(t, e, n2, ctl.ApplyOptions{}).Changes,
		"update inbound vm-ws [path]", "update server s1 [xray.inbound_copy.path,xray.inbound_copy.connect_address]")
	if s := instByName(t, e, "s1").Server.XrayInbound; s.Path != "/inline" || s.ConnectAddress != "cdn.example.com" {
		t.Fatalf("inline: %+v", s)
	}
	// prune deletes library entries; servers keep their copies
	n3 := &ctl.Network{Servers: []ctl.NetServer{{Name: "s1"}, {Name: "s2"}}}
	expectChanges(t, mustApply(t, e, n3, ctl.ApplyOptions{Prune: true}).Changes, "delete inbound vm-ws", "delete inbound ss")
	if instByName(t, e, "s1").Server.XrayInbound == nil {
		t.Fatal("prune dropped the server's copy")
	}
	// back to auto
	n4 := &ctl.Network{Servers: []ctl.NetServer{{Name: "s1", Xray: &ctl.NetServerXray{Inbound: ctl.Ptr("auto")}}}}
	mustApply(t, e, n4, ctl.ApplyOptions{})
	if instByName(t, e, "s1").Server.XrayInbound != nil {
		t.Fatal("auto")
	}
	// errors abort everything
	before = stateBytes(t, dir)
	for name, bad := range map[string]*ctl.Network{
		"both":          {Servers: []ctl.NetServer{{Name: "s1", Xray: &ctl.NetServerXray{Inbound: ctl.Ptr("x"), InboundCopy: &ctl.NetInboundCopy{}}}}},
		"copy port":     {Servers: []ctl.NetServer{{Name: "s1", Xray: &ctl.NetServerXray{InboundCopy: &ctl.NetInboundCopy{NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("vmess"), Port: ctl.Ptr(1)}}}}}},
		"h3":            {Inbounds: []ctl.NetInbound{{Name: "x", NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("vless"), Security: ctl.Ptr("tls"), CertFile: ctl.Ptr("c"), KeyFile: ctl.Ptr("k"), ALPN: ctl.Ptr("h3")}}}},
		"reserved name": {Inbounds: []ctl.NetInbound{{Name: "auto", NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("vmess")}}}},
		"duplicate":     {Inbounds: []ctl.NetInbound{{Name: "a", NetInboundSpec: ctl.NetInboundSpec{Protocol: ctl.Ptr("vmess")}}, {Name: "A"}}},
	} {
		if _, err := e.Apply(context.Background(), bad, ctl.ApplyOptions{}); ctl.CodeOf(err) != ctl.CodeUsage {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := e.Apply(context.Background(), &ctl.Network{Servers: []ctl.NetServer{{Name: "s1", Xray: &ctl.NetServerXray{Inbound: ctl.Ptr("missing")}}}}, ctl.ApplyOptions{}); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Fatalf("missing entry: %v", err)
	}
	if !bytes.Equal(before, stateBytes(t, dir)) {
		t.Fatal("a failed apply changed state.json")
	}
}
