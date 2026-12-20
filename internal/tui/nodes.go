package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/xray"
)

// ---------------------------------------------------------------- node list

type latencyMsg map[string]string

type nodesScreen struct {
	cursor  int
	nodes   []*config.Node
	latency map[string]string
}

func (s *nodesScreen) Title() string { return T("Xray Nodes", "Xray 节点库") }

func (s *nodesScreen) Help() string {
	return keys("a", T("import links", "导入链接"), "u", T("subscription", "订阅"), "n", T("add manually", "手动添加"),
		"enter/e", T("edit", "编辑"), "v", T("share link", "分享链接"), "t", T("latency", "测延迟"), "d", T("delete", "删除"), "esc", T("back", "返回"))
}

func (s *nodesScreen) refresh(a *App) {
	s.nodes = a.snap.nodes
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
				n := cur
				return a.Push(newTextViewer(func() string { return T("Share link: ", "分享链接：") + n.Name }, func() string {
					return xray.ToLink(n) + "\n\n" + sDim.Render(T("(select and copy it; import it on another device with a in the node library)",
						"（可直接选中复制；在其它设备的节点库中按 a 导入）"))
				}))
			}
		case "t":
			nodes := s.nodes
			if len(nodes) == 0 {
				return nil
			}
			s.latency = map[string]string{}
			for _, n := range nodes {
				s.latency[n.ID] = T("testing", "测试中")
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
							res[n.ID] = T("timeout/failed", "超时/失败")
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
				name, id := cur.Name, cur.ID
				a.Confirm(func() string {
					text := fmt.Sprintf(T("Delete node %q?", "删除节点「%s」？"), name)
					if len(users) > 0 {
						text += T("\n\nIt is used in the relay chain of these clients and will be removed from them:\n",
							"\n\n以下客户端的代理链正在使用它，将同时从链中移除：\n") + strings.Join(users, ", ")
					}
					return text
				}, func() tea.Cmd {
					if err := a.call(func(ctx context.Context, c ctl.Controller) error { return c.DeleteNode(ctx, id) }); err != nil {
						a.Fail(err)
					} else {
						a.Flash(T("node deleted", "已删除节点"))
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
	for _, in := range a.instances() {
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
	b.WriteString("  " + section(fmt.Sprintf(T("Xray Nodes (%d)", "Xray 节点库 (%d)"), len(s.nodes))) + "\n")
	b.WriteString(sDim.Render(T("  Nodes can be used as relay hops in a client's chain (e.g. a jump host or an acceleration node), or to keep other Xray server profiles.",
		"  节点可作为客户端代理链中的中转跳点（如跳板机、加速节点），也可用于保存其它 Xray 服务器的连接信息。")) + "\n\n")
	if len(s.nodes) == 0 {
		b.WriteString(sDim.Render(T("     The library is empty. Press a to paste share links (vless/vmess/trojan/ss/socks), u to import a subscription, n to add one manually.",
			"     节点库为空。按 a 粘贴分享链接导入（vless/vmess/trojan/ss/socks），按 u 导入订阅，按 n 手动添加。")))
		return b.String()
	}
	b.WriteString(sDim.Render("     "+cell(T("Name", "名称"), 24)+"  "+cell(T("Protocol", "协议"), 11)+"  "+cell(T("Address", "地址"), 30)+"  "+
		cell(T("Transport", "传输/安全"), 16)+"  "+T("Latency", "延迟")) + "\n")
	for i, n := range s.nodes {
		name := cell(n.Name, 24)
		if i == s.cursor {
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
		b.WriteString(cursor(i == s.cursor) + "  " + name + "  " + cell(n.Protocol, 11) + "  " + cell(addr, 30) + "  " + cell(transportDesc(n), 16) + "  " + lat + "\n")
	}
	return b.String()
}

// ---------------------------------------------------------------- import links

type importScreen struct {
	ta textarea.Model
}

func newImportScreen() *importScreen {
	ta := textarea.New()
	ta.Placeholder = T("Paste share links here, one per line: vless:// vmess:// trojan:// ss:// socks://\nBase64-encoded subscription content also works",
		"在此粘贴分享链接，每行一个：vless:// vmess:// trojan:// ss:// socks://\n也可以粘贴 base64 编码的订阅内容")
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.ShowLineNumbers = false
	ta.Prompt = "| " // the default prompt is a box-drawing char with ambiguous width
	return &importScreen{ta: ta}
}

func (s *importScreen) Title() string { return T("Import nodes", "导入节点") }

func (s *importScreen) Help() string {
	return keys("ctrl+s", T("import", "导入"), "esc", T("cancel", "取消"))
}

func (s *importScreen) Init(a *App) tea.Cmd { return s.ta.Focus() }

func (s *importScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "esc":
			a.Pop()
			return nil
		case "ctrl+s":
			text := s.ta.Value()
			if strings.TrimSpace(text) == "" {
				a.Fail(errors.New(T("nothing to import", "没有可导入的内容")))
				return nil
			}
			var res *ctl.ImportResult
			err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
				res, err = c.ImportNodes(ctx, text)
				return err
			})
			if err != nil {
				a.Fail(err)
				if res != nil {
					a.Pop() // the links were read but none was usable
				}
				return nil
			}
			a.Pop()
			reportImport(a, len(res.Added), res.Errors)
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
	return "  " + section(T("Import nodes", "导入节点")) + "\n" + sDim.Render(T("  Paste, then press ctrl+s to import", "  粘贴后按 ctrl+s 导入")) + "\n\n" + indent(s.ta.View(), 2)
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func reportImport(a *App, added int, errs []string) {
	if len(errs) == 0 {
		a.Flash(fmt.Sprintf(T("imported %d node(s)", "已导入 %d 个节点"), added))
		return
	}
	a.Fail(fmt.Errorf(T("imported %d node(s), %d failed: %v", "导入 %d 个节点，%d 条失败：%v"), added, len(errs), errs[0]))
}

// ---------------------------------------------------------------- subscription

func subscriptionForm() *form {
	f := &form{title: T("Import subscription", "导入订阅"),
		note: T("Downloads nodes in v2rayN format (a base64 list of share links) from a subscription URL and adds them to the library.",
			"从订阅地址下载 v2rayN 格式（base64 分享链接列表）的节点并加入节点库。")}
	f.fields = []*field{
		textF("url", T("Subscription URL", "订阅地址"), "", T("A URL starting with http:// or https://", "以 http:// 或 https:// 开头的订阅链接")).placeholder("https://..."),
	}
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		u := f.str("url")
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return nil, errors.New(T("the URL must start with http:// or https://", "订阅地址需以 http:// 或 https:// 开头"))
		}
		a.Pop()
		c := a.ctl
		return a.Run(T("downloading subscription ..", "正在下载订阅 .."), func() (string, error) {
			ctx, cancel := ctxTimeout(time.Minute)
			defer cancel()
			body, err := xray.FetchSubscription(ctx, u)
			if err != nil {
				return "", err
			}
			res, err := c.ImportNodes(ctx, body)
			if err != nil || res == nil || len(res.Added) == 0 {
				if err != nil {
					return "", fmt.Errorf(T("no recognizable nodes in the subscription: %v", "订阅中没有可识别的节点：%v"), err)
				}
				return "", errors.New(T("no recognizable nodes in the subscription", "订阅中没有可识别的节点"))
			}
			msg := fmt.Sprintf(T("imported %d node(s) from the subscription", "已从订阅导入 %d 个节点"), len(res.Added))
			if len(res.Errors) > 0 {
				msg += fmt.Sprintf(T(" (%d unrecognized entries skipped)", "（%d 条无法识别已跳过）"), len(res.Errors))
			}
			return msg, nil
		}), nil
	}
	return f
}

// ---------------------------------------------------------------- node form

var (
	vmessSecurities = opts("auto", "aes-128-gcm", "chacha20-poly1305", "none", "zero")
	ssMethods       = opts("2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
		"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305")
)

func fingerprintOpts() []option {
	return []option{{"", T("(not set)", "（不设置）")}, {"chrome", "chrome"}, {"firefox", "firefox"}, {"safari", "safari"},
		{"edge", "edge"}, {"ios", "ios"}, {"android", "android"}, {"random", "random"}, {"randomized", "randomized"}}
}

func nodeForm(existing *config.Node) *form {
	n := existing
	isNew := n == nil
	if isNew {
		n = &config.Node{Protocol: "vless", Network: "tcp", Security: "tls", Port: 443} // the ID is assigned on save
	}
	in := func(v string, set ...string) bool {
		for _, x := range set {
			if v == x {
				return true
			}
		}
		return false
	}
	proto := func(ps ...string) func(f *form) bool {
		return func(f *form) bool { return in(f.choice("protocol"), ps...) }
	}
	streamy := proto("vless", "vmess", "trojan")
	netIs := func(ns ...string) func(f *form) bool {
		return func(f *form) bool { return streamy(f) && in(f.choice("network"), ns...) }
	}
	secIs := func(ss ...string) func(f *form) bool {
		return func(f *form) bool { return streamy(f) && in(f.choice("security"), ss...) }
	}
	vmessSec, ssMethod := n.Method, n.Method
	if n.Protocol != "vmess" {
		vmessSec = "auto"
	}
	if n.Protocol != "shadowsocks" {
		ssMethod = "2022-blake3-aes-128-gcm"
	}

	f := &form{title: T("Add node", "添加节点")}
	if !isNew {
		f.title = T("Edit node: ", "编辑节点：") + n.Name
	}
	f.fields = []*field{
		textF("name", T("Name", "名称"), n.Name, T("Display name of the node", "节点显示名称")),
		selectF("protocol", T("Protocol", "协议"), opts("vless", "vmess", "trojan", "shadowsocks", "socks", "http"), n.Protocol, T("Outbound protocol", "出站协议")),
		textF("address", T("Address", "地址"), n.Address, T("Server domain or IP", "服务器域名或 IP")),
		numF("port", T("Port", "端口"), n.Port, T("Server port", "服务器端口")),
		textF("uuid", "UUID", n.UUID, T("User ID", "用户 ID")).when(proto("vless", "vmess")),
		numF("alter_id", "alterId", n.AlterID, T("VMess alterId, usually 0 on current servers", "VMess alterId，新版服务端一般为 0")).when(proto("vmess")),
		selectF("vmess_sec", T("Encryption", "加密"), vmessSecurities, vmessSec, T("VMess encryption", "VMess 加密方式")).when(proto("vmess")),
		selectF("ss_method", T("Cipher", "加密方式"), ssMethods, ssMethod, T("Shadowsocks cipher", "Shadowsocks 加密方式")).when(proto("shadowsocks")),
		textF("username", T("Username", "用户名"), n.Username, T("Optional", "可选")).when(proto("socks", "http")),
		textF("password", T("Password", "密码"), n.Password, T("Trojan / Shadowsocks password, or SOCKS/HTTP auth password", "Trojan / Shadowsocks 密码，或 SOCKS/HTTP 认证密码")).
			when(proto("trojan", "shadowsocks", "socks", "http")),
		selectF("flow", "Flow", []option{{"", T("(none)", "（无）")}, {"xtls-rprx-vision", "xtls-rprx-vision"}}, n.Flow,
			T("VLESS flow control, used with TLS/REALITY", "VLESS 流控，配合 TLS/REALITY 使用")).when(proto("vless")),
		selectF("network", T("Transport", "传输方式"), opts("tcp", "ws", "grpc", "httpupgrade", "xhttp"), orStr(n.Network, "tcp"), T("Underlying transport", "底层传输协议")).when(streamy),
		textF("path", T("Path/service", "路径/服务名"), n.Path, T("Path for ws/httpupgrade/xhttp, or the gRPC serviceName", "ws/httpupgrade/xhttp 的路径，或 gRPC 的 serviceName")).
			when(netIs("ws", "grpc", "httpupgrade", "xhttp")),
		textF("host", "Host", n.Host, T("HTTP Host header (optional)", "HTTP Host 头（可选）")).when(netIs("ws", "httpupgrade", "xhttp")),
		selectF("security", T("Security", "安全层"), opts("none", "tls", "reality"), orStr(n.Security, "none"), T("Transport security layer", "传输安全层")).when(streamy),
		textF("sni", "SNI", n.SNI, T("Server name for TLS/REALITY", "TLS/REALITY 的服务器名称")).when(secIs("tls", "reality")),
		selectF("fp", T("uTLS fingerprint", "uTLS 指纹"), fingerprintOpts(), n.Fingerprint, T("TLS client fingerprint to present", "模拟的 TLS 客户端指纹")).when(secIs("tls", "reality")),
		textF("alpn", "ALPN", n.ALPN, T("Comma separated, e.g. h2,http/1.1 (optional)", "逗号分隔，如 h2,http/1.1（可选）")).when(secIs("tls")),
		toggleF("insecure", T("Skip cert check", "跳过证书验证"), n.AllowInsecure, T("Insecure; only for testing with self-signed certificates", "不安全，仅用于自签名证书测试")).when(secIs("tls")),
		textF("pbk", T("REALITY pubkey", "REALITY 公钥"), n.PublicKey, T("The server's REALITY public key (pbk)", "服务端 REALITY 公钥 (pbk)")).when(secIs("reality")),
		textF("sid", "ShortId", n.ShortID, T("REALITY shortId (sid)", "REALITY shortId (sid)")).when(secIs("reality")),
		textF("spx", "SpiderX", n.SpiderX, T("REALITY spiderX (optional)", "REALITY spiderX（可选）")).when(secIs("reality")),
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
			if in(out.Network, "ws", "httpupgrade", "xhttp") {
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
		var saved *config.Node
		if err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
			saved, err = c.SaveNode(ctx, out)
			return err
		}); err != nil {
			return nil, err
		}
		a.Pop()
		a.Flash(T("saved node ", "已保存节点 ") + saved.Name)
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
