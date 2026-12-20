package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/netfile"
)

// ---------------------------------------------------------------- settings

func (a *app) cmdSettings(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"show": a.settingsShow,
		"set":  a.settingsSet,
	}, map[string]string{"get": "show"})
}

// settingsOut is the JSON shape of `settings show|set --json`.
type settingsOut struct {
	XrayPath     string `json:"xray_path"`
	WGQuickPath  string `json:"wg_quick_path"`
	WGPath       string `json:"wg_path"`
	XrayLogLevel string `json:"xray_log_level"`
	Language     string `json:"language"`
}

func toSettings(s *config.Settings) settingsOut {
	return settingsOut{XrayPath: s.XrayPath, WGQuickPath: s.WGQuickPath, WGPath: s.WGPath, XrayLogLevel: s.XrayLogLevel, Language: s.Language}
}

func (a *app) printSettings(s *config.Settings) {
	auto := i18n.T("(auto-detect)", "（自动检测）")
	or := func(v string) string {
		if v == "" {
			return auto
		}
		return v
	}
	w := a.table()
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Xray path:", "Xray 路径："), or(s.XrayPath))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("wg-quick / wireguard.exe path:", "wg-quick / wireguard.exe 路径："), or(s.WGQuickPath))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("wg path:", "wg 路径："), or(s.WGPath))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Xray log level:", "Xray 日志级别："), s.XrayLogLevel)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Language:", "语言："), s.Language)
	w.Flush()
}

func (a *app) settingsShow(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	s, err := c.Settings(a.ctx)
	if err != nil {
		return err
	}
	if *js {
		return a.printJSON(toSettings(s))
	}
	a.printSettings(s)
	return nil
}

func (a *app) settingsSet(args []string) error {
	f := a.newFlags(a.path)
	f.str("xray-path")
	f.str("wg-quick-path")
	f.str("wg-path")
	f.str("xray-log-level")
	f.str("lang", "language")
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	o := ctl.SettingsOptions{XrayLogLevel: f.optS("xray-log-level"), Language: f.optS("lang")}
	for name, p := range map[string]**string{"xray-path": &o.XrayPath, "wg-quick-path": &o.WGQuickPath, "wg-path": &o.WGPath} {
		var err error
		if *p, err = f.optPath(name); err != nil {
			return err
		}
	}
	if o == (ctl.SettingsOptions{}) {
		return usageMsg(i18n.T("nothing to change: give at least one option", "没有要修改的内容：请至少指定一个参数"))
	}
	if o.Language != nil && !validLang(*o.Language) {
		return usageMsg(i18n.T("--lang must be en or zh", "--lang 只能是 en 或 zh"))
	}
	if o.XrayLogLevel != nil && !contains(core.LogLevels, strings.ToLower(*o.XrayLogLevel)) {
		return usageErr(i18n.T("--xray-log-level must be one of: %s", "--xray-log-level 只能是：%s"), strings.Join(core.LogLevels, ", "))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	s, err := c.UpdateSettings(a.ctx, o)
	if err != nil {
		return err
	}
	if o.Language != nil && !a.langFixed {
		i18n.SetLang(s.Language)
	}
	if *js {
		return a.printJSON(toSettings(s))
	}
	a.println(i18n.T("Settings saved.", "设置已保存。"))
	a.printSettings(s)
	return nil
}

// ---------------------------------------------------------------- apply / export

// applyResultOut is the JSON shape of `apply --json`.
type applyResultOut struct {
	DryRun   bool         `json:"dry_run"`
	Changes  []ctl.Change `json:"changes"`
	Warnings []string     `json:"warnings"`
	Apply    []*applyOut  `json:"apply,omitempty"`
}

func (a *app) cmdApply(args []string) error {
	f := a.newFlags(a.path)
	file := f.str("file", "f")
	dry := f.bool("dry-run")
	prune := f.bool("prune")
	js := f.bool("json")
	noWait := f.bool("no-wait")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 1 && !f.has("file") {
		*file = pos[0]
	} else if len(pos) > 0 {
		return usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[0])
	}
	if *file == "" {
		return usageMsg(i18n.T("-f FILE is required (- reads standard input)", "必须指定 -f 文件（- 表示标准输入）"))
	}
	var b []byte
	base := "."
	if *file == "-" {
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, 10<<20))
	} else {
		b, err = os.ReadFile(*file)
		base = filepath.Dir(*file)
	}
	if err != nil {
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	n, err := netfile.Parse(b, base, a.env.Getenv)
	if err != nil {
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	res, err := c.Apply(a.ctx, n, ctl.ApplyOptions{DryRun: *dry, Prune: *prune})
	if err != nil {
		return err
	}
	out := applyResultOut{DryRun: res.DryRun, Changes: res.Changes, Warnings: res.Warnings}
	if out.Changes == nil {
		out.Changes = []ctl.Change{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	var aerr error
	if !*dry && len(res.Changes) > 0 && c.Mode() != ctl.ModeOffline {
		if vs, err := c.Instances(a.ctx); err == nil {
			for _, v := range vs {
				if !v.Status.Running {
					continue
				}
				ap, err := a.waitApplied(c, v.Instance.ID, *noWait)
				if ap != nil {
					ap.Instance = v.Instance.Name
					out.Apply = append(out.Apply, ap)
				}
				if err != nil && aerr == nil {
					aerr = err
				}
			}
		}
	}
	if *js {
		if err := a.printJSON(out); err != nil {
			return err
		}
		return aerr
	}
	for _, w := range out.Warnings {
		a.warnf("%s", w)
	}
	switch {
	case len(out.Changes) == 0:
		a.println(i18n.T("No changes.", "没有变更。"))
	case out.DryRun:
		a.println(i18n.T("Planned changes (dry run, nothing was changed):", "计划的变更（试运行，未做任何修改）："))
	default:
		a.println(i18n.T("Applied changes:", "已应用的变更："))
	}
	for _, ch := range out.Changes {
		line := fmt.Sprintf("  %s %s %s", ch.Action, ch.Kind, ch.Name)
		if len(ch.Fields) > 0 {
			line += " (" + strings.Join(ch.Fields, ", ") + ")"
		}
		a.println(line)
	}
	if !out.DryRun && len(out.Changes) > 0 && c.Mode() == ctl.ModeOffline {
		a.printApply(c, nil)
	}
	for _, ap := range out.Apply {
		if s := describeApply(c, ap); s != "" {
			a.printf("%s: %s\n", ap.Instance, s)
		}
	}
	return aerr
}

func (a *app) cmdExport(args []string) error {
	f := a.newFlags(a.path)
	output := f.str("output", "o")
	secrets := f.bool("include-secrets")
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	n, err := c.Export(a.ctx, *secrets)
	if err != nil {
		return err
	}
	if *js && *output == "" {
		return a.printJSON(n)
	}
	b, err := netfile.Marshal(n)
	if err != nil {
		return err
	}
	if *output == "" || *output == "-" {
		_, err = a.out().Write(b)
		return err
	}
	if err := os.WriteFile(*output, b, 0o600); err != nil {
		return err
	}
	a.printf(i18n.T("Exported to %s.\n", "已导出到 %s。\n"), *output)
	if *secrets {
		a.warnf("%s", i18n.T("the file contains private keys and tokens: keep it safe", "该文件包含私钥和令牌，请妥善保管"))
	}
	return nil
}
