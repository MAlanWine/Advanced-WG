package core

// Engine runtime tests with FakeWG and a fake xray: the xray "process" is
// this test binary (see fakeXrayMain) and the xray API is an in-memory model
// that starts from the config file, like a freshly started xray would.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

const fakeXrayEnv = "ADVWG_FAKE_XRAY"

func init() {
	if os.Getenv(fakeXrayEnv) == "1" {
		fakeXrayMain()
	}
}

// fakeXrayMain makes the test binary behave like the parts of xray the
// engine runs: `version`, `run -test -c F` and `run -c F` (runs until killed).
func fakeXrayMain() {
	a := os.Args[1:]
	switch {
	case len(a) > 0 && a[0] == "version":
		fmt.Println("Xray 0.0.0 (fake)")
		os.Exit(0)
	case len(a) > 1 && a[0] == "run" && a[1] == "-test":
		os.Exit(0)
	case len(a) > 0 && a[0] == "run":
		fmt.Println("fake xray running")
		for {
			time.Sleep(time.Hour)
		}
	}
	os.Exit(2)
}

// fakeAPI is an in-memory xray API. Its state is (re)loaded from the
// instance's config file whenever the xray process changes.
type fakeAPI struct {
	mu        sync.Mutex
	e         *Engine
	id        string
	pid       int
	act       *xray.Actual
	calls     []string
	failRmo   bool
	failList  bool
	listCalls int
}

func (f *fakeAPI) factory() func(string, int) XrayAPI {
	return func(string, int) XrayAPI { return f }
}

// sync reloads the state after an xray (re)start. Called with f.mu held.
func (f *fakeAPI) sync() error {
	f.e.mu.Lock()
	rt := f.e.rts[f.id]
	f.e.mu.Unlock()
	if rt == nil {
		return fmt.Errorf("instance not running")
	}
	rt.mu.Lock()
	x := rt.xr
	rt.mu.Unlock()
	if x == nil {
		return fmt.Errorf("xray not running")
	}
	if pid := x.pid(); pid != f.pid || f.act == nil {
		b, err := os.ReadFile(f.e.xrayConfPath(f.id, ""))
		if err != nil {
			return err
		}
		l, err := xray.ParseLayout(b)
		if err != nil {
			return err
		}
		f.act, f.pid = actualFromLayout(l), pid
	}
	return nil
}

func (f *fakeAPI) record(s string) { f.calls = append(f.calls, s) }

func (f *fakeAPI) AddOutbounds(ctx context.Context, items []json.RawMessage) error {
	if len(items) == 0 {
		return nil // like the real client
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		return err
	}
	var tags []string
	for _, raw := range items {
		var o struct {
			Tag            string `json:"tag"`
			StreamSettings struct {
				Sockopt struct {
					DialerProxy string `json:"dialerProxy"`
				} `json:"sockopt"`
			} `json:"streamSettings"`
		}
		if err := json.Unmarshal(raw, &o); err != nil {
			return err
		}
		for _, it := range f.act.Outbounds {
			if it.Tag == o.Tag {
				return fmt.Errorf("existing tag found: %s", o.Tag)
			}
		}
		it := xray.Item{Tag: o.Tag}
		if dp := o.StreamSettings.Sockopt.DialerProxy; dp != "" {
			it.Deps = []string{dp}
		}
		f.act.Outbounds = append(f.act.Outbounds, it)
		tags = append(tags, o.Tag)
	}
	f.record("ado " + strings.Join(tags, ","))
	return nil
}

func (f *fakeAPI) RemoveOutbounds(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		return err
	}
	f.record("rmo " + strings.Join(tags, ","))
	if f.failRmo {
		return fmt.Errorf("injected rmo failure")
	}
	rm := map[string]bool{}
	for _, t := range tags {
		rm[t] = true
	}
	var keep []xray.Item
	for _, it := range f.act.Outbounds {
		if !rm[it.Tag] {
			keep = append(keep, it)
		}
	}
	f.act.Outbounds = keep
	return nil
}

