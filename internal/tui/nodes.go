package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/xray"
)

// ---------------------------------------------------------------- 节点库列表

type latencyMsg map[string]string

type nodesScreen struct {
	cursor  int
	nodes   []*config.Node
	latency map[string]string
}

func (s *nodesScreen) Title() string { return "Xray 节点库" }

func (s *nodesScreen) Help() string {
	return keys("a", "导入链接", "u", "订阅", "n", "手动添加", "enter/e", "编辑", "v", "分享链接", "t", "测延迟", "d", "删除", "esc", "返回")
}

func (s *nodesScreen) refresh(a *App) {
	s.nodes = a.eng.Store.Nodes()
	if s.cursor >= len(s.nodes) {
		s.cursor = len(s.nodes) - 1
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
}

func (s *nodesScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	s.refresh(a)
	switch m := msg.(type) {
	case latencyMsg:
		s.latency = m
	case tea.KeyMsg:
		var cur *config.Node
		if s.cursor < len(s.nodes) {
			cur = s.nodes[s.cursor]
		}
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "up", "k":
			if s.cursor > 0 {
				s.cursor--
			}
		case "down", "j":
			if s.cursor < len(s.nodes)-1 {
				s.cursor++
			}
		case "a":
			return a.Push(newImportScreen())
		case "u":
			return a.Push(subscriptionForm())
		case "n":
			return a.Push(nodeForm(nil))
		case "enter", "e":
			if cur != nil {
				return a.Push(nodeForm(cur))
			}
		case "v":
			if cur != nil {
				return a.Push(newTextViewer("分享链接 · "+cur.Name, xray.ToLink(cur)+"\n\n"+sDim.Render("（可直接选中复制；在其它设备的节点库中按 a 导入）")))
			}
		case "t":
			nodes := s.nodes
			if len(nodes) == 0 {
				return nil
			}
			s.latency = map[string]string{}
			for _, n := range nodes {
				s.latency[n.ID] = "测试中…"
			}
			return func() tea.Msg {
				res := latencyMsg{}
				var mu sync.Mutex
				var wgp sync.WaitGroup
				for _, n := range nodes {
					wgp.Add(1)
					go func(n *config.Node) {
						defer wgp.Done()
						d, err := core.TestNodeLatency(n)
						mu.Lock()
						defer mu.Unlock()
						if err != nil {
							res[n.ID] = "超时/失败"
						} else {
							res[n.ID] = fmt.Sprintf("%d ms", d.Milliseconds())
						}
					}(n)
				}
				wgp.Wait()
				return res
			}
		case "d", "delete":
			if cur != nil {
				users := chainUsers(a, cur.ID)
				text := fmt.Sprintf("删除节点「%s」？", cur.Name)
				if len(users) > 0 {
					text += "\n\n以下客户端的代理链正在使用它，将同时从链中移除：\n" + strings.Join(users, "、")
				}
				id := cur.ID
				a.Confirm(text, func() tea.Cmd {
					if err := a.eng.Store.Update(func(d *config.Data) error { d.RemoveNode(id); return nil }); err != nil {
						a.Fail(err)
					} else {
						a.Flash("已删除节点")
					}
					return nil
				})
			}
		}
	}
	return nil
}

func chainUsers(a *App, nodeID string) []string {
	var out []string
	for _, in := range a.eng.Store.Instances() {
		if in.Client == nil {
			continue
		}
		for _, c := range in.Client.Chain {
			if c == nodeID {
				out = append(out, in.Name)
				break
			}
		}
	}
	return out
}

func transportDesc(n *config.Node) string {
	nw := n.Network
	if nw == "" {
		nw = "tcp"
	}
	sec := n.Security
	if sec == "" {
		sec = "none"
	}
	return nw + "/" + sec
}

