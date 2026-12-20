package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/svcinstall"
	"advancedwg/internal/upgrade"
)

// upgradeWaitOut is the JSON shape of `upgrade --json --wait`.
type upgradeWaitOut struct {
	Plan   *ctl.UpgradePlan   `json:"plan"`
	Result *ctl.UpgradeResult `json:"result"` // null if no result arrived in time
}

// upgradeWaitTimeout bounds `upgrade --wait`.
var upgradeWaitTimeout = 3 * time.Minute

// upgradeTarget finds the binary an offline upgrade replaces (tests replace it).
var upgradeTarget = offlineTarget

// upgradeFileCheck checks the opened new binary before it is copied (tests replace it).
var upgradeFileCheck = upgrade.CheckFileTrust

// upgradeDirCheck checks the directory of the binary an offline upgrade replaces.
var upgradeDirCheck = upgrade.CheckDirTrust

// cmdUpgrade is `advanced-wg upgrade PATH`.
func (a *app) cmdUpgrade(args []string) error {
	f := a.newFlags("upgrade")
	dry := f.bool("dry-run")
	yes := f.bool("yes", "y")
	js := f.bool("json")
	force := f.bool("force")
	wait := f.bool("wait")
	path, err := f.parseOne(args, i18n.T("the path of the new binary", "新程序的路径"))
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	if st, err := os.Stat(abs); err != nil || !st.Mode().IsRegular() {
		return usageErr(i18n.T("the new binary does not exist or is not a file: %s", "新程序不存在或不是文件：%s"), abs)
	}
	if *dry && *wait {
		return usageMsg(i18n.T("--wait cannot be used with --dry-run", "--wait 不能与 --dry-run 一起使用"))
	}
	c, err := a.controller(kindRun)
	if ctl.CodeOf(err) == ctl.CodeNotRunning {
		return a.upgradeOffline(abs, *dry, *yes, *js, *force)
	}
	if err != nil {
		return err
	}
	req := ctl.UpgradeRequest{Path: abs, Force: *force}
	if info, err := c.Info(a.ctx); err == nil {
		if info.Exe != "" && upgrade.SamePath(abs, info.Exe) {
			return usageErr(i18n.T("%s is the installed binary itself; give the path of the new binary",
				"%s 就是已安装的程序本身；请给出新程序的路径"), abs)
		}
		// hand the file over through the service's data directory: the service
		// may not see the original (systemd PrivateTmp hides /tmp; macOS
		// privacy protection hides ~/Downloads from daemons). The original is
		// checked (owner, mode) on the handle the copy is made from.
		if info.DataDir != "" {
			inc, cleanup, err := handOverFile(abs, info.DataDir, upgradeFileCheck)
			var ce *ctl.Error
			switch {
			case err == nil:
				defer cleanup()
				req.Path = inc
			case errors.As(err, &ce):
				return err // the file is not trusted (or unusable)
			}
			// otherwise (data directory not writable): send the original path
		}
	}
	call := func(dryRun bool) (*ctl.UpgradePlan, error) {
		req.DryRun = dryRun
		p, err := c.Upgrade(a.ctx, req)
		if err != nil {
			return nil, upgradeErr(err, abs)
		}
		p.NewFile = abs
		return p, nil
	}
	shown := false
	if *dry || !*yes {
		plan, err := call(true)
		if err != nil {
			return err
		}
		if *dry {
			if *js {
				return a.printJSON(plan)
			}
			a.printf("%s", upgrade.RenderPlan(plan))
			return nil
		}
		if err := a.confirmUpgrade(plan, *js); err != nil {
			return err
		}
		shown = true
	}
	start := time.Now()
	plan, err := call(false)
	if err != nil {
		return err
	}
	if !*js {
		if !shown {
			a.printf("%s", upgrade.RenderPlan(plan))
		}
		a.println()
		a.println(i18n.T(
			"Accepted: the service is restarting now. If your SSH session goes through the tunnel it may pause for a moment;\n"+
				"the upgrade continues in the background either way. Check the result in about 30 s with: advanced-wg info\n"+
				"(or: advanced-wg service status).",
			"已受理：服务正在重启。如果你的 SSH 会话经过隧道，可能会短暂停顿；无论如何升级都会在后台继续。\n"+
				"约 30 秒后可用 advanced-wg info（或 advanced-wg service status）查看结果。"))
	}
	if !*wait {
		if *js {
			return a.printJSON(plan)
		}
		return nil
	}
	res := a.waitUpgrade(plan, start, *js)
	if *js {
		if err := a.printJSON(upgradeWaitOut{Plan: plan, Result: res}); err != nil {
			return err
		}
	}
	switch {
	case res == nil:
		return ctl.New(ctl.CodeGeneral, i18n.T("no upgrade result within ", "在规定时间内没有升级结果：")+upgradeWaitTimeout.String()+
			i18n.T("; check later with: advanced-wg info", "；稍后可用 advanced-wg info 查看"))
	case !res.OK:
		return ctl.New(ctl.CodeGeneral, upgradeResultText(res))
	}
	if !*js {
		a.println(upgradeResultText(res))
	}
	return nil
}

