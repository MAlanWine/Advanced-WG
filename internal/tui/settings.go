package tui

import (
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/xray"
)

func detected(path string, err error) string {
	if err != nil {
		return "未找到"
	}
	return path
}

func settingsForm(a *App) *form {
	s := a.eng.Store.Settings()
	xp, xerr := a.eng.XrayPath()
	xver := ""
	if xerr == nil {
		if v, err := xray.Version(xp); err == nil {
			xver = "（" + v + "）"
		}
	}
	m := a.eng.WGManager()
	wgCheck := "已找到"
	if err := m.Check(); err != nil {
		wgCheck = err.Error()
	}
	f := &form{
		title: "设置",
		note: "数据目录：" + a.eng.Store.Dir() + "\n" +
			"xray：" + detected(xp, xerr) + xver + "\n" +
			"WireGuard 工具：" + m.QuickTool() + " / " + m.WGTool() + " — " + wgCheck,
	}
	f.fields = []*field{
		textF("xray", "xray 路径", s.XrayPath, "留空则自动查找：PATH、本程序所在目录、数据目录/bin").placeholder("自动检测"),
		textF("quick", "wg-quick 路径", s.WGQuickPath, "Linux/macOS 为 wg-quick；Windows 为 wireguard.exe。留空自动检测").placeholder("自动检测"),
		textF("wg", "wg 路径", s.WGPath, "wg / wg.exe 命令行工具。留空自动检测").placeholder("自动检测"),
		selectF("loglevel", "Xray 日志级别", opts("warning", "info", "debug", "error", "none"), orStr(s.XrayLogLevel, "warning"), "xray 输出到实例日志的详细程度（重启实例后生效）"),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		for _, k := range []string{"xray", "quick", "wg"} {
			if p := f.str(k); p != "" {
				if _, err := os.Stat(p); err != nil {
					return nil, &pathError{label: f.get(k).label, path: p}
				}
			}
		}
		err := a.eng.Store.Update(func(d *config.Data) error {
			d.Settings.XrayPath = cleanPath(f.str("xray"))
			d.Settings.WGQuickPath = cleanPath(f.str("quick"))
			d.Settings.WGPath = cleanPath(f.str("wg"))
			d.Settings.XrayLogLevel = f.choice("loglevel")
			return nil
		})
		if err != nil {
			return nil, err
		}
		a.Pop()
		a.Flash("设置已保存")
		return nil, nil
	}
	return f
}

type pathError struct{ label, path string }

func (e *pathError) Error() string { return "「" + e.label + "」文件不存在: " + e.path }

func cleanPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}
