package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/upgrade"
	"advancedwg/internal/wg"
)

const fakeVersionEnv = "AWG_CLI_FAKE_VERSION"

// The test binary answers `version --json` like an advanced-wg of the
// version in AWG_CLI_FAKE_VERSION, or with "embedded" of the version appended
// to its own file (see fakeBinary): a fake new or installed binary that
// keeps its version when it is copied (staged).
func init() {
	v := os.Getenv(fakeVersionEnv)
	if v == "" {
		return
	}
	if v == "embedded" {
		v = embeddedVersion()
	}
	if len(os.Args) == 3 && os.Args[1] == "version" && os.Args[2] == "--json" {
		fmt.Printf(`{"version":%q,"os":%q,"arch":%q,"handoff":1}`+"\n", v, runtime.GOOS, runtime.GOARCH)
		os.Exit(0)
	}
	os.Exit(2)
}

// embeddedVersion reads the version fakeBinary appended to this executable.
func embeddedVersion() string {
	self, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	f, err := os.Open(self)
	if err != nil {
		os.Exit(2)
	}
	defer f.Close()
	st, _ := f.Stat()
	buf := make([]byte, 64)
	n, _ := f.ReadAt(buf, st.Size()-64)
	_, v, ok := strings.Cut(string(buf[:n]), "\nAWGVER=")
	if !ok {
		os.Exit(2)
	}
	return strings.TrimSpace(v)
}

// fakeBinary copies the test binary (see init) to dir/name (+ .exe on
// Windows); a version v is appended to the file (AWG_CLI_FAKE_VERSION=embedded).
func fakeBinary(t *testing.T, dir, name string, v ...string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) > 0 {
		b = append(b, []byte("\nAWGVER="+v[0]+"\n")...)
	}
	p := filepath.Join(dir, name+filepath.Ext(self))
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o755)
	return p
}

// fakeNewBinary is a fake new binary (version from AWG_CLI_FAKE_VERSION).
func fakeNewBinary(t *testing.T) string { return fakeBinary(t, t.TempDir(), "advanced-wg-new") }

