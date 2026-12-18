// Package tui 基于 Bubble Tea 的终端界面。
package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/core"
	"advancedwg/internal/wg"
)

// screen 是界面栈中的一个页面。
type screen interface {
	Title() string
	Update(a *App, msg tea.Msg) tea.Cmd
	View(a *App) string
	Help() string
}

// initer 可选：页面入栈时调用。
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
	text string
	yes  func() tea.Cmd
}

// App 根模型。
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

// Run 启动 TUI。
func Run(eng *core.Engine) error {
	a := &App{eng: eng, admin: wg.IsAdmin(), w: 100, h: 30}
	a.stack = []screen{&homeScreen{}}
	_, err := tea.NewProgram(a, tea.WithAltScreen()).Run()
	return err
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init 实现 tea.Model。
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
	return a.Run("正在自动启动 "+strings.Join(names, "、")+" …", func() (string, error) {
		var errs []string
		for i, id := range ids {
			if err := a.eng.Start(id); err != nil {
				errs = append(errs, names[i]+": "+err.Error())
			}
		}
		if len(errs) > 0 {
			return "", errors.New("自动启动失败 — " + strings.Join(errs, "；"))
		}
		return fmt.Sprintf("已自动启动 %d 个实例", len(ids)), nil
	})
}

func (a *App) top() screen { return a.stack[len(a.stack)-1] }

// Push 压入新页面。
func (a *App) Push(s screen) tea.Cmd {
	a.stack = append(a.stack, s)
	if in, ok := s.(initer); ok {
		return in.Init(a)
	}
	return nil
}

// Pop 返回上一页。
func (a *App) Pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
}

// Replace 替换当前页面。
func (a *App) Replace(s screen) tea.Cmd {
	a.Pop()
	return a.Push(s)
}

// Flash 在状态栏显示提示。
func (a *App) Flash(text string) {
	a.flash, a.flashErr, a.flashTime = text, false, time.Now()
}

// Fail 在状态栏显示错误。
func (a *App) Fail(err error) {
	a.flash, a.flashErr, a.flashTime = err.Error(), true, time.Now()
}

// Confirm 弹出确认框。
func (a *App) Confirm(text string, yes func() tea.Cmd) {
	a.confirm = &confirmBox{text: text, yes: yes}
}

// Run 在后台执行耗时操作，期间状态栏显示 busy。
func (a *App) Run(busy string, fn func() (string, error)) tea.Cmd {
	a.busy = busy
	return func() tea.Msg {
		t, err := fn()
		return opDoneMsg{text: t, err: err}
	}
}

func (a *App) headerHeight() int {
	if a.admin {
		return 2
	}
	return 3
}

// BodyHeight 页面主体可用的行数。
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
	a.Confirm(fmt.Sprintf("还有 %d 个实例正在运行。\n退出程序将停止它们（WireGuard 接口与 Xray 进程）。\n\n确认退出？", n), func() tea.Cmd {
		a.busy = "正在停止所有实例 …"
		return func() tea.Msg {
			a.eng.StopAll()
			return quitMsg{}
		}
	})
	return nil
}

// Update 实现 tea.Model。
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
			return a, nil // 操作进行中，忽略按键
		}
	}
	return a, a.top().Update(a, msg)
}

// View 实现 tea.Model。
func (a *App) View() string {
	var header []string
	var crumbs []string
	for _, s := range a.stack {
		crumbs = append(crumbs, s.Title())
	}
	left := sTitle.Render("Advanced-WG") + " " + sDim.Render(strings.Join(crumbs, " › "))
	right := sDim.Render("v" + core.Version + " ")
	gap := a.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	header = append(header, left+strings.Repeat(" ", gap)+right)
	if !a.admin {
		header = append(header, sWarn.Render(" ⚠ 当前未以管理员/root 权限运行：启动 WireGuard 接口会失败（Windows 请用管理员终端，Linux/macOS 请用 sudo）"))
	}
	header = append(header, "")

	bh := a.BodyHeight()
	var body string
	if a.confirm != nil {
		box := sBox.Render(a.confirm.text + "\n\n" + keys("y/enter", "确认", "n/esc", "取消"))
		body = lipgloss.Place(a.w, bh, lipgloss.Center, lipgloss.Center, box)
	} else {
		body = a.top().View(a)
	}

	status := ""
	switch {
	case a.busy != "":
		status = sWarn.Render(" ⏳ " + a.busy)
	case a.flash != "" && time.Since(a.flashTime) < 8*time.Second:
		if a.flashErr {
			status = sErr.Render(" ✗ " + oneLine(a.flash))
		} else {
			status = sOK.Render(" ✓ " + oneLine(a.flash))
		}
	}
	help := " " + a.top().Help() + sDim.Render("  ·  ") + keys("ctrl+c", "退出")

	return fit(strings.Join(header, "\n"), a.headerHeight(), a.w) + "\n" +
		fit(body, bh, a.w) + "\n" +
		fit(status, 1, a.w) + "\n" +
		fit(help, 1, a.w)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}

// fit 把内容裁剪/填充为恰好 h 行，并截断超宽的行。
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
				lines[i] = ansi.Truncate(l, w, "…")
			}
		}
	}
	return strings.Join(lines, "\n")
}

// wrap 按宽度折行。
func wrap(s string, w int) string {
	if w < 10 {
		w = 10
	}
	return lipgloss.NewStyle().Width(w).Render(s)
}
