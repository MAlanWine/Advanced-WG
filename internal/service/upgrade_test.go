package service

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/upgrade"
)

// End-to-end upgrade tests: real services (run, in this process, on a
// temporary data directory and a private endpoint) with FakeWG, the upgrade
// route over IPC, and the helper run in-process with a fake service manager
// that stops one service and starts the next. Nothing touches the real
// binary, data directory or service manager.

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// svcRun is one running service process (simulated).
type svcRun struct {
	t      *testing.T
	cancel context.CancelFunc
	done   chan error
	logs   *syncBuffer
}

func (s *svcRun) stop() {
	s.t.Helper()
	s.cancel()
	select {
	case err := <-s.done:
		if err != nil {
			s.t.Errorf("service stopped with %v", err)
		}
	case <-time.After(30 * time.Second):
		s.t.Fatal("service did not stop")
	}
}

type upgradeHarness struct {
	t                   *testing.T
	dir, ep             string
	exe, newBin, oldBin string
	fake                *core.FakeWG
	spawned             chan []string
}

func newUpgradeHarness(t *testing.T) *upgradeHarness {
	i18n.SetLang("en")
	bin := t.TempDir()
	name := "advanced-wg"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	h := &upgradeHarness{t: t, dir: t.TempDir(), ep: testEndpoint(t), exe: filepath.Join(bin, name),
		fake: core.NewFakeWG(), spawned: make(chan []string, 4)}
	dl := t.TempDir()
	h.newBin, h.oldBin = filepath.Join(dl, "advanced-wg-new"), filepath.Join(dl, "advanced-wg-older")
	for p, v := range map[string]string{h.exe: "0.4.0", h.newBin: "0.5.0", h.oldBin: "0.3.0"} {
		if err := os.WriteFile(p, []byte("version="+v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// env is the upgrade environment of a service process running version v.
func (h *upgradeHarness) env(v string) *upgradeEnv {
	return &upgradeEnv{
		version: v, goos: runtime.GOOS, arch: runtime.GOARCH,
		exe:     func() (string, error) { return h.exe, nil },
		managed: func() error { return nil },
		spawn:   func(argv []string) error { h.spawned <- argv; return nil },
		probe: func(p string) (*upgrade.BinaryInfo, error) {
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			return &upgrade.BinaryInfo{Version: strings.TrimPrefix(string(b), "version="), OS: runtime.GOOS,
				Arch: runtime.GOARCH, Handoff: upgrade.HandoffProtocol}, nil
		},
		style: upgrade.DefaultStyle(), now: time.Now, timeout: 10 * time.Second,
	}
}

// start runs a service process with version v (a fake PID, so that several
// "processes" can run one after the other in this test process).
func (h *upgradeHarness) start(v string) *svcRun {
	h.t.Helper()
	o := Options{DataDir: h.dir, Endpoint: h.ep, SDDL: ipc.CurrentUserSDDL(), Lang: "en", upgrade: h.env(v),
		privileged: func(*http.Request) error { return nil }}
	ctx, cancel := context.WithCancel(context.Background())
	s := &svcRun{t: h.t, cancel: cancel, done: make(chan error, 1), logs: &syncBuffer{}}
	ready := make(chan struct{})
	go func() {
		s.done <- run(ctx, o, core.Options{WG: h.fake.Factory(), Debounce: 20 * time.Millisecond}, s.logs, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-s.done:
		h.t.Fatalf("service %s exited early: %v\n%s", v, err, s.logs)
	case <-time.After(30 * time.Second):
		h.t.Fatalf("service %s not ready\n%s", v, s.logs)
	}
	return s
}

func (h *upgradeHarness) connect() *ipc.Client {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := ipc.Connect(ctx, h.ep)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(c.Close)
	return c
}

func (h *upgradeHarness) read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// helper runs the upgrade helper in-process: restarts go through next.
func (h *upgradeHarness) helper(next func(n int)) *upgrade.ResultFile {
	h.t.Helper()
	n := 0
	res, err := upgrade.RunHelper(context.Background(), upgrade.HelperOptions{
		DataDir: h.dir, Timeout: 10 * time.Second, Poll: 50 * time.Millisecond,
		Manager: managerFunc(func() { n++; next(n) }),
		Connect: func(ctx context.Context) (upgrade.Status, func(), error) {
			c, err := ipc.Connect(ctx, h.ep)
			if err != nil {
				return nil, nil, err
			}
			return c, c.Close, nil
		},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

type managerFunc func()

func (f managerFunc) Restart(context.Context) error { f(); return nil }

// startServerInstance creates and starts a server instance (no xray).
func startServerInstance(t *testing.T, c ctl.Controller) string {
	t.Helper()
	ctx := context.Background()
	v, err := c.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("hq"), Interface: ctl.Ptr("awg0"),
		APIPort: ctl.Ptr(freeTCPPort(t)), WGPort: ctl.Ptr(freeTCPPort(t)), XrayEnabled: ctl.Ptr(false), AutoStart: ctl.Ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(ctx, v.Instance.ID); err != nil {
		t.Fatal(err)
	}
	return v.Instance.ID
}

func waitLog(t *testing.T, s *svcRun, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(s.logs.String(), want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("log lacks %q:\n%s", want, s.logs)
}

func TestUpgradeThroughServiceHandsOver(t *testing.T) {
	h := newUpgradeHarness(t)
	a := h.start("0.4.0")
	c := h.connect()
	id := startServerInstance(t, c)
	ctx := context.Background()

	// validation errors
	for _, bad := range []struct {
		r    ctl.UpgradeRequest
		code ctl.Code
	}{
		{ctl.UpgradeRequest{Path: "relative/advanced-wg"}, ctl.CodeUsage},
		{ctl.UpgradeRequest{Path: h.exe}, ctl.CodeUsage},
		{ctl.UpgradeRequest{Path: h.oldBin}, ctl.CodeUsage}, // downgrade without --force
		{ctl.UpgradeRequest{Path: filepath.Join(h.dir, "missing")}, ctl.CodeUsage},
	} {
		if _, err := c.Upgrade(ctx, bad.r); ctl.CodeOf(err) != bad.code {
			t.Errorf("%+v: err = %v (code %s), want %s", bad.r, err, ctl.CodeOf(err), bad.code)
		}
	}
	if p, err := c.Upgrade(ctx, ctl.UpgradeRequest{Path: h.oldBin, Force: true, DryRun: true}); err != nil || p.NewVersion != "0.3.0" {
		t.Fatalf("forced downgrade dry run: %+v %v", p, err)
	}

	// dry run: the plan, nothing changed
	plan, err := c.Upgrade(ctx, ctl.UpgradeRequest{Path: h.newBin, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Accepted || !plan.DryRun || plan.OldVersion != "0.4.0" || plan.NewVersion != "0.5.0" || plan.Exe != h.exe ||
		len(plan.Instances) != 1 || plan.Instances[0].Interface != "awg0" || len(plan.Steps) == 0 {
		t.Fatalf("dry-run plan %+v", plan)
	}
	if h.read(h.exe) != "version=0.4.0" {
		t.Fatal("dry run changed the binary")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(h.exe), ".*")); len(left) != 0 {
		t.Fatalf("dry run left files: %v", left)
	}
	if m, _ := upgrade.ReadMarker(h.dir); m != nil {
		t.Fatal("dry run wrote a marker")
	}
	select {
	case argv := <-h.spawned:
		t.Fatalf("dry run started the helper: %v", argv)
	default:
	}

	// the upgrade
	plan, err = c.Upgrade(ctx, ctl.UpgradeRequest{Path: h.newBin})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Accepted || plan.Backup != upgrade.BackupPath(h.exe) {
		t.Fatalf("plan %+v", plan)
	}
	if h.read(h.exe) != "version=0.5.0" || h.read(plan.Backup) != "version=0.4.0" {
		t.Fatal("binary not replaced")
	}
	argv := <-h.spawned
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, h.exe+" upgrade-helper --data "+h.dir+" --socket "+h.ep) {
		t.Fatalf("helper argv %q", argv)
	}
	if runtime.GOOS == "linux" && argv[0] != "systemd-run" {
		t.Fatalf("linux helper argv %q", argv)
	}
	m, err := upgrade.ReadMarker(h.dir)
	infoA, _ := c.Info(ctx)
	// the marker identifies the old process by its boot ID and is complete
	// already (WireGuard keys, sync state), even if that process were killed
	if err != nil || m == nil || m.Phase != upgrade.PhaseRestarting || m.OldBootID == "" || m.OldBootID != infoA.BootID ||
		m.HelperRestart || m.NewVersion != "0.5.0" || len(m.Instances) != 1 || m.Instances[0].ID != id ||
		m.Instances[0].WGKey == "" || !m.Instances[0].InSync {
		t.Fatalf("marker %+v %v", m, err)
	}
	if _, err := c.Upgrade(ctx, ctl.UpgradeRequest{Path: h.newBin}); ctl.CodeOf(err) != ctl.CodeConflict {
		t.Fatalf("second upgrade while one is in progress: %v", err)
	}
	waitLog(t, a, "upgrade 0.4.0 -> 0.5.0 accepted")

	// the helper restarts: A stops for the upgrade, B (0.5.0) takes over
	upsBefore := h.fake.CountCalls("up ")
	var b *svcRun
	res := h.helper(func(n int) {
		a.stop()
		if mm, _ := upgrade.ReadMarker(h.dir); mm == nil || len(mm.Instances) != 1 || mm.Instances[0].WGKey == "" {
			t.Errorf("the old service must record the WireGuard keys at its upgrade shutdown: %+v", mm)
		}
		b = h.start("0.5.0")
	})
	defer func() {
		if b != nil {
			b.stop()
		}
	}()
	if !res.OK || res.RolledBack || res.From != "0.4.0" || res.To != "0.5.0" {
		t.Fatalf("result %+v\nA:\n%s\nB:\n%s", res, a.logs, b.logs)
	}
	if n := h.fake.CountCalls("down "); n != 0 {
		t.Fatalf("WireGuard was brought down %d time(s): %v", n, h.fake.CallLog())
	}
	if h.fake.CountCalls("up ") != upsBefore {
		t.Fatalf("WireGuard was rebuilt: %v", h.fake.CallLog())
	}
	if !strings.Contains(a.logs.String(), "stopped for the upgrade") {
		t.Errorf("A log:\n%s", a.logs)
	}
	for _, want := range []string{"upgrade handoff from version 0.4.0", "kept WireGuard interface awg0 up", "running again: hq"} {
		waitLog(t, b, want)
	}
	waitLog(t, b, "upgrade 0.4.0 -> 0.5.0 succeeded") // the result is logged by the new service
	if mm, _ := upgrade.ReadMarker(h.dir); mm != nil {
		t.Fatal("marker not removed")
	}
	_, berr := os.Stat(plan.Backup)
	if (upgrade.DefaultStyle() == upgrade.StyleWindows) != os.IsNotExist(berr) {
		t.Errorf("backup after success: %v (windows deletes it, unix keeps it)", berr)
	}
	c2 := h.connect()
	info, err := c2.Info(ctx)
	if err != nil || info.Version != "0.5.0" || info.LastUpgrade == nil || !info.LastUpgrade.OK || info.Exe != h.exe {
		t.Fatalf("info %+v %v", info, err)
	}
	// every "process" here has the same PID (finding 2: a reused PID): the
	// handover works on boot IDs
	if info.PID != infoA.PID || info.BootID == "" || info.BootID == infoA.BootID {
		t.Fatalf("boot IDs: old %q (pid %d), new %q (pid %d)", infoA.BootID, infoA.PID, info.BootID, info.PID)
	}
	v, err := c2.Instance(ctx, id)
	if err != nil || !v.Status.Running || !v.Status.InSync {
		t.Fatalf("instance after the upgrade: %+v %v", v, err)
	}
}

func TestUpgradeThroughServiceRollsBack(t *testing.T) {
	h := newUpgradeHarness(t)
	a := h.start("0.4.0")
	c := h.connect()
	id := startServerInstance(t, c)
	if _, err := c.Upgrade(context.Background(), ctl.UpgradeRequest{Path: h.newBin}); err != nil {
		t.Fatal(err)
	}
	<-h.spawned
	var b, last *svcRun
	res := h.helper(func(n int) {
		switch n {
		case 1: // the new binary turns out to be broken (reports a wrong version)
			a.stop()
			b = h.start("0.5.1")
		case 2: // rollback: the restored old binary starts
			if got := h.read(h.exe); got != "version=0.4.0" {
				t.Errorf("binary at the rollback restart: %q", got)
			}
			b.stop()
			last = h.start("0.4.0")
		}
	})
	defer func() {
		if last != nil {
			last.stop()
		}
	}()
	if res.OK || !res.RolledBack || !strings.Contains(res.Reason, "version 0.5.1, expected 0.5.0") || res.RollbackError != "" {
		t.Fatalf("result %+v", res)
	}
	if h.read(h.exe) != "version=0.4.0" {
		t.Fatal("binary not restored")
	}
	waitLog(t, last, "upgrade 0.4.0 -> 0.5.0 failed and was rolled back to 0.4.0")
	ctx := context.Background()
	info, err := h.connect().Info(ctx)
	if err != nil || info.Version != "0.4.0" || info.LastUpgrade == nil || !info.LastUpgrade.RolledBack {
		t.Fatalf("info %+v %v", info, err)
	}
	if v, err := h.connect().Instance(ctx, id); err != nil || !v.Status.Running {
		t.Fatalf("instance after the rollback: %+v %v", v, err)
	}
}

// Without a marker naming this process, a stop takes the interfaces down
// as always; an expired marker is ignored and removed at the next start.
func TestServiceStopWithoutMarker(t *testing.T) {
	h := newUpgradeHarness(t)
	a := h.start("0.4.0")
	startServerInstance(t, h.connect())
	// a marker for another process, and one that expired, change nothing
	m := &upgrade.Marker{WrittenAt: time.Now().UTC(), Phase: upgrade.PhaseRestarting, OldBootID: "someone-else", HelperRestart: true, NewVersion: "9"}
	if err := upgrade.WriteMarker(h.dir, m); err != nil {
		t.Fatal(err)
	}
	a.stop()
	if h.fake.CountCalls("down awg0") != 1 {
		t.Fatalf("normal stop: %v", h.fake.CallLog())
	}
	m.WrittenAt = time.Now().Add(-time.Hour).UTC()
	if err := upgrade.WriteMarker(h.dir, m); err != nil {
		t.Fatal(err)
	}
	h.fake.SetUp("awg0") // a leftover interface
	b := h.start("0.4.0")
	defer b.stop()
	if !strings.Contains(b.logs.String(), "expired handoff marker") || !strings.Contains(b.logs.String(), "brought down leftover WireGuard interface awg0") {
		t.Fatalf("log:\n%s", b.logs)
	}
	if mm, _ := upgrade.ReadMarker(h.dir); mm != nil {
		t.Fatal("expired marker not removed")
	}
}

// An administrator stop between the accepted upgrade and the helper's
// restart is a normal stop (interfaces down), and the helper then does not
// start the service again (finding 9).
func TestUpgradeAdminStopBeforeHelperRestart(t *testing.T) {
	h := newUpgradeHarness(t)
	a := h.start("0.4.0")
	c := h.connect()
	startServerInstance(t, c)
	if _, err := c.Upgrade(context.Background(), ctl.UpgradeRequest{Path: h.newBin}); err != nil {
		t.Fatal(err)
	}
	<-h.spawned
	a.stop() // the administrator stops the service before the helper runs
	if h.fake.CountCalls("down awg0") != 1 {
		t.Fatalf("an admin stop must be a normal stop: %v", h.fake.CallLog())
	}
	restarted := false
	res := h.helper(func(int) { restarted = true })
	if restarted || res.OK || !strings.Contains(res.Reason, "stopped or restarted by someone else") {
		t.Fatalf("restarted %v, result %+v", restarted, res)
	}
	if m, _ := upgrade.ReadMarker(h.dir); m != nil {
		t.Fatal("marker not removed")
	}
	if h.read(h.exe) != "version=0.5.0" {
		t.Fatal("the new binary stays installed (it runs from the next start)")
	}
}

// A binary directory other users can write to is refused before anything
// is staged (finding 11; the real check is Unix-only).
func TestUpgradeRefusesUntrustedDirectory(t *testing.T) {
	h := newUpgradeHarness(t)
	o := Options{DataDir: h.dir, Endpoint: h.ep, SDDL: ipc.CurrentUserSDDL(), Lang: "en", upgrade: h.env("0.4.0"),
		privileged: func(*http.Request) error { return nil }}
	o.upgrade.checkDir = func(dir string) error {
		if dir != filepath.Dir(h.exe) {
			t.Errorf("checked %s", dir)
		}
		return ctl.New(ctl.CodePermission, "writable by others")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		done <- run(ctx, o, core.Options{WG: h.fake.Factory()}, &syncBuffer{}, func() { close(ready) })
	}()
	<-ready
	defer func() { cancel(); <-done }()
	if _, err := h.connect().Upgrade(ctx, ctl.UpgradeRequest{Path: h.newBin, DryRun: true}); ctl.CodeOf(err) != ctl.CodePermission {
		t.Fatalf("err = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(h.exe), ".*")); len(left) != 0 {
		t.Fatalf("staged: %v", left)
	}
}
