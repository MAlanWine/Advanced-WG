package core

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
)

// successor opens a second engine on the same data directory and the same
// (fake) WireGuard, like the new service process after an upgrade.
func successor(t *testing.T, env *rtEnv) *Engine {
	t.Helper()
	st, err := config.Open(env.st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(st, Options{Mode: ctl.ModeService, WG: env.wg.Factory(), Debounce: 50 * time.Millisecond,
		ReconcileInterval: time.Hour, PollInterval: time.Hour})
	if err != nil {
		t.Fatalf("successor: %v", err)
	}
	t.Cleanup(e.Close)
	return e
}

// handoffEnv runs a server (no xray) and an xray-mode client (fake xray).
func handoffEnv(t *testing.T) (*rtEnv, *config.Instance, *config.Instance) {
	t.Helper()
	env := newRTEnv(t, "", func(o *Options) { o.Debounce = 50 * time.Millisecond })
	srv := env.addServer()
	cli := env.addClient(config.ModeXray, nil)
	env.start(srv.ID)
	env.start(cli.ID)
	env.waitSynced(srv.ID)
	env.waitSynced(cli.ID)
	return env, srv, cli
}

func callsSince(f *FakeWG, n int) []string { return f.CallLog()[n:] }

func TestHandoffKeepsInterfacesAndAdopts(t *testing.T) {
	env, srv, cli := handoffEnv(t)
	mark := len(env.wg.CallLog())

	kept := env.e.StopForUpgrade()
	env.e.Close()
	if len(kept) != 2 || kept[0].Interface != "awg0" || kept[1].Interface != "awg1" || kept[0].WGKey == "" {
		t.Fatalf("kept %+v", kept)
	}
	if calls := callsSince(env.wg, mark); len(calls) != 0 {
		t.Fatalf("the upgrade shutdown touched WireGuard: %v", calls)
	}
	if !env.wg.IsUp("awg0") || !env.wg.IsUp("awg1") {
		t.Fatal("interfaces must stay up")
	}
	if _, err := os.Stat(filepath.Join(env.st.Dir(), "wg", "awg1.conf")); err != nil {
		t.Fatalf("conf file removed: %v", err)
	}
	if pids, _ := filepath.Glob(filepath.Join(env.st.Dir(), "run", "xray-*.pid")); len(pids) != 0 {
		t.Fatalf("xray was not stopped: %v", pids)
	}

	b := successor(t, env)
	res := b.CleanupOrphansKeep(kept)
	if len(res.DownedWG) != 0 || len(res.KeptWG) != 2 || len(res.Errors) != 0 {
		t.Fatalf("cleanup %+v", res)
	}
	started, errs := b.StartAdopted()
	if len(errs) != 0 || len(started) != 2 {
		t.Fatalf("adopted %v, errors %v", started, errs)
	}
	if calls := callsSince(env.wg, mark); len(calls) != 0 {
		t.Fatalf("taking over unchanged interfaces must not touch WireGuard: %v", calls)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, id := range []string{srv.ID, cli.ID} {
		st, err := b.WaitSynced(ctx, id)
		if err != nil || !st.Running || !st.InSync {
			t.Fatalf("%s: %+v %v", id, st, err)
		}
	}
	v, _ := b.Instance(ctx, cli.ID)
	if !v.Status.XrayRunning {
		t.Fatal("client xray not running after the takeover")
	}
	logs, _ := b.Logs(ctx, cli.ID, 50)
	if !strings.Contains(strings.Join(logs, "\n"), "took over WireGuard interface awg1") {
		t.Fatalf("log:\n%s", strings.Join(logs, "\n"))
	}
	// the adopted instances behave normally afterwards: a stop brings them down
	if err := b.Stop(ctx, srv.ID); err != nil {
		t.Fatal(err)
	}
	if env.wg.IsUp("awg0") {
		t.Fatal("stop after takeover")
	}
}

func TestHandoffChangedInstanceIsRebuilt(t *testing.T) {
	env, srv, cli := handoffEnv(t)
	kept := env.e.StopForUpgrade()
	env.e.Close()
	// the server's configuration changed between the two processes
	if err := env.st.Update(func(d *config.Data) error {
		d.Instance(srv.ID).Server.MTU = 1380
		d.Instance(srv.ID).Generation++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// and the client's interface vanished meanwhile (e.g. its userspace
	// WireGuard process died with the old service)
	_ = env.wg.Down("awg1", "")
	mark := len(env.wg.CallLog())

	b := successor(t, env)
	res := b.CleanupOrphansKeep(kept)
	if len(res.DownedWG) != 0 || len(res.KeptWG) != 1 {
		t.Fatalf("cleanup %+v", res)
	}
	if _, errs := b.StartAdopted(); len(errs) != 0 {
		t.Fatal(errs)
	}
	cl := callsSince(env.wg, mark)
	sort.Strings(cl)
	calls := strings.Join(cl, ",")
	if calls != "down awg0,up awg0,up awg1" {
		t.Fatalf("calls %q: the changed server is rebuilt, the vanished client is brought up", calls)
	}
	if !b.IsRunning(srv.ID) || !b.IsRunning(cli.ID) {
		t.Fatal("not running")
	}
}

func TestNoMarkerCleansUpAsBefore(t *testing.T) {
	env, _, _ := handoffEnv(t)
	env.e.StopForUpgrade()
	env.e.Close()
	b := successor(t, env)
	res := b.CleanupOrphansKeep(nil) // no (valid) marker
	if strings.Join(res.DownedWG, ",") != "awg0,awg1" && strings.Join(res.DownedWG, ",") != "awg1,awg0" {
		t.Fatalf("cleanup %+v", res)
	}
	if started, _ := b.StartAdopted(); len(started) != 0 {
		t.Fatalf("nothing to adopt: %v", started)
	}
	if env.wg.IsUp("awg0") || env.wg.IsUp("awg1") {
		t.Fatal("leftovers must be brought down")
	}
	// a normal Close still brings everything down
	env2, _, _ := handoffEnv(t)
	env2.e.Close()
	if env2.wg.IsUp("awg0") || env2.wg.IsUp("awg1") {
		t.Fatal("normal close")
	}
}

// An instance whose last apply failed is stopped normally (its interface
// state is unknown) but stays in the list without a WireGuard key, so the
// successor starts it again the normal way (review finding 1).
func TestHandoffRestartsFailedInstance(t *testing.T) {
	env, srv, cli := handoffEnv(t)
	rt := env.rt(srv.ID)
	rt.mu.Lock()
	rt.attemptedGen = rt.appliedGen + 1
	rt.lastErr = "boom"
	rt.mu.Unlock()
	kept := env.e.StopForUpgrade()
	env.e.Close()
	if len(kept) != 2 || kept[0].Interface != "awg0" || kept[0].WGKey != "" || kept[1].WGKey == "" || env.wg.IsUp("awg0") {
		t.Fatalf("kept %+v, awg0 up %v", kept, env.wg.IsUp("awg0"))
	}
	mark := len(env.wg.CallLog())
	b := successor(t, env)
	if res := b.CleanupOrphansKeep(kept); strings.Join(res.KeptWG, ",") != "awg1" {
		t.Fatalf("cleanup %+v", res)
	}
	if _, errs := b.StartAdopted(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if calls := strings.Join(callsSince(env.wg, mark), ","); calls != "up awg0" {
		t.Fatalf("calls %q: only the failed server is started again", calls)
	}
	if !b.IsRunning(srv.ID) || !b.IsRunning(cli.ID) {
		t.Fatal("not running")
	}
}

// The reviewer's repro: a running client whose latest change cannot be
// applied (its relay node is gone) is not lost silently: it is recorded as
// running before and out of sync, so the successor tries to start it and the
// health check only warns.
func TestHandoffOutOfSyncInstanceIsRecorded(t *testing.T) {
	env, _, cli := handoffEnv(t)
	if _, err := env.e.mutate(func(d *config.Data) error {
		d.Instance(cli.ID).Client.Chain = []string{"does-not-exist"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, _ := env.e.Instance(context.Background(), cli.ID); v.Status.LastError != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	snap := env.e.HandoffSnapshot()
	kept := env.e.StopForUpgrade()
	env.e.Close()
	var c HandoffInstance
	for _, h := range kept {
		if h.ID == cli.ID {
			c = h
		}
	}
	if c.ID == "" || c.InSync || len(kept) != 2 {
		t.Fatalf("kept %+v", kept)
	}
	for i := range snap {
		if snap[i] != kept[i] {
			t.Errorf("snapshot at accept %+v differs from the shutdown record %+v", snap[i], kept[i])
		}
	}
	b := successor(t, env)
	b.CleanupOrphansKeep(kept)
	_, errs := b.StartAdopted()
	if errs["c1"] == nil || !strings.Contains(errs["c1"].Error(), "does-not-exist") {
		t.Fatalf("the successor must try to start the client (and report why it cannot): %v", errs)
	}
}

// HandoffSnapshot records what StopForUpgrade would leave up, without stopping.
func TestHandoffSnapshot(t *testing.T) {
	env, _, _ := handoffEnv(t)
	snap := env.e.HandoffSnapshot()
	if len(snap) != 2 || snap[0].WGKey == "" || !snap[0].InSync || snap[1].WGKey == "" || env.e.RunningCount() != 2 {
		t.Fatalf("%+v", snap)
	}
	kept := env.e.StopForUpgrade()
	for i := range snap {
		if snap[i] != kept[i] {
			t.Errorf("%+v != %+v", snap[i], kept[i])
		}
	}
}

func TestEngineUpgradeRefused(t *testing.T) {
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	off := NewOffline(st)
	if _, err := off.Upgrade(context.Background(), ctl.UpgradeRequest{Path: "/x"}); ctl.CodeOf(err) != ctl.CodeNotRunning {
		t.Fatalf("offline: %v", err)
	}
	off.Close()
	emb, err := New(st, Options{Mode: ctl.ModeEmbedded, WG: NewFakeWG().Factory(), PollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer emb.Close()
	if _, err := emb.Upgrade(context.Background(), ctl.UpgradeRequest{Path: "/x"}); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("embedded: %v", err)
	}
}
