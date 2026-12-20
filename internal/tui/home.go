package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

type homeItem struct {
	kind string // inst | nodes | inbounds | service | settings
	inst *config.Instance
}

type homeScreen struct {
	cursor   int
	items    []homeItem
	nodes    int
	inbounds int
}

func (s *homeScreen) Title() string { return T("Home", "主界面") }

func (s *homeScreen) Help() string {
	return keys("up/down", T("select", "选择"), "enter", T("open", "打开"), "n", T("new server", "新建服务端"),
		"c", T("new client", "新建客户端"), "s", T("start/stop", "启动/停止"), "d", T("delete", "删除"),
		"x", T("relay nodes", "中转节点"), "i", T("server inbounds", "服务端入站"), "L", T("中文", "English"), "q", T("quit", "退出"))
}

func (s *homeScreen) refresh(a *App) {
	s.items = s.items[:0]
	for _, in := range a.instances() {
		s.items = append(s.items, homeItem{kind: "inst", inst: in})
	}
	s.items = append(s.items, homeItem{kind: "nodes"}, homeItem{kind: "inbounds"}, homeItem{kind: "service"}, homeItem{kind: "settings"})
	s.nodes, s.inbounds = len(a.snap.nodes), len(a.snap.inbounds)
	if s.cursor >= len(s.items) {
		s.cursor = len(s.items) - 1
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
}

func (s *homeScreen) selected() homeItem {
	if s.cursor < len(s.items) {
		return s.items[s.cursor]
	}
	return homeItem{}
}

func (s *homeScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	s.refresh(a)
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	it := s.selected()
	switch km.String() {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.items)-1 {
			s.cursor++
		}
	case "enter", "right", "l":
		switch it.kind {
		case "inst":
			return a.Push(instanceScreen(it.inst))
		case "nodes":
			return a.Push(&nodesScreen{})
		case "inbounds":
			return a.Push(&inboundsScreen{})
		case "service":
			return a.Push(&serviceScreen{})
		case "settings":
			return a.Push(settingsForm(a))
		}
	case "n":
		return a.Push(serverForm(a, nil))
	case "c":
		return a.Push(clientForm(a, nil))
	case "x":
		return a.Push(&nodesScreen{})
	case "i":
		return a.Push(&inboundsScreen{})
	case "L":
		next := i18n.ZH
		if i18n.IsZH() {
			next = i18n.EN
		}
		if err := a.SetLanguage(next); err != nil {
			a.Fail(err)
		} else {
			a.Flash(T("Language: English", "语言：简体中文"))
		}
	case "s", " ":
		if it.kind == "inst" {
			return toggleInstance(a, it.inst)
		}
	case "d", "delete":
		if it.kind == "inst" {
			in := it.inst
			a.Confirm(func() string {
				return fmt.Sprintf(T("Delete instance %q?\nIt will be stopped first if running, and its generated config files removed.",
					"删除实例「%s」？\n运行中的实例会先被停止，相关配置文件会被删除。"), in.Name)
			}, func() tea.Cmd {
				c := a.ctl
				return a.Run(T("deleting ", "正在删除 ")+in.Name+" ..", func() (string, error) {
					ctx, cancel := ctxTimeout(time.Minute)
					defer cancel()
					return T("deleted instance ", "已删除实例 ") + in.Name, c.DeleteInstance(ctx, in.ID)
				})
			})
		}
	case "q":
		return a.requestQuit()
	}
	return nil
}

func instanceScreen(in *config.Instance) screen {
	if in.Kind == config.KindServer {
		return &serverScreen{id: in.ID}
	}
	return &clientScreen{id: in.ID}
}