// fakeInstalled makes the offline upgrade target a temporary "installed"
// binary (the service is "installed"); content: a fake binary of version v
// (run with AWG_CLI_FAKE_VERSION=embedded), or plain text when v is "".
func fakeInstalled(t *testing.T, v string) string {
	t.Helper()
	dir := t.TempDir()
	var exe string
	if v != "" {
		exe = fakeBinary(t, dir, "advanced-wg", v)
	} else {
		exe = filepath.Join(dir, "advanced-wg")
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		if err := os.WriteFile(exe, []byte("installed binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := upgradeTarget
	upgradeTarget = func() (string, string, error) {
		return chooseOfflineTarget(`C:\elsewhere\this-program`, nil, exe, true, nil)
	}
	t.Cleanup(func() { upgradeTarget = old })
	return exe
}

func TestUpgradeUsage(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	r.want(2, "upgrade")
	r.want(2, "upgrade", filepath.Join(t.TempDir(), "missing"))
	r.want(2, "upgrade", t.TempDir())
	nb := fakeNewBinary(t)
	r.want(2, "upgrade", nb, "--dry-run", "--wait")
	if res := r.want(0, "help", "upgrade"); !strings.Contains(res.out, "--dry-run") || !strings.Contains(res.out, "<exe>.old") {
		t.Fatalf("help:\n%s", res.out)
	}
	over := r.want(0, "--help").out
	if !strings.Contains(over, "upgrade    replace the binary") || strings.Contains(over, "upgrade-helper") {
		t.Fatalf("overview:\n%s", over)
	}
	// the help is ASCII only (also in Chinese the English part)
	for i, c := range r.want(0, "help", "upgrade").out {
		if c > 0x7e || (c < 0x20 && c != '\n') {
			t.Fatalf("non-ASCII %q at %d", c, i)
		}
	}
}

func TestVersionJSONHandoff(t *testing.T) {
	r := &runner{t: t, base: []string{"--data", t.TempDir()}}
	v := decode[map[string]any](t, r.want(0, "version", "--json").out)
	if v["handoff"] != float64(upgrade.HandoffProtocol) || v["version"] != core.Version {
		t.Fatalf("version --json: %v", v)
	}
}

// Offline (service not running), the installed service binary is replaced,
// not this program (finding 6): `sudo ./advanced-wg-new upgrade
// ./advanced-wg-new` works for a service too old for the upgrade route.
func TestUpgradeOffline(t *testing.T) {
	exe := fakeInstalled(t, "1.0.0")
	oldContent, _ := os.ReadFile(exe)
	t.Setenv(fakeVersionEnv, "embedded")
	nb := fakeBinary(t, t.TempDir(), "new", "99.0.0")
	newContent, _ := os.ReadFile(nb)
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}

	res := r.want(0, "upgrade", nb, "--dry-run")
	for _, want := range []string{"Upgrade plan, service not running", exe + "  (1.0.0)", "99.0.0", "only the file is replaced",
		"Replaces the installed service binary " + exe} {
		if !strings.Contains(res.out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, res.out)
		}
	}
	p := decode[ctl.UpgradePlan](t, r.want(0, "upgrade", nb, "--dry-run", "--json").out)
	if !p.Offline || !p.DryRun || p.Accepted || p.NewVersion != "99.0.0" || p.OldVersion != "1.0.0" || p.Exe != exe {
		t.Fatalf("plan %+v", p)
	}
	// without a terminal, --yes is required; nothing is changed
	if res := r.want(2, "upgrade", nb); !strings.Contains(res.err, "--yes") {
		t.Fatalf("stderr: %s", res.err)
	}
	r.want(2, "upgrade", nb, "--json")
	if b, _ := os.ReadFile(exe); string(b) != string(oldContent) {
		t.Fatal("binary changed without --yes")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".*")); len(left) != 0 {
		t.Fatalf("staged copies left: %v", left)
	}
	r.want(2, "upgrade", exe, "--yes") // the binary that would be replaced

	// same version / downgrade need --force (compared with the installed binary)
	same := fakeBinary(t, t.TempDir(), "same", "1.0.0")
	if res := r.want(2, "upgrade", same, "--yes"); !strings.Contains(res.err, "same version") {
		t.Fatalf("stderr: %s", res.err)
	}
	older := fakeBinary(t, t.TempDir(), "older", "0.0.1")
	r.want(2, "upgrade", older, "--yes")

	res = r.want(0, "upgrade", nb, "--yes")
	if !strings.Contains(res.out, "Replaced "+exe+" (1.0.0 -> 99.0.0)") || !strings.Contains(res.out, "advanced-wg service start") {
		t.Fatalf("output:\n%s", res.out)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(newContent) {
		t.Fatal("binary not replaced")
	}
	if b, _ := os.ReadFile(upgrade.BackupPath(exe)); string(b) != string(oldContent) {
		t.Fatal("backup missing")
	}
	p = decode[ctl.UpgradePlan](t, r.want(0, "upgrade", older, "--yes", "--force", "--json").out)
	if !p.Accepted || !p.Offline || p.NewVersion != "0.0.1" || p.OldVersion != "99.0.0" {
		t.Fatalf("forced downgrade %+v", p)
	}
	// not an advanced-wg binary
	other := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(other, []byte("hello"), 0o644)
	r.want(2, "upgrade", other, "--yes")
}

// An installed binary whose version cannot be read: any version is accepted.
func TestUpgradeOfflineUnknownInstalledVersion(t *testing.T) {
	exe := fakeInstalled(t, "")
	t.Setenv(fakeVersionEnv, "0.0.1")
	nb := fakeNewBinary(t)
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	p := decode[ctl.UpgradePlan](t, r.want(0, "upgrade", nb, "--yes", "--json").out)
	if p.OldVersion != "unknown" || p.Exe != exe {
		t.Fatalf("%+v", p)
	}
}

// The offline target: the installed service binary; this program only when
// the service is not installed; refused when it is installed but unknown.
func TestChooseOfflineTarget(t *testing.T) {
	i18n.SetLang("en")
	self := filepath.Join(t.TempDir(), "self")
	inst := filepath.Join(t.TempDir(), "installed")
	if tg, note, err := chooseOfflineTarget(self, nil, inst, true, nil); err != nil || tg != inst || !strings.Contains(note, "installed service binary") {
		t.Errorf("installed: %q %q %v", tg, note, err)
	}
	if tg, note, err := chooseOfflineTarget(inst, nil, inst, true, nil); err != nil || tg != inst || note != "" {
		t.Errorf("running the installed binary: %q %q %v", tg, note, err)
	}
	if tg, note, err := chooseOfflineTarget(self, nil, "", false, nil); err != nil || tg != self || !strings.Contains(note, "not installed") {
		t.Errorf("not installed: %q %q %v", tg, note, err)
	}
	if _, _, err := chooseOfflineTarget(self, nil, "", true, fmt.Errorf("access denied")); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("installed, unknown: %v", err)
	}
	if _, _, err := chooseOfflineTarget("", fmt.Errorf("x"), "", false, nil); err == nil {
		t.Error("no target at all")
	}
}

