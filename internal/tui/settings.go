package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func settingsForm(a *App) *form {
	s := a.snap.settings
	note := ""
	if in := a.loadInfo(); in != nil {
		xdesc := T("not found", "未找到")
		if in.XrayPath != "" {
			xdesc = in.XrayPath
			if in.XrayVersion != "" {
				xdesc += " (" + in.XrayVersion + ")"
			}
		} else if in.XrayError != "" {
			xdesc = in.XrayError
		}
		wgCheck := T("found", "已找到")
		if in.WGError != "" {
			wgCheck = in.WGError
		}
		dirLabel := T("Data dir: ", "数据目录：")
		if in.Mode == ctl.ModeService {
			dirLabel = T("Service data dir: ", "服务数据目录：")
		}
		note = dirLabel + in.DataDir + "\n" +
			"xray: " + xdesc + "\n" +
			T("WireGuard tools: ", "WireGuard 工具：") + in.WGQuickTool + " / " + in.WGTool + " - " + wgCheck
		if in.Mode == ctl.ModeService {
			note += "\n" + T("Paths are checked and used by the service process.", "路径由服务进程检查和使用。")
		}
	}
	f := &form{title: T("Settings", "设置"), note: note}
	f.fields = []*field{
		selectF("lang", T("Language", "语言"), []option{{i18n.EN, "English"}, {i18n.ZH, "简体中文"}}, i18n.Lang(),
			T("UI language (also switchable with L on the main screen)", "界面语言（也可在主界面按 L 切换）")),
		textF("xray", T("xray path", "xray 路径"), s.XrayPath, T("Empty = auto-detect: PATH, this program's directory, <data dir>/bin",
			"留空则自动查找：PATH、本程序所在目录、数据目录/bin")).placeholder(T("auto-detect", "自动检测")),
		textF("quick", T("wg-quick path", "wg-quick 路径"), s.WGQuickPath, T("wg-quick on Linux/macOS; wireguard.exe on Windows. Empty = auto-detect",
			"Linux/macOS 为 wg-quick；Windows 为 wireguard.exe。留空自动检测")).placeholder(T("auto-detect", "自动检测")),
		textF("wg", T("wg path", "wg 路径"), s.WGPath, T("The wg / wg.exe command line tool. Empty = auto-detect", "wg / wg.exe 命令行工具。留空自动检测")).
			placeholder(T("auto-detect", "自动检测")),
		selectF("loglevel", T("Xray log level", "Xray 日志级别"), opts("warning", "info", "debug", "error", "none"), orStr(s.XrayLogLevel, "warning"),
			T("How much xray writes to instance logs (applied to running instances automatically)", "xray 输出到实例日志的详细程度（自动应用到运行中的实例）")),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		// Only what the user changed is sent: an untouched setting keeps its
		// stored value (an empty log level or language stays empty instead of
		// becoming the shown default), and a stored path that no longer exists
		// does not make every other change fail with "file does not exist".
		lang := f.choice("lang")
		var o ctl.SettingsOptions
		if f.get("xray").changed() {
			o.XrayPath = ctl.Ptr(f.str("xray"))
		}
		if f.get("quick").changed() {
			o.WGQuickPath = ctl.Ptr(f.str("quick"))
		}
		if f.get("wg").changed() {
			o.WGPath = ctl.Ptr(f.str("wg"))
		}
		if f.get("loglevel").changed() {
			o.XrayLogLevel = ctl.Ptr(f.choice("loglevel"))
		}
		langChanged := f.get("lang").changed()
		if langChanged {
			o.Language = ctl.Ptr(lang)
		}
		if err := a.call(func(ctx context.Context, c ctl.Controller) error {
			_, err := c.UpdateSettings(ctx, o)
			return err
		}); err != nil {
			return nil, err
		}
		i18n.SetLang(lang)
		if langChanged {
			a.opts.LangFixed = false
		}
		a.loadInfo()
		a.Pop()
		a.Flash(T("settings saved", "设置已保存"))
		return nil, nil
	}
	return f
}
