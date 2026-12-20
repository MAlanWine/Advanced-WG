package upgrade

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

const fakeBinEnv = "AWG_FAKE_BIN"

// TestMain lets the test binary act as a fake advanced-wg (or a process that
// just runs) when AWG_FAKE_BIN is set.
func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeBinEnv); mode != "" {
		fakeBinMain(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeBinMain(mode string) {
	args := os.Args[1:]
	switch mode {
	case "sleep":
		time.Sleep(time.Hour)
	case "jobcheck": // wait until the test put this process into a job, then check
		bufio.NewReader(os.Stdin).ReadString('\n')
		if err := CheckDetachable(); err != nil {
			fmt.Println(err)
		} else {
			fmt.Println("ok")
		}
	case "garbage":
		fmt.Println("hello")
	case "fail":
		fmt.Fprintln(os.Stderr, "broken")
		os.Exit(3)
	default: // a version
		if len(args) == 2 && args[0] == "version" && args[1] == "--json" {
			b, _ := json.Marshal(BinaryInfo{Version: mode, OS: runtime.GOOS, Arch: runtime.GOARCH, Handoff: HandoffProtocol})
			fmt.Println(string(b))
			return
		}
		os.Exit(2)
	}
}

// ---------------------------------------------------------------- versions

func TestParseAndCompareVersion(t *testing.T) {
	for _, s := range []string{"1.2.3", "v0.4.0", "0.5.0-rc.1", "1.0.0+build5", "10.20.30-beta"} {
		if _, err := ParseVersion(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "1.2", "1.2.3.4", "a.b.c", "1.02.3", "1.2.3-", "-1.2.3", "1..3"} {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("%q: expected an error", s)
		}
	}
	order := []string{"0.4.0", "0.4.1-alpha", "0.4.1-alpha.1", "0.4.1-alpha.beta", "0.4.1-beta.2", "0.4.1-beta.11", "0.4.1-rc.1", "0.4.1", "0.5.0", "1.0.0"}
	for i := range order {
		for j := range order {
			a, _ := ParseVersion(order[i])
			b, _ := ParseVersion(order[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := Compare(a, b); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
}

func TestCheckCandidate(t *testing.T) {
	i18n.SetLang("en")
	cur := Current{Version: "0.5.0", OS: "linux", Arch: "amd64"}
	nb := func(v, goos, arch string, h int) *BinaryInfo {
		return &BinaryInfo{Version: v, OS: goos, Arch: arch, Handoff: h}
	}
	cases := []struct {
		name        string
		b           *BinaryInfo
		force, hand bool
		wantErr     string
	}{
		{"newer", nb("0.6.0", "linux", "amd64", 1), false, true, ""},
		{"newer pre-release", nb("0.6.0-rc.1", "linux", "amd64", 1), false, true, ""},
		{"same version", nb("0.5.0", "linux", "amd64", 1), false, true, "same version"},
		{"same version forced", nb("0.5.0", "linux", "amd64", 1), true, true, ""},
		{"downgrade", nb("0.4.9", "linux", "amd64", 1), false, true, "--force to downgrade"},
		{"downgrade forced", nb("0.4.9", "linux", "amd64", 1), true, true, ""},
		{"wrong os", nb("0.6.0", "windows", "amd64", 1), true, true, "windows/amd64"},
		{"wrong arch", nb("0.6.0", "linux", "arm64", 1), true, true, "linux/arm64"},
		{"bad version", nb("six", "linux", "amd64", 1), true, true, "invalid version"},
		{"no handoff (service)", nb("0.6.0", "linux", "amd64", 0), true, true, "does not support the seamless upgrade"},
		{"no handoff (offline)", nb("0.6.0", "linux", "amd64", 0), false, false, ""},
		{"nil", nil, true, true, "did not report"},
	}
	for _, c := range cases {
		err := CheckCandidate(cur, c.b, c.force, c.hand)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
		case err != nil && ctl.CodeOf(err) != ctl.CodeUsage:
			t.Errorf("%s: code %s, want usage", c.name, ctl.CodeOf(err))
		}
	}
	// a development build (or an installed binary of unknown version) accepts any valid version
	for _, v := range []string{"dev", "unknown"} {
		if err := CheckCandidate(Current{Version: v, OS: "linux", Arch: "amd64"}, nb("0.1.0", "linux", "amd64", 1), false, true); err != nil {
			t.Errorf("%s build: %v", v, err)
		}
	}
}

// ---------------------------------------------------------------- marker

func TestMarkerReadWriteAndValidity(t *testing.T) {
	dir := t.TempDir()
	if m, err := ReadMarker(dir); m != nil || err != nil {
		t.Fatalf("no marker: %v %v", m, err)
	}
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m := &Marker{WrittenAt: t0, Phase: PhaseRestarting, OldVersion: "0.4.0", NewVersion: "0.5.0",
		OldExe: "/usr/local/bin/advanced-wg", Backup: "/usr/local/bin/advanced-wg.old", Style: StyleRename,
		OldPID: 100, OldBootID: "b1", HelperRestart: true, Endpoint: "/run/x.sock", DataDir: dir,
		HelperTimeout: Duration(30 * time.Second),
		Instances:     []Instance{{ID: "a", Name: "s1", Interface: "awg0", WGKey: "k1", Generation: 3, InSync: true}}}
	if err := WriteMarker(dir, m); err != nil {
		t.Fatal(err)
	}
	got, err := ReadMarker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != 1 || !got.WrittenAt.Equal(t0) || got.Instances[0].WGKey != "k1" || !got.Instances[0].InSync ||
		time.Duration(got.HelperTimeout) != 30*time.Second || got.Style != StyleRename || got.OldBootID != "b1" {
		t.Fatalf("round trip: %+v", got)
	}
	raw, _ := os.ReadFile(MarkerPath(dir))
	for _, k := range []string{`"written_at"`, `"phase": "restarting"`, `"old_version"`, `"new_version"`, `"old_exe"`,
		`"backup_path"`, `"old_pid": 100`, `"old_boot_id": "b1"`, `"helper_restart": true`, `"instances"`, `"wg_key"`,
		`"in_sync": true`, `"helper_timeout": "30s"`} {
		if !bytes.Contains(raw, []byte(k)) {
			t.Errorf("marker JSON lacks %s:\n%s", k, raw)
		}
	}
	// no temporary files are left behind
	files, _ := os.ReadDir(RunDir(dir))
	if len(files) != 1 {
		t.Errorf("run dir: %v", files)
	}

	cases := []struct {
		name               string
		phase              string
		age                time.Duration
		boot               string
		helper             bool // the helper announced its restart
		shutdown, takeover bool
	}{
		{"old process, helper restarting", PhaseRestarting, 10 * time.Second, "boot-old", true, true, true},
		{"old process, stopped before the helper restarts it (admin stop)", PhaseRestarting, 10 * time.Second, "boot-old", false, false, true},
		{"another process", PhaseRestarting, 10 * time.Second, "boot-new", true, false, true},
		{"no boot ID", PhaseRestarting, 10 * time.Second, "", true, false, true},
		{"rolling back", PhaseRollingBack, time.Minute, "boot-new", true, false, true},
		{"at the limit", PhaseRestarting, MarkerTTL, "boot-old", true, true, true},
		{"expired", PhaseRestarting, MarkerTTL + time.Second, "boot-old", true, false, false},
		{"already adopted", PhaseAdopted, 10 * time.Second, "boot-old", true, false, false},
		{"clock skew (future)", PhaseRestarting, -time.Minute, "boot-old", true, true, true},
	}
	for _, c := range cases {
		mm := *m
		mm.Phase, mm.OldBootID, mm.HelperRestart = c.phase, "boot-old", c.helper
		now := t0.Add(c.age)
		if got := mm.ValidForShutdown(c.boot, now); got != c.shutdown {
			t.Errorf("%s: ValidForShutdown = %v", c.name, got)
		}
		// a starting process takes over whatever its PID (PIDs are reused)
		if got := mm.ValidForTakeover(now); got != c.takeover {
			t.Errorf("%s: ValidForTakeover = %v", c.name, got)
		}
	}
	mm := *m
	mm.OldBootID, mm.HelperRestart = "", true
	if mm.ValidForShutdown("", t0) {
		t.Error("an empty boot ID never matches")
	}
	if m.Stale(t0.Add(StaleAfter)) || !m.Stale(t0.Add(StaleAfter+time.Second)) {
		t.Error("Stale")
	}
	var nilM *Marker
	if nilM.ValidForShutdown("x", t0) || nilM.ValidForTakeover(t0) {
		t.Error("nil marker must not be valid")
	}

	// malformed markers
	for _, s := range []string{"{", `{"format":2,"written_at":"2026-01-01T00:00:00Z"}`, `{"format":1}`} {
		if err := os.WriteFile(MarkerPath(dir), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadMarker(dir); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: err = %v, want ErrMalformed", s, err)
		}
	}
	if err := RemoveMarker(dir); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMarker(dir); err != nil {
		t.Fatalf("removing a missing marker: %v", err)
	}
}

func TestResultReadWrite(t *testing.T) {
	dir := t.TempDir()
	if r, err := ReadResult(dir); r != nil || err != nil {
		t.Fatalf("no result: %v %v", r, err)
	}
	r := &ResultFile{UpgradeResult: ctl.UpgradeResult{Time: time.Now().UTC().Truncate(time.Second), From: "0.4.0", To: "0.5.0",
		RolledBack: true, Reason: "x"}}
	if err := WriteResult(dir, r); err != nil {
		t.Fatal(err)
	}
	got, err := ReadResult(dir)
	if err != nil || got.To != "0.5.0" || !got.RolledBack || got.Reported || !got.Time.Equal(r.Time) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	raw, _ := os.ReadFile(ResultPath(dir))
	for _, k := range []string{`"time"`, `"from"`, `"to"`, `"ok": false`, `"rolled_back": true`, `"reason": "x"`, `"reported": false`} {
		if !bytes.Contains(raw, []byte(k)) {
			t.Errorf("result JSON lacks %s:\n%s", k, raw)
		}
	}
	os.WriteFile(ResultPath(dir), []byte("nope"), 0o600)
	if _, err := ReadResult(dir); !errors.Is(err, ErrMalformed) {
		t.Errorf("malformed: %v", err)
	}
}

// ---------------------------------------------------------------- replace

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "advanced-wg.exe"
	}
	return "advanced-wg"
}

func TestReplaceStyles(t *testing.T) {
	for _, style := range []Style{StyleRename, StyleWindows} {
		t.Run(string(style), func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "bin", exeName())
			os.MkdirAll(filepath.Dir(exe), 0o755)
			writeFile(t, exe, "old binary")
			src := filepath.Join(dir, "download", "new")
			os.MkdirAll(filepath.Dir(src), 0o755)
			writeFile(t, src, "new binary")
			// a previous backup is replaced
			writeFile(t, BackupPath(exe), "older binary")

			var checked fs.FileInfo
			s, err := Stage(exe, src, func(fi fs.FileInfo) error { checked = fi; return nil })
			if err != nil {
				t.Fatal(err)
			}
			if checked == nil || checked.Size() != int64(len("new binary")) {
				t.Fatalf("check saw %v", checked)
			}
			if filepath.Dir(s.Path) != filepath.Dir(exe) || !strings.HasPrefix(filepath.Base(s.Path), ".advanced-wg.upgrade-") {
				t.Fatalf("staged at %s", s.Path)
			}
			if readFile(t, s.Path) != "new binary" || readFile(t, exe) != "old binary" {
				t.Fatal("staging must not touch the installed binary")
			}
			// the source changing after staging does not matter
			writeFile(t, src, "tampered")
			backup, err := s.Commit(style)
			if err != nil {
				t.Fatal(err)
			}
			if backup != BackupPath(exe) {
				t.Errorf("backup = %s", backup)
			}
			if got := readFile(t, exe); got != "new binary" {
				t.Fatalf("exe = %q", got)
			}
			if got := readFile(t, backup); got != "old binary" {
				t.Fatalf("backup = %q", got)
			}
			if _, err := os.Stat(s.Path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("staged file still there: %v", err)
			}
			if runtime.GOOS != "windows" {
				if st, _ := os.Stat(exe); st.Mode().Perm() != 0o755 {
					t.Errorf("mode %v", st.Mode())
				}
			}

			// rollback
			if err := Restore(exe, backup, style); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, exe); got != "old binary" {
				t.Fatalf("after restore exe = %q", got)
			}
			_, berr := os.Stat(backup)
			if style == StyleRename && berr != nil {
				t.Errorf("rename style keeps the backup: %v", berr)
			}
			if style == StyleWindows && !errors.Is(berr, fs.ErrNotExist) {
				t.Errorf("windows style moves the backup back: %v", berr)
			}
			if left, _ := filepath.Glob(exe + ".failed-*"); len(left) != 0 {
				t.Errorf("failed binary not deleted: %v", left)
			}

			// leftovers
			writeFile(t, filepath.Join(filepath.Dir(exe), ".advanced-wg.upgrade-abc"), "x")
			writeFile(t, exe+".failed-1", "x")
			writeFile(t, BackupPath(exe), "x")
			writeFile(t, BackupPath(exe)+".1", "x")
			removed := CleanupLeftovers(exe, style, true)
			want := 2
			if style == StyleWindows {
				want = 4
			}
			if len(removed) != want {
				t.Errorf("removed %v, want %d files", removed, want)
			}
			if _, err := os.Stat(exe); err != nil {
				t.Fatal("the binary itself must stay")
			}
		})
	}
}