// toggleInstance starts or stops an instance.
func toggleInstance(a *App, in *config.Instance) tea.Cmd {
	c, id := a.ctl, in.ID
	if a.running(id) {
		return a.Run(T("stopping ", "正在停止 ")+in.Name+" ..", func() (string, error) {
			ctx, cancel := ctxTimeout(time.Minute)
			defer cancel()
			return T("stopped ", "已停止 ") + in.Name, c.Stop(ctx, id)
		})
	}
	return a.Run(T("starting ", "正在启动 ")+in.Name+" ..", func() (string, error) {
		ctx, cancel := ctxTimeout(time.Minute)
		defer cancel()
		return T("started ", "已启动 ") + in.Name, c.Start(ctx, id)
	})
}

// applyResult waits until a running instance has applied a change and
// flashes how it was applied (without blocking the UI).
func applyResult(a *App, id, prefix string) tea.Cmd {
	if !a.running(id) {
		return nil
	}
	c := a.ctl
	return a.Background(func() (string, error) {
		ctx, cancel := ctxTimeout(time.Minute)
		defer cancel()
		st, err := c.WaitSynced(ctx, id)
		if err != nil {
			return "", fmt.Errorf("%s%w", prefix+T("; applying failed: ", "；应用失败："), err)
		}
		if st.LastError != "" {
			return "", fmt.Errorf("%s%s%s", prefix, T("; applying failed: ", "；应用失败："), st.LastError)
		}
		return prefix + T("; applied to the running instance", "；已应用到运行中的实例") + " (" + methodLabel(st.ApplyMethod) + ")", nil
	})
}

func methodLabel(m string) string {
	switch m {
	case ctl.ApplyHot:
		return T("hot", "热更新")
	case ctl.ApplyRestart:
		return T("restart", "重启")
	case ctl.ApplyStart:
		return T("start", "启动")
	case ctl.ApplyNone:
		return T("no change", "无变更")
	}
	return m
}

// statusMark is the one-character status used in lists: * running, - stopped,
// ~ busy or applying, ! last apply failed.
func statusMark(a *App, id string) string {
	st := a.status(id)
	switch {
	case st.Busy:
		return sWarn.Render("~")
	case st.Running && st.LastError != "":
		return sErr.Render("!")
	case st.Running && !st.InSync:
		return sWarn.Render("~")
	case st.Running:
		return sOK.Render("*")
	default:
		return sDim.Render("-")
	}
}

// syncText describes whether the running instance has applied its desired state.
func syncText(st ctl.Status) string {
	var t string
	if !st.InSync {
		t = sWarn.Render(fmt.Sprintf(T("applying g%d -> g%d", "正在应用 g%d -> g%d"), st.AppliedGeneration, st.DesiredGeneration))
	} else {
		x := T("in sync", "已同步")
		if st.ApplyMethod != "" {
			x += " (" + methodLabel(st.ApplyMethod) + ")"
		}
		t = sOK.Render(x)
	}
	if st.LastError != "" {
		t += sErr.Render("  | " + T("last error: ", "最近错误：") + oneLine(st.LastError))
	}
	return t
}

func statusText(a *App, id string) string {
	st := a.status(id)
	switch {
	case st.Busy:
		return sWarn.Render(T("~ BUSY", "~ 处理中"))
	case st.Running:
		t := sOK.Render(T("* RUNNING", "* 运行中")) + sDim.Render(T("  up ", "  已运行 ")+uptime(time.Since(st.Since)))
		t += sDim.Render("  | ") + syncText(st)
		if st.HasXray && !st.XrayRunning {
			t += sErr.Render(T("  | xray exited, restarting", "  | xray 已退出，正在重启"))
		}
		return t
	default:
		return sDim.Render(T("- STOPPED", "- 已停止"))
	}
}

