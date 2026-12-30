// Package tui is the Bubble Tea terminal UI. It is a client of a
// ctl.Controller: the background service (over IPC) or, in embedded mode, a
// core.Engine running inside this process.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/wg"
)

// Options configure the TUI.
type Options struct {
	DataDir  string // data directory for embedded mode (empty = config.DefaultDir())
	Endpoint string // control endpoint of the service (empty = ipc.DefaultEndpoint())
	// LangFixed keeps the language that is active at the start (--lang)
	// instead of the saved one, until the user picks another in the TUI.
	LangFixed bool
}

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

// closer is optional: called when the screen leaves the stack (Pop, Replace,
// or when the whole stack is reset).
type closer interface {
	Close()
}

type tickMsg time.Time

// opDoneMsg reports the end of a background operation.
type opDoneMsg struct {
	text  string
	err   error
	after func(a *App) tea.Cmd // runs on the UI goroutine (may be nil)
	quiet bool                 // does not clear the busy indicator
}

type quitMsg struct{}

type confirmBox struct {
	text func() string
	yes  func() tea.Cmd
}

// snapshot is the data screens render; it is refreshed on every tick and
// after every operation.
type snapshot struct {
	insts    []ctl.InstanceView
	nodes    []*config.Node
	inbounds []*config.InboundProfile
	settings config.Settings
	err      error
}

// App is the root model.
type App struct {
	opts     Options
	endpoint string
	sys      system

	ctl  ctl.Controller // nil while not connected (start screen)
	eng  *core.Engine   // embedded mode only
	snap snapshot
	info *ctl.Info

	stack     []screen
	w, h      int
	flash     string
	flashErr  bool
	flashTime time.Time
	busy      string
	fetchErrs map[string]string // instance ID -> last failed config fetch (UI goroutine only)
	confirm   *confirmBox
	admin     bool
	ticks     int
}

func newApp(o Options, sys system) *App {
	ep := o.Endpoint
	if ep == "" {
		ep = ipc.DefaultEndpoint()
	}
	return &App{opts: o, endpoint: ep, sys: sys, admin: wg.IsAdmin(), w: 100, h: 30}
}

// Run starts the TUI: it connects to the service, or offers to start or
// install it, or to run instances in embedded mode.
func Run(o Options) error {
	a := newApp(o, defaultSystem())
	a.adoptLanguageFromDisk()
	a.boot()
	_, err := tea.NewProgram(a, tea.WithAltScreen()).Run()
	a.shutdown()
	return err
}

// boot connects to the service or shows the start screen.
func (a *App) boot() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := a.sys.connect(ctx, a.endpoint)
	if err != nil {
		a.setRoot(newStartScreen(err))
		return
	}
	a.attach(c, nil)
	a.adoptLanguage()
}

// shutdown releases everything when the program ends.
func (a *App) shutdown() {
	for _, s := range a.stack {
		closeScreen(s)
	}
	a.stack = nil
	a.closeController()
}

func (a *App) dataDir() string {
	if a.opts.DataDir != "" {
		return a.opts.DataDir
	}
	return config.DefaultDir()
}

// adoptLanguageFromDisk applies the saved language before any connection
// (best effort: reads state.json without creating anything).
func (a *App) adoptLanguageFromDisk() {
	if a.opts.LangFixed {
		return
	}
	b, err := os.ReadFile(filepath.Join(a.dataDir(), "state.json"))
	if err != nil {
		return
	}
	var d struct {
		Settings struct {
			Language string `json:"language"`
		} `json:"settings"`
	}
	if json.Unmarshal(b, &d) == nil && d.Settings.Language != "" {
		i18n.SetLang(d.Settings.Language)
	}
}

// adoptLanguage applies the controller's saved language.
func (a *App) adoptLanguage() {
	if l := a.snap.settings.Language; l != "" && !a.opts.LangFixed {
		i18n.SetLang(l)
	}
}

// attach switches to a controller and shows the home screen. eng is set in
// embedded mode.
func (a *App) attach(c ctl.Controller, eng *core.Engine) {
	a.closeController()
	a.ctl, a.eng = c, eng
	a.snap, a.info = snapshot{}, nil
	a.refresh()
	a.loadInfo()
	a.setRoot(&homeScreen{})
}

// swapController replaces the service connection, keeping the screens.
func (a *App) swapController(c ctl.Controller) {
	if a.ctl == nil || a.eng != nil {
		a.attach(c, nil)
		return
	}
	if old, ok := a.ctl.(*ipc.Client); ok && old != c {
		old.Close()
	}
	a.ctl, a.eng = c, nil
	a.refresh()
	a.loadInfo()
}

// closeController drops the current controller (stopping the embedded engine).
func (a *App) closeController() {
	if c, ok := a.ctl.(*ipc.Client); ok {
		c.Close()
	}
	if a.eng != nil {
		a.eng.Close()
	}
	a.ctl, a.eng = nil, nil
}

// lost returns to the start screen (the service went away or was stopped).
func (a *App) lost(err error) {
	a.closeController()
	a.snap, a.info = snapshot{}, nil
	a.setRoot(newStartScreen(err))
}