// upgradeErr explains a service that is too old to know the upgrade route,
// with the exact steps that work instead (newPath: the new binary).
func upgradeErr(err error, newPath string) error {
	if ctl.CodeOf(err) != ctl.CodeNotFound || !strings.Contains(err.Error(), "no such endpoint") {
		return err
	}
	self, serr := upgrade.Executable()
	if serr != nil {
		self = "advanced-wg"
	}
	q := func(s string) string {
		if strings.ContainsAny(s, " \t'\"") {
			return `"` + s + `"`
		}
		return s
	}
	steps := fmt.Sprintf("  1. %s service stop\n  2. %s upgrade %s --yes\n  3. %s service start", q(self), q(self), q(newPath), q(self))
	return ctl.New(ctl.CodeGeneral, i18n.T(
		"the running service is too old for a seamless upgrade (it has no upgrade route). Upgrade it with the service stopped (as root, or from an elevated terminal on Windows); step 2 replaces the installed service binary, the tunnels are down between steps 1 and 3:\n",
		"运行中的服务版本过旧，不支持无缝升级（没有升级接口）。请在服务停止时升级（以 root 身份，Windows 上在以管理员身份运行的终端中）；第 2 步会替换已安装的服务程序，第 1 步到第 3 步之间隧道中断：\n")+steps)
}

// isTerminal reports whether r is an interactive terminal.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// confirmUpgrade shows the plan and asks y/N on a terminal; without a
// terminal (or with --json) --yes is required.
func (a *app) confirmUpgrade(plan *ctl.UpgradePlan, js bool) error {
	if js || !isTerminal(a.env.Stdin) {
		return usageMsg(i18n.T("upgrade replaces the installed binary and restarts the service: add --yes to confirm (or --dry-run to see the plan)",
			"upgrade 会替换已安装的程序并重启服务：请加 --yes 确认（或用 --dry-run 查看计划）"))
	}
	a.printf("%s\n", upgrade.RenderPlan(plan))
	a.printf("%s", i18n.T("Proceed? [y/N] ", "是否继续？[y/N] "))
	line, _ := bufio.NewReader(a.env.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "j", "是":
		return nil
	}
	return ctl.New(ctl.CodeGeneral, i18n.T("cancelled", "已取消"))
}

// waitUpgrade polls the service (reconnecting while it restarts) until the
// helper recorded the result of this upgrade.
func (a *app) waitUpgrade(plan *ctl.UpgradePlan, start time.Time, quiet bool) *ctl.UpgradeResult {
	if !quiet {
		a.println(i18n.T("Waiting for the result ...", "正在等待结果 ..."))
	}
	deadline := time.Now().Add(upgradeWaitTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-a.ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
		ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
		c, err := ipc.Connect(ctx, a.endpoint())
		if err != nil {
			cancel()
			continue
		}
		info, err := c.Info(ctx)
		c.Close()
		cancel()
		if err != nil || info.LastUpgrade == nil {
			continue
		}
		r := info.LastUpgrade
		if r.To == plan.NewVersion && !r.Time.Before(start.Add(-2*time.Second)) {
			return r
		}
	}
	return nil
}

// upgradeResultText is the one-line description of an upgrade result.
func upgradeResultText(r *ctl.UpgradeResult) string {
	var s string
	switch {
	case r.OK:
		s = fmt.Sprintf(i18n.T("upgrade %s -> %s succeeded", "升级 %s -> %s 成功"), r.From, r.To)
	case r.RolledBack:
		s = fmt.Sprintf(i18n.T("upgrade %s -> %s failed and was rolled back: %s", "升级 %s -> %s 失败，已回滚：%s"), r.From, r.To, r.Reason)
	default:
		s = fmt.Sprintf(i18n.T("upgrade %s -> %s failed: %s", "升级 %s -> %s 失败：%s"), r.From, r.To, r.Reason)
	}
	if r.RollbackError != "" {
		s += i18n.T("; rollback problem: ", "；回滚问题：") + r.RollbackError
	}
	if !r.Time.IsZero() {
		s += " (" + r.Time.Local().Format("2006-01-02 15:04:05") + ")"
	}
	return s
}