func instanceSummary(in *config.Instance) string {
	if in.Kind == config.KindServer {
		sc := in.Server
		x := T("Xray off", "Xray 关闭")
		if sc.XrayEnabled {
			x = fmt.Sprintf("Xray:%d", sc.XrayPort)
		}
		return fmt.Sprintf(T("%s  API:%d  WG:%d  %s  %s  %d client(s)", "%s  API:%d  WG:%d  %s  %s  %d 个客户端"),
			in.Interface, sc.APIPort, sc.WGPort, x, sc.Subnet, len(sc.Peers))
	}
	cc := in.Client
	mode := T("direct", "直连")
	if cc.Mode == config.ModeXray {
		mode = "Xray"
		if len(cc.Chain) > 0 {
			mode += fmt.Sprintf(T("+chain(%d)", "+链(%d)"), len(cc.Chain))
		}
	}
	addr := T("no config yet", "未获取配置")
	if cc.Received != nil {
		addr = cc.Received.Address
	}
	return fmt.Sprintf("%s  %s:%d  %s  %s", in.Interface, cc.ServerHost, cc.APIPort, mode, addr)
}

func kindBadge(k config.Kind) string {
	if k == config.KindServer {
		return sServer.Render(cell(" "+T("SERVER", "服务端"), 8))
	}
	return sClient.Render(cell(" "+T("CLIENT", "客户端"), 8))
}

func (s *homeScreen) View(a *App) string {
	s.refresh(a)
	var b strings.Builder
	b.WriteString("  " + section(T("Instances", "实例")) + "\n")
	ninst := 0
	for i, it := range s.items {
		if it.kind != "inst" {
			continue
		}
		ninst++
		in := it.inst
		name := cell(in.Name, 18)
		if i == s.cursor {
			name = sSel.Render(name)
		}
		b.WriteString(cursor(i == s.cursor) + statusMark(a, in.ID) + " " + kindBadge(in.Kind) + " " + name + "  " + sDim.Render(instanceSummary(in)) + "\n")
	}
	if ninst == 0 {
		b.WriteString(sDim.Render(T("     No instances yet. Press n to create a server, c to create a client.",
			"     还没有实例。按 n 新建服务端，按 c 新建客户端。")) + "\n")
	}
	b.WriteString("\n  " + section(T("More", "其它")) + "\n")
	for i, it := range s.items {
		if it.kind == "inst" {
			continue
		}
		sel := i == s.cursor
		var label, desc string
		switch it.kind {
		case "nodes":
			label = T("Relay nodes", "中转节点")
			desc = fmt.Sprintf(T("%d node(s) - client side: relay/upstream hops for a client's Xray chain",
				"%d 个节点 - 客户端用：客户端 Xray 代理链中的中转/上游跳点"), s.nodes)
		case "inbounds":
			label = T("Server inbounds", "服务端入站")
			desc = fmt.Sprintf(T("%d profile(s) - server side: Xray inbound profiles a server can copy (auto REALITY stays the default)",
				"%d 个配置 - 服务端用：可复制到服务端的 Xray 入站配置（默认仍为自动 REALITY）"), s.inbounds)
		case "service":
			label = T("Service", "服务")
			if a.embedded() {
				desc = T("embedded mode now - install / start the background service so instances keep running after you quit",
					"当前为嵌入模式 - 安装/启动后台服务，退出后实例可继续运行")
			} else {
				desc = T("connected to the background service - status, install / start / stop / restart",
					"已连接后台服务 - 状态、安装/启动/停止/重启")
			}
		case "settings":
			label = T("Settings", "设置")
			desc = T("language, xray / WireGuard tool paths, log level", "语言、xray / WireGuard 工具路径、日志级别")
		}
		label = cell(label, 18)
		if sel {
			label = sSel.Render(label)
		}
		b.WriteString(cursor(sel) + "  " + label + "  " + sDim.Render(desc) + "\n")
	}
	foot := "Advanced-WG " + core.Version
	if a.info != nil {
		foot = T("Data dir: ", "数据目录: ") + a.info.DataDir + sep + foot
	}
	if err := a.snap.err; err != nil {
		b.WriteString("\n" + sErr.Render("  "+oneLine(err.Error())))
	}
	b.WriteString("\n" + sDim.Render("  "+foot))
	return b.String()
}
