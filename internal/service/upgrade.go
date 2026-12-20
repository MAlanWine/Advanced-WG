package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/svcinstall"
	"advancedwg/internal/upgrade"
)

// upgradeEnv is what an upgrade needs from the system; tests replace it so
// that no service manager is called and only temporary files are touched.
type upgradeEnv struct {
	version    string // version of this binary
	goos, arch string
	exe        func() (string, error)                         // the installed binary (this process's)
	managed    func() error                                   // nil if the service manager runs this process
	spawn      func(argv []string) error                      // start the detached helper
	probe      func(path string) (*upgrade.BinaryInfo, error) // `<file> version --json`
	checkFile  func(fs.FileInfo) error                        // owner/mode of the new binary
	checkDir   func(dir string) error                         // the installed binary's directory (nil = no check)
	style      upgrade.Style
	now        func() time.Time
	timeout    time.Duration // health-check window of the helper
}

func defaultUpgradeEnv() *upgradeEnv {
	return &upgradeEnv{
		version: core.Version, goos: runtime.GOOS, arch: runtime.GOARCH,
		exe: upgrade.Executable, managed: managedBySystem, spawn: upgrade.SpawnHelper,
		probe: upgrade.Probe, checkFile: upgrade.CheckFileTrust, checkDir: upgrade.CheckDirTrust,
		style: upgrade.DefaultStyle(), now: time.Now, timeout: upgrade.DefaultHealthTimeout,
	}
}

// managedBySystem checks that this process is the installed service as run
// by the service manager: the helper restarts the service through it.
func managedBySystem() error {
	notManaged := func(detail string) error {
		return ctl.New(ctl.CodeUsage, i18n.T(
			"this service process is not the one the service manager runs ("+detail+"), so the upgrade cannot restart it: stop it, run advanced-wg upgrade again (it then only replaces the file) and start the service",
			"当前服务进程不是由服务管理器运行的那个（"+detail+"），升级无法重启它：请先停止它，再次运行 advanced-wg upgrade（此时只替换文件），然后启动服务"))
	}
	pid, err := svcinstall.ManagedPID()
	if err != nil {
		return notManaged(err.Error())
	}
	if pid != os.Getpid() {
		return notManaged(fmt.Sprintf("pid %d / %d", os.Getpid(), pid))
	}
	if err := upgrade.CheckDetachable(); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("systemd-run"); err != nil {
			return ctl.New(ctl.CodeUsage, i18n.T(
				"systemd-run was not found: the upgrade helper must run outside the service's cgroup",
				"未找到 systemd-run：升级辅助进程必须在服务的 cgroup 之外运行"))
		}
	}
	return nil
}

// upgrader performs `POST /v1/upgrade` inside the service.
type upgrader struct {
	mu       sync.Mutex
	env      *upgradeEnv
	eng      *core.Engine
	dataDir  string
	endpoint string
	log      *logger
	// bootID identifies this service process (ctl.Info.BootID, marker old_boot_id).
	bootID string
}

// controller is the engine as served over IPC: Upgrade and the upgrade
// result in Info are provided by the service.
type controller struct {
	*core.Engine
	u *upgrader
}

// Info implements ctl.Controller.
func (c *controller) Info(ctx context.Context) (*ctl.Info, error) {
	in, err := c.Engine.Info(ctx)
	if err != nil {
		return nil, err
	}
	in.Version, in.BootID = c.u.env.version, c.u.bootID
	if exe, err := c.u.env.exe(); err == nil {
		in.Exe = exe
	}
	if r, err := upgrade.ReadResult(c.u.dataDir); err == nil && r != nil {
		res := r.UpgradeResult
		in.LastUpgrade = &res
	}
	return in, nil
}

// Upgrade implements ctl.Controller.
func (c *controller) Upgrade(ctx context.Context, r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	return c.u.upgrade(r)
}

func toPlanInstances(snap []core.HandoffInstance) []ctl.UpgradeInstance {
	out := []ctl.UpgradeInstance{}
	for _, h := range snap {
		out = append(out, ctl.UpgradeInstance{ID: h.ID, Name: h.Name, Interface: h.Interface})
	}
	return out
}

func toMarkerInstances(snap []core.HandoffInstance) []upgrade.Instance {
	out := []upgrade.Instance{}
	for _, h := range snap {
		out = append(out, upgrade.Instance{ID: h.ID, Name: h.Name, Interface: h.Interface, WGKey: h.WGKey,
			Generation: h.Generation, InSync: h.InSync})
	}
	return out
}

