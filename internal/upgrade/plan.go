package upgrade

import (
	"fmt"
	"strings"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// DefaultHealthTimeout is how long the helper waits for the new service to
// become healthy after it was (re)started.
const DefaultHealthTimeout = 30 * time.Second

// PlanInput is everything the plan depends on. BuildPlan is a pure function
// of it, so the plans of every OS can be rendered (and snapshot-tested) anywhere.
type PlanInput struct {
	GOOS, Arch string
	Exe        string // installed binary
	NewFile    string
	DataDir    string
	Endpoint   string
	OldVersion string
	NewVersion string
	Instances  []ctl.UpgradeInstance // running instances
	Offline    bool                  // the service is not running: replace the file only
	Force      bool                  // same version or downgrade allowed
	Timeout    time.Duration         // health-check window (0 = default)
	// Unit is the systemd unit name of the helper (linux); empty = a placeholder.
	Unit string
}

func sepFor(goos string) string {
	if goos == "windows" {
		return `\`
	}
	return "/"
}

func dirOf(goos, p string) string {
	if i := strings.LastIndex(p, sepFor(goos)); i > 0 {
		return p[:i]
	}
	return p
}

func baseOf(goos, p string) string {
	if i := strings.LastIndex(p, sepFor(goos)); i >= 0 {
		return p[i+1:]
	}
	return p
}

// winQuote quotes one argument for display in a Windows command line.
func quoteFor(goos, s string) string {
	if s == "" {
		return `""`
	}
	if goos == "windows" {
		if strings.ContainsAny(s, " \t\"") {
			return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
		}
		return s
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_@%+=:,./-", r)) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

func joinArgv(goos string, argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = quoteFor(goos, a)
	}
	return strings.Join(q, " ")
}

// BuildPlan describes the upgrade (bilingual: uses the active language).
func BuildPlan(in PlanInput) *ctl.UpgradePlan {
	goos := in.GOOS
	sep := sepFor(goos)
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = DefaultHealthTimeout
	}
	backup := BackupPath(in.Exe)
	dir := dirOf(goos, in.Exe)
	base := baseOf(goos, in.Exe)
	ext := ""
	if goos == "windows" && strings.HasSuffix(strings.ToLower(base), ".exe") {
		ext = base[len(base)-4:]
	}
	stage := dir + sep + "." + strings.TrimSuffix(base, ext) + ".upgrade-XXXXXXXXXXXX" + ext
	marker := in.DataDir + sep + "run" + sep + "upgrade.json"
	result := in.DataDir + sep + "run" + sep + "upgrade-result.json"
	p := &ctl.UpgradePlan{
		Offline: in.Offline, OS: goos + "/" + in.Arch, Exe: in.Exe, Backup: backup, NewFile: in.NewFile,
		OldVersion: in.OldVersion, NewVersion: in.NewVersion, Instances: in.Instances,
	}
	if p.Instances == nil {
		p.Instances = []ctl.UpgradeInstance{}
	}
	step := func(format string, a ...any) { p.Steps = append(p.Steps, fmt.Sprintf(format, a...)) }
	add := func(s string) { p.Steps = append(p.Steps, s) }
	ifaces := make([]string, 0, len(in.Instances))
	for _, it := range in.Instances {
		ifaces = append(ifaces, it.Interface)
	}

	step(i18n.T("Check the new binary: copy it to %s and run `version --json` (version, %s/%s, handoff support)",
		"检查新程序：复制到 %s 并运行 `version --json`（版本、%s/%s、交接支持）"), stage, goos, in.Arch)
	if goos == "windows" {
		step(i18n.T("Rename the running %s to %s (a running .exe cannot be overwritten, but it can be renamed)",
			"把运行中的 %s 改名为 %s（运行中的 .exe 不能覆盖，但可以改名）"), in.Exe, backup)
		step(i18n.T("Rename the checked copy to %s", "把检查过的副本改名为 %s"), in.Exe)
	} else {
		step(i18n.T("Keep the current binary as %s (hard link, or a copy)", "把当前程序保留为 %s（硬链接或复制）"), backup)
		step(i18n.T("Rename the checked copy over %s (file and directory synced)", "把检查过的副本改名覆盖 %s（同步文件和目录）"), in.Exe)
	}
	if in.Offline {
		p.Notes = append(p.Notes,
			i18n.T("The service is not running: only the file is replaced. Start the service afterwards (advanced-wg service start).",
				"服务未运行：只替换文件。之后请启动服务（advanced-wg service start）。"))
		if goos == "windows" {
			p.Notes = append(p.Notes, fmt.Sprintf(i18n.T("%s is deleted at the next start of the service (if it is not in use).",
				"%s 会在服务下次启动时删除（如未被占用）。"), backup))
		} else {
			p.Notes = append(p.Notes, fmt.Sprintf(i18n.T("%s is kept for a manual rollback.", "%s 会保留，用于手动回滚。"), backup))
		}
		addForceNote(p, in)
		return p
	}

	step(i18n.T("Write the handoff marker %s (versions, backup, old service boot ID, running instances with their WireGuard config hashes)",
		"写入交接标记 %s（版本、备份、旧服务启动 ID、运行中的实例及其 WireGuard 配置哈希）"), marker)
	helper := HelperArgv(goos, in.Exe, HelperArgs(in.DataDir, in.Endpoint), in.unit())
	switch goos {
	case "linux":
		step(i18n.T("Start the helper in its own transient systemd unit (outside the service's cgroup): $ %s",
			"在独立的临时 systemd 单元中（服务的 cgroup 之外）启动辅助进程：$ %s"), joinArgv(goos, helper))
		add(i18n.T("Helper: $ systemctl restart advanced-wg", "辅助进程：$ systemctl restart advanced-wg"))
	case "darwin":
		step(i18n.T("Start the helper in a new session (setsid; launchd's process-group kill does not reach it): $ %s",
			"在新会话中启动辅助进程（setsid；launchd 按进程组结束任务时不会波及）：$ %s"), joinArgv(goos, helper))
		add(i18n.T("Helper: $ launchctl kill 15 system/com.alanwine.advanced-wg, wait up to 30s for launchd to start a new process, then $ launchctl kickstart system/com.alanwine.advanced-wg",
			"辅助进程：$ launchctl kill 15 system/com.alanwine.advanced-wg，最多等待 30 秒让 launchd 启动新进程，再执行 $ launchctl kickstart system/com.alanwine.advanced-wg"))
	default:
		step(i18n.T("Start the helper detached (no console, new process group, outside the job object of the xray processes): %s",
			"以脱离方式启动辅助进程（无控制台、新进程组、不在 xray 进程的 Job 对象中）：%s"), joinArgv(goos, helper))
		add(i18n.T("Helper: stop the service advanced-wg through the service control manager, wait until it stopped, start it",
			"辅助进程：通过服务控制管理器停止 advanced-wg 服务，等待其停止后再启动"))
	}
	if len(ifaces) > 0 {
		step(i18n.T("Old service: stops the control endpoint, the config services and xray; the WireGuard interfaces %s stay up",
			"旧服务：停止控制端点、配置下发服务和 xray；WireGuard 接口 %s 保持运行"), strings.Join(ifaces, ", "))
		take := i18n.T("New service: takes %s over (unchanged configuration: not rebuilt; changed: rebuilt) and starts xray again right away",
			"新服务：接管 %s（配置未变：不重建；已变：重建），并立即重新启动 xray")
		step(take, strings.Join(ifaces, ", "))
		switch goos {
		case "linux":
			p.Notes = append(p.Notes, i18n.T("Kernel WireGuard interfaces stay up. A userspace wireguard-go (no kernel module) runs in the service's cgroup and stops with it: such an interface is rebuilt.",
				"内核 WireGuard 接口保持运行。用户态 wireguard-go（无内核模块时）运行在服务的 cgroup 中，会随服务停止：这样的接口会被重建。"))
		case "windows":
			p.Notes = append(p.Notes, i18n.T("The WireGuard tunnel services (WireGuardTunnel$<interface>) are left installed and running.",
				"WireGuard 隧道服务（WireGuardTunnel$<接口>）保持安装和运行，不会卸载重装。"))
		case "darwin":
			p.Notes = append(p.Notes, i18n.T("The wireguard-go processes keep running (they are started in their own process group).",
				"wireguard-go 进程继续运行（它们在独立的进程组中启动）。"))
		}
	} else {
		add(i18n.T("Old service stops; new service starts (no instance is running, nothing to hand over)",
			"旧服务停止，新服务启动（没有运行中的实例，无需交接）"))
	}
	step(i18n.T("Helper: health check within %s: the control endpoint answers, version %s, every instance that was running and in sync is so again (instances already out of sync before only warn)",
		"辅助进程：在 %s 内检查健康状态：控制端点可连接、版本为 %s、升级前运行且已同步的实例都恢复运行并已同步（升级前就未同步的实例只给出警告）"), timeout, in.NewVersion)
	step(i18n.T("On failure: restore %s, restart once more (never a second rollback); the reason goes to %s and the service log",
		"失败时：恢复 %s 并再重启一次（不会再次回滚）；原因写入 %s 和服务日志"), backup, result)
	if goos == "windows" {
		step(i18n.T("On success: remove the marker and delete %s", "成功后：删除交接标记和 %s"), backup)
	} else {
		step(i18n.T("On success: remove the marker; %s is kept for a manual rollback", "成功后：删除交接标记；%s 保留，用于手动回滚"), backup)
	}
	p.Notes = append(p.Notes,
		i18n.T("This command returns as soon as the service accepted the upgrade; the rest runs in the service and the helper, so a lost SSH session does not stop it.",
			"服务受理升级后本命令立即返回；其余步骤由服务和辅助进程完成，SSH 断开不影响升级。"),
		i18n.T("Check the result in about 30 seconds: advanced-wg info (or: advanced-wg service status).",
			"约 30 秒后查看结果：advanced-wg info（或：advanced-wg service status）。"),
		i18n.T("If the service is stopped or restarted by someone else before the helper restarts it, the helper does nothing (the new binary runs from the next start, unchecked); stopping it during the health check counts as a failure and is rolled back.",
			"如果在辅助进程重启服务之前服务被他人停止或重启，辅助进程不做任何操作（新程序在下次启动时运行，不做检查）；在健康检查期间停止服务视为失败并回滚。"))
	addForceNote(p, in)
	return p
}

func (in PlanInput) unit() string {
	if in.Unit != "" {
		return in.Unit
	}
	return HelperUnit("<time>")
}

func addForceNote(p *ctl.UpgradePlan, in PlanInput) {
	if !in.Force {
		return
	}
	nv, e1 := ParseVersion(in.NewVersion)
	ov, e2 := ParseVersion(in.OldVersion)
	if e1 != nil || e2 != nil {
		return
	}
	switch Compare(nv, ov) {
	case 0:
		p.Notes = append(p.Notes, i18n.T("--force: the new binary has the same version.", "--force：新程序版本相同。"))
	case -1:
		p.Notes = append(p.Notes, i18n.T("--force: this is a downgrade.", "--force：这是降级。"))
	}
}

// RenderPlan prints a plan (used by `upgrade --dry-run` and before the confirmation).
func RenderPlan(p *ctl.UpgradePlan) string {
	var b strings.Builder
	line := func(label, v string) { fmt.Fprintf(&b, "%-20s %s\n", label+":", v) }
	title := i18n.T("Upgrade plan", "升级计划")
	if p.Offline {
		title = i18n.T("Upgrade plan, service not running", "升级计划（服务未运行）")
	}
	goos, _, _ := strings.Cut(p.OS, "/")
	fmt.Fprintf(&b, "== %s (%s) ==\n", title, goos)
	line(i18n.T("Installed binary", "已安装程序"), p.Exe+"  ("+p.OldVersion+")")
	line(i18n.T("New binary", "新程序"), p.NewFile+"  ("+p.NewVersion+", "+p.OS+")")
	line(i18n.T("Backup", "备份"), p.Backup)
	if !p.Offline {
		var names []string
		for _, it := range p.Instances {
			names = append(names, it.Name+" ("+it.Interface+")")
		}
		v := strings.Join(names, ", ")
		if v == "" {
			v = i18n.T("none", "无")
		}
		line(i18n.T("Running instances", "运行中的实例"), v)
	}
	b.WriteString("\n" + i18n.T("Steps:", "步骤：") + "\n")
	for i, s := range p.Steps {
		fmt.Fprintf(&b, "  %2d. %s\n", i+1, s)
	}
	if len(p.Notes) > 0 {
		b.WriteString("\n" + i18n.T("Notes:", "说明：") + "\n")
		for _, n := range p.Notes {
			b.WriteString("  - " + n + "\n")
		}
	}
	return b.String()
}