func TestStageRejects(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, exeName())
	writeFile(t, exe, "old")
	if _, err := Stage(exe, filepath.Join(dir, "missing"), nil); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Errorf("missing: %v", err)
	}
	if _, err := Stage(exe, dir, nil); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Errorf("directory: %v", err)
	}
	src := filepath.Join(dir, "new")
	writeFile(t, src, "new")
	deny := ctl.New(ctl.CodePermission, "no")
	if _, err := Stage(exe, src, func(fs.FileInfo) error { return deny }); err != deny {
		t.Errorf("check: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".advanced-wg.upgrade-*")); len(left) != 0 {
		t.Errorf("staged copies left: %v", left)
	}
	if !SamePath(exe, filepath.Join(dir, ".", exeName())) || SamePath(exe, src) {
		t.Error("SamePath")
	}
}

// copyTestBinary copies this test binary to dir/name (a runnable fake advanced-wg).
func copyTestBinary(t *testing.T, dir, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, name)
	if err := copyFile(self, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// On Windows a running .exe cannot be overwritten, but the windows style
// renames it aside; a locked .old moves the backup to .old.1.
func TestReplaceRunningExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := copyTestBinary(t, dir, exeName())
	src := copyTestBinary(t, t.TempDir(), "new"+filepath.Ext(exeName()))
	start := func(p string) *exec.Cmd {
		cmd := exec.Command(p)
		cmd.Env = append(os.Environ(), fakeBinEnv+"=sleep")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	running := start(exe)
	s, err := Stage(exe, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := s.Commit(DefaultStyle())
	if err != nil {
		t.Fatalf("replace a running binary: %v", err)
	}
	// the new file is in place and runs
	cmd := exec.Command(exe, "version", "--json")
	cmd.Env = append(os.Environ(), fakeBinEnv+"=9.9.9")
	if out, err := cmd.Output(); err != nil || !strings.Contains(string(out), "9.9.9") {
		t.Fatalf("new binary: %v %s", err, out)
	}
	if runtime.GOOS != "windows" {
		return
	}
	// a second upgrade while the first backup still runs: .old is locked
	start(exe) // the "new service"
	s2, err := Stage(exe, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup2, err := s2.Commit(StyleWindows)
	if err != nil {
		t.Fatal(err)
	}
	if backup2 != BackupPath(exe)+".1" {
		t.Fatalf("backup with a locked .old = %s", backup2)
	}
	// locked backups are skipped by the cleanup, the others go
	if removed := CleanupLeftovers(exe, StyleWindows, true); len(removed) != 0 {
		t.Errorf("removed files in use: %v", removed)
	}
	running.Process.Kill()
	running.Wait()
	if removed := CleanupLeftovers(exe, StyleWindows, true); len(removed) != 1 || removed[0] != backup {
		t.Errorf("removed %v, want %s", removed, backup)
	}
}

func TestProbe(t *testing.T) {
	i18n.SetLang("en")
	bin := copyTestBinary(t, t.TempDir(), exeName())
	t.Setenv(fakeBinEnv, "0.9.1")
	bi, err := Probe(bin)
	if err != nil {
		t.Fatal(err)
	}
	if bi.Version != "0.9.1" || bi.OS != runtime.GOOS || bi.Arch != runtime.GOARCH || bi.Handoff != HandoffProtocol {
		t.Fatalf("probe: %+v", bi)
	}
	for _, mode := range []string{"garbage", "fail"} {
		t.Setenv(fakeBinEnv, mode)
		if _, err := Probe(bin); ctl.CodeOf(err) != ctl.CodeUsage {
			t.Errorf("%s: err = %v", mode, err)
		}
	}
	if _, err := Probe(filepath.Join(t.TempDir(), "missing")); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Errorf("missing: %v", err)
	}
}

// ---------------------------------------------------------------- helper argv / plan

func TestHelperArgv(t *testing.T) {
	args := HelperArgs("/var/lib/advanced-wg", "/run/advanced-wg/control.sock")
	got := HelperArgv("linux", "/usr/local/bin/advanced-wg", args, HelperUnit("123"))
	want := "systemd-run --unit advanced-wg-upgrade-123 --collect --quiet --description=Advanced-WG upgrade helper " +
		"/usr/local/bin/advanced-wg upgrade-helper --data /var/lib/advanced-wg --socket /run/advanced-wg/control.sock"
	if strings.Join(got, " ") != want {
		t.Errorf("linux: %q", got)
	}
	for _, goos := range []string{"darwin", "windows"} {
		got := HelperArgv(goos, "X", args, "u")
		if got[0] != "X" || got[1] != HelperCommand || len(got) != 6 {
			t.Errorf("%s: %q", goos, got)
		}
	}
}

type planCase struct {
	name string
	in   PlanInput
}

func goldenCases(goos string) []planCase {
	exe, newf, data, ep := "/usr/local/bin/advanced-wg", "/home/admin/advanced-wg-0.5.0", "/var/lib/advanced-wg", "/run/advanced-wg/control.sock"
	switch goos {
	case "darwin":
		newf, data, ep = "/Users/admin/Downloads/advanced-wg", "/Library/Application Support/advanced-wg", "/var/run/advanced-wg/control.sock"
	case "windows":
		exe, newf, data, ep = `C:\Program Files\Advanced-WG\advanced-wg.exe`, `C:\Users\admin\Downloads\advanced-wg.exe`, `C:\ProgramData\advanced-wg`, `\\.\pipe\advanced-wg`
	}
	base := PlanInput{GOOS: goos, Arch: "amd64", Exe: exe, NewFile: newf, DataDir: data, Endpoint: ep,
		OldVersion: "0.4.0", NewVersion: "0.5.0", Unit: HelperUnit("1767225600")}
	two := base
	two.Instances = []ctl.UpgradeInstance{{ID: "a1", Name: "hq", Interface: "awg0"}, {ID: "b2", Name: "branch", Interface: "awg1"}}
	down := base
	down.NewVersion, down.Force, down.Timeout = "0.3.9", true, 45*time.Second
	off := base
	off.Offline, off.Endpoint = true, ""
	return []planCase{
		{"service running, two instances", two},
		{"service running, no instances, forced downgrade, 45s health check", down},
		{"service not running (offline replace)", off},
	}
}

func TestPlanGolden(t *testing.T) {
	i18n.SetLang("en")
	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			var b strings.Builder
			for _, c := range goldenCases(goos) {
				b.WriteString("######## case: " + c.name + "\n")
				b.WriteString(RenderPlan(BuildPlan(c.in)))
				b.WriteString("\n")
			}
			got := b.String()
			for i, r := range got {
				if r > 0x7e || (r < 0x20 && r != '\n' && r != '\t') {
					t.Fatalf("non-ASCII or control character %q at offset %d", r, i)
				}
			}
			path := filepath.Join("testdata", goos+".golden")
			if *update {
				os.MkdirAll("testdata", 0o755)
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run: go test ./internal/upgrade -run TestPlanGolden -update)", err)
			}
			if w := strings.ReplaceAll(string(want), "\r\n", "\n"); got != w {
				t.Errorf("plan differs from %s (run with -update to accept):\n%s", path, firstDiff(w, got))
			}
		})
	}
	// the Chinese plan renders too, and the JSON shape is stable
	i18n.SetLang("zh")
	defer i18n.SetLang("en")
	p := BuildPlan(goldenCases("linux")[0].in)
	if !strings.Contains(RenderPlan(p), "升级计划") {
		t.Error("zh plan")
	}
	b, _ := json.Marshal(p)
	for _, k := range []string{`"accepted":false`, `"dry_run":false`, `"offline":false`, `"os":"linux/amd64"`, `"exe"`, `"backup"`,
		`"new_file"`, `"old_version":"0.4.0"`, `"new_version":"0.5.0"`, `"instances":[{"id":"a1","name":"hq","interface":"awg0"}`, `"steps"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("plan JSON lacks %s: %s", k, b)
		}
	}
}

func firstDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n  want: " + w + "\n  got:  " + g
		}
	}
	return ""
}