func (u *upgrader) upgrade(r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	env := u.env
	now := env.now()
	if m, err := upgrade.ReadMarker(u.dataDir); err == nil && m != nil && !m.Stale(now) {
		return nil, ctl.Errorf(ctl.CodeConflict, i18n.T(
			"an upgrade to %s is already in progress (started %s); wait until it finished (advanced-wg info shows the result)",
			"已有一个升级到 %s 的操作正在进行（开始于 %s）；请等待其完成（advanced-wg info 会显示结果）"),
			m.NewVersion, m.WrittenAt.Local().Format("15:04:05"))
	}
	path := strings.TrimSpace(r.Path)
	if path == "" || !filepath.IsAbs(path) {
		return nil, ctl.Errorf(ctl.CodeUsage, i18n.T("the new binary must be given as an absolute path: %q", "新程序必须以绝对路径给出：%q"), path)
	}
	exe, err := env.exe()
	if err != nil {
		return nil, err
	}
	if upgrade.SamePath(path, exe) {
		return nil, ctl.Errorf(ctl.CodeUsage, i18n.T("%s is the installed binary itself; give the path of the new binary",
			"%s 就是已安装的程序本身；请给出新程序的路径"), path)
	}
	if err := env.managed(); err != nil {
		return nil, err
	}
	if env.checkDir != nil {
		if err := env.checkDir(filepath.Dir(exe)); err != nil {
			return nil, err
		}
	}
	staged, err := upgrade.Stage(exe, path, env.checkFile)
	if err != nil {
		return nil, err
	}
	bi, err := env.probe(staged.Path)
	if err == nil {
		err = upgrade.CheckCandidate(upgrade.Current{Version: env.version, OS: env.goos, Arch: env.arch}, bi, r.Force, true)
	}
	if err != nil {
		staged.Abort()
		return nil, err
	}
	unit := upgrade.HelperUnit(strconv.FormatInt(now.Unix(), 10))
	snap := u.eng.HandoffSnapshot()
	insts := toPlanInstances(snap)
	plan := upgrade.BuildPlan(upgrade.PlanInput{GOOS: env.goos, Arch: env.arch, Exe: exe, NewFile: path,
		DataDir: u.dataDir, Endpoint: u.endpoint, OldVersion: env.version, NewVersion: bi.Version,
		Instances: insts, Force: r.Force, Timeout: env.timeout, Unit: unit})
	plan.DryRun = r.DryRun
	if r.DryRun {
		staged.Abort()
		return plan, nil
	}

	backup, err := staged.Commit(env.style)
	if err != nil {
		return nil, err
	}
	plan.Backup = backup
	undo := func(cause error) error {
		_ = upgrade.RemoveMarker(u.dataDir)
		if rerr := upgrade.Restore(exe, backup, env.style); rerr != nil {
			u.log.printf(i18n.T("upgrade: restoring %s failed: %v", "升级：恢复 %s 失败：%v"), exe, rerr)
			return fmt.Errorf("%w; %s%v", cause, i18n.T("restoring the old binary failed too: ", "恢复旧程序也失败了："), rerr)
		}
		return cause
	}
	m := &upgrade.Marker{
		WrittenAt: now.UTC(), Phase: upgrade.PhaseRestarting, OldVersion: env.version, NewVersion: bi.Version,
		OldExe: exe, Backup: backup, Style: env.style, OldBootID: u.bootID, OldPID: os.Getpid(), Endpoint: u.endpoint,
		DataDir: u.dataDir, HelperTimeout: upgrade.Duration(env.timeout), Instances: toMarkerInstances(snap),
	}
	if err := upgrade.WriteMarker(u.dataDir, m); err != nil {
		return nil, undo(err)
	}
	argv := upgrade.HelperArgv(env.goos, exe, upgrade.HelperArgs(u.dataDir, u.endpoint), unit)
	if err := env.spawn(argv); err != nil {
		return nil, undo(fmt.Errorf("%s%w", i18n.T("cannot start the upgrade helper: ", "无法启动升级辅助进程："), err))
	}
	u.log.printf(i18n.T("upgrade %s -> %s accepted: %s replaced (backup %s), helper started; the service restarts now",
		"已受理升级 %s -> %s：已替换 %s（备份 %s），辅助进程已启动；服务即将重启"), env.version, bi.Version, exe, backup)
	plan.Accepted = true
	return plan, nil
}

// handoffAtStart handles the marker when the service starts. It returns the
// instances to take over (nil = normal start) and whether a marker file
// existed at all (then backups may still be needed for a rollback).
func (u *upgrader) handoffAtStart() (keep []core.HandoffInstance, m *upgrade.Marker, existed bool) {
	m, err := upgrade.ReadMarker(u.dataDir)
	if errors.Is(err, upgrade.ErrMalformed) {
		u.log.printf(i18n.T("upgrade: ignoring and removing a malformed handoff marker %s", "升级：忽略并删除格式错误的交接标记 %s"), upgrade.MarkerPath(u.dataDir))
		_ = upgrade.RemoveMarker(u.dataDir)
		return nil, nil, true
	}
	if err != nil {
		u.log.printf(i18n.T("upgrade: cannot read the handoff marker: %v", "升级：无法读取交接标记：%v"), err)
		return nil, nil, true
	}
	if m == nil {
		return nil, nil, false
	}
	now := u.env.now()
	if !m.ValidForTakeover(now) {
		if m.Stale(now) || m.Phase != upgrade.PhaseAdopted {
			u.log.printf(i18n.T("upgrade: ignoring and removing an expired handoff marker (phase %s, written %s)",
				"升级：忽略并删除已过期的交接标记（阶段 %s，写入于 %s）"), m.Phase, m.WrittenAt.Local().Format(time.RFC3339))
			_ = upgrade.RemoveMarker(u.dataDir)
		}
		return nil, nil, true
	}
	for _, it := range m.Instances {
		keep = append(keep, core.HandoffInstance{ID: it.ID, Name: it.Name, Interface: it.Interface,
			WGKey: it.WGKey, Generation: it.Generation, InSync: it.InSync})
	}
	return keep, m, true
}