func (s *nodesScreen) View(a *App) string {
	s.refresh(a)
	var b strings.Builder
	b.WriteString("  " + section(fmt.Sprintf("Xray 节点库 (%d)", len(s.nodes))) + "\n")
	b.WriteString(sDim.Render("  节点可用于客户端的代理链（例如机场/加速节点），也可用于保存其它 Xray 服务器的连接信息。") + "\n\n")
	if len(s.nodes) == 0 {
		b.WriteString(sDim.Render("     节点库为空。按 a 粘贴分享链接导入（vless/vmess/trojan/ss/socks），按 u 导入订阅，按 n 手动添加。"))
		return b.String()
	}
	b.WriteString(sDim.Render("     "+cell("名称", 24)+"  "+cell("协议", 11)+"  "+cell("地址", 30)+"  "+cell("传输/安全", 16)+"  延迟") + "\n")
	for i, n := range s.nodes {
		cur := "   "
		name := cell(n.Name, 24)
		if i == s.cursor {
			cur = sAccent.Render(" ▸ ")
			name = sSel.Render(name)
		}
		lat := s.latency[n.ID]
		switch {
		case strings.HasSuffix(lat, "ms"):
			lat = sOK.Render(lat)
		case lat != "":
			lat = sErr.Render(lat)
		}
		addr := fmt.Sprintf("%s:%d", n.Address, n.Port)
		b.WriteString(cur + "  " + name + "  " + cell(n.Protocol, 11) + "  " + cell(addr, 30) + "  " + cell(transportDesc(n), 16) + "  " + lat + "\n")
	}
	return b.String()
}

// ---------------------------------------------------------------- 导入链接

type importScreen struct {
	ta textarea.Model
}

func newImportScreen() *importScreen {
	ta := textarea.New()
	ta.Placeholder = "在此粘贴分享链接，每行一个：vless:// vmess:// trojan:// ss:// socks://\n也可以粘贴 base64 编码的订阅内容"
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.ShowLineNumbers = false
	return &importScreen{ta: ta}
}

func (s *importScreen) Title() string { return "导入节点" }

func (s *importScreen) Help() string { return keys("ctrl+s", "导入", "esc", "取消") }

func (s *importScreen) Init(a *App) tea.Cmd { return s.ta.Focus() }

func (s *importScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "esc":
			a.Pop()
			return nil
		case "ctrl+s":
			added, errs := importNodes(a, s.ta.Value())
			if added == 0 && len(errs) == 0 {
				a.Fail(errors.New("没有可导入的内容"))
				return nil
			}
			a.Pop()
			reportImport(a, added, errs)
			return nil
		}
	}
	var cmd tea.Cmd
	s.ta, cmd = s.ta.Update(msg)
	return cmd
}

func (s *importScreen) View(a *App) string {
	s.ta.SetWidth(a.w - 6)
	s.ta.SetHeight(a.BodyHeight() - 4)
	return "  " + section("导入节点") + "\n" + sDim.Render("  粘贴后按 ctrl+s 导入") + "\n\n" + indent(s.ta.View(), 2)
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func importNodes(a *App, text string) (int, []error) {
	nodes, errs := xray.ParseLinks(text)
	if len(nodes) == 0 {
		return 0, errs
	}
	if err := a.eng.Store.Update(func(d *config.Data) error {
		d.Nodes = append(d.Nodes, nodes...)
		return nil
	}); err != nil {
		return 0, append(errs, err)
	}
	return len(nodes), errs
}

func reportImport(a *App, added int, errs []error) {
	if len(errs) == 0 {
		a.Flash(fmt.Sprintf("已导入 %d 个节点", added))
		return
	}
	a.Fail(fmt.Errorf("导入 %d 个节点，%d 条失败：%v", added, len(errs), errs[0]))
}

// ---------------------------------------------------------------- 订阅

func subscriptionForm() *form {
	f := &form{title: "导入订阅", note: "从订阅地址下载 v2rayN 格式（base64 分享链接列表）的节点并加入节点库。"}
	f.fields = []*field{
		textF("url", "订阅地址", "", "以 http:// 或 https:// 开头的订阅链接").placeholder("https://…"),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		u := f.str("url")
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return nil, errors.New("订阅地址需以 http:// 或 https:// 开头")
		}
		a.Pop()
		return a.Run("正在下载订阅 …", func() (string, error) {
			body, err := xray.FetchSubscription(context.Background(), u)
			if err != nil {
				return "", err
			}
			added, errs := importNodes(a, body)
			if added == 0 {
				if len(errs) > 0 {
					return "", fmt.Errorf("订阅中没有可识别的节点：%v", errs[0])
				}
				return "", errors.New("订阅中没有可识别的节点")
			}
			msg := fmt.Sprintf("已从订阅导入 %d 个节点", added)
			if len(errs) > 0 {
				msg += fmt.Sprintf("（%d 条无法识别已跳过）", len(errs))
			}
			return msg, nil
		}), nil
	}
	return f
}

