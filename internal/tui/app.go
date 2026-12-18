// Package tui is the Bubble Tea terminal UI.
package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
	"advancedwg/internal/wg"
)

// screen is one page on the navigation stack. Title/Help/View are evaluated on
// every render, so they always follow the active language.
type screen interface {
	Title() string
	Update(a *App, msg tea.Msg) tea.Cmd
	View(a *App) string
	Help() string
}

// initer is optional: called when the screen is pushed.
type initer interface {
	Init(a *App) tea.Cmd
}

type tickMsg time.Time

type opDoneMsg struct {
	text string
	err  error
}

type quitMsg struct{}

type confirmBox struct {
	text func() string
	yes  func() tea.Cmd
}

// App is the root model.
type App struct {
	eng       *core.Engine
	stack     []screen
	w, h      int
	flash     string
	flashErr  bool
	flashTime time.Time
	busy      string
	confirm   *confirmBox
	admin     bool
}

// Run starts the TUI.
func Run(eng *core.Engine) error {
	a := &App{eng: eng, admin: wg.IsAdmin(), w: 100, h: 30}
	a.stack = []screen{&homeScreen{}}
	_, err := tea.NewProgram(a, tea.WithAltScreen()).Run()
	return err
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init implements tea.Model.
func (a *App) Init() tea.Cmd {
	return tea.Batch(tick(), a.autostart())
}

func (a *App) autostart() tea.Cmd {
	var ids, names []string
	for _, in := range a.eng.Store.Instances() {
		if in.AutoStart {
			ids = append(ids, in.ID)
			names = append(names, in.Name)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return a.Run(T("auto-starting ", "正在自动启动 ")+strings.Join(names, ", ")+" ...", func() (string, error) {
		var errs []string
		for i, id := range ids {
			if err := a.eng.Start(id); err != nil {
				errs = append(errs, names[i]+": "+err.Error())
			}
		}
		if len(errs) > 0 {
			return "", errors.New(T("auto-start failed - ", "自动启动失败 - ") + strings.Join(errs, "; "))
		}
		return fmt.Sprintf(T("auto-started %d instance(s)", "已自动启动 %d 个实例"), len(ids)), nil
	})
}

func (a *App) top() screen { return a.stack[len(a.stack)-1] }

// Push pushes a screen.
func (a *App) Push(s screen) tea.Cmd {
	a.stack = append(a.stack, s)
	if in, ok := s.(initer); ok {
		return in.Init(a)
	}
	return nil
}

// Pop goes back one screen.
func (a *App) Pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
}

// Replace replaces the current screen.
func (a *App) Replace(s screen) tea.Cmd {
	a.Pop()
	return a.Push(s)
}

// Flash shows a message in the status bar.
func (a *App) Flash(text string) {
	a.flash, a.flashErr, a.flashTime = text, false, time.Now()
}

// Fail shows an error in the status bar.
func (a *App) Fail(err error) {
	a.flash, a.flashErr, a.flashTime = err.Error(), true, time.Now()
}

// Confirm opens a yes/no dialog. text is a func so it follows language changes.
func (a *App) Confirm(text func() string, yes func() tea.Cmd) {
	a.confirm = &confirmBox{text: text, yes: yes}
}

// Run executes a slow operation in the background, showing busy meanwhile.
func (a *App) Run(busy string, fn func() (string, error)) tea.Cmd {
	a.busy = busy
	return func() tea.Msg {
		t, err := fn()
		return opDoneMsg{text: t, err: err}
	}
}

// SetLanguage switches and persists the UI language.
func (a *App) SetLanguage(lang string) error {
	lang = i18n.Normalize(lang)
	i18n.SetLang(lang)
	return a.eng.Store.Update(func(d *config.Data) error {
		d.Settings.Language = lang
		return nil
	})
}

func (a *App) headerHeight() int {
	if a.admin {
		return 2
	}
	return 3
}

// BodyHeight is the number of lines available to the current screen.
func (a *App) BodyHeight() int {
	h := a.h - a.headerHeight() - 2
	if h < 5 {
		h = 5
	}
	return h
}

func (a *App) requestQuit() tea.Cmd {
	n := a.eng.RunningCount()
	if n == 0 {
		return tea.Quit
	}
	a.Confirm(func() string {
		return fmt.Sprintf(T("%d instance(s) are still running.\nQuitting will stop them (WireGuard interfaces and Xray processes).\n\nQuit anyway?",
			"还有 %d 个实例正在运行。\n退出程序将停止它们（WireGuard 接口与 Xray 进程）。\n\n确认退出？"), n)
	}, func() tea.Cmd {
		a.busy = T("stopping all instances ...", "正在停止所有实例 ...")
		return func() tea.Msg {
			a.eng.StopAll()
			return quitMsg{}
		}
	})
	return nil
}

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = m.Width, m.Height
	case tickMsg:
		return a, tea.Batch(tick(), a.top().Update(a, msg))
	case quitMsg:
		return a, tea.Quit
	case opDoneMsg:
		a.busy = ""
		if m.err != nil {
			a.Fail(m.err)
		} else if m.text != "" {
			a.Flash(m.text)
		}
	case tea.KeyMsg:
		k := m.String()
		if a.confirm != nil {
			switch k {
			case "y", "Y", "enter":
				c := a.confirm
				a.confirm = nil
				return a, c.yes()
			case "n", "N", "esc", "q", "ctrl+c":
				a.confirm = nil
			}
			return a, nil
		}
		if k == "ctrl+c" {
			return a, a.requestQuit()
		}
		if a.busy != "" {
			return a, nil // ignore keys while an operation is in progress
		}
	}
	return a, a.top().Update(a, msg)
}

