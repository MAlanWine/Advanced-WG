package upgrade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func TestDecide(t *testing.T) {
	i18n.SetLang("en")
	ok := InstanceHealth{ID: "a", Name: "hq", RunningBefore: true, InSyncBefore: true, Present: true, Running: true, InSync: true}
	base := HealthInput{Version: "0.5.0", WantVersion: "0.5.0", BootID: "boot-20", OldBootID: "boot-10", Instances: []InstanceHealth{ok}}
	with := func(f func(*HealthInput)) HealthInput {
		in := base
		in.Instances = append([]InstanceHealth(nil), base.Instances...)
		f(&in)
		return in
	}
	cases := []struct {
		name     string
		in       HealthInput
		ok       bool
		reason   string
		warnings int
	}{
		{"healthy", base, true, "", 0},
		{"endpoint down", with(func(in *HealthInput) { in.IPCErr = errors.New("refused") }), false, "does not answer", 0},
		{"old version", with(func(in *HealthInput) { in.Version = "0.4.0" }), false, "expected 0.5.0", 0},
		{"same process", with(func(in *HealthInput) { in.BootID = "boot-10" }), false, "not restarted", 0},
		{"instance stopped", with(func(in *HealthInput) { in.Instances[0].Running = false; in.Instances[0].LastError = "boom" }), false, "hq: not running (boom)", 0},
		{"instance not in sync", with(func(in *HealthInput) { in.Instances[0].InSync = false }), false, "hq: not in sync", 0},
		{"instance deleted meanwhile", with(func(in *HealthInput) { in.Instances[0].Present = false }), true, "", 0},
		{"auto-start instance that was not running before", with(func(in *HealthInput) {
			in.Instances = append(in.Instances, InstanceHealth{ID: "b", Name: "broken", AutoStart: true, Present: true})
		}), true, "", 1},
		{"no instances", with(func(in *HealthInput) { in.Instances = nil }), true, "", 0},
	}
	for _, c := range cases {
		v := Decide(c.in)
		if v.OK != c.ok || !strings.Contains(v.Reason, c.reason) || len(v.Warnings) != c.warnings {
			t.Errorf("%s: %+v", c.name, v)
		}
	}
	m := &Marker{Backup: "x"}
	if !ShouldRollback(Verdict{}, m) || ShouldRollback(Verdict{OK: true}, m) {
		t.Error("ShouldRollback: first failure rolls back, success does not")
	}
	if ShouldRollback(Verdict{}, &Marker{Backup: "x", Rollbacks: 1}) {
		t.Error("never a second rollback")
	}
	if ShouldRollback(Verdict{}, &Marker{}) || ShouldRollback(Verdict{}, nil) {
		t.Error("no backup, no marker: no rollback")
	}
}

func TestInstanceHealthMerge(t *testing.T) {
	before := []Instance{{ID: "a", Name: "hq"}, {ID: "gone", Name: "old"}}
	views := []ctl.InstanceView{
		{Instance: &config.Instance{ID: "a", Name: "hq2", AutoStart: true}, Status: ctl.Status{Running: true, InSync: true}},
		{Instance: &config.Instance{ID: "c", Name: "auto", AutoStart: true}, Status: ctl.Status{}},
		{Instance: &config.Instance{ID: "d", Name: "manual"}, Status: ctl.Status{}},
	}
	got := instanceHealth(before, views)
	if len(got) != 3 || got[0].Name != "hq2" || !got[0].RunningBefore || !got[0].Present || got[1].Present ||
		got[2].ID != "c" || got[2].RunningBefore || !got[2].AutoStart {
		t.Fatalf("%+v", got)
	}
}

// fakeService is a service the helper restarts and queries.
type fakeService struct {
	mu         sync.Mutex
	up         bool
	version    string
	pid        int
	views      []ctl.InstanceView
	restarts   int
	restartErr error
	onRestart  func(n int, f *fakeService)
}

func (f *fakeService) Restart(context.Context) error {
	f.mu.Lock()
	f.restarts++
	n, hook, err := f.restarts, f.onRestart, f.restartErr
	f.mu.Unlock()
	if hook != nil {
		hook(n, f)
	}
	return err
}

