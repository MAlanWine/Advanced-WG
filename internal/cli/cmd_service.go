package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"strconv"
	"strings"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/service"
	"advancedwg/internal/svcinstall"
)

// cmdService runs service mode (no subcommand) or controls the installed service.
func (a *app) cmdService(args []string) error {
	if len(args) == 0 || (strings.HasPrefix(args[0], "-") && !isHelpArg(args[0])) {
		return a.cmdServiceRun(args)
	}
	return a.subcommand(args, map[string]func([]string) error{
		"run":     a.cmdServiceRun,
		"status":  a.serviceStatus,
		"start":   func(args []string) error { return a.serviceControl("start", args) },
		"stop":    func(args []string) error { return a.serviceControl("stop", args) },
		"restart": func(args []string) error { return a.serviceControl("restart", args) },
	}, nil)
}

func isHelpArg(s string) bool { return s == "-h" || s == "--help" || s == "-help" }

// serviceLang is the --lang passed to service mode (empty = use the settings).
func (a *app) serviceLang() string {
	if a.lang == "" {
		return ""
	}
	return i18n.Normalize(a.lang)
}

// classifySvc maps permission errors of the service manager to exit code 7.
func classifySvc(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrPermission) {
		return ctl.Wrap(ctl.CodePermission, err)
	}
	return err
}

// cmdServiceRun is `advanced-wg service`: the background service itself.
func (a *app) cmdServiceRun(args []string) error {
	f := a.newFlags(a.path)
	group := f.str("group")
	sddl := f.str("sddl")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		a.warnf(i18n.T("ignoring arguments %v: the service starts the instances that have auto-start enabled",
			"忽略参数 %v：服务会启动所有开启了「自动启动」的实例"), pos)
	}
	return service.Run(service.Options{DataDir: a.dataDirPath(), Endpoint: a.endpoint(), Group: *group, SDDL: *sddl, Lang: a.serviceLang()})
}

// serviceStatusOut is the JSON shape of `service status --json`.
type serviceStatusOut struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Detail    string `json:"detail,omitempty"`
	Endpoint  string `json:"endpoint"`
	// Reachable: the control endpoint answered; Access: ok | denied | unavailable.
	Reachable bool   `json:"reachable"`
	Access    string `json:"access"`
	Version   string `json:"version,omitempty"`
	DataDir   string `json:"data_dir,omitempty"`
	Instances int    `json:"running_instances"`
	// LastUpgrade is the outcome of the last `advanced-wg upgrade` (access ok only).
	LastUpgrade *ctl.UpgradeResult `json:"last_upgrade,omitempty"`
}

func (a *app) serviceStatus(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	out := serviceStatusOut{Endpoint: a.endpoint(), Access: "unavailable"}
	st, serr := svcinstall.Status()
	if serr == nil && st != nil {
		out.Installed, out.Running, out.Detail = st.Installed, st.Running, st.Detail
	} else if serr != nil {
		out.Detail = serr.Error()
	}
	ctx, cancel := context.WithTimeout(a.ctx, connectTimeout)
	c, err := ipc.Connect(ctx, out.Endpoint)
	cancel()
	switch {
	case err == nil:
		out.Reachable, out.Access = true, "ok"
		if info, err := c.Info(a.ctx); err == nil {
			out.Version, out.DataDir, out.Instances = info.Version, info.DataDir, info.Running
			out.LastUpgrade = info.LastUpgrade
		}
		out.Running = true
		c.Close()
	case ctl.CodeOf(err) == ctl.CodePermission:
		out.Reachable, out.Access = true, "denied"
		out.Running = true
	}
	if *js {
		return a.printJSON(out)
	}
	w := a.table()
	row := func(k, v string) { fmt.Fprintf(w, "%s\t%s\n", k, v) }
	row(i18n.T("Installed:", "已安装："), yesNo(out.Installed))
	row(i18n.T("Running:", "运行中："), yesNo(out.Running))
	row(i18n.T("Control endpoint:", "控制端点："), out.Endpoint)
	switch out.Access {
	case "ok":
		row(i18n.T("Access:", "访问："), i18n.T("ok", "正常"))
		row(i18n.T("Version:", "版本："), out.Version)
		row(i18n.T("Data directory:", "数据目录："), out.DataDir)
		row(i18n.T("Running instances:", "运行中的实例："), strconv.Itoa(out.Instances))
		if out.LastUpgrade != nil {
			row(i18n.T("Last upgrade:", "上次升级："), upgradeResultText(out.LastUpgrade))
		}
	case "denied":
		row(i18n.T("Access:", "访问："), i18n.T("permission denied (run as Administrator/root)", "权限不足（请以管理员/root 运行）"))
	default:
		row(i18n.T("Access:", "访问："), i18n.T("not reachable", "无法连接"))
	}
	if out.Detail != "" {
		row(i18n.T("Detail:", "详情："), out.Detail)
	}
	return w.Flush()
}

func (a *app) serviceControl(action string, args []string) error {
	f := a.newFlags(a.path)
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if err := classifySvc(svcinstall.Control(action)); err != nil {
		return err
	}
	switch action {
	case "start":
		a.println(i18n.T("Service started.", "服务已启动。"))
	case "stop":
		a.println(i18n.T("Service stopped.", "服务已停止。"))
	default:
		a.println(i18n.T("Service restarted.", "服务已重启。"))
	}
	return nil
}

func (a *app) cmdInstall(args []string) error {
	f := a.newFlags(a.path)
	lang := f.str("lang")
	group := f.str("group")
	noStart := f.bool("no-start")
	dry := f.bool("dry-run")
	importFrom := f.str("import-from")
	goos := f.str("os")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if f.has("lang") && !validLang(*lang) {
		return usageMsg(i18n.T("--lang must be en or zh", "--lang 只能是 en 或 zh"))
	}
	o := svcinstall.Options{Group: *group, ImportFrom: *importFrom, NoStart: *noStart, DryRun: *dry}
	if a.dataDir != "" {
		o.DataDir = a.dataDir
	}
	switch {
	case f.has("lang"):
		o.Lang = i18n.Normalize(*lang)
	case a.lang != "":
		o.Lang = i18n.Normalize(a.lang)
	}
	if f.has("os") && !*dry {
		return usageMsg(i18n.T("--os is only valid with --dry-run", "--os 只能与 --dry-run 一起使用"))
	}
	if *dry && (!f.has("os") || *goos == runtime.GOOS) {
		return svcinstall.Install(o, a.out()) // prints the plan, changes nothing
	}
	if *dry {
		p, err := svcinstall.BuildPlan(*goos, o)
		if err != nil {
			return err
		}
		a.printf("%s", p.Render())
		return nil
	}
	// (svcinstall.Install itself prints the hint about data of older versions)
	return classifySvc(svcinstall.Install(o, a.out()))
}

func (a *app) cmdUninstall(args []string) error {
	f := a.newFlags(a.path)
	purge := f.bool("purge")
	yes := f.bool("yes", "y")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if *purge {
		if err := requireYes(*yes, i18n.T("uninstall --purge (deletes the data directory)", "uninstall --purge（删除数据目录）")); err != nil {
			return err
		}
	}
	return classifySvc(svcinstall.Uninstall(*purge, a.out()))
}