// ---------------------------------------------------------------- 节点表单

var (
	vmessSecurities = opts("auto", "aes-128-gcm", "chacha20-poly1305", "none", "zero")
	ssMethods       = opts("2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
		"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305")
	fingerprints = []option{{"", "（不设置）"}, {"chrome", "chrome"}, {"firefox", "firefox"}, {"safari", "safari"},
		{"edge", "edge"}, {"ios", "ios"}, {"android", "android"}, {"random", "random"}, {"randomized", "randomized"}}
)

func nodeForm(existing *config.Node) *form {
	n := existing
	isNew := n == nil
	if isNew {
		n = &config.Node{ID: config.NewID(), Protocol: "vless", Network: "tcp", Security: "tls", Port: 443}
	}
	proto := func(ps ...string) func(f *form) bool {
		return func(f *form) bool {
			p := f.choice("protocol")
			for _, x := range ps {
				if p == x {
					return true
				}
			}
			return false
		}
	}
	streamy := proto("vless", "vmess", "trojan")
	netIs := func(ns ...string) func(f *form) bool {
		return func(f *form) bool {
			if !streamy(f) {
				return false
			}
			nw := f.choice("network")
			for _, x := range ns {
				if nw == x {
					return true
				}
			}
			return false
		}
	}
	secIs := func(ss ...string) func(f *form) bool {
		return func(f *form) bool {
			if !streamy(f) {
				return false
			}
			s := f.choice("security")
			for _, x := range ss {
				if s == x {
					return true
				}
			}
			return false
		}
	}
	vmessSec, ssMethod := n.Method, n.Method
	if n.Protocol != "vmess" {
		vmessSec = "auto"
	}
	if n.Protocol != "shadowsocks" {
		ssMethod = "2022-blake3-aes-128-gcm"
	}

	f := &form{title: "添加节点"}
	if !isNew {
		f.title = "编辑节点 · " + n.Name
	}
	f.fields = []*field{
		textF("name", "名称", n.Name, "节点显示名称"),
		selectF("protocol", "协议", opts("vless", "vmess", "trojan", "shadowsocks", "socks", "http"), n.Protocol, "出站协议"),
		textF("address", "地址", n.Address, "服务器域名或 IP"),
		numF("port", "端口", n.Port, "服务器端口"),
		textF("uuid", "UUID", n.UUID, "用户 ID").when(proto("vless", "vmess")),
		numF("alter_id", "alterId", n.AlterID, "VMess alterId，新版服务端一般为 0").when(proto("vmess")),
		selectF("vmess_sec", "加密", vmessSecurities, vmessSec, "VMess 加密方式").when(proto("vmess")),
		selectF("ss_method", "加密方式", ssMethods, ssMethod, "Shadowsocks 加密方式").when(proto("shadowsocks")),
		textF("username", "用户名", n.Username, "可选").when(proto("socks", "http")),
		textF("password", "密码", n.Password, "Trojan / Shadowsocks 密码，或 SOCKS/HTTP 认证密码").when(proto("trojan", "shadowsocks", "socks", "http")),
		selectF("flow", "Flow", []option{{"", "（无）"}, {"xtls-rprx-vision", "xtls-rprx-vision"}}, n.Flow, "VLESS 流控，配合 TLS/REALITY 使用").when(proto("vless")),
		selectF("network", "传输方式", opts("tcp", "ws", "grpc", "httpupgrade", "xhttp"), orStr(n.Network, "tcp"), "底层传输协议").when(streamy),
		textF("path", "路径/服务名", n.Path, "ws/httpupgrade/xhttp 的路径，或 gRPC 的 serviceName").when(netIs("ws", "grpc", "httpupgrade", "xhttp")),
		textF("host", "Host", n.Host, "HTTP Host 头（可选）").when(netIs("ws", "httpupgrade", "xhttp")),
		selectF("security", "安全层", opts("none", "tls", "reality"), orStr(n.Security, "none"), "传输安全层").when(streamy),
		textF("sni", "SNI", n.SNI, "TLS/REALITY 的服务器名称").when(secIs("tls", "reality")),
		selectF("fp", "uTLS 指纹", fingerprints, n.Fingerprint, "模拟的 TLS 客户端指纹").when(secIs("tls", "reality")),
		textF("alpn", "ALPN", n.ALPN, "逗号分隔，如 h2,http/1.1（可选）").when(secIs("tls")),
		toggleF("insecure", "跳过证书验证", n.AllowInsecure, "不安全，仅用于自签名证书测试").when(secIs("tls")),
		textF("pbk", "REALITY 公钥", n.PublicKey, "服务端 REALITY 公钥 (pbk)").when(secIs("reality")),
		textF("sid", "ShortId", n.ShortID, "REALITY shortId (sid)").when(secIs("reality")),
		textF("spx", "SpiderX", n.SpiderX, "REALITY spiderX（可选）").when(secIs("reality")),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		port, err := f.port("port")
		if err != nil {
			return nil, err
		}
		alter, err := f.intIn("alter_id", 0, 65535)
		if err != nil {
			return nil, err
		}
		out := &config.Node{
			ID: n.ID, Name: f.str("name"), Protocol: f.choice("protocol"), Address: f.str("address"), Port: port,
		}
		if out.Name == "" {
			out.Name = out.Address
		}
		switch out.Protocol {
		case "vless":
			out.UUID, out.Flow = f.str("uuid"), f.choice("flow")
		case "vmess":
			out.UUID, out.AlterID, out.Method = f.str("uuid"), alter, f.choice("vmess_sec")
		case "trojan":
			out.Password = f.str("password")
		case "shadowsocks":
			out.Method, out.Password = f.choice("ss_method"), f.str("password")
		case "socks", "http":
			out.Username, out.Password = f.str("username"), f.str("password")
		}
		out.Network, out.Security = "tcp", "none"
		if streamy(f) {
			out.Network, out.Security = f.choice("network"), f.choice("security")
			if out.Network != "tcp" {
				out.Path = f.str("path")
			}
			if out.Network == "ws" || out.Network == "httpupgrade" || out.Network == "xhttp" {
				out.Host = f.str("host")
			}
			if out.Security != "none" {
				out.SNI, out.Fingerprint = f.str("sni"), f.choice("fp")
			}
			if out.Security == "tls" {
				out.ALPN, out.AllowInsecure = f.str("alpn"), f.flag("insecure")
			}
			if out.Security == "reality" {
				out.PublicKey, out.ShortID, out.SpiderX = f.str("pbk"), f.str("sid"), f.str("spx")
			}
		}
		if _, err := xray.NodeOutbound(out, "check"); err != nil {
			return nil, err
		}
		if err := a.eng.Store.Update(func(d *config.Data) error {
			if cur := d.Node(out.ID); cur != nil {
				*cur = *out
			} else {
				d.Nodes = append(d.Nodes, out)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		a.Pop()
		a.Flash("已保存节点 " + out.Name)
		return nil, nil
	}
	return f
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
