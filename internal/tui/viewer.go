package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// viewer is a scrollable text/log page.
type viewer struct {
	title  func() string
	src    func() []string
	static bool
	vp     viewport.Model
	follow bool
	ready  bool
	lastW  int
}

func newLogViewer(title func() string, src func() []string) *viewer {
	return &viewer{title: title, src: src, follow: true}
}

func newTextViewer(title func() string, text func() string) *viewer {
	return &viewer{title: title, src: func() []string { return strings.Split(text(), "\n") }, static: true}
}

func (v *viewer) Title() string { return v.title() }

func (v *viewer) Help() string {
	return keys("up/down/pgup/pgdn", T("scroll", "滚动"), "g/G", T("top/bottom", "顶部/底部"), "esc", T("back", "返回"))
}

func (v *viewer) layout(a *App) {
	w, h := a.w-2, a.BodyHeight()-2
	if h < 3 {
		h = 3
	}
	if !v.ready {
		v.vp = viewport.New(w, h)
		v.ready = true
	} else {
		v.vp.Width, v.vp.Height = w, h
	}
	if w != v.lastW {
		v.lastW = w
		v.refresh()
	}
}

func (v *viewer) refresh() {
	content := strings.Join(v.src(), "\n")
	if strings.TrimSpace(content) == "" {
		content = sDim.Render(T("(nothing yet)", "（暂无内容）"))
	}
	v.vp.SetContent(wrap(content, v.vp.Width))
	if v.follow {
		v.vp.GotoBottom()
	}
}

func (v *viewer) Init(a *App) tea.Cmd {
	v.layout(a)
	v.refresh()
	return nil
}

func (v *viewer) Update(a *App, msg tea.Msg) tea.Cmd {
	v.layout(a)
	switch m := msg.(type) {
	case tickMsg:
		v.refresh() // also re-renders static text after a language switch
		return nil
	case tea.KeyMsg:
		switch m.String() {
		case "esc", "q":
			a.Pop()
			return nil
		case "G", "end":
			v.follow = true
			v.vp.GotoBottom()
			return nil
		case "g", "home":
			v.follow = false
			v.vp.GotoTop()
			return nil
		}
	}
	var cmd tea.Cmd
	v.vp, cmd = v.vp.Update(msg)
	v.follow = v.vp.AtBottom()
	return cmd
}

func (v *viewer) View(a *App) string {
	v.layout(a)
	return "  " + section(v.title()) + "\n" + v.vp.View()
}