func (f *fakeAPI) AddRules(ctx context.Context, rules []json.RawMessage) error {
	if len(rules) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		return err
	}
	var tags []string
	for _, raw := range rules {
		var r struct {
			RuleTag string `json:"ruleTag"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		f.act.Rules = append(f.act.Rules, r.RuleTag)
		tags = append(tags, r.RuleTag)
	}
	f.record("adrules " + strings.Join(tags, ","))
	return nil
}

func (f *fakeAPI) RemoveRules(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		return err
	}
	f.record("rmrules " + strings.Join(tags, ","))
	rm := map[string]bool{}
	for _, t := range tags {
		rm[t] = true
	}
	var keep []string
	for _, t := range f.act.Rules {
		if !rm[t] {
			keep = append(keep, t)
		}
	}
	f.act.Rules = keep
	return nil
}

func (f *fakeAPI) List(ctx context.Context) (*xray.Actual, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		return nil, err
	}
	f.listCalls++
	if f.failList {
		return nil, fmt.Errorf("injected list failure")
	}
	c := &xray.Actual{Inbounds: append([]string(nil), f.act.Inbounds...), Rules: append([]string(nil), f.act.Rules...)}
	c.Outbounds = append(c.Outbounds, f.act.Outbounds...)
	return c, nil
}

// changes returns the recorded ado/rmo/adrules/rmrules calls.
func (f *fakeAPI) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// drop removes an outbound behind the engine's back.
func (f *fakeAPI) drop(logical string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.sync(); err != nil {
		panic(err)
	}
	for i, it := range f.act.Outbounds {
		if xray.Logical(it.Tag) == logical {
			f.act.Outbounds = append(f.act.Outbounds[:i:i], f.act.Outbounds[i+1:]...)
			return it.Tag
		}
	}
	return ""
}

// ---------------------------------------------------------------- env

type rtEnv struct {
	t  *testing.T
	st *config.Store
	e  *Engine
	wg *FakeWG
	fx *fakeAPI
}

// newRTEnv starts a service-mode engine with FakeWG. xrayBin == "" uses the
// fake xray (this test binary).
func newRTEnv(t *testing.T, xrayBin string, mod func(*Options)) *rtEnv {
	t.Helper()
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if xrayBin == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(fakeXrayEnv, "1")
		xrayBin = exe
	}
	if err := st.Update(func(d *config.Data) error { d.Settings.XrayPath = xrayBin; return nil }); err != nil {
		t.Fatal(err)
	}
	env := &rtEnv{t: t, st: st, wg: NewFakeWG()}
	o := Options{Mode: ctl.ModeService, WG: env.wg.Factory(), Debounce: 300 * time.Millisecond,
		ReconcileInterval: time.Hour, PollInterval: time.Hour}
	if mod != nil {
		mod(&o)
	}
	env.e, err = New(st, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.e.Close)
	return env
}

// newFakeEnv is newRTEnv with the fake xray and the in-memory API.
func newFakeEnv(t *testing.T) *rtEnv {
	t.Helper()
	fx := &fakeAPI{}
	env := newRTEnv(t, "", func(o *Options) { o.XrayAPI = fx.factory() })
	fx.e = env.e
	env.fx = fx
	return env
}

// addNodes adds SOCKS relay nodes (never dialled by the fake xray).
func (env *rtEnv) addNodes(names ...string) []string {
	env.t.Helper()
	var ids []string
	err := env.st.Update(func(d *config.Data) error {
		for i, n := range names {
			node := &config.Node{ID: config.NewID(), Name: n, Protocol: "socks", Address: "127.0.0.1", Port: 21080 + i}
			d.Nodes = append(d.Nodes, node)
			ids = append(ids, node.ID)
		}
		return nil
	})
	if err != nil {
		env.t.Fatal(err)
	}
	return ids
}

// addClient adds a client with a received config (as if fetched).
func (env *rtEnv) addClient(mode config.Mode, chain []string) *config.Instance {
	env.t.Helper()
	in, err := NewClientInstance()
	if err != nil {
		env.t.Fatal(err)
	}
	_, spub, _ := wg.GenerateKeyPair()
	psk, _, _ := wg.GenerateKeyPair()
	lp, _ := freePort()
	in.Name, in.Interface = "c1", "awg1"
	cc := in.Client
	cc.ServerHost, cc.Token, cc.Mode, cc.LocalPort, cc.Chain = "127.0.0.1", "tok", mode, lp, chain
	cc.Received = &config.ReceivedConfig{Address: "10.66.0.2/24", ServerIP: "10.66.0.1", Subnet: "10.66.0.0/24",
		ServerPublicKey: spub, PresharedKey: psk, WGPort: 51820, MTU: 1420, Keepalive: 25,
		Xray: &config.XrayParams{Port: 8443, Protocol: "vless", UUID: xray.NewUUID(), Security: "none"}}
	if err := env.st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, in); return nil }); err != nil {
		env.t.Fatal(err)
	}
	if env.fx != nil {
		env.fx.mu.Lock()
		env.fx.id = in.ID
		env.fx.mu.Unlock()
	}
	return in
}

// addServer adds a server without Xray on free ports.
func (env *rtEnv) addServer() *config.Instance {
	env.t.Helper()
	in, err := NewServerInstance()
	if err != nil {
		env.t.Fatal(err)
	}
	in.Name, in.Interface = "s1", "awg0"
	in.Server.APIPort, _ = freePort()
	in.Server.WGPort, _ = freePort()
	in.Server.XrayEnabled = false
	if err := env.st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, in); return nil }); err != nil {
		env.t.Fatal(err)
	}
	return in
}

func (env *rtEnv) start(id string) {
	env.t.Helper()
	if err := env.e.Start(context.Background(), id); err != nil {
		env.t.Fatal(err)
	}
	if env.fx != nil { // the fake API state starts from the config xray was started with (if any)
		_, _ = env.fx.List(context.Background())
		env.fx.mu.Lock()
		env.fx.listCalls = 0
		env.fx.mu.Unlock()
	}
}

func (env *rtEnv) rt(id string) *instRuntime {
	env.e.mu.Lock()
	defer env.e.mu.Unlock()
	return env.e.rts[id]
}

func (env *rtEnv) applyCount(id string) int {
	rt := env.rt(id)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.applyCount
}

// waitSynced waits until the instance applied its desired generation.
func (env *rtEnv) waitSynced(id string) ctl.Status {
	env.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := env.e.WaitSynced(ctx, id)
	if err != nil {
		env.t.Fatalf("not synced: %v (%+v)\n%s", err, st, env.logs(id))
	}
	if !st.InSync {
		env.t.Fatalf("not in sync: %+v\n%s", *st, env.logs(id))
	}
	return *st
}

func (env *rtEnv) logs(id string) string {
	l, _ := env.e.Logs(context.Background(), id, 200)
	return strings.Join(l, "\n")
}

func (env *rtEnv) gen(id string) int64 {
	in, _ := env.st.Instance(id)
	return in.Generation
}

func strp(s string) *string { return &s }

func countPrefix(l []string, p string) int {
	n := 0
	for _, s := range l {
		if strings.HasPrefix(s, p) {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------- tests

// Only changes that matter at runtime bump the generation.
func TestGenerationBumpOnlyOnRuntimeChanges(t *testing.T) {
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := &rtEnv{t: t, st: st, e: NewOffline(st)}
	ctx := context.Background()
	ids := env.addNodes("n1", "n2")
	srv := env.addServer()
	cli := env.addClient(config.ModeXray, ids[:1])

	same := func(id, what string, fn func() error) {
		t.Helper()
		g := env.gen(id)
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if env.gen(id) != g {
			t.Fatalf("%s bumped the generation %d -> %d", what, g, env.gen(id))
		}
	}
	bump := func(id, what string, fn func() error) {
		t.Helper()
		g := env.gen(id)
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if env.gen(id) != g+1 {
			t.Fatalf("%s: generation %d -> %d, want +1", what, g, env.gen(id))
		}
	}
	same(srv.ID, "token regenerate", func() error { _, err := env.e.RegenerateToken(ctx, srv.ID); return err })
	same(srv.ID, "autostart on", func() error { _, err := env.e.SetAutoStart(ctx, srv.ID, true); return err })
	same(srv.ID, "autostart off", func() error { _, err := env.e.SetAutoStart(ctx, srv.ID, false); return err })
	same(srv.ID, "rename", func() error {
		_, err := env.e.UpdateServer(ctx, srv.ID, ctl.ServerOptions{Name: strp("s2")})
		return err
	})
	bump(srv.ID, "mtu", func() error {
		m := 1380
		_, err := env.e.UpdateServer(ctx, srv.ID, ctl.ServerOptions{MTU: &m})
		return err
	})

	same(cli.ID, "client autostart", func() error { _, err := env.e.SetAutoStart(ctx, cli.ID, true); return err })
	same(cli.ID, "client token", func() error {
		_, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Token: strp("other")})
		return err
	})
	same(cli.ID, "same chain", func() error {
		_, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Chain: &[]string{"n1"}})
		return err
	})
	bump(cli.ID, "chain change", func() error {
		_, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Chain: &[]string{"n1", "n2"}})
		return err
	})
	bump(cli.ID, "mode direct", func() error {
		_, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Mode: strp("direct")})
		return err
	})
	// in direct mode the chain does not matter
	same(cli.ID, "chain in direct mode", func() error {
		_, err := env.e.UpdateClient(ctx, cli.ID, ctl.ClientOptions{Chain: &[]string{"n2"}})
		return err
	})
}

// Five rapid changes inside the debounce window are applied in one pass,
// and the applied generation equals the desired one.
func TestDebounceRapidChanges(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	env.addNodes("n1", "n2", "n3")
	in := env.addClient(config.ModeXray, nil)
	env.start(in.ID)
	env.waitSynced(in.ID)
	g0 := env.gen(in.ID)
	chains := [][]string{{"n1"}, {"n2"}, {"n1", "n2"}, {"n3", "n1"}, {"n2", "n3"}}
	begin := time.Now()
	for _, c := range chains {
		c := c
		if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &c}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(begin); d > 250*time.Millisecond {
		t.Logf("warning: the 5 changes took %v (debounce 300ms)", d)
	}
	st := env.waitSynced(in.ID)
	if n := env.applyCount(in.ID); n != 1 {
		t.Fatalf("%d apply passes, want 1\n%s", n, env.logs(in.ID))
	}
	if st.AppliedGeneration != g0+5 || st.DesiredGeneration != g0+5 || st.ApplyMethod != ctl.ApplyHot {
		t.Fatalf("status %+v (start generation %d)", st, g0)
	}
	if n := countPrefix(env.fx.changes(), "ado "); n != 1 {
		t.Fatalf("%d ado calls, want 1: %v", n, env.fx.changes())
	}
	// the running xray matches the last generation
	act, _ := env.fx.List(ctx)
	want := env.rt(in.ID).applied.layout
	if ops := xray.Reconcile(want, act); !ops.Empty() {
		t.Fatalf("running xray differs from the applied layout: %+v", ops)
	}
	if !strings.Contains(string(env.rt(in.ID).applied.xray), `"chain-2#`) {
		t.Fatal("the last chain (2 hops) was not applied")
	}
	// a hot chain change moves WireGuard to a new source port, once
	if n := env.wg.CountCalls("listen-port awg1"); n != 1 {
		t.Fatalf("listen port rotations: %d, want 1: %v", n, env.wg.CallLog())
	}
}

