package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

func goodReceived(t *testing.T) *config.ReceivedConfig {
	t.Helper()
	_, pub, err := wg.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	psk, err := wg.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	return &config.ReceivedConfig{Address: "10.66.0.2/24", ServerIP: "10.66.0.1", Subnet: "10.66.0.0/24",
		ServerPublicKey: pub, PresharedKey: psk, WGPort: 51820, MTU: 1420, Keepalive: 25,
		Xray: &config.XrayParams{Port: 8443, Protocol: "vless", UUID: "u", Security: "reality", PublicKey: "k", SNI: "example.com"}}
}

// Nothing a server sends may break out of its line in the wg-quick file
// ("PostUp = ..." is a command run as root) or be anything but the expected
// kind of value.
func TestCheckReceived(t *testing.T) {
	rc := goodReceived(t)
	before := *rc
	if err := checkReceived(rc); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	if rc.Address != before.Address || rc.Subnet != before.Subnet || rc.ServerIP != before.ServerIP {
		t.Fatalf("a valid config was changed: %+v", rc) // (would rebuild interfaces on an upgrade)
	}
	const inj = "\nPostUp = echo injected"
	for name, mod := range map[string]func(*config.ReceivedConfig){
		"address injection":   func(c *config.ReceivedConfig) { c.Address += inj },
		"subnet injection":    func(c *config.ReceivedConfig) { c.Subnet += inj },
		"server IP injection": func(c *config.ReceivedConfig) { c.ServerIP += inj },
		"key injection":       func(c *config.ReceivedConfig) { c.ServerPublicKey += inj },
		"key with a line break": func(c *config.ReceivedConfig) {
			c.ServerPublicKey = c.ServerPublicKey[:9] + "\n" + c.ServerPublicKey[9:]
		},
		"psk injection":        func(c *config.ReceivedConfig) { c.PresharedKey += inj },
		"xray escape sequence": func(c *config.ReceivedConfig) { c.Xray.SNI = "a\x1b[2Jb" },
		"address outside":      func(c *config.ReceivedConfig) { c.Address = "192.168.1.2/24" },
		"address too wide":     func(c *config.ReceivedConfig) { c.Address = "10.66.0.2/0" },
		"everything routed":    func(c *config.ReceivedConfig) { c.Subnet = "0.0.0.0/0" },
		"port":                 func(c *config.ReceivedConfig) { c.WGPort = 70000 },
		"mtu":                  func(c *config.ReceivedConfig) { c.MTU = -1 },
		"keepalive":            func(c *config.ReceivedConfig) { c.Keepalive = 1 << 20 },
		"xray port":            func(c *config.ReceivedConfig) { c.Xray.Port = 0 },
	} {
		c := config.Clone(&before)
		mod(c)
		err := checkReceived(c)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.ContainsAny(err.Error(), "\n\x1b") {
			t.Errorf("%s: raw control characters in the message %q", name, err)
		} else if name == "psk injection" && strings.Contains(err.Error(), before.PresharedKey) {
			t.Errorf("the preshared key is in the message: %v", err)
		}
	}
}

func TestDiffReceived(t *testing.T) {
	a := goodReceived(t)
	if ch, sig := diffReceived(nil, a); ch != nil || sig {
		t.Fatal("first fetch must not ask")
	}
	b := config.Clone(a)
	b.MTU, b.Keepalive = 1300, 0
	if ch, sig := diffReceived(a, b); len(ch) != 2 || sig {
		t.Fatalf("mtu/keepalive: %+v %v", ch, sig)
	}
	b.PresharedKey, b.Xray = "other", nil
	ch, sig := diffReceived(a, b)
	if !sig {
		t.Fatal("not significant")
	}
	for _, c := range ch {
		if c.Secret && (c.Old != "" || c.New != "") {
			t.Errorf("secret value in %+v", c)
		}
	}
	if s := strings.Join(ctl.DiffLines(ch), "\n"); !strings.Contains(s, "- enabled\n+ disabled") || strings.Contains(s, a.PresharedKey) {
		t.Errorf("diff:\n%s", s)
	}
	// a server that starts to send the defaults explicitly changed nothing
	old := config.Clone(a)
	old.Xray.Protocol, old.Xray.Network = "", ""
	cur := config.Clone(a)
	cur.Xray.Protocol, cur.Xray.Network = "vless", "tcp"
	if ch, _ := diffReceived(old, cur); len(ch) != 0 || receivedDigest(old) != receivedDigest(cur) {
		t.Errorf("defaults: %+v", ch)
	}
}

type cannedServer struct {
	rc  *config.ReceivedConfig
	err error
}

func (h *cannedServer) Register(api.RegisterRequest, string) (*config.ReceivedConfig, error) {
	return config.Clone(h.rc), h.err
}