// Through the service, the upgrade route checks the caller's identity: an
// unprivileged caller gets exit code 7 even though the endpoint ACL let it
// connect. (A privileged caller reaches the engine, which only upgrades as
// part of the service process: usage error.)
func TestUpgradeThroughServicePermission(t *testing.T) {
	ep, eng := startServiceAs(t, ipc.CurrentUserSDDL(), nil)
	nb := fakeNewBinary(t)
	t.Setenv(fakeVersionEnv, "99.0.0")
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	want := 7
	if wg.IsAdmin() {
		want = 2
	}
	r.want(want, "upgrade", nb, "--yes")
	r.want(want, "upgrade", nb, "--dry-run")
	// the hand-over copy in the service's data directory is removed again
	if left, _ := filepath.Glob(filepath.Join(eng.Store.Dir(), "run", "incoming-*")); len(left) != 0 {
		t.Fatalf("hand-over copies left: %v", left)
	}
}

func TestHandOverFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "new-bin")
	os.WriteFile(src, []byte("payload"), 0o644)
	data := t.TempDir()
	var checked fs.FileInfo
	p, cleanup, err := handOverFile(src, data, func(fi fs.FileInfo) error { checked = fi; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if checked == nil || checked.Size() != 7 {
		t.Fatal("the original was not checked")
	}
	if b, _ := os.ReadFile(p); string(b) != "payload" || filepath.Base(p) != "new-bin" ||
		!strings.HasPrefix(p, filepath.Join(data, "run", "incoming-")) {
		t.Fatalf("copy %s", p)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o700 {
			t.Errorf("mode %v", st.Mode())
		}
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
	if _, _, err := handOverFile(filepath.Join(t.TempDir(), "missing"), data, nil); err == nil {
		t.Fatal("missing source")
	}
	// an untrusted original is refused before anything is copied (finding 4)
	deny := ctl.New(ctl.CodePermission, "owned by bob")
	if _, _, err := handOverFile(src, data, func(fs.FileInfo) error { return deny }); err != deny {
		t.Fatalf("check error: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(data, "run", "incoming-*")); len(left) != 0 {
		t.Fatalf("left: %v", left)
	}
}

func TestUpgradeHelperWithoutMarker(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	r.want(3, "upgrade-helper")
	r.want(2, "upgrade-helper", "--timeout", "soon")
}

func TestInfoShowsLastUpgrade(t *testing.T) {
	dir := t.TempDir()
	res := &upgrade.ResultFile{UpgradeResult: ctl.UpgradeResult{Time: time.Now().UTC(), From: "0.4.0", To: "0.5.0",
		RolledBack: true, Reason: "instances not healthy: hq: not running"}}
	if err := upgrade.WriteResult(dir, res); err != nil {
		t.Fatal(err)
	}
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", dir}}
	out := r.want(0, "info").out
	if !strings.Contains(out, "Last upgrade") || !strings.Contains(out, "upgrade 0.4.0 -> 0.5.0 failed and was rolled back") {
		t.Fatalf("info:\n%s", out)
	}
	var in ctl.Info
	if err := json.Unmarshal([]byte(r.want(0, "info", "--json").out), &in); err != nil || in.LastUpgrade == nil || !in.LastUpgrade.RolledBack {
		t.Fatalf("info --json: %+v %v", in, err)
	}
}

func TestUpgradeErrOldService(t *testing.T) {
	i18n.SetLang("en")
	err := upgradeErr(ctl.New(ctl.CodeNotFound, "no such endpoint: POST /v1/upgrade"), "/tmp/advanced-wg new")
	if ctl.CodeOf(err) != ctl.CodeGeneral || !strings.Contains(err.Error(), "too old") ||
		!strings.Contains(err.Error(), "service stop\n") || !strings.Contains(err.Error(), ` upgrade "/tmp/advanced-wg new" --yes`) ||
		!strings.Contains(err.Error(), "service start") {
		t.Fatalf("%v", err)
	}
	other := ctl.New(ctl.CodeUsage, "x")
	if upgradeErr(other, "x") != other {
		t.Fatal("other errors pass through")
	}
}

// stubUpgradeCtl is a service whose Info reports the installed binary and
// whose Upgrade records the request.
type stubUpgradeCtl struct {
	*core.Engine
	exe string
	got chan ctl.UpgradeRequest
}

func (s *stubUpgradeCtl) Info(ctx context.Context) (*ctl.Info, error) {
	in, err := s.Engine.Info(ctx)
	if err == nil {
		in.Exe, in.BootID = s.exe, "stub"
	}
	return in, err
}

func (s *stubUpgradeCtl) Upgrade(_ context.Context, r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	b, _ := os.ReadFile(r.Path) // the service reads the hand-over copy while the request runs
	s.got <- r
	return &ctl.UpgradePlan{Accepted: !r.DryRun, DryRun: r.DryRun, NewFile: string(b), OS: "x/y"}, nil
}

func startStubUpgradeService(t *testing.T, exe string) (string, *stubUpgradeCtl) {
	t.Helper()
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng, err := core.New(st, core.Options{Mode: ctl.ModeService, WG: core.NewFakeWG().Factory()})
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubUpgradeCtl{Engine: eng, exe: exe, got: make(chan ctl.UpgradeRequest, 4)}
	ep := testEndpoint(t)
	l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: ipc.CurrentUserSDDL()})
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(stub)
	srv.SetPrivilegedCheck(func(*http.Request) error { return nil })
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); eng.Close() })
	return ep, stub
}