// Renaming the interface several times quickly restarts it once under the
// final name (with the config file of that name).
func TestDebounceInterfaceRename(t *testing.T) {
	env := newRTEnv(t, "", nil)
	ctx := context.Background()
	in := env.addClient(config.ModeDirect, nil)
	env.start(in.ID)
	for i := 2; i <= 6; i++ {
		if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Interface: strp(fmt.Sprintf("awg%d", i))}); err != nil {
			t.Fatal(err)
		}
	}
	st := env.waitSynced(in.ID)
	if n := env.applyCount(in.ID); n != 1 || st.ApplyMethod != ctl.ApplyRestart {
		t.Fatalf("%d apply passes (%s), want 1 restart", n, st.ApplyMethod)
	}
	calls := strings.Join(env.wg.CallLog(), "|")
	if calls != "up awg1|down awg1|up awg6" {
		t.Fatalf("calls %s", calls)
	}
	rt := env.rt(in.ID)
	if rt.iface != "awg6" || rt.conf != env.e.wgConfPath("awg6") {
		t.Fatalf("runtime still uses %s %s", rt.iface, rt.conf)
	}
	if _, err := os.Stat(rt.conf); err != nil {
		t.Fatal(err)
	}
}

// Switching direct <-> xray starts/stops xray and changes the peer endpoint;
// the WireGuard interface is never rebuilt.
func TestModeSwitchUsesEndpoint(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	env.addNodes("n1")
	in := env.addClient(config.ModeDirect, []string{})
	env.start(in.ID)
	env.waitSynced(in.ID)
	lp := in.Client.LocalPort

	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Mode: strp("xray"), Chain: &[]string{"n1"}}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(in.ID)
	if st.ApplyMethod != ctl.ApplyHot || !st.HasXray || !st.XrayRunning {
		t.Fatalf("to xray: %+v\n%s", st, env.logs(in.ID))
	}
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Mode: strp("direct")}); err != nil {
		t.Fatal(err)
	}
	st = env.waitSynced(in.ID)
	if st.ApplyMethod != ctl.ApplyHot || st.HasXray {
		t.Fatalf("to direct: %+v\n%s", st, env.logs(in.ID))
	}
	want := []string{"up awg1", fmt.Sprintf("endpoint awg1 127.0.0.1:%d", lp), "endpoint awg1 127.0.0.1:51820"}
	if got := env.wg.CallLog(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("WireGuard calls %v, want %v", got, want)
	}

	// if the endpoint cannot be changed, the interface is reconnected
	env.wg.FailSetEP = true
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Mode: strp("xray")}); err != nil {
		t.Fatal(err)
	}
	st = env.waitSynced(in.ID)
	got := env.wg.CallLog()
	if st.ApplyMethod != ctl.ApplyRestart || strings.Join(got[3:], "|") != fmt.Sprintf("endpoint awg1 127.0.0.1:%d|down awg1|up awg1", lp) {
		t.Fatalf("fallback: %+v %v", st, got)
	}
}

