package cli

import (
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"

	"advancedwg/internal/i18n"
	"advancedwg/internal/upgrade"
)

// cmdInfo prints what the controller detects: when the service is running
// these are the service's own findings (it runs as root/LocalSystem and sees
// the system PATH), otherwise those of this process.
//
// `info --json`: ctl.Info as is:
//
//	{"version", "mode": "service"|"offline", "data_dir", "pid", "admin": bool,
//	 "os", "lang", "xray_path", "xray_version", "xray_error", "wg_quick_tool",
//	 "wg_tool", "wg_error", "wg_backend": "wgctrl"|"wg", "running": int,
//	 "boot_id", "exe" (service only: random ID of the service process, its binary),
//	 "last_upgrade": UpgradeResult, "forwarding_checks": [ForwardCheck]}
//	(xray_*, wg_error, last_upgrade and forwarding_checks omitted if empty;
//	see doc.go)
func (a *app) cmdInfo(args []string) error {
	a.path = "info"
	f := a.newFlags("info")
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	in, err := c.Info(a.ctx)
	if err != nil {
		return err
	}
	if in.Mode != "service" {
		in.DataDir = a.dataDirPath() // not the empty placeholder used for read-only access
		if r, err := upgrade.ReadResult(in.DataDir); err == nil && r != nil {
			res := r.UpgradeResult
			in.LastUpgrade = &res
		}
	}
	if *js {
		return a.printJSON(in)
	}
	mode := i18n.T("service (values below are what the service detects)", "服务（以下为服务检测到的结果）")
	if in.Mode != "service" {
		mode = i18n.T("service not running (values below are what this process detects)", "服务未运行（以下为本进程检测到的结果）")
	}
	ok := func(path, errText string) string {
		if errText != "" {
			return i18n.T("NOT FOUND - ", "未找到 - ") + errText
		}
		return path
	}
	xray := ok(in.XrayPath, in.XrayError)
	if in.XrayVersion != "" {
		xray += "  (" + in.XrayVersion + ")"
	}
	wgTools := in.WGQuickTool + ", " + in.WGTool
	rows := [][2]string{
		{i18n.T("Version", "版本"), in.Version + "  " + in.OS},
		{i18n.T("Mode", "模式"), mode},
		{i18n.T("Data dir", "数据目录"), in.DataDir},
		{i18n.T("Administrator/root", "管理员/root"), yesNo(in.Admin)},
		{"xray", xray},
		{i18n.T("WireGuard tools", "WireGuard 工具"), ok(wgTools, in.WGError)},
		{i18n.T("WireGuard control", "WireGuard 控制方式"), in.WGBackend},
		{i18n.T("Running instances", "运行中的实例"), strconv.Itoa(in.Running)},
	}
	if in.LastUpgrade != nil {
		rows = append(rows, [2]string{i18n.T("Last upgrade", "上次升级"), upgradeResultText(in.LastUpgrade)})
	}
	if len(in.ForwardChecks) > 0 {
		var parts []string
		for i := range in.ForwardChecks {
			fc := &in.ForwardChecks[i]
			parts = append(parts, fc.Name+" ("+fc.Interface+"): "+forwardSummary(fc))
		}
		rows = append(rows, [2]string{i18n.T("Forwarding check", "转发检查"), strings.Join(parts, "; ")})
	}
	w := 0
	for _, r := range rows {
		w = max(w, runewidth.StringWidth(r[0]))
	}
	for _, r := range rows {
		a.printf("%s:%s  %s\n", r[0], strings.Repeat(" ", w-runewidth.StringWidth(r[0])), r[1])
	}
	for i := range in.ForwardChecks {
		fc := &in.ForwardChecks[i]
		if len(fc.Findings) > 0 {
			a.println()
			a.printf(i18n.T("Forwarding check of server %s (%s):\n", "服务端 %s (%s) 的转发检查:\n"), fc.Name, fc.Interface)
			a.printForwardFindings(fc)
		}
	}
	if in.XrayError != "" || in.WGError != "" {
		a.println()
		a.println(i18n.T("See docs/USAGE.md, chapter Installation, for what Advanced-WG needs.",
			"所需环境见 docs/USAGE.zh-CN.md 的「安装」一章。"))
	}
	return nil
}