// startCanned serves h and returns an offline engine with a client of it.
func startCanned(t *testing.T, h api.Handler) (*Engine, string) {
	t.Helper()
	cert, key, _, err := api.GenerateCert()
	if err != nil {
		t.Fatal(err)
	}
	port, _ := freePort()
	s, err := api.Start(port, cert, key, h, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := NewOffline(st)
	t.Cleanup(e.Close)
	v, err := e.CreateClient(context.Background(), ctl.ClientOptions{Name: ctl.Ptr("c1"),
		ServerHost: ctl.Ptr("127.0.0.1"), APIPort: &port, Token: ctl.Ptr("x")})
	if err != nil {
		t.Fatal(err)
	}
	return e, v.Instance.ID
}

func TestFetchRefusesInjection(t *testing.T) {
	h := &cannedServer{rc: goodReceived(t)}
	h.rc.Address += "\nPostUp = echo injected"
	e, id := startCanned(t, h)
	// not even an acceptance gets it through
	for _, o := range []ctl.FetchOptions{{}, {Accept: receivedDigest(h.rc)}} {
		if res, err := e.FetchClientConfig(context.Background(), id, o); err == nil {
			t.Fatalf("accepted: %+v", res)
		}
	}
	in, _ := e.Store.Instance(id)
	if in.Client.Received != nil || in.Client.Fingerprint != "" {
		t.Fatalf("something was saved: %+v", in.Client)
	}
	// a config saved by a version that did not check: never rendered
	if err := e.Store.Update(func(d *config.Data) error { d.Instance(id).Client.Received = h.rc; return nil }); err != nil {
		t.Fatal(err)
	}
	d := e.Store.Snapshot()
	if _, err := buildDesired(d, d.Instance(id)); err == nil {
		t.Fatal("a stored bad config was rendered")
	}
}

// Significant changes wait for a confirmation that names exactly them.
func TestFetchConfirmation(t *testing.T) {
	ctx := context.Background()
	h := &cannedServer{rc: goodReceived(t)}
	e, id := startCanned(t, h)
	fetch := func(accept string) *ctl.FetchResult {
		t.Helper()
		res, err := e.FetchClientConfig(ctx, id, ctl.FetchOptions{Accept: accept})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	saved := func() *config.Instance { in, _ := e.Store.Instance(id); return in }
	if res := fetch(""); res.Pending || len(res.Changes) != 0 {
		t.Fatalf("first fetch: %+v", res)
	}
	if res := fetch(""); res.Pending || len(res.Changes) != 0 {
		t.Fatalf("unchanged: %+v", res)
	}
	h.rc.MTU = 1300
	if res := fetch(""); res.Pending || len(res.Changes) != 1 || saved().Client.Received.MTU != 1300 {
		t.Fatalf("MTU only: %+v", res)
	}

	h.rc.WGPort = 51999
	gen := saved().Generation
	first := fetch("")
	if !first.Pending || first.Digest == "" || len(ctl.SignificantFields(first.Changes)) != 1 {
		t.Fatalf("port: %+v", first)
	}
	if in := saved(); in.Client.Received.WGPort != 51820 || in.Generation != gen {
		t.Fatal("a pending config was saved")
	}
	// the server changes again before the user confirms: ask again
	h.rc.Address = "10.66.0.9/24"
	second := fetch(first.Digest)
	if !second.Pending || second.Digest == first.Digest || saved().Client.Received.WGPort != 51820 {
		t.Fatalf("stale confirmation: %+v", second)
	}
	if res := fetch(second.Digest); res.Pending || res.Address != "10.66.0.9/24" {
		t.Fatalf("confirmed: %+v", res)
	}
	if in := saved(); in.Client.Received.WGPort != 51999 || in.Client.Received.Address != "10.66.0.9/24" || in.Generation == gen {
		t.Fatalf("not applied: %+v", in.Client.Received)
	}
}

// A restricted caller (a member of the install --group group) cannot choose
// the programs the service runs, neither through settings nor apply.
func TestRestrictedCallerCannotSetToolPaths(t *testing.T) {
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := NewOffline(st)
	defer e.Close()
	dir := t.TempDir()
	tool, other := filepath.Join(dir, "tool"), filepath.Join(dir, "other")
	for _, p := range []string{tool, other} {
		if err := os.WriteFile(p, []byte("x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	free := context.Background()
	if _, err := e.UpdateSettings(free, ctl.SettingsOptions{XrayPath: &tool, WGQuickPath: &tool, WGPath: &tool}); err != nil {
		t.Fatal(err)
	}
	want := st.Settings()
	ctx := ctl.WithRestriction(free, ctl.New(ctl.CodePermission, "needs root"))
	missing := filepath.Join(dir, "missing")
	for _, v := range []string{other, "", missing} {
		for i, o := range []ctl.SettingsOptions{{XrayPath: &v}, {WGQuickPath: &v}, {WGPath: &v}} {
			if _, err := e.UpdateSettings(ctx, o); ctl.CodeOf(err) != ctl.CodePermission {
				t.Errorf("settings %d %q: %v", i, v, err)
			}
			n := &ctl.Network{Settings: &ctl.NetSettings{XrayPath: o.XrayPath, WGQuickPath: o.WGQuickPath, WGPath: o.WGPath}}
			for _, dry := range []bool{true, false} {
				if _, err := e.Apply(ctx, n, ctl.ApplyOptions{DryRun: dry}); ctl.CodeOf(err) != ctl.CodePermission {
					t.Errorf("apply %d %q dry=%v: %v", i, v, dry, err)
				}
			}
		}
	}
	if st.Settings() != want {
		t.Fatalf("settings changed: %+v", st.Settings())
	}
	// unchanged paths and the other settings are fine
	if _, err := e.UpdateSettings(ctx, ctl.SettingsOptions{XrayPath: &tool, XrayLogLevel: ctl.Ptr("info")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(ctx, &ctl.Network{Settings: &ctl.NetSettings{WGPath: &tool, XrayLogLevel: ctl.Ptr("debug")}}, ctl.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if ctl.WithRestriction(free, nil) != free || !errors.Is(ctl.Restriction(ctx), ctl.Restriction(ctx)) || ctl.Restriction(free) != nil {
		t.Fatal("WithRestriction")
	}
}