// mode is the controller's mode ("" while not connected).
func (a *App) mode() ctl.Mode {
	if a.ctl == nil {
		return ""
	}
	return a.ctl.Mode()
}

func (a *App) embedded() bool { return a.eng != nil }

// ctxTimeout returns a context for one controller call.
func ctxTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// call runs one controller operation synchronously and refreshes the snapshot.
func (a *App) call(fn func(ctx context.Context, c ctl.Controller) error) error {
	if a.ctl == nil {
		return ctl.New(ctl.CodeNotRunning, T("not connected", "未连接"))
	}
	ctx, cancel := ctxTimeout(20 * time.Second)
	defer cancel()
	err := fn(ctx, a.ctl)
	a.refresh()
	return err
}

// refresh reloads the snapshot from the controller.
func (a *App) refresh() {
	if a.ctl == nil {
		return
	}
	ctx, cancel := ctxTimeout(5 * time.Second)
	defer cancel()
	insts, err := a.ctl.Instances(ctx)
	if err != nil {
		a.snap.err = err
		return
	}
	nodes, err := a.ctl.Nodes(ctx)
	if err != nil {
		a.snap.err = err
		return
	}
	st, err := a.ctl.Settings(ctx)
	if err != nil {
		a.snap.err = err
		return
	}
	// best effort: a service from before 0.4 has no server inbound library
	inbounds, _ := a.ctl.Inbounds(ctx)
	a.snap = snapshot{insts: insts, nodes: nodes, inbounds: inbounds, settings: *st}
}

// loadInfo refreshes the controller's process information.
func (a *App) loadInfo() *ctl.Info {
	if a.ctl == nil {
		return nil
	}
	ctx, cancel := ctxTimeout(10 * time.Second)
	defer cancel()
	if in, err := a.ctl.Info(ctx); err == nil {
		a.info = in
	}
	return a.info
}

// ---------------------------------------------------------------- snapshot access

func (a *App) view(id string) (*ctl.InstanceView, bool) {
	for i := range a.snap.insts {
		if v := &a.snap.insts[i]; v.Instance != nil && v.Instance.ID == id {
			return v, true
		}
	}
	return nil, false
}

func (a *App) instance(id string) (*config.Instance, bool) {
	if v, ok := a.view(id); ok {
		return v.Instance, true
	}
	return nil, false
}

func (a *App) status(id string) ctl.Status {
	if v, ok := a.view(id); ok {
		return v.Status
	}
	return ctl.Status{}
}

func (a *App) running(id string) bool { return a.status(id).Running }

func (a *App) instances() []*config.Instance {
	out := make([]*config.Instance, 0, len(a.snap.insts))
	for _, v := range a.snap.insts {
		if v.Instance != nil {
			out = append(out, v.Instance)
		}
	}
	return out
}

func (a *App) node(id string) (*config.Node, bool) {
	for _, n := range a.snap.nodes {
		if n.ID == id {
			return n, true
		}
	}
	return nil, false
}