// Through the service: the original file is checked before the hand-over
// copy (finding 4), the installed binary itself is refused although the
// service only sees the copy (finding 5), and the copy is removed again.
func TestUpgradeOnlineChecksBeforeHandOver(t *testing.T) {
	installed := filepath.Join(t.TempDir(), "advanced-wg")
	os.WriteFile(installed, []byte("installed"), 0o755)
	ep, stub := startStubUpgradeService(t, installed)
	dataDir := stub.Engine.Store.Dir()
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}

	if res := r.want(2, "upgrade", installed, "--yes", "--force"); !strings.Contains(res.err, "installed binary itself") {
		t.Fatalf("stderr: %s", res.err)
	}
	nb := filepath.Join(t.TempDir(), "advanced-wg-new")
	os.WriteFile(nb, []byte("new binary"), 0o755)
	old := upgradeFileCheck
	t.Cleanup(func() { upgradeFileCheck = old })
	upgradeFileCheck = func(fs.FileInfo) error {
		return ctl.New(ctl.CodePermission, "the new binary must be owned by root (it is owned by uid 1000)")
	}
	if res := r.want(7, "upgrade", nb, "--yes"); !strings.Contains(res.err, "owned by root") {
		t.Fatalf("stderr: %s", res.err)
	}
	select {
	case req := <-stub.got:
		t.Fatalf("the service was asked although the file is not trusted: %+v", req)
	default:
	}
	upgradeFileCheck = func(fs.FileInfo) error { return nil }
	p := decode[ctl.UpgradePlan](t, r.want(0, "upgrade", nb, "--yes", "--json").out)
	req := <-stub.got
	if !strings.HasPrefix(req.Path, filepath.Join(dataDir, "run", "incoming-")) || p.NewFile != nb {
		t.Fatalf("request %+v, plan %+v", req, p)
	}
	if left, _ := filepath.Glob(filepath.Join(dataDir, "run", "incoming-*")); len(left) != 0 {
		t.Fatalf("hand-over copies left: %v", left)
	}
}
