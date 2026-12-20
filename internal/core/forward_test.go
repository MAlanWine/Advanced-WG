package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/fwcheck"
	"advancedwg/internal/i18n"
)

const incidentWarning = "warning: Traffic between clients on awg0 is dropped by the firewall (IPv4): ufw's default routed policy is deny"

// waitLog waits until the instance log contains s.
func (env *rtEnv) waitLog(id, s string) string {
	env.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		l := env.logs(id)
		if strings.Contains(l, s) {
			return l
		}
		if time.Now().After(deadline) {
			env.t.Fatalf("log lacks %q:\n%s", s, l)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestForwardCheckOnServerStart(t *testing.T) {
	i18n.SetLang(i18n.EN)
	fake := fwcheck.IncidentFake()
	env := newRTEnv(t, "", func(o *Options) { o.Firewall = fake })
	srv := env.addServer()
	env.start(srv.ID)
	logs := env.waitLog(srv.ID, incidentWarning)
	if !strings.Contains(logs, "Fix: sudo ufw route allow in on awg0 out on awg0") ||
		!strings.Contains(logs, "forwarding check: problems found: 1 (checked: net.ipv4.ip_forward, ufw status verbose, iptables-save, nft list ruleset)") {
		t.Errorf("log:\n%s", logs)
	}
	if strings.Count(logs, "warning: ") != 1 {
		t.Errorf("expected one warning:\n%s", logs)
	}
	ctx := context.Background()
	nCalls := len(fake.Calls())

	// cached: no new commands
	fc, err := env.e.ForwardCheck(ctx, "s1", false)
	if err != nil || fc == nil {
		t.Fatalf("ForwardCheck = %+v, %v", fc, err)
	}
	if len(fc.Findings) != 1 || fc.Findings[0].Kind != "forward_dropped" || fc.Findings[0].Source != "ufw" ||
		fc.Name != "s1" || fc.Interface != "awg0" || fc.InstanceID != srv.ID {
		t.Errorf("check = %+v", fc)
	}
	info, err := env.e.Info(ctx)
	if err != nil || len(info.ForwardChecks) != 1 || len(info.ForwardChecks[0].Findings) != 1 {
		t.Fatalf("info checks = %+v, %v", info.ForwardChecks, err)
	}
	if got := len(fake.Calls()); got != nCalls {
		t.Errorf("cached check ran %d commands", got-nCalls)
	}

	// explicit refresh runs it again (after the de-duplication window)
	ent := env.e.fwEntryFor(srv.ID)
	ent.mu.Lock()
	ent.rep.CheckedAt = ent.rep.CheckedAt.Add(-forwardRefreshTTL)
	ent.mu.Unlock()
	if fc, _ := env.e.ForwardCheck(ctx, srv.ID, true); fc == nil || len(fc.Findings) != 1 {
		t.Fatalf("refresh = %+v", fc)
	}
	if got := len(fake.Calls()); got <= nCalls {
		t.Error("refresh did not run the check")
	}
	// a stale cache is refreshed on the next request, not periodically
	n2 := len(fake.Calls())
	ent = env.e.fwEntryFor(srv.ID)
	ent.mu.Lock()
	ent.rep.CheckedAt = ent.rep.CheckedAt.Add(-forwardTTL)
	ent.mu.Unlock()
	if fc, _ := env.e.ForwardCheck(ctx, srv.ID, false); fc == nil {
		t.Fatal("stale check: nil")
	}
	if len(fake.Calls()) <= n2 {
		t.Error("stale cache was not refreshed")
	}

	// through the service (IPC)
	c := serveCtl(t, env.e)
	fc, err = c.ForwardCheck(ctx, "s1", false)
	if err != nil || fc == nil || len(fc.Findings) != 1 || !strings.HasPrefix(fc.Findings[0].Text, "Traffic between clients on awg0") {
		t.Fatalf("ipc check = %+v, %v", fc, err)
	}
	if info, err := c.Info(ctx); err != nil || len(info.ForwardChecks) != 1 {
		t.Fatalf("ipc info = %+v, %v", info, err)
	}

	// stopped: nothing
	if err := env.e.Stop(ctx, srv.ID); err != nil {
		t.Fatal(err)
	}
	if fc, err := c.ForwardCheck(ctx, "s1", true); err != nil || fc != nil {
		t.Errorf("stopped: %+v, %v", fc, err)
	}
	if info, _ := env.e.Info(ctx); len(info.ForwardChecks) != 0 {
		t.Errorf("stopped: info checks = %+v", info.ForwardChecks)
	}
	if _, err := c.ForwardCheck(ctx, "nope", false); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Errorf("unknown instance: %v", err)
	}
}

func TestForwardCheckClean(t *testing.T) {
	i18n.SetLang(i18n.EN)
	fake := fwcheck.IncidentFake()
	fake.Outputs["ufw status verbose"] = "Status: inactive\n"
	fake.Outputs["iptables-save"] = "*filter\n:INPUT ACCEPT [0:0]\n:FORWARD ACCEPT [0:0]\n:OUTPUT ACCEPT [0:0]\nCOMMIT\n"
	env := newRTEnv(t, "", func(o *Options) { o.Firewall = fake })
	srv := env.addServer()
	env.start(srv.ID)
	logs := env.waitLog(srv.ID, "forwarding check: no problem found")
	if strings.Contains(logs, "warning: ") {
		t.Errorf("unexpected warning:\n%s", logs)
	}
	fc, _ := env.e.ForwardCheck(context.Background(), srv.ID, false)
	if fc == nil || fc.Findings == nil || len(fc.Findings) != 0 {
		t.Errorf("check = %+v", fc)
	}
}

// Without Options.Firewall and with a fake WireGuard (all tests), or on
// other systems, no check runs; offline never runs one.
func TestForwardCheckDisabled(t *testing.T) {
	env := newRTEnv(t, "", nil)
	srv := env.addServer()
	env.start(srv.ID)
	ctx := context.Background()
	if fc, err := env.e.ForwardCheck(ctx, srv.ID, true); fc != nil || err != nil {
		t.Errorf("disabled: %+v, %v", fc, err)
	}
	if info, _ := env.e.Info(ctx); info.ForwardChecks != nil {
		t.Errorf("disabled: info = %+v", info.ForwardChecks)
	}
	time.Sleep(100 * time.Millisecond)
	if l := env.logs(srv.ID); strings.Contains(l, "forwarding check") {
		t.Errorf("log:\n%s", l)
	}
	off := NewOffline(env.st)
	if fc, err := off.ForwardCheck(ctx, srv.ID, true); fc != nil || err != nil {
		t.Errorf("offline: %+v, %v", fc, err)
	}
}