// View implements tea.Model.
func (a *App) View() string {
	var crumbs []string
	for _, s := range a.stack {
		crumbs = append(crumbs, s.Title())
	}
	left := sTitle.Render("Advanced-WG") + " " + sDim.Render(strings.Join(crumbs, " > "))
	right := sDim.Render(T("Lang: EN", "语言: 中文") + "  v" + core.Version + " ")
	gap := a.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	header := []string{left + strings.Repeat(" ", gap) + right}
	if !a.admin {
		header = append(header, sWarn.Render(T(
			" ! Not running as Administrator/root: bringing up WireGuard interfaces will fail (use an elevated terminal on Windows, sudo on Linux/macOS)",
			" ! 当前未以管理员/root 权限运行：启动 WireGuard 接口会失败（Windows 请用管理员终端，Linux/macOS 请用 sudo）")))
	}
	header = append(header, "")

	bh := a.BodyHeight()
	var body string
	if a.confirm != nil {
		box := sBox.Render(a.confirm.text() + "\n\n" + keys("y/enter", T("confirm", "确认"), "n/esc", T("cancel", "取消")))
		body = lipgloss.Place(a.w, bh, lipgloss.Center, lipgloss.Center, box)
	} else {
		body = a.top().View(a)
	}

	status := ""
	switch {
	case a.busy != "":
		status = sWarn.Render(" [..] " + a.busy)
	case a.flash != "" && time.Since(a.flashTime) < 8*time.Second:
		if a.flashErr {
			status = sErr.Render(T(" [ERROR] ", " [错误] ") + oneLine(a.flash))
		} else {
			status = sOK.Render(" [OK] " + oneLine(a.flash))
		}
	}
	help := " " + a.top().Help() + sDim.Render(sep) + keys("ctrl+c", T("quit", "退出"))

	return fit(strings.Join(header, "\n"), a.headerHeight(), a.w) + "\n" +
		fit(body, bh, a.w) + "\n" +
		fit(status, 1, a.w) + "\n" +
		fit(help, 1, a.w)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}

// fit crops/pads content to exactly h lines and truncates over-wide lines.
func fit(s string, h, w int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	if w > 0 {
		for i, l := range lines {
			if lipgloss.Width(l) > w {
				lines[i] = ansi.Truncate(l, w, ellipsis)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// wrap word-wraps text to width w.
func wrap(s string, w int) string {
	if w < 10 {
		w = 10
	}
	return lipgloss.NewStyle().Width(w).Render(s)
}