// markAdopted records in the marker that this process took over.
func (u *upgrader) markAdopted(m *upgrade.Marker) {
	m.Phase, m.AdoptedBy, m.AdoptedByBoot, m.AdoptedAt = upgrade.PhaseAdopted, os.Getpid(), u.bootID, u.env.now().UTC()
	if err := upgrade.WriteMarker(u.dataDir, m); err != nil {
		u.log.printf(i18n.T("upgrade: cannot update the handoff marker: %v", "升级：无法更新交接标记：%v"), err)
	}
}

// shutdownForUpgrade is the upgrade shutdown: if a marker names this
// process, the instances are stopped without taking WireGuard down and the
// marker gets the WireGuard keys the successor compares. It reports whether
// it did so (otherwise the caller stops normally).
func (u *upgrader) shutdownForUpgrade() bool {
	// not while an upgrade request is between writing the marker and
	// starting the helper
	u.mu.Lock()
	defer u.mu.Unlock()
	m, err := upgrade.ReadMarker(u.dataDir)
	if err != nil || !m.ValidForShutdown(u.bootID, u.env.now()) {
		return false
	}
	u.log.printf(i18n.T("upgrade to %s: stopping the control plane only; WireGuard interfaces stay up",
		"升级到 %s：只停止控制面，WireGuard 接口保持运行"), m.NewVersion)
	kept := u.eng.StopForUpgrade()
	m.Instances = toMarkerInstances(kept)
	var names []string
	for _, h := range kept {
		if h.WGKey != "" {
			names = append(names, h.Interface)
		}
	}
	m.WrittenAt = u.env.now().UTC()
	if err := upgrade.WriteMarker(u.dataDir, m); err != nil {
		u.log.printf(i18n.T("upgrade: cannot update the handoff marker: %v", "升级：无法更新交接标记：%v"), err)
	}
	if len(names) > 0 {
		u.log.printf(i18n.T("upgrade: left up for the new service: %s", "升级：留给新服务接管的接口：%s"), strings.Join(names, ", "))
	}
	return true
}

// reportResult writes an upgrade result the helper recorded to the service
// log (once). It reports whether there was a new result.
func (u *upgrader) reportResult() bool {
	r, err := upgrade.ReadResult(u.dataDir)
	if err != nil || r == nil || r.Reported {
		return false
	}
	switch {
	case r.OK:
		u.log.printf(i18n.T("upgrade %s -> %s succeeded", "升级 %s -> %s 成功"), r.From, r.To)
	case r.RolledBack:
		u.log.printf(i18n.T("upgrade %s -> %s failed and was rolled back to %s: %s", "升级 %s -> %s 失败，已回滚到 %s：%s"),
			r.From, r.To, r.From, r.Reason)
	default:
		u.log.printf(i18n.T("upgrade %s -> %s failed (not rolled back): %s", "升级 %s -> %s 失败（未回滚）：%s"), r.From, r.To, r.Reason)
	}
	if r.RollbackError != "" {
		u.log.printf(i18n.T("upgrade: rollback problem: %s", "升级：回滚出现问题：%s"), r.RollbackError)
	}
	for _, w := range r.Warnings {
		u.log.printf(i18n.T("upgrade warning: %s", "升级警告：%s"), w)
	}
	r.Reported = true
	if err := upgrade.WriteResult(u.dataDir, r); err != nil {
		u.log.printf(i18n.T("upgrade: cannot update %s: %v", "升级：无法更新 %s：%v"), upgrade.ResultPath(u.dataDir), err)
	}
	return true
}

// watchResult logs the helper's result as soon as it is written (after a
// handoff the helper checks this process and records the outcome).
func (u *upgrader) watchResult(ctx context.Context, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		if u.reportResult() {
			return
		}
	}
}

// cleanupLeftovers removes staged copies, failed binaries and (Windows) the
// backup of a finished upgrade next to the installed binary.
func (u *upgrader) cleanupLeftovers(markerExisted bool) {
	if !markerExisted {
		// hand-over copies of new binaries left by an interrupted `upgrade`
		dirs, _ := filepath.Glob(filepath.Join(upgrade.RunDir(u.dataDir), "incoming-*"))
		for _, d := range dirs {
			if os.RemoveAll(d) == nil {
				u.log.printf(i18n.T("upgrade: removed leftover %s", "升级：已删除残留文件 %s"), d)
			}
		}
	}
	exe, err := u.env.exe()
	if err != nil {
		return
	}
	for _, f := range upgrade.CleanupLeftovers(exe, u.env.style, !markerExisted) {
		u.log.printf(i18n.T("upgrade: removed leftover %s", "升级：已删除残留文件 %s"), f)
	}
}

// newBootID returns a random ID for this service process.
func newBootID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