// Applying unchanged content makes no xray API changes; neither does the
// periodic check of a running xray that matches.
func TestReconcileUnchangedNoOps(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	env.addNodes("n1", "n2")
	in := env.addClient(config.ModeXray, nil)
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1", "n2"}}); err != nil {
		t.Fatal(err)
	}
	env.start(in.ID)
	env.waitSynced(in.ID)
	g := env.gen(in.ID)
	// saving the same chain again: no new generation, no apply pass
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1", "n2"}}); err != nil {
		t.Fatal(err)
	}
	env.rt(in.ID).kickApply()
	time.Sleep(600 * time.Millisecond)
	env.e.ReconcileNow(in.ID)
	env.e.ReconcileNow(in.ID)
	if env.gen(in.ID) != g || env.applyCount(in.ID) != 0 {
		t.Fatalf("generation %d->%d, apply passes %d", g, env.gen(in.ID), env.applyCount(in.ID))
	}
	if c := env.fx.changes(); len(c) != 0 {
		t.Fatalf("unchanged content caused xray API changes: %v", c)
	}
	if env.fx.listCalls < 2 {
		t.Fatalf("the periodic check did not list the running state (%d)", env.fx.listCalls)
	}
	// a real change, then the check again: only the change itself
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n2"}}); err != nil {
		t.Fatal(err)
	}
	env.waitSynced(in.ID)
	n := len(env.fx.changes())
	env.e.ReconcileNow(in.ID)
	if c := env.fx.changes(); len(c) != n || n == 0 {
		t.Fatalf("calls after a check of a matching xray: %v", c)
	}
}

