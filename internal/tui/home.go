package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
)

type homeItem struct {
	kind string // inst | nodes | settings
	inst *config.Instance
}

type homeScreen struct {
	cursor int
	items  []homeItem
	nodes  int
}

func (s *homeScreen) Title() string { return T("Home", "主界面") }

func (s *homeScreen) Help() string {
	return keys("up/down", T("select", "选择"), "enter", T("open", "打开"), "n", T("new server", "新建服务端"),
		"c", T("new client", "新建客户端"), "s", T("start/stop", "启动/停止"), "d", T("delete", "删除"),
		"x", T("nodes", "节点库"), "L", T("中文", "English"), "q", T("quit", "退出"))
}

func (s *homeScreen) refresh(a *App) {
	s.items = s.items[:0]
	for _, in := range a.eng.Store.Instances() {
		s.items = append(s.items, homeItem{kind: "inst", inst: in})
	}
	s.items = append(s.items, homeItem{kind: "nodes"}, homeItem{kind: "settings"})
	s.nodes = len(a.eng.Store.Nodes())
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
		case "settings":
			return a.Push(settingsForm(a))
		}
	case "n":
		return a.Push(serverForm(a, nil))
	case "c":
		return a.Push(clientForm(a, nil))
	case "x":
		return a.Push(&nodesScreen{})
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
				return a.Run(T("deleting ", "正在删除 ")+in.Name+" ...", func() (string, error) {
					return T("deleted instance ", "已删除实例 ") + in.Name, a.eng.Delete(in.ID)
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
	if a.eng.IsRunning(in.ID) {
		return a.Run(T("stopping ", "正在停止 ")+in.Name+" ...", func() (string, error) {
			return T("stopped ", "已停止 ") + in.Name, a.eng.Stop(in.ID)
		})
	}
	return a.Run(T("starting ", "正在启动 ")+in.Name+" ...", func() (string, error) {
		return T("started ", "已启动 ") + in.Name, a.eng.Start(in.ID)
	})
}

// statusMark is the one-character status used in lists: * running, - stopped, ~ busy.
func statusMark(a *App, id string) string {
	st := a.eng.Status(id)
	switch {
	case st.Busy:
		return sWarn.Render("~")
	case st.Running:
		return sOK.Render("*")
	default:
		return sDim.Render("-")
	}
}

func statusText(a *App, id string) string {
	st := a.eng.Status(id)
	switch {
	case st.Busy:
		return sWarn.Render(T("~ BUSY", "~ 处理中"))
	case st.Running:
		t := sOK.Render(T("* RUNNING", "* 运行中")) + sDim.Render(T("  up ", "  已运行 ")+uptime(time.Since(st.Since)))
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
			label = T("Xray Nodes", "Xray 节点库")
			desc = fmt.Sprintf(T("%d node(s) - relay/upstream nodes for the proxy chain, or saved Xray server profiles",
				"%d 个节点 - 用于代理链的中转/上游节点，或保存的 Xray 服务器连接信息"), s.nodes)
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
	b.WriteString("\n" + sDim.Render("  "+T("Data dir: ", "数据目录: ")+a.eng.Store.Dir()+sep+"Advanced-WG "+core.Version))
	return b.String()
}
