package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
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

func (s *homeScreen) Title() string { return "主界面" }

func (s *homeScreen) Help() string {
	return keys("↑↓", "选择", "enter", "打开", "n", "新建服务端", "c", "新建客户端", "s", "启动/停止", "d", "删除", "x", "节点库", "q", "退出")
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
	case "s", " ":
		if it.kind == "inst" {
			return toggleInstance(a, it.inst)
		}
	case "d", "delete":
		if it.kind == "inst" {
			in := it.inst
			a.Confirm(fmt.Sprintf("删除实例「%s」？\n运行中的实例会先被停止，相关配置文件会被删除。", in.Name), func() tea.Cmd {
				return a.Run("正在删除 "+in.Name+" …", func() (string, error) {
					return "已删除实例 " + in.Name, a.eng.Delete(in.ID)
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

// toggleInstance 启动或停止实例。
func toggleInstance(a *App, in *config.Instance) tea.Cmd {
	if a.eng.IsRunning(in.ID) {
		return a.Run("正在停止 "+in.Name+" …", func() (string, error) {
			return "已停止 " + in.Name, a.eng.Stop(in.ID)
		})
	}
	return a.Run("正在启动 "+in.Name+" …", func() (string, error) {
		return "已启动 " + in.Name, a.eng.Start(in.ID)
	})
}

func statusText(a *App, id string) string {
	st := a.eng.Status(id)
	switch {
	case st.Busy:
		return sWarn.Render("◌ 处理中")
	case st.Running:
		t := sOK.Render("● 运行中") + sDim.Render("  已运行 "+uptime(time.Since(st.Since)))
		if st.HasXray && !st.XrayRunning {
			t += sErr.Render("  · xray 已退出，正在重启")
		}
		return t
	default:
		return sDim.Render("○ 已停止")
	}
}

func instanceSummary(in *config.Instance) string {
	if in.Kind == config.KindServer {
		sc := in.Server
		x := "Xray 关闭"
		if sc.XrayEnabled {
			x = fmt.Sprintf("Xray:%d", sc.XrayPort)
		}
		return fmt.Sprintf("%s  API:%d  WG:%d  %s  %s  %d 个客户端", in.Interface, sc.APIPort, sc.WGPort, x, sc.Subnet, len(sc.Peers))
	}
	cc := in.Client
	mode := "直连"
	if cc.Mode == config.ModeXray {
		mode = "Xray"
		if len(cc.Chain) > 0 {
			mode += fmt.Sprintf("+链(%d)", len(cc.Chain))
		}
	}
	addr := "未获取配置"
	if cc.Received != nil {
		addr = cc.Received.Address
	}
	return fmt.Sprintf("%s  %s:%d  %s  %s", in.Interface, cc.ServerHost, cc.APIPort, mode, addr)
}

func (s *homeScreen) View(a *App) string {
	s.refresh(a)
	var b strings.Builder
	b.WriteString("  " + section("实例") + "\n")
	ninst := 0
	for i, it := range s.items {
		if it.kind != "inst" {
			continue
		}
		ninst++
		in := it.inst
		cur := "   "
		name := cell(in.Name, 18)
		if i == s.cursor {
			cur = sAccent.Render(" ▸ ")
			name = sSel.Render(name)
		}
		dot := sDim.Render("○")
		st := a.eng.Status(in.ID)
		if st.Busy {
			dot = sWarn.Render("◌")
		} else if st.Running {
			dot = sOK.Render("●")
		}
		badge := sServer.Render(" 服务端 ")
		if in.Kind == config.KindClient {
			badge = sClient.Render(" 客户端 ")
		}
		b.WriteString(cur + dot + " " + badge + " " + name + "  " + sDim.Render(instanceSummary(in)) + "\n")
	}
	if ninst == 0 {
		b.WriteString(sDim.Render("     还没有实例。按 n 新建服务端，按 c 新建客户端。") + "\n")
	}
	b.WriteString("\n  " + section("其它") + "\n")
	for i, it := range s.items {
		if it.kind == "inst" {
			continue
		}
		cur := "   "
		sel := i == s.cursor
		if sel {
			cur = sAccent.Render(" ▸ ")
		}
		var label, desc string
		switch it.kind {
		case "nodes":
			label, desc = "Xray 节点库", fmt.Sprintf("%d 个节点 — 用于代理链（机场/加速节点）或保存 Xray 服务器连接信息", s.nodes)
		case "settings":
			label, desc = "设置", "xray / WireGuard 工具路径、日志级别"
		}
		label = cell(label, 18)
		if sel {
			label = sSel.Render(label)
		}
		b.WriteString(cur + "◆ " + label + "  " + sDim.Render(desc) + "\n")
	}
	b.WriteString("\n" + sDim.Render("  数据目录: "+a.eng.Store.Dir()+"   ·   Advanced-WG "+core.Version))
	return b.String()
}