func (f *fakeService) set(up bool, version string, pid int, running, inSync bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up, f.version, f.pid = up, version, pid
	f.views = []ctl.InstanceView{{Instance: &config.Instance{ID: "a", Name: "hq", AutoStart: true},
		Status: ctl.Status{Running: running, InSync: inSync}}}
}

func (f *fakeService) Info(context.Context) (*ctl.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &ctl.Info{Version: f.version, PID: f.pid, BootID: fmt.Sprintf("boot-%d", f.pid)}, nil
}

func (f *fakeService) Instances(context.Context) ([]ctl.InstanceView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.views, nil
}

func (f *fakeService) connect(context.Context) (Status, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.up {
		return nil, nil, ctl.New(ctl.CodeNotRunning, "not running")
	}
	return f, func() {}, nil
}

// helperEnv is an installed "binary" that was just replaced, with a marker.
type helperEnv struct {
	dir, exe, backup string
	svc              *fakeService
	m                *Marker
}

func newHelperEnv(t *testing.T, style Style) *helperEnv {
	t.Helper()
	i18n.SetLang("en")
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", exeName())
	os.MkdirAll(filepath.Dir(exe), 0o755)
	writeFile(t, exe, "old binary")
	src := filepath.Join(dir, "new")
	writeFile(t, src, "new binary")
	s, err := Stage(exe, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := s.Commit(style)
	if err != nil {
		t.Fatal(err)
	}
	m := &Marker{WrittenAt: time.Now().UTC(), Phase: PhaseRestarting, OldVersion: "0.4.0", NewVersion: "0.5.0",
		OldExe: exe, Backup: backup, Style: style, OldPID: 10, OldBootID: "boot-10", DataDir: dir,
		Instances: []Instance{{ID: "a", Name: "hq", Interface: "awg0", InSync: true}}}
	if err := WriteMarker(dir, m); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{}
	svc.set(true, "0.4.0", 10, true, true)
	return &helperEnv{dir: dir, exe: exe, backup: backup, svc: svc, m: m}
}

func (h *helperEnv) run(t *testing.T) (*ResultFile, string) {
	t.Helper()
	var log strings.Builder
	var mu sync.Mutex
	res, err := RunHelper(context.Background(), HelperOptions{DataDir: h.dir, Manager: h.svc, Connect: h.svc.connect,
		Timeout: 400 * time.Millisecond, Poll: 20 * time.Millisecond, Log: writerFunc(func(p []byte) {
			mu.Lock()
			log.Write(p)
			mu.Unlock()
		})})
	if err != nil {
		t.Fatal(err)
	}
	return res, log.String()
}

type writerFunc func([]byte)

func (w writerFunc) Write(p []byte) (int, error) { w(p); return len(p), nil }

func TestHelperSuccess(t *testing.T) {
	for _, style := range []Style{StyleRename, StyleWindows} {
		t.Run(string(style), func(t *testing.T) {
			h := newHelperEnv(t, style)
			h.svc.onRestart = func(n int, f *fakeService) {
				f.set(false, "", 0, false, false)
				go func() { // comes up a moment later, applies shortly after
					time.Sleep(50 * time.Millisecond)
					f.set(true, "0.5.0", 20, true, false)
					time.Sleep(50 * time.Millisecond)
					f.set(true, "0.5.0", 20, true, true)
				}()
			}
			res, log := h.run(t)
			if !res.OK || res.RolledBack || res.Reason != "" || h.svc.restarts != 1 {
				t.Fatalf("result %+v, restarts %d\n%s", res, h.svc.restarts, log)
			}
			if m, _ := ReadMarker(h.dir); m != nil {
				t.Error("marker not removed")
			}
			if readFile(t, h.exe) != "new binary" {
				t.Error("binary changed")
			}
			_, err := os.Stat(h.backup)
			if style == StyleWindows && err == nil {
				t.Error("windows: the .old is deleted after success")
			}
			if style == StyleRename && err != nil {
				t.Error("unix: the .old is kept after success")
			}
			r, err := ReadResult(h.dir)
			if err != nil || r == nil || !r.OK || r.From != "0.4.0" || r.To != "0.5.0" || r.Reported {
				t.Fatalf("result file %+v %v", r, err)
			}
			if !strings.Contains(log, "succeeded") {
				t.Errorf("log:\n%s", log)
			}
		})
	}
}

func TestHelperRollback(t *testing.T) {
	for _, style := range []Style{StyleRename, StyleWindows} {
		t.Run(string(style), func(t *testing.T) {
			h := newHelperEnv(t, style)
			var during *Marker
			var resultBefore *ResultFile
			h.svc.onRestart = func(n int, f *fakeService) {
				switch n {
				case 1: // the new version runs, but the instance does not come back
					// the old service recorded the instance with its key when it stopped
					mm, _ := ReadMarker(h.dir)
					mm.Instances[0].WGKey = "key-from-shutdown"
					WriteMarker(h.dir, mm)
					f.set(true, "0.5.0", 20, false, false)
				case 2: // the rollback restart: what the old service would see
					during, _ = ReadMarker(h.dir)
					resultBefore, _ = ReadResult(h.dir)
					if got := readFile(t, h.exe); got != "old binary" {
						t.Errorf("binary at the rollback restart: %q", got)
					}
					f.set(true, "0.4.0", 30, true, true)
				}
			}
			res, log := h.run(t)
			if res.OK || !res.RolledBack || !strings.Contains(res.Reason, "hq: not running") || res.RollbackError != "" {
				t.Fatalf("result %+v\n%s", res, log)
			}
			if h.svc.restarts != 2 {
				t.Fatalf("restarts = %d", h.svc.restarts)
			}
			if during == nil || during.Instances[0].WGKey != "key-from-shutdown" || during.Phase != PhaseRollingBack || during.OldBootID != "boot-20" || !during.HelperRestart || during.Rollbacks != 1 ||
				!strings.Contains(during.RollbackReason, "hq") {
				t.Fatalf("marker during the rollback restart: %+v", during)
			}
			if resultBefore == nil || !resultBefore.RolledBack {
				t.Fatalf("the result must be written before the rollback restart (the restored service logs it): %+v", resultBefore)
			}
			if readFile(t, h.exe) != "old binary" {
				t.Error("not restored")
			}
			if m, _ := ReadMarker(h.dir); m != nil {
				t.Error("marker not removed")
			}
			r, _ := ReadResult(h.dir)
			if r == nil || !r.RolledBack || r.OK {
				t.Fatalf("result file %+v", r)
			}
		})
	}
}

func TestHelperRollbackFailsToo(t *testing.T) {
	h := newHelperEnv(t, StyleRename)
	h.svc.onRestart = func(n int, f *fakeService) { f.set(false, "", 0, false, false) } // never comes up
	res, _ := h.run(t)
	if res.OK || !res.RolledBack || !strings.Contains(res.Reason, "does not answer") || !strings.Contains(res.RollbackError, "not healthy either") {
		t.Fatalf("%+v", res)
	}
	if h.svc.restarts != 2 {
		t.Fatalf("restarts = %d (one rollback only)", h.svc.restarts)
	}
}

func TestHelperNoSecondRollback(t *testing.T) {
	h := newHelperEnv(t, StyleRename)
	h.m.Rollbacks = 1
	if err := WriteMarker(h.dir, h.m); err != nil {
		t.Fatal(err)
	}
	h.svc.onRestart = func(n int, f *fakeService) { f.set(true, "0.4.0", 20, true, true) } // wrong version
	res, log := h.run(t)
	if res.OK || res.RolledBack || h.svc.restarts != 1 || !strings.Contains(log, "no automatic rollback") {
		t.Fatalf("%+v restarts %d\n%s", res, h.svc.restarts, log)
	}
	if readFile(t, h.exe) != "new binary" {
		t.Error("must not roll back a second time")
	}
}

func TestHelperRestartErrorButHealthy(t *testing.T) {
	h := newHelperEnv(t, StyleRename)
	h.svc.restartErr = errors.New("manager timed out")
	h.svc.onRestart = func(n int, f *fakeService) { f.set(true, "0.5.0", 20, true, true) }
	res, log := h.run(t)
	if !res.OK || h.svc.restarts != 1 {
		t.Fatalf("%+v\n%s", res, log)
	}
}

func TestHelperWithoutMarker(t *testing.T) {
	if _, err := RunHelper(context.Background(), HelperOptions{DataDir: t.TempDir()}); !errors.Is(err, ErrNoMarker) {
		t.Fatalf("err = %v", err)
	}
}

// Instances that were already out of sync before the upgrade (their last
// change had failed) do not make the upgrade fail: starting them again may
// fail for the same reason (review finding 1).
func TestDecidePreviouslyOutOfSync(t *testing.T) {
	i18n.SetLang("en")
	for _, st := range []InstanceHealth{
		{Present: true, Running: false},
		{Present: true, Running: true, InSync: false},
	} {
		st.ID, st.Name, st.RunningBefore, st.InSyncBefore = "c", "client", true, false
		v := Decide(HealthInput{Version: "1", WantVersion: "1", Instances: []InstanceHealth{st}})
		if !v.OK || len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "already failed to apply") {
			t.Errorf("%+v: %+v", st, v)
		}
	}
}

