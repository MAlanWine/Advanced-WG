package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
)

// TestUpgradeHandoffRealXray simulates the handoff restart of an upgrade
// with real xray processes (skipped unless XRAY_BIN is set): an xray-mode
// client and its server carry a UDP flow (the WireGuard packets) through a
// relay; engine A stops for the upgrade, engine B (the "new service" on the
// same data directory and WireGuard) takes over. WireGuard must not be
// touched and the UDP flow must resume quickly. The measured gap is logged.
func TestUpgradeHandoffRealXray(t *testing.T) {
	n := newHotNet(t)
	if !n.flow.WaitEchoes(10, 10*time.Second) {
		t.Fatal("flow not stable")
	}
	mark := len(n.wg.CallLog())
	n.flow.ResetGap()

	t0 := time.Now()
	kept := n.e.StopForUpgrade()
	n.e.Close()
	tStopped := time.Since(t0)
	if len(kept) != 2 {
		t.Fatalf("kept %+v", kept)
	}

	st, err := config.Open(n.st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(st, Options{Mode: ctl.ModeService, WG: n.wg.Factory(), ReconcileInterval: time.Hour, PollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	t.Cleanup(func() {
		if t.Failed() {
			for _, id := range []string{n.srv, n.cli} {
				l, _ := b.Logs(context.Background(), id, 200)
				t.Logf("new engine, log of %s:\n%s", id, strings.Join(l, "\n"))
			}
		}
	})
	if res := b.CleanupOrphansKeep(kept); len(res.KeptWG) != 2 || len(res.DownedWG) != 0 {
		t.Fatalf("cleanup %+v", res)
	}
	started, errs := b.StartAdopted()
	tAdopted := time.Since(t0)
	if len(errs) != 0 || len(started) != 2 {
		t.Fatalf("adopted %v, errors %v", started, errs)
	}
	if !n.flow.WaitEchoes(5, 20*time.Second) {
		t.Fatal("the UDP flow did not resume after the handoff")
	}
	_, gap := n.flow.Stats()
	// (StartAdopted returns 800ms after starting xray: xray.Start waits that
	// long to catch an immediate exit; xray forwards long before)
	t.Logf("handoff: control plane stopped after %v, StartAdopted returned after %v; longest UDP gap (packets every 50ms): %v",
		tStopped.Round(time.Millisecond), tAdopted.Round(time.Millisecond), gap.Round(time.Millisecond))
	if gap > 2*time.Second {
		t.Errorf("UDP gap %v during the handoff (want < 2s)", gap)
	}
	if calls := n.wg.CallLog()[mark:]; len(calls) != 0 {
		t.Errorf("WireGuard was touched during the handoff: %v", calls)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, id := range []string{n.srv, n.cli} {
		if s, err := b.WaitSynced(ctx, id); err != nil || !s.InSync || !s.XrayRunning {
			t.Fatalf("%s after the handoff: %+v %v", id, s, err)
		}
	}
	// the new engine's tunnel still goes through the relay
	if !n.carried("relay1", n.srvXray) {
		t.Error("not through relay1 after the handoff")
	}
}
