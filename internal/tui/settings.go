package tui

import (
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
	"advancedwg/internal/xray"
)

func settingsForm(a *App) *form {
	s := a.eng.Store.Settings()
	xp, xerr := a.eng.XrayPath()
	xdesc := T("not found", "未找到")
	if xerr == nil {
		xdesc = xp
		if v, err := xray.Version(xp); err == nil {
			xdesc += " (" + v + ")"
		}
	}
	m := a.eng.WGManager()
	wgCheck := T("found", "已找到")
	if err := m.Check(); err != nil {
		wgCheck = err.Error()
	}
	f := &form{
		title: T("Settings", "设置"),
		note: T("Data dir: ", "数据目录：") + a.eng.Store.Dir() + "\n" +
			"xray: " + xdesc + "\n" +
			T("WireGuard tools: ", "WireGuard 工具：") + m.QuickTool() + " / " + m.WGTool() + " - " + wgCheck,
	}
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
			T("How much xray writes to instance logs (applies after an instance restart)", "xray 输出到实例日志的详细程度（重启实例后生效）")),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		for _, k := range []string{"xray", "quick", "wg"} {
			if p := f.str(k); p != "" {
				if _, err := os.Stat(p); err != nil {
					return nil, fmt.Errorf(T("%q: file does not exist: %s", "「%s」文件不存在: %s"), f.get(k).label, p)
				}
			}
		}
		lang := f.choice("lang")
		err := a.eng.Store.Update(func(d *config.Data) error {
			d.Settings.XrayPath = cleanPath(f.str("xray"))
			d.Settings.WGQuickPath = cleanPath(f.str("quick"))
			d.Settings.WGPath = cleanPath(f.str("wg"))
			d.Settings.XrayLogLevel = f.choice("loglevel")
			d.Settings.Language = lang
			return nil
		})
		if err != nil {
			return nil, err
		}
		i18n.SetLang(lang)
		a.Pop()
		a.Flash(T("settings saved", "设置已保存"))
		return nil, nil
	}
	return f
}

func cleanPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}