// The helper uses the instance list the old service wrote when it stopped
// (sync state), not its accept-time copy.
func TestHelperUsesRefreshedInstances(t *testing.T) {
	h := newHelperEnv(t, StyleRename)
	h.svc.onRestart = func(n int, f *fakeService) {
		m, _ := ReadMarker(h.dir)
		if !m.HelperRestart || m.OldBootID != "boot-10" {
			t.Errorf("the restart must be announced in the marker: %+v", m)
		}
		// the old service's upgrade shutdown: hq was out of sync
		m.Instances[0].InSync = false
		WriteMarker(h.dir, m)
		f.set(true, "0.5.0", 20, false, false)
	}
	res, log := h.run(t)
	if !res.OK || len(res.Warnings) != 1 || h.svc.restarts != 1 {
		t.Fatalf("%+v\n%s", res, log)
	}
}

// If the service that accepted the upgrade was stopped (or restarted) by
// someone else before the helper restarts it, the helper does nothing
// (review finding 9).
func TestHelperServiceStoppedBeforeRestart(t *testing.T) {
	for name, set := range map[string]func(f *fakeService){
		"stopped":   func(f *fakeService) { f.set(false, "", 0, false, false) },
		"restarted": func(f *fakeService) { f.set(true, "0.5.0", 11, true, true) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHelperEnv(t, StyleRename)
			set(h.svc)
			res, _ := h.run(t)
			if res.OK || res.RolledBack || h.svc.restarts != 0 || !strings.Contains(res.Reason, "stopped or restarted by someone else") {
				t.Fatalf("%+v restarts %d", res, h.svc.restarts)
			}
			if m, _ := ReadMarker(h.dir); m != nil {
				t.Error("marker not removed")
			}
			if readFile(t, h.exe) != "new binary" {
				t.Error("the new binary stays installed")
			}
		})
	}
}

// A rollback problem found after the restored service logged the result
// must be logged again: Reported is reset when the content changes (review
// finding 8).
func TestHelperRollbackErrorIsReportedAgain(t *testing.T) {
	h := newHelperEnv(t, StyleRename)
	h.svc.onRestart = func(n int, f *fakeService) {
		if n == 2 { // the restored service starts and logs the result
			r, _ := ReadResult(h.dir)
			if r == nil || !r.RolledBack || r.RollbackError != "" {
				t.Errorf("result at the rollback restart: %+v", r)
			} else {
				r.Reported = true
				WriteResult(h.dir, r)
			}
		}
		f.set(true, "0.4.0", 30+n, false, false) // never healthy
	}
	res, _ := h.run(t)
	if !res.RolledBack || res.RollbackError == "" {
		t.Fatalf("%+v", res)
	}
	r, _ := ReadResult(h.dir)
	if r == nil || r.RollbackError == "" || r.Reported {
		t.Fatalf("the changed result must be reported again: %+v", r)
	}
}