func (a *App) runningCount() int {
	if a.eng != nil {
		return a.eng.RunningCount()
	}
	n := 0
	for _, v := range a.snap.insts {
		if v.Status.Running {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------- navigation

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init implements tea.Model.
func (a *App) Init() tea.Cmd { return tea.Batch(tick(), a.autostart()) }

// autostart starts the auto-start instances in embedded mode.
func (a *App) autostart() tea.Cmd {
	eng := a.eng
	if eng == nil {
		return nil
	}
	var names []string
	for _, in := range a.instances() {
		if in.AutoStart {
			names = append(names, in.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return a.Run(T("auto-starting ", "正在自动启动 ")+strings.Join(names, ", ")+" ..", func() (string, error) {
		errs := eng.AutoStartAll()
		if len(errs) > 0 {
			var parts []string
			for n, err := range errs {
				parts = append(parts, n+": "+err.Error())
			}
			return "", fmt.Errorf("%s%s", T("auto-start failed - ", "自动启动失败 - "), strings.Join(parts, "; "))
		}
		return fmt.Sprintf(T("auto-started %d instance(s)", "已自动启动 %d 个实例"), len(names)), nil
	})
}

func (a *App) top() screen { return a.stack[len(a.stack)-1] }

func closeScreen(s screen) {
	if c, ok := s.(closer); ok {
		c.Close()
	}
}

func initScreen(a *App, s screen) tea.Cmd {
	if in, ok := s.(initer); ok {
		return in.Init(a)
	}
	return nil
}

// setRoot replaces the whole stack with one screen.
func (a *App) setRoot(s screen) tea.Cmd {
	for _, old := range a.stack {
		closeScreen(old)
	}
	a.stack = []screen{s}
	a.confirm = nil
	return initScreen(a, s)
}

// Push pushes a screen.
func (a *App) Push(s screen) tea.Cmd {
	a.stack = append(a.stack, s)
	return initScreen(a, s)
}

// Pop goes back one screen.
func (a *App) Pop() {
	if len(a.stack) > 1 {
		s := a.top()
		a.stack = a.stack[:len(a.stack)-1]
		closeScreen(s)
	}
}

// Replace replaces the current screen.
func (a *App) Replace(s screen) tea.Cmd {
	if len(a.stack) == 0 {
		return a.Push(s)
	}
	closeScreen(a.top())
	a.stack[len(a.stack)-1] = s
	return initScreen(a, s)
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

// Do executes a slow operation in the background, showing busy meanwhile.
// fn runs on another goroutine: it must not touch the App (use after).
func (a *App) Do(busy string, fn func() opDoneMsg) tea.Cmd {
	a.busy = busy
	return func() tea.Msg { return fn() }
}

// Run executes a slow operation in the background, showing busy meanwhile.
func (a *App) Run(busy string, fn func() (string, error)) tea.Cmd {
	return a.Do(busy, func() opDoneMsg {
		t, err := fn()
		return opDoneMsg{text: t, err: err}
	})
}

// Background runs fn without blocking the UI and flashes its result.
func (a *App) Background(fn func() (string, error)) tea.Cmd {
	return func() tea.Msg {
		t, err := fn()
		return opDoneMsg{text: t, err: err, quiet: true}
	}
}

// SetLanguage switches and persists the UI language.
func (a *App) SetLanguage(lang string) error {
	lang = i18n.Normalize(lang)
	if err := a.call(func(ctx context.Context, c ctl.Controller) error {
		_, err := c.UpdateSettings(ctx, ctl.SettingsOptions{Language: ctl.Ptr(lang)})
		return err
	}); err != nil {
		return err
	}
	i18n.SetLang(lang)
	a.opts.LangFixed = false // picked here: saved and active are the same again
	return nil
}

func (a *App) showAdminWarning() bool { return a.embedded() && !a.admin }

func (a *App) headerHeight() int {
	if a.showAdminWarning() {
		return 3
	}
	return 2
}

// BodyHeight is the number of lines available to the current screen.
func (a *App) BodyHeight() int {
	h := a.h - a.headerHeight() - 2
	if h < 5 {
		h = 5
	}
	return h
}

// requestQuit quits; in embedded mode running instances are stopped first
// (after a confirmation). In service mode nothing is stopped.
func (a *App) requestQuit() tea.Cmd {
	eng := a.eng
	if eng == nil {
		return tea.Quit
	}
	n := eng.RunningCount()
	if n == 0 {
		return tea.Quit
	}
	a.Confirm(func() string {
		return fmt.Sprintf(T("Embedded mode: %d instance(s) are still running in this program.\nQuitting will stop them (WireGuard interfaces and Xray processes).\n\nQuit anyway?",
			"嵌入模式：本程序中还有 %d 个实例正在运行。\n退出程序将停止它们（WireGuard 接口与 Xray 进程）。\n\n确认退出？"), n)
	}, func() tea.Cmd {
		a.busy = T("stopping all instances ..", "正在停止所有实例 ..")
		return func() tea.Msg {
			eng.Close()
			return quitMsg{}
		}
	})
	return nil
}

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		// Never draw into the last column: a character there makes several
		// terminals (Windows console, xterm.js) wrap into the next row.
		a.w, a.h = m.Width-1, m.Height
	case tickMsg:
		a.ticks++
		if a.ctl != nil {
			a.refresh()
			// (not while an operation such as a service restart is in progress)
			if err := a.snap.err; err != nil && a.busy == "" && a.mode() == ctl.ModeService && ctl.CodeOf(err) == ctl.CodeNotRunning {
				a.lost(err)
				a.Fail(err)
			}
		}
		return a, tea.Batch(tick(), a.top().Update(a, msg))
	case quitMsg:
		return a, tea.Quit
	case opDoneMsg:
		if !m.quiet {
			a.busy = ""
		}
		if m.err != nil {
			a.Fail(m.err)
		} else if m.text != "" {
			a.Flash(m.text)
		}
		var after tea.Cmd
		if m.after != nil {
			after = m.after(a)
		}
		a.refresh()
		return a, tea.Batch(after, a.top().Update(a, msg))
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

// modeBadge is the header's mode label.
func (a *App) modeBadge() string {
	switch {
	case a.ctl == nil:
		return sDim.Render("[" + T("Not connected", "未连接") + "]")
	case a.embedded() || a.mode() == ctl.ModeEmbedded:
		return sWarn.Render("[" + T("Embedded - quitting stops all instances", "嵌入 - 退出即停止所有实例") + "]")
	default:
		return sOK.Render("[" + T("Service", "服务") + "]")
	}
}

// View implements tea.Model.
func (a *App) View() string {
	var crumbs []string
	for _, s := range a.stack {
		crumbs = append(crumbs, s.Title())
	}
	left := sTitle.Render("Advanced-WG") + " " + a.modeBadge() + " " + sDim.Render(strings.Join(crumbs, " > "))
	right := sDim.Render(T("Lang: EN", "语言: 中文") + "  v" + core.Version + " ")
	gap := a.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	header := []string{left + strings.Repeat(" ", gap) + right}
	if a.showAdminWarning() {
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