// Drift (an outbound removed behind the engine's back) is repaired by the
// periodic check.
func TestReconcileRepairsDrift(t *testing.T) {
	env := newFakeEnv(t)
	env.addNodes("n1")
	in := env.addClient(config.ModeXray, []string{})
	if _, err := env.e.UpdateClient(context.Background(), in.ID, ctl.ClientOptions{Chain: &[]string{"n1"}}); err != nil {
		t.Fatal(err)
	}
	env.start(in.ID)
	env.waitSynced(in.ID)
	tag := env.fx.drop("chain-1")
	if tag == "" {
		t.Fatal("no chain-1 outbound")
	}
	env.e.ReconcileNow(in.ID)
	if c := env.fx.changes(); len(c) != 1 || c[0] != "ado "+tag {
		t.Fatalf("repair calls %v, want ado %s", c, tag)
	}
	if l := env.logs(in.ID); !strings.Contains(l, "repaired") {
		t.Fatalf("log does not mention the repair:\n%s", l)
	}
}

// A failure in the middle of a hot update restarts xray from the written
// file; the instance ends in sync and the error is recorded.
func TestRuntimeHotFailureRestartsXray(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	env.addNodes("n1", "n2")
	in := env.addClient(config.ModeXray, []string{})
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1"}}); err != nil {
		t.Fatal(err)
	}
	env.start(in.ID)
	env.waitSynced(in.ID)
	pid := env.rt(in.ID).xr.pid()
	env.fx.mu.Lock()
	env.fx.failRmo = true
	env.fx.mu.Unlock()
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n2"}}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(in.ID)
	if st.ApplyMethod != ctl.ApplyRestart || !strings.Contains(st.LastError, "hot update failed") || !strings.Contains(st.LastError, "injected rmo failure") {
		t.Fatalf("status %+v", st)
	}
	if np := env.rt(in.ID).xr.pid(); np == pid || np == 0 {
		t.Fatalf("xray was not restarted (pid %d -> %d)", pid, np)
	}
	act, _ := env.fx.List(ctx)
	if ops := xray.Reconcile(env.rt(in.ID).applied.layout, act); !ops.Empty() {
		t.Fatalf("restarted xray differs from the desired layout: %+v", ops)
	}
	if n := env.wg.CountCalls("listen-port"); n != 0 {
		t.Fatalf("a restarted xray needs no listen-port rotation (%d)", n)
	}
}