// offlineTarget is the binary an offline upgrade replaces: the installed
// service's binary (from the systemd unit, launchd plist or Windows service
// configuration), or this program when the service is not installed.
func offlineTarget() (target, note string, err error) {
	self, serr := upgrade.Executable()
	inst, installed, ierr := svcinstall.InstalledBinary()
	return chooseOfflineTarget(self, serr, inst, installed, ierr)
}

// chooseOfflineTarget is the decision of offlineTarget (pure).
func chooseOfflineTarget(self string, selfErr error, inst string, installed bool, instErr error) (string, string, error) {
	switch {
	case installed && (instErr != nil || inst == ""):
		detail := "?"
		if instErr != nil {
			detail = instErr.Error()
		}
		return "", "", ctl.Errorf(ctl.CodeGeneral, i18n.T(
			"the service is installed, but the binary it runs cannot be determined (%s); replace that binary by hand",
			"服务已安装，但无法确定其运行的程序（%s）；请手动替换该程序"), detail)
	case installed:
		if selfErr == nil && upgrade.SamePath(inst, self) {
			return inst, "", nil
		}
		return inst, fmt.Sprintf(i18n.T("Replaces the installed service binary %s (not this program, %s).",
			"替换已安装的服务程序 %s（而不是当前程序 %s）。"), inst, self), nil
	case selfErr != nil:
		return "", "", selfErr
	}
	return self, fmt.Sprintf(i18n.T("The service is not installed: replaces this program, %s.",
		"服务未安装：替换当前程序 %s。"), self), nil
}

