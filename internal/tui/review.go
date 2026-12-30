package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/ctl"
)

// reviewScreen asks the user to confirm significant changes in a config the
// server sent. Until then the client keeps running with its current config.
type reviewScreen struct {
	id    string
	res   *ctl.FetchResult
	again bool // the config changed once more after a confirmation
}

func (s *reviewScreen) Title() string { return T("Review changes", "确认变动") }

func (s *reviewScreen) Help() string {
	return keys("v", T("view the changes", "查看变动"), "y", T("apply and reconnect", "应用并重新连接"),
		"n/esc", T("keep the current config", "保留当前配置"))
}

func (s *reviewScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	if _, ok := a.instance(s.id); !ok {
		a.Pop()
		return nil
	}
	m, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch m.String() {
	case "v":
		return a.Push(newTextViewer(func() string { return T("Config changes", "配置变动") }, s.diff))
	case "y": // (not enter: this must not be confirmed by habit)
		a.Pop()
		return fetchConfig(a, s.id, s.res.Digest)
	case "n", "esc", "q", "left":
		a.Pop()
		a.Flash(T("new config not applied, the current one stays in use (f fetches again)", "新配置未应用，继续使用当前配置（按 f 可重新获取）"))
	}
	return nil
}

func (s *reviewScreen) diff() string {
	lines := ctl.DiffLines(s.res.Changes)
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "@@ "):
			lines[i] = sAccent.Render(l)
		case strings.HasPrefix(l, "- "):
			lines[i] = sErr.Render(l)
		case strings.HasPrefix(l, "+ "):
			lines[i] = sOK.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}

func (s *reviewScreen) View(a *App) string {
	name := s.id
	if in, ok := a.instance(s.id); ok {
		name = in.Name
	}
	var b strings.Builder
	para := func(style func(...string) string, text string) {
		for _, l := range strings.Split(wrap(text, a.w-6), "\n") {
			b.WriteString("  " + style(strings.TrimRight(l, " ")) + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("  " + section(T("The server changed the config of ", "服务端更改了配置：")+name) + "\n\n")
	if s.again {
		para(sWarn.Render, T("The config changed once more while you were reviewing it. Please check it again.", "在你查看期间配置又发生了变化，请重新确认。"))
	}
	para(sWarn.Render, T("The new config has significant changes and was NOT applied. The current config stays in use until you confirm.",
		"新配置有重大变动，尚未应用。在你确认之前，继续使用当前配置。"))
	for _, f := range ctl.SignificantFields(s.res.Changes) {
		b.WriteString("    * " + f + "\n")
	}
	b.WriteString("\n")
	para(sDim.Render, T("Expected after a change of the server's settings, or when it was set up again. If you did not expect it, check the server first: it may have been replaced or compromised.",
		"如果你刚改过服务端设置或重建过服务端，这属于正常情况。如果这不是你预期的变动，请先检查服务端：它可能已被替换或入侵。"))
	b.WriteString("  " + s.Help() + "\n")
	return b.String()
}
