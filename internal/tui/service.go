package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/svcinstall"
)

// system is how the TUI reaches the service and the OS service manager
// (replaced in tests).
type system struct {
	connect      func(ctx context.Context, endpoint string) (ctl.Controller, error)
	status       func() (*svcinstall.State, error)
	control      func(action string) error
	install      func(o svcinstall.Options, out io.Writer) error
	openEmbedded func(dir string) (*core.Engine, error)
	waitTimeout  time.Duration // how long to wait for the service to answer after start/install
}

func defaultSystem() system {
	return system{
		connect: func(ctx context.Context, endpoint string) (ctl.Controller, error) {
			c, err := ipc.Connect(ctx, endpoint)
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		status:  svcinstall.Status,
		control: svcinstall.Control,
		install: svcinstall.Install,
		openEmbedded: func(dir string) (*core.Engine, error) {
			st, err := config.Open(dir)
			if err != nil {
				return nil, err
			}
			return core.New(st, core.Options{Mode: ctl.ModeEmbedded})
		},
		waitTimeout: 15 * time.Second,
	}
}

// waitConnect polls the control endpoint until the service answers.
func (s system) waitConnect(endpoint string) (ctl.Controller, error) {
	deadline := time.Now().Add(s.waitTimeout)
	for {
		ctx, cancel := ctxTimeout(2 * time.Second)
		c, err := s.connect(ctx, endpoint)
		cancel()
		if err == nil {
			return c, nil
		}
		if ctl.CodeOf(err) == ctl.CodePermission || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// permHint makes "needs Administrator/root" errors explicit.
func permHint(err error) error {
	if err == nil {
		return nil
	}
	if ctl.CodeOf(err) == ctl.CodePermission {
		return &ctl.Error{Code: ctl.CodePermission, Err: err, Msg: T("Administrator/root required: ", "需要管理员/root 权限：") + err.Error()}
	}
	return err
}

func stateText(st *svcinstall.State, err error) string {
	switch {
	case err != nil:
		return sErr.Render(T("unknown: ", "未知：") + oneLine(err.Error()))
	case st == nil:
		return sDim.Render(T("checking ..", "检查中 .."))
	case !st.Installed:
		return sWarn.Render(T("not installed", "未安装"))
	case st.Running:
		return sOK.Render(T("installed, running", "已安装，运行中"))
	default:
		return sWarn.Render(T("installed, stopped", "已安装，未运行"))
	}
}

// connectAfter attaches the service controller on the UI goroutine.
func connectAfter(c ctl.Controller) func(a *App) tea.Cmd {
	return func(a *App) tea.Cmd {
		a.attach(c, nil)
		a.adoptLanguage()
		return nil
	}
}

// ---------------------------------------------------------------- start screen

type startItem struct {
	key, label string
	desc       func() string
}

// startScreen is shown when the TUI is not connected to the service.
type startScreen struct {
	reason error
	perm   bool
	state  *svcinstall.State
	stErr  error
	out    string
	cursor int
}

func newStartScreen(reason error) *startScreen {
	return &startScreen{reason: reason, perm: ctl.CodeOf(reason) == ctl.CodePermission}
}

func (s *startScreen) Title() string {
	if s.perm {
		return T("Permission denied", "权限不足")
	}
	return T("Start", "启动")
}

func (s *startScreen) Help() string {
	return keys("up/down", T("select", "选择"), "enter", T("run", "执行"), "r", T("retry", "重试"), "q", T("quit", "退出"))
}

func (s *startScreen) Init(a *App) tea.Cmd {
	s.loadState(a)
	return nil
}

func (s *startScreen) loadState(a *App) {
	if s.perm {
		return
	}
	s.state, s.stErr = a.sys.status()
}

func (s *startScreen) items() []startItem {
	if s.perm {
		return []startItem{
			{"r", T("Retry connecting", "重新连接"), func() string { return T("after fixing the permissions", "修正权限后再试") }},
			{"q", T("Quit", "退出"), func() string { return "" }},
		}
	}
	var out []startItem
	if s.state != nil && s.state.Installed {
		out = append(out, startItem{"s", T("Start the installed service", "启动已安装的服务"), func() string {
			return T("needs Administrator/root; instances keep running after you quit the TUI", "需要管理员/root 权限；退出 TUI 后实例继续运行")
		}})
	}
	out = append(out,
		startItem{"i", T("Install the service", "安装服务"), func() string {
			return T("needs Administrator/root: copies this program, registers the system service and starts it",
				"需要管理员/root 权限：复制本程序、注册系统服务并启动")
		}},
		startItem{"e", T("Embedded mode", "嵌入模式"), func() string {
			return T("run instances inside this TUI - instances stop when you quit", "在本 TUI 进程内运行实例 - 退出即停止所有实例")
		}},
		startItem{"r", T("Retry connecting", "重新连接"), func() string { return T("if the service was started elsewhere", "服务已在别处启动时") }},
		startItem{"q", T("Quit", "退出"), func() string { return "" }},
	)
	return out
}

func (s *startScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	switch msg.(type) {
	case tickMsg:
		if a.ticks%5 == 0 {
			s.loadState(a)
		}
		return nil
	case opDoneMsg:
		s.loadState(a)
		return nil
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	items := s.items()
	if s.cursor >= len(items) {
		s.cursor = len(items) - 1
	}
	k := km.String()
	switch k {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
		return nil
	case "down", "j":
		if s.cursor < len(items)-1 {
			s.cursor++
		}
		return nil
	case "enter":
		k = items[s.cursor].key
	case "esc":
		return nil
	}
	for _, it := range items {
		if it.key == k {
			return s.run(a, k)
		}
	}
	return nil
}

func (s *startScreen) run(a *App, k string) tea.Cmd {
	sys, ep := a.sys, a.endpoint
	switch k {
	case "q":
		return tea.Quit
	case "r":
		ctx, cancel := ctxTimeout(5 * time.Second)
		defer cancel()
		c, err := sys.connect(ctx, ep)
		if err != nil {
			s.reason, s.perm = err, ctl.CodeOf(err) == ctl.CodePermission
			s.loadState(a)
			a.Fail(err)
			return nil
		}
		connectAfter(c)(a)
		a.Flash(T("connected to the service", "已连接到服务"))
		return nil
	case "s":
		return a.Do(T("starting the service ..", "正在启动服务 .."), func() opDoneMsg {
			if err := sys.control("start"); err != nil {
				return opDoneMsg{err: permHint(err)}
			}
			c, err := sys.waitConnect(ep)
			if err != nil {
				return opDoneMsg{err: err}
			}
			return opDoneMsg{text: T("service started; connected", "服务已启动并已连接"), after: connectAfter(c)}
		})
	case "i":
		dir, lang := a.opts.DataDir, i18n.Lang()
		return a.Do(T("installing the service ..", "正在安装服务 .."), func() opDoneMsg {
			var buf bytes.Buffer
			err := sys.install(svcinstall.Options{DataDir: dir, Lang: lang}, &buf)
			out := buf.String()
			setOut := func(a *App) tea.Cmd {
				if ss, ok := a.top().(*startScreen); ok {
					ss.out = out
				}
				return nil
			}
			if err != nil {
				return opDoneMsg{err: permHint(err), after: setOut}
			}
			c, err := sys.waitConnect(ep)
			if err != nil {
				return opDoneMsg{err: fmt.Errorf("%s%w", T("installed, but the service does not answer: ", "已安装，但服务没有响应："), err), after: setOut}
			}
			return opDoneMsg{text: T("service installed; connected", "服务已安装并已连接"), after: connectAfter(c)}
		})
	case "e":
		eng, err := sys.openEmbedded(a.dataDir())
		if err != nil {
			a.Fail(err)
			return nil
		}
		a.attach(eng, eng)
		a.adoptLanguage()
		a.Flash(T("embedded mode: instances stop when you quit", "嵌入模式：退出即停止所有实例"))
		return a.autostart()
	}
	return nil
}

func (s *startScreen) View(a *App) string {
	var b strings.Builder
	w := a.w - 6
	if s.perm {
		b.WriteString("  " + section(T("Cannot connect to the Advanced-WG service: permission denied", "无法连接 Advanced-WG 服务：权限不足")) + "\n\n")
		if s.reason != nil {
			b.WriteString(indent(sErr.Render(wrap(s.reason.Error(), w)), 2) + "\n\n")
		}
		b.WriteString(indent(wrap(T("The control endpoint only accepts root / Administrators. Run Advanced-WG with sudo (Linux/macOS) or from an elevated \"Run as administrator\" terminal (Windows). On Linux/macOS the service can also be installed with --group NAME; members of that group can use the TUI and command line without sudo (log in again after joining the group).",
			"控制端点只允许 root / 管理员访问。请用 sudo 运行（Linux/macOS），或在「以管理员身份运行」的终端中运行（Windows）。Linux/macOS 上也可在安装服务时使用 --group 组名，该组成员无需 sudo 即可使用 TUI 和命令行（加入组后需重新登录）。"), w), 2) + "\n")
		b.WriteString("  " + sDim.Render(T("Control endpoint: ", "控制端点：")+a.endpoint) + "\n\n")
	} else {
		b.WriteString("  " + section(T("The Advanced-WG service is not running", "Advanced-WG 服务未运行")) + "\n\n")
		b.WriteString(indent(wrap(T("The service runs the instances in the background, so they keep running after you close the TUI. Choose how to continue:",
			"服务在后台运行实例，关闭 TUI 后实例继续运行。请选择："), w), 2) + "\n\n")
		b.WriteString(kvBlock([][2]string{
			{T("System service", "系统服务"), stateText(s.state, s.stErr)},
			{T("Control endpoint", "控制端点"), a.endpoint},
			{T("Data dir", "数据目录"), a.dataDir()},
		}) + "\n")
		if s.state != nil && s.state.Detail != "" {
			b.WriteString("  " + sDim.Render(oneLine(s.state.Detail)) + "\n")
		}
		b.WriteString("\n")
	}
	for i, it := range s.items() {
		sel := i == s.cursor
		label := cell("["+it.key+"] "+it.label, 34)
		if sel {
			label = sSel.Render(label)
		}
		b.WriteString(cursor(sel) + label + "  " + sDim.Render(it.desc()) + "\n")
	}
	if s.out != "" {
		b.WriteString("\n  " + section(T("Installer output", "安装输出")) + "\n" + indent(sDim.Render(strings.TrimRight(s.out, "\n")), 2) + "\n")
	}
	if s.reason != nil && !s.perm {
		b.WriteString("\n" + indent(sDim.Render(wrap(s.reason.Error(), w)), 2))
	}
	return b.String()
}

// ---------------------------------------------------------------- service screen

// serviceScreen shows the system service and controls it.
type serviceScreen struct {
	state *svcinstall.State
	stErr error
	out   string
}

func (s *serviceScreen) Title() string { return T("Service", "服务") }

func (s *serviceScreen) Help() string {
	return keys("i", T("install", "安装"), "s", T("start", "启动"), "t", T("stop", "停止"), "r", T("restart", "重启"), "esc", T("back", "返回"))
}

func (s *serviceScreen) Init(a *App) tea.Cmd {
	s.load(a)
	a.loadInfo()
	return nil
}

func (s *serviceScreen) load(a *App) { s.state, s.stErr = a.sys.status() }

func (s *serviceScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case tickMsg:
		if a.ticks%5 == 0 {
			s.load(a)
		}
	case opDoneMsg:
		s.load(a)
	case tea.KeyMsg:
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "i":
			return s.install(a)
		case "s":
			return s.start(a, false)
		case "r":
			return s.start(a, true)
		case "t":
			return s.stop(a)
		}
	}
	return nil
}

// leaveEmbedded is the confirmation text for operations that end embedded mode.
func leaveEmbeddedText(a *App) string {
	return fmt.Sprintf(T("This program is running in embedded mode (%d instance(s) running).\nThey will be stopped first; the service then starts the instances marked auto-start.\n\nContinue?",
		"本程序当前为嵌入模式（%d 个实例正在运行）。\n将先停止它们，之后由服务启动标记为自动启动的实例。\n\n继续？"), a.runningCount())
}

// toService stops the embedded engine, starts the service and connects to
// it. If that fails, embedded mode is opened again.
func toService(a *App, busy string, prepare func() error, onDone func(a *App)) tea.Cmd {
	sys, ep, eng, dir := a.sys, a.endpoint, a.eng, a.dataDir()
	done := func(a *App) {
		if onDone != nil {
			onDone(a)
		}
	}
	return a.Do(busy, func() opDoneMsg {
		if prepare != nil {
			if err := prepare(); err != nil {
				return opDoneMsg{err: permHint(err), after: func(a *App) tea.Cmd { done(a); return nil }}
			}
		}
		eng.Close() // releases the runtime lock for the service
		var c ctl.Controller
		err := permHint(sys.control("start"))
		if err == nil {
			c, err = sys.waitConnect(ep)
		}
		if err != nil {
			return opDoneMsg{after: func(a *App) tea.Cmd { done(a); return reopenEmbedded(a, dir, err) }}
		}
		return opDoneMsg{text: T("now using the service: instances keep running after you quit", "已切换到服务：退出后实例继续运行"),
			after: func(a *App) tea.Cmd { done(a); return connectAfter(c)(a) }}
	})
}

// reopenEmbedded returns to embedded mode after a failed switch to the service.
func reopenEmbedded(a *App, dir string, cause error) tea.Cmd {
	a.eng, a.ctl = nil, nil // already closed
	eng, err := a.sys.openEmbedded(dir)
	if err != nil {
		a.lost(cause)
		a.Fail(cause)
		return nil
	}
	a.attach(eng, eng)
	a.Fail(fmt.Errorf("%w%s", cause, T(" - back in embedded mode", " - 已回到嵌入模式")))
	return a.autostart()
}

func (s *serviceScreen) install(a *App) tea.Cmd {
	sys, ep, dir, lang := a.sys, a.endpoint, a.opts.DataDir, i18n.Lang()
	out := &bytes.Buffer{}
	setOut := func(a *App) tea.Cmd {
		for _, sc := range a.stack {
			if ss, ok := sc.(*serviceScreen); ok {
				ss.out = out.String()
			}
		}
		return nil
	}
	if a.embedded() {
		a.Confirm(func() string {
			return T("Install the Advanced-WG system service (needs Administrator/root)?\n\n", "安装 Advanced-WG 系统服务（需要管理员/root 权限）？\n\n") + leaveEmbeddedText(a)
		}, func() tea.Cmd {
			return toService(a, T("installing the service ..", "正在安装服务 .."), func() error {
				return sys.install(svcinstall.Options{DataDir: dir, Lang: lang, NoStart: true}, out)
			}, func(a *App) { setOut(a) })
		})
		return nil
	}
	a.Confirm(func() string {
		return T("Install (or reinstall) the Advanced-WG system service?\nThis needs Administrator/root.", "安装（或重新安装）Advanced-WG 系统服务？\n需要管理员/root 权限。")
	}, func() tea.Cmd {
		return a.Do(T("installing the service ..", "正在安装服务 .."), func() opDoneMsg {
			if err := sys.install(svcinstall.Options{DataDir: dir, Lang: lang}, out); err != nil {
				return opDoneMsg{err: permHint(err), after: setOut}
			}
			c, err := sys.waitConnect(ep)
			if err != nil {
				return opDoneMsg{err: err, after: func(a *App) tea.Cmd { setOut(a); a.lost(err); return nil }}
			}
			return opDoneMsg{text: T("service installed", "服务已安装"), after: func(a *App) tea.Cmd { setOut(a); a.swapController(c); return nil }}
		})
	})
	return nil
}

func (s *serviceScreen) start(a *App, restart bool) tea.Cmd {
	sys, ep := a.sys, a.endpoint
	if a.embedded() {
		a.Confirm(func() string {
			return T("Start the Advanced-WG service and switch to it?\n\n", "启动 Advanced-WG 服务并切换到服务模式？\n\n") + leaveEmbeddedText(a)
		}, func() tea.Cmd {
			return toService(a, T("starting the service ..", "正在启动服务 .."), nil, nil)
		})
		return nil
	}
	if !restart {
		if s.state != nil && s.state.Running && a.ctl != nil {
			a.Flash(T("the service is already running", "服务已在运行"))
			return nil
		}
		return a.Do(T("starting the service ..", "正在启动服务 .."), func() opDoneMsg {
			if err := sys.control("start"); err != nil {
				return opDoneMsg{err: permHint(err)}
			}
			c, err := sys.waitConnect(ep)
			if err != nil {
				return opDoneMsg{err: err}
			}
			return opDoneMsg{text: T("service started", "服务已启动"), after: func(a *App) tea.Cmd { a.swapController(c); return nil }}
		})
	}
	a.Confirm(func() string {
		return T("Restart the Advanced-WG service?\nIts instances are stopped and the auto-start ones are started again.",
			"重启 Advanced-WG 服务？\n服务中的实例会被停止，之后重新启动标记为自动启动的实例。")
	}, func() tea.Cmd {
		return a.Do(T("restarting the service ..", "正在重启服务 .."), func() opDoneMsg {
			if err := sys.control("restart"); err != nil {
				return opDoneMsg{err: permHint(err)}
			}
			time.Sleep(time.Second)
			c, err := sys.waitConnect(ep)
			if err != nil {
				return opDoneMsg{err: err, after: func(a *App) tea.Cmd { a.lost(err); return nil }}
			}
			return opDoneMsg{text: T("service restarted", "服务已重启"), after: func(a *App) tea.Cmd { a.swapController(c); return nil }}
		})
	})
	return nil
}

func (s *serviceScreen) stop(a *App) tea.Cmd {
	sys := a.sys
	if a.mode() != ctl.ModeService {
		return a.Run(T("stopping the service ..", "正在停止服务 .."), func() (string, error) {
			return T("service stopped", "服务已停止"), permHint(sys.control("stop"))
		})
	}
	a.Confirm(func() string {
		return T("Stop the Advanced-WG service?\nAll instances it runs will be stopped, and this TUI returns to the start screen.",
			"停止 Advanced-WG 服务？\n服务中的所有实例都会停止，本 TUI 将回到启动界面。")
	}, func() tea.Cmd {
		return a.Do(T("stopping the service ..", "正在停止服务 .."), func() opDoneMsg {
			if err := sys.control("stop"); err != nil {
				return opDoneMsg{err: permHint(err)}
			}
			return opDoneMsg{text: T("service stopped", "服务已停止"), after: func(a *App) tea.Cmd {
				a.lost(errors.New(T("the service was stopped", "服务已停止")))
				return nil
			}}
		})
	})
	return nil
}

func (s *serviceScreen) View(a *App) string {
	var b strings.Builder
	b.WriteString("  " + section(T("Service", "服务")) + "\n")
	modeText := sOK.Render(T("Service - instances keep running after you quit", "服务 - 退出后实例继续运行"))
	if a.embedded() {
		modeText = sWarn.Render(T("Embedded - quitting stops all instances", "嵌入 - 退出即停止所有实例"))
	}
	rows := [][2]string{
		{T("TUI mode", "TUI 模式"), modeText},
		{T("System service", "系统服务"), stateText(s.state, s.stErr)},
	}
	if s.state != nil && s.state.Detail != "" {
		rows = append(rows, [2]string{T("Detail", "详情"), oneLine(s.state.Detail)})
	}
	rows = append(rows, [2]string{T("Control endpoint", "控制端点"), a.endpoint})
	if in := a.info; in != nil {
		dirLabel := T("Data dir", "数据目录")
		if in.Mode == ctl.ModeService {
			dirLabel = T("Service data dir", "服务数据目录")
		}
		rows = append(rows,
			[2]string{dirLabel, in.DataDir},
			[2]string{T("Version", "版本"), fmt.Sprintf("%s  (pid %d, %s)", in.Version, in.PID, in.OS)},
			[2]string{T("Running instances", "运行中实例"), fmt.Sprint(a.runningCount())})
	}
	b.WriteString(kvBlock(rows) + "\n\n")
	notes := []string{
		T("- In service mode the instances run in the background service and keep running after you quit the TUI.",
			"- 服务模式下实例由后台服务运行，退出 TUI 后继续运行。"),
		T("- Installing, starting, stopping and restarting the service needs Administrator/root.",
			"- 安装、启动、停止、重启服务需要管理员/root 权限。"),
	}
	if a.embedded() {
		notes = append(notes, T("- Installing or starting the service first stops the instances running in this TUI; the service then starts the instances marked auto-start.",
			"- 安装或启动服务前会先停止本 TUI 中运行的实例，之后由服务启动标记为自动启动的实例。"))
	} else {
		notes = append(notes, T("- Stopping the service stops all its instances; the TUI then returns to the start screen.",
			"- 停止服务会停止其所有实例，随后 TUI 回到启动界面。"))
	}
	for _, n := range notes {
		b.WriteString(indent(sDim.Render(wrap(n, a.w-6)), 2) + "\n")
	}
	if s.out != "" {
		b.WriteString("\n  " + section(T("Installer output", "安装输出")) + "\n" + indent(sDim.Render(strings.TrimRight(s.out, "\n")), 2) + "\n")
	}
	return b.String()
}
