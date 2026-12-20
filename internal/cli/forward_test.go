package cli

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/fwcheck"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
)

// startServiceFW is startService with a fake system for the forwarding check.
func startServiceFW(t *testing.T, fw fwcheck.Runner) string {
	t.Helper()
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng, err := core.New(st, core.Options{Mode: ctl.ModeService, WG: core.NewFakeWG().Factory(),
		Debounce: 20 * time.Millisecond, Firewall: fw})
	if err != nil {
		t.Fatal(err)
	}
	ep := testEndpoint(t)
	l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: ipc.CurrentUserSDDL()})
	if err != nil {
		eng.Close()
		t.Fatal(err)
	}
	srv := ipc.NewServer(eng)
	go srv.Serve(l)
	t.Cleanup(func() {
		srv.Close()
		eng.Close()
	})
	return ep
}

const incidentText = "Traffic between clients on awg0 is dropped by the firewall (IPv4): ufw's default routed policy is deny"

func TestForwardCheckOutput(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	i18n.SetLang(i18n.EN)
	ep := startServiceFW(t, fwcheck.IncidentFake())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	r.want(0, "server", "create", "--name", "s1", "--iface", "awg0", "--no-xray",
		"--api-port", strconv.Itoa(freePort(t)), "--wg-port", strconv.Itoa(freePort(t)))

	// not running: nothing
	if res := r.want(0, "server", "show", "s1"); strings.Contains(res.out, "Forwarding") {
		t.Errorf("stopped server shows a forwarding check:\n%s", res.out)
	}
	if res := r.want(0, "info"); strings.Contains(res.out, "Forwarding") {
		t.Errorf("info without running servers shows a forwarding check:\n%s", res.out)
	}

	r.want(0, "instance", "start", "s1")
	res := r.want(0, "server", "show", "s1")
	for _, s := range []string{"Forwarding check:", "1 problem(s), see below", "  - " + incidentText,
		"Fix: sudo ufw route allow in on awg0 out on awg0"} {
		if !strings.Contains(res.out, s) {
			t.Errorf("server show lacks %q:\n%s", s, res.out)
		}
	}
	so := decode[instanceOut](t, r.want(0, "server", "show", "s1", "--json").out)
	if fc := so.ForwardingCheck; fc == nil || len(fc.Findings) != 1 || fc.Findings[0].Source != "ufw" ||
		fc.Findings[0].Fix[0] != "sudo ufw route allow in on awg0 out on awg0" || fc.Interface != "awg0" {
		t.Errorf("server show --json: %+v", so.ForwardingCheck)
	}
	// instance list/status do not carry it
	if res := r.want(0, "instance", "status", "s1", "--json"); strings.Contains(res.out, "forwarding") {
		t.Errorf("instance status: %s", res.out)
	}

	res = r.want(0, "info")
	for _, s := range []string{"Forwarding check", "s1 (awg0): 1 problem(s), see below",
		"Forwarding check of server s1 (awg0):", "  - " + incidentText} {
		if !strings.Contains(res.out, s) {
			t.Errorf("info lacks %q:\n%s", s, res.out)
		}
	}
	in := decode[ctl.Info](t, r.want(0, "info", "--json").out)
	if len(in.ForwardChecks) != 1 || in.ForwardChecks[0].Name != "s1" || len(in.ForwardChecks[0].Findings) != 1 {
		t.Errorf("info --json: %+v", in.ForwardChecks)
	}
}

func TestForwardCheckOutputClean(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	i18n.SetLang(i18n.EN)
	fw := fwcheck.IncidentFake()
	fw.Outputs["iptables-save"] = strings.Replace(fw.Outputs["iptables-save"], "COMMIT",
		"-A ufw-user-forward -i awg0 -o awg0 -j ACCEPT\nCOMMIT", 1)
	fw.Outputs["ufw status verbose"] += "Anywhere on awg0           ALLOW FWD   Anywhere on awg0\n"
	ep := startServiceFW(t, fw)
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	r.want(0, "server", "create", "--name", "s1", "--iface", "awg0", "--no-xray",
		"--api-port", strconv.Itoa(freePort(t)), "--wg-port", strconv.Itoa(freePort(t)))
	r.want(0, "instance", "start", "s1")
	res := r.want(0, "server", "show", "s1")
	if !strings.Contains(res.out, "Forwarding check:") || !strings.Contains(res.out, "ok (checked ") || strings.Contains(res.out, "  - ") {
		t.Errorf("server show:\n%s", res.out)
	}
	res = r.want(0, "info")
	if !strings.Contains(res.out, "s1 (awg0): ok (checked ") || strings.Contains(res.out, "Forwarding check of") {
		t.Errorf("info:\n%s", res.out)
	}
}

// Offline (no service): nothing is shown and nothing fails.
func TestForwardCheckOffline(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	r.want(0, "server", "create", "--name", "s1", "--no-xray")
	for _, args := range [][]string{{"server", "show", "s1"}, {"info"}, {"server", "show", "s1", "--json"}, {"info", "--json"}} {
		if res := r.want(0, args...); strings.Contains(strings.ToLower(res.out), "forwarding") {
			t.Errorf("%v shows a forwarding check:\n%s", args, res.out)
		}
	}
}