// upgradeOffline replaces the installed binary while the service is not
// running (no restart, no handoff).
func (a *app) upgradeOffline(newPath string, dry, yes, js, force bool) error {
	exe, note, err := upgradeTarget()
	if err != nil {
		return err
	}
	if upgrade.SamePath(newPath, exe) {
		return usageErr(i18n.T("%s is the binary that would be replaced; give the path of the new binary",
			"%s 就是要被替换的程序本身；请给出新程序的路径"), newPath)
	}
	if upgradeDirCheck != nil {
		if err := upgradeDirCheck(filepath.Dir(exe)); err != nil {
			return classifySvc(err)
		}
	}
	// the version that is replaced: the installed binary's own (it may differ
	// from this program's), else this program's
	oldVersion := core.Version
	if self, err := upgrade.Executable(); err != nil || !upgrade.SamePath(self, exe) {
		oldVersion = "unknown"
		if bi, err := upgrade.Probe(exe); err == nil {
			oldVersion = bi.Version
		}
	}
	cur := upgrade.Current{Version: oldVersion, OS: runtime.GOOS, Arch: runtime.GOARCH}
	build := func(bi *upgrade.BinaryInfo) *ctl.UpgradePlan {
		p := upgrade.BuildPlan(upgrade.PlanInput{GOOS: runtime.GOOS, Arch: runtime.GOARCH, Exe: exe, NewFile: newPath,
			DataDir: a.dataDirPath(), OldVersion: oldVersion, NewVersion: bi.Version, Offline: true, Force: force})
		if note != "" {
			p.Notes = append([]string{note}, p.Notes...)
		}
		p.DryRun = dry
		return p
	}
	if dry {
		// nothing is written next to the binary: check a copy in a temporary
		// directory (with the binary's extension, which Windows needs to run it)
		tmp, err := os.MkdirTemp("", "advanced-wg-upgrade-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		st, err := upgrade.Stage(filepath.Join(tmp, filepath.Base(exe)), newPath, upgradeFileCheck)
		if err != nil {
			return err
		}
		bi, err := upgrade.Probe(st.Path)
		if err == nil {
			err = upgrade.CheckCandidate(cur, bi, force, false)
		}
		if err != nil {
			return err
		}
		if js {
			return a.printJSON(build(bi))
		}
		a.printf("%s", upgrade.RenderPlan(build(bi)))
		return nil
	}
	staged, err := upgrade.Stage(exe, newPath, upgradeFileCheck)
	if err != nil {
		return classifySvc(err)
	}
	bi, err := upgrade.Probe(staged.Path)
	if err == nil {
		err = upgrade.CheckCandidate(cur, bi, force, false)
	}
	if err != nil {
		staged.Abort()
		return err
	}
	plan := build(bi)
	if !yes {
		if err := a.confirmUpgrade(plan, js); err != nil {
			staged.Abort()
			return err
		}
	}
	backup, err := staged.Commit(upgrade.DefaultStyle())
	if err != nil {
		return classifySvc(err)
	}
	plan.Backup, plan.Accepted = backup, true
	if js {
		return a.printJSON(plan)
	}
	if yes {
		a.printf("%s", upgrade.RenderPlan(plan))
	}
	a.println()
	a.printf(i18n.T("Replaced %s (%s -> %s); the previous binary is %s.\n", "已替换 %s（%s -> %s）；旧程序为 %s。\n"),
		exe, oldVersion, bi.Version, backup)
	a.println(i18n.T("The service is not running: start it with: advanced-wg service start",
		"服务未运行：启动服务：advanced-wg service start"))
	return nil
}

// svcManager restarts the installed service through the service manager.
type svcManager struct{}

func (svcManager) Restart(context.Context) error { return svcinstall.RestartForUpgrade() }

// helperLogMax is the size at which <data>/upgrade.log is truncated.
const helperLogMax = 1 << 20

// cmdUpgradeHelper is the hidden `advanced-wg upgrade-helper`, started by
// the service (from the new binary, detached from the service) to restart
// it, check it and roll back if needed. Its log goes to stdout (the journal
// of its transient unit on Linux) and to <data>/upgrade.log.
func (a *app) cmdUpgradeHelper(args []string) error {
	f := a.newFlags("upgrade-helper")
	timeout := f.str("timeout")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	var to time.Duration
	if *timeout != "" {
		d, err := time.ParseDuration(*timeout)
		if err != nil || d <= 0 {
			return usageErr(i18n.T("invalid --timeout %q", "--timeout 取值无效：%q"), *timeout)
		}
		to = d
	}
	dir, ep := a.dataDirPath(), a.endpoint()
	if m, err := upgrade.ReadMarker(dir); err == nil && m == nil {
		return ctl.New(ctl.CodeNotFound, i18n.T("no upgrade in progress", "没有正在进行的升级"))
	}
	logw := a.env.Stdout
	if lf, err := openHelperLog(upgrade.LogPath(dir)); err == nil {
		defer lf.Close()
		logw = io.MultiWriter(a.env.Stdout, lf)
	}
	res, err := upgrade.RunHelper(a.ctx, upgrade.HelperOptions{
		DataDir: dir, Manager: svcManager{}, Timeout: to, Delay: 500 * time.Millisecond, Log: logw,
		Connect: func(ctx context.Context) (upgrade.Status, func(), error) {
			c, err := ipc.Connect(ctx, ep)
			if err != nil {
				return nil, nil, err
			}
			return c, c.Close, nil
		},
	})
	if errors.Is(err, upgrade.ErrNoMarker) {
		return ctl.New(ctl.CodeNotFound, i18n.T("no upgrade in progress", "没有正在进行的升级"))
	}
	if err != nil {
		return err
	}
	if !res.OK {
		return ctl.New(ctl.CodeGeneral, upgradeResultText(&res.UpgradeResult))
	}
	return nil
}

func openHelperLog(path string) (*os.File, error) {
	if st, err := os.Stat(path); err == nil && st.Size() > helperLogMax {
		_ = os.Remove(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// handOverFile copies the new binary into <data>/run/incoming-<random>/
// (owner-only), where the service can read it, and returns the copy and a
// function that removes it. check (optional) inspects the opened original
// (owner, mode) and the copy is made from that same handle; its error (a
// *ctl.Error) is returned as is. The service stages its own copy before it
// answers, so the hand-over copy is removed right after the request. Other
// errors (e.g. no write access to the service's data directory without
// root/Administrator rights) let the caller send the original path instead.
func handOverFile(src, dataDir string, check func(fs.FileInfo) error) (string, func(), error) {
	in, err := os.Open(src)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return "", nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, ctl.Errorf(ctl.CodeUsage, i18n.T("the new binary is not a regular file: %s", "新程序不是普通文件：%s"), src)
	}
	if check != nil {
		if err := check(fi); err != nil {
			return "", nil, err
		}
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	dir := filepath.Join(dataDir, "run", "incoming-"+hex.EncodeToString(b))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dst := filepath.Join(dir, filepath.Base(src))
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err == nil {
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return dst, cleanup, nil
}
