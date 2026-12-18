package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

type harness struct {
	t *testing.T
	a *App
}

func (h *harness) send(msgs ...tea.Msg) {
	h.t.Helper()
	for _, m := range msgs {
		h.a.Update(m)
		if v := h.a.View(); strings.TrimSpace(v) == "" {
			h.t.Fatal("empty view")
		}
	}
}

func (h *harness) keys(ks ...string) {
	for _, k := range ks {
		h.send(key(k))
	}
}

func (h *harness) form() *form {
	h.t.Helper()
	f, ok := h.a.top().(*form)
	if !ok {
		h.t.Fatalf("top screen is %T, want *form", h.a.top())
	}
	return f
}

func (h *harness) settle() { h.send(opDoneMsg{}) } // 模拟后台操作完成

func TestTUISmoke(t *testing.T) {
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{eng: core.New(st), stack: []screen{&homeScreen{}}}
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})

	// 新建服务端
	h.keys("n")
	f := h.form()
	f.get("name").input.SetValue("my-server")
	h.keys("tab", "tab", "tab", "tab", "tab", "tab", "space", "space") // 切换 Xray 开关两次
	h.keys("ctrl+s")
	if _, ok := a.top().(*serverScreen); !ok {
		t.Fatalf("after creating server, top is %T (form err: %s)", a.top(), f.err)
	}
	h.send(tickMsg{})
	h.keys("i")
	if !strings.Contains(a.View(), "接入令牌") {
		t.Fatal("access info missing token")
	}
	h.keys("esc", "e")
	h.form().get("subnet").input.SetValue("bad")
	h.keys("ctrl+s")
	if h.form().err == "" {
		t.Fatal("expected subnet validation error")
	}
	h.keys("esc", "esc")

	// 节点库：导入链接
	h.keys("x", "a")
	imp := a.top().(*importScreen)
	imp.ta.SetValue("trojan://pw@a.example.com:443#A\nss://YWVzLTI1Ni1nY206cGFzcw@1.2.3.4:8388#B")
	h.keys("ctrl+s")
	if n := len(st.Nodes()); n != 2 {
		t.Fatalf("imported %d nodes, flash=%q", n, a.flash)
	}
	h.keys("down", "v", "esc", "enter")
	h.form() // 编辑节点表单
	h.keys("down", "right", "right", "down", "down", "esc")
	h.keys("n")
	nf := h.form()
	nf.get("address").input.SetValue("r.example.com")
	nf.get("uuid").input.SetValue("11111111-2222-4333-8444-555555555555")
	for i := 0; i < 20; i++ { // 遍历所有字段，覆盖条件可见性
		h.keys("down")
	}
	h.keys("ctrl+s")
	if n := len(st.Nodes()); n != 3 {
		t.Fatalf("manual node not saved: %d, err=%s", n, nf.err)
	}
	h.keys("esc")

	// 新建客户端（Xray 模式 + 代理链）
	h.keys("c")
	cf := h.form()
	cf.get("host").input.SetValue("203.0.113.10")
	cf.get("token").input.SetValue("tok")
	cf.get("mode").sel = 1
	cf.setFocus(8) // 代理链
	h.keys("space", "down", "space")
	h.keys("ctrl+s")
	if _, ok := a.top().(*clientScreen); !ok {
		t.Fatalf("after creating client, top is %T (err %s)", a.top(), cf.err)
	}
	if a.busy == "" {
		t.Fatal("expected fetch to start")
	}
	h.settle()
	var cli *config.Instance
	for _, in := range st.Instances() {
		if in.Kind == config.KindClient {
			cli = in
		}
	}
	if cli == nil || cli.Client.Mode != config.ModeXray || len(cli.Client.Chain) != 2 {
		t.Fatalf("client not saved correctly: %+v", cli)
	}
	h.keys("m") // 切换为直连
	h.keys("l", "esc", "esc")

	// 删除节点时同步从代理链移除
	h.keys("x", "d", "y")
	h.keys("esc")
	cli, _ = st.Instance(cli.ID)
	if len(cli.Client.Chain) != 1 {
		t.Fatalf("chain after node delete: %v", cli.Client.Chain)
	}

	// 设置页与主界面
	h.keys("down", "down", "down", "enter")
	h.form()
	h.keys("esc")
	if !strings.Contains(a.View(), "my-server") {
		t.Fatal("home should list server")
	}
	// 删除实例
	h.keys("up", "up", "up", "d", "y")
	h.settle()
}