// If SyncPeers fails, the instance falls back to a full restart and ends in
// sync.
func TestRuntimeFailSyncFallsBackToRestart(t *testing.T) {
	env := newRTEnv(t, "", nil)
	srv := env.addServer()
	env.start(srv.ID)
	env.waitSynced(srv.ID)
	env.wg.FailSync = true
	_, pub, _ := wg.GenerateKeyPair()
	if _, err := env.e.mutate(func(d *config.Data) error {
		s := d.Instance(srv.ID).Server
		s.Peers = append(s.Peers, config.Peer{Name: "p1", PublicKey: pub, IP: "10.66.0.2"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(srv.ID)
	if st.ApplyMethod != ctl.ApplyRestart || !strings.Contains(st.LastError, "fake sync failure") {
		t.Fatalf("status %+v", st)
	}
	if got := strings.Join(env.wg.CallLog(), "|"); got != "up awg0|sync awg0 1|down awg0|up awg0" {
		t.Fatalf("calls %s", got)
	}
	b, _ := os.ReadFile(env.e.wgConfPath("awg0"))
	if !strings.Contains(string(b), pub) {
		t.Fatal("the restarted interface's config misses the new peer")
	}
	// with a working SyncPeers the next peer change is hot
	env.wg.FailSync = false
	_, pub2, _ := wg.GenerateKeyPair()
	if _, err := env.e.mutate(func(d *config.Data) error {
		s := d.Instance(srv.ID).Server
		s.Peers = append(s.Peers, config.Peer{Name: "p2", PublicKey: pub2, IP: "10.66.0.3"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if st := env.waitSynced(srv.ID); st.ApplyMethod != ctl.ApplyHot || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
}

// If the listen port cannot be rotated after a hot chain change, the
// interface is reconnected (so the tunnel still moves to the new chain).
func TestRotateListenPortFallback(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	env.addNodes("n1", "n2")
	in := env.addClient(config.ModeXray, []string{})
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1"}}); err != nil {
		t.Fatal(err)
	}
	env.start(in.ID)
	env.waitSynced(in.ID)
	env.wg.FailListenPort = true
	if _, err := env.e.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n2"}}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(in.ID)
	got := env.wg.CallLog()
	if st.ApplyMethod != ctl.ApplyRestart || len(got) < 3 || got[len(got)-2] != "down awg1" || got[len(got)-1] != "up awg1" {
		t.Fatalf("status %+v calls %v", st, got)
	}
}

func TestWGOutboundChanged(t *testing.T) {
	lay := func(targets ...string) *xray.Layout {
		l := &xray.Layout{}
		for i, tg := range targets {
			l.Rules = append(l.Rules, xray.Item{Tag: fmt.Sprintf("r%d", i), Deps: []string{tg}})
		}
		return l
	}
	if wgOutboundChanged(lay("to-server#aaaa"), lay("to-server#aaaa")) {
		t.Fatal("same target reported as changed")
	}
	if !wgOutboundChanged(lay("to-server#aaaa"), lay("to-server#bbbb")) {
		t.Fatal("changed target not detected")
	}
	if !wgOutboundChanged(nil, lay("x")) || wgOutboundChanged(nil, nil) {
		t.Fatal("nil layouts")
	}
}
