package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

type statsMsg struct {
	id    string
	stats map[string]wg.PeerStatus
	err   error
}

func statsCmd(a *App, id string) tea.Cmd {
	if !a.running(id) || a.ctl == nil {
		return nil
	}
	c := a.ctl
	return func() tea.Msg {
		ctx, cancel := ctxTimeout(5 * time.Second)
		defer cancel()
		st, err := c.PeerStats(ctx, id)
		return statsMsg{id: id, stats: st, err: err}
	}
}

// forwardMsg carries the forwarding check of a running server (nil: does not
// apply, e.g. not Linux, or an older service).
type forwardMsg struct {
	id      string
	fc      *ctl.ForwardCheck
	refresh bool
}

// forwardAsk is how often the page asks for the (cached) forwarding check;
// the engine itself runs the check at most once a minute unless refreshed.
const forwardAsk = 60 * time.Second

func forwardCmd(a *App, id string, refresh bool) tea.Cmd {
	if !a.running(id) || a.ctl == nil {
		return nil
	}
	c := a.ctl
	return func() tea.Msg {
		ctx, cancel := ctxTimeout(30 * time.Second)
		defer cancel()
		fc, err := c.ForwardCheck(ctx, id, refresh)
		if err != nil {
			fc = nil // optional information: show nothing
		}
		return forwardMsg{id: id, fc: fc, refresh: refresh}
	}
}

// ---------------------------------------------------------------- server detail

type serverScreen struct {
	id     string
	cursor int
	stats  map[string]wg.PeerStatus
	notice string // e.g. "clients must fetch again" after an edit (until the page is left)

	fw      *ctl.ForwardCheck // last forwarding check (running server on Linux)
	fwAsked time.Time         // when it was last requested
	fwRun   bool              // the server was running at that request
}

func (s *serverScreen) Title() string { return T("Server", "服务端") }

func (s *serverScreen) Help() string {
	return keys("s", T("start/stop", "启动/停止"), "e", T("edit", "编辑"), "i", T("join info", "接入信息"),
		"t", T("new token", "重置令牌"), "up/down", T("select client", "选择客户端"), "x", T("remove client", "移除客户端"),
		"f", T("check forwarding", "检查转发"), "l", T("log", "日志"), "esc", T("back", "返回"))
}

func (s *serverScreen) Init(a *App) tea.Cmd {
	return tea.Batch(statsCmd(a, s.id), s.askForward(a, false))
}

// askForward requests the forwarding check (refresh: run it again now).
func (s *serverScreen) askForward(a *App, refresh bool) tea.Cmd {
	cmd := forwardCmd(a, s.id, refresh)
	if cmd != nil {
		s.fwAsked, s.fwRun = time.Now(), true
	}
	return cmd
}

func (s *serverScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	inst, ok := a.instance(s.id)
	if !ok {
		a.Pop()
		return nil
	}
	switch m := msg.(type) {
	case tickMsg:
		if !a.running(s.id) {
			s.stats, s.fw, s.fwRun = nil, nil, false
			return statsCmd(a, s.id)
		}
		if !s.fwRun || time.Since(s.fwAsked) >= forwardAsk {
			return tea.Batch(statsCmd(a, s.id), s.askForward(a, false))
		}
		return statsCmd(a, s.id)
	case statsMsg:
		if m.id == s.id {
			s.stats = m.stats
		}
	case forwardMsg:
		if m.id == s.id {
			s.fw = m.fc
			if m.refresh {
				if m.fc == nil {
					a.Flash(T("the forwarding check is only available for a running server on Linux",
						"转发检查仅适用于 Linux 上运行中的服务端"))
				} else {
					a.Flash(T("forwarding checked", "转发检查已完成"))
				}
			}
		}
	case tea.KeyMsg:
		peers := inst.Server.Peers
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "s":
			return toggleInstance(a, inst)
		case "f":
			if cmd := s.askForward(a, true); cmd != nil {
				a.Flash(T("checking forwarding ..", "正在检查转发 .."))
				return cmd
			}
			a.Flash(T("the forwarding check is only available for a running server on Linux",
				"转发检查仅适用于 Linux 上运行中的服务端"))
		case "e":
			return a.Push(serverForm(a, inst))
		case "l":
			return a.Push(newLogViewer(a, s.id, inst.Name))
		case "i":
			id := s.id
			return a.Push(newTextViewer(func() string { return T("Join info: ", "接入信息：") + inst.Name }, func() string {
				cur, ok := a.instance(id)
				if !ok {
					return ""
				}
				return accessInfo(cur)
			}))
		case "up", "k":
			if s.cursor > 0 {
				s.cursor--
			}
		case "down", "j":
			if s.cursor < len(peers)-1 {
				s.cursor++
			}
		case "t":
			a.Confirm(func() string {
				return T("Generate a new access token?\nAlready registered clients keep working; new clients must use the new token.",
					"重新生成接入令牌？\n已注册的客户端不受影响，新客户端需使用新令牌。")
			}, func() tea.Cmd {
				var tok string
				err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
					tok, err = c.RegenerateToken(ctx, s.id)
					return err
				})
				if err != nil {
					a.Fail(err)
				} else {
					a.Flash(T("new token: ", "新令牌: ") + tok)
				}
				return nil
			})
		case "x", "delete":
			if s.cursor < len(peers) {
				p := peers[s.cursor]
				a.Confirm(func() string {
					return fmt.Sprintf(T("Remove client %q (%s)?\nIt will no longer be able to connect until it fetches a config again.",
						"移除客户端「%s」(%s)？\n它将无法再连接，需重新获取配置才能再次加入。"), p.Name, p.IP)
				}, func() tea.Cmd {
					c, id := a.ctl, s.id
					return a.Run(T("removing client ..", "正在移除客户端 .."), func() (string, error) {
						ctx, cancel := ctxTimeout(30 * time.Second)
						defer cancel()
						_, err := c.RemovePeer(ctx, id, p.PublicKey)
						return T("removed client ", "已移除客户端 ") + p.Name, err
					})
				})
			}
		}
	}
	return nil
}

func xrayServerDesc(sc *config.ServerConfig) string {
	if !sc.XrayEnabled {
		return sDim.Render(T("disabled (clients can only connect directly)", "未启用（客户端只能直连）"))
	}
	if sc.XrayInbound != nil {
		return fmt.Sprintf("%d/tcp  %s", sc.XrayPort, inboundDesc(sc.XrayInbound))
	}
	if sc.XraySecurity == "reality" {
		return fmt.Sprintf(T("%d/tcp  VLESS + REALITY  SNI=%s  target=%s", "%d/tcp  VLESS + REALITY  SNI=%s  目标=%s"), sc.XrayPort, sc.RealitySNI, sc.RealityDest)
	}
	return fmt.Sprintf(T("%d/tcp  VLESS (no security layer)", "%d/tcp  VLESS（无加密层）"), sc.XrayPort)
}

// xrayInboundSource tells where a server's Xray inbound comes from.
func xrayInboundSource(sc *config.ServerConfig) string {
	if sc.XrayInbound == nil {
		return T("automatic VLESS + REALITY (default)", "自动 VLESS + REALITY（默认）")
	}
	from := sc.XrayInboundFrom
	if from == "" {
		from = "-"
	}
	return fmt.Sprintf(T("copied from %q (a copy: later edits of the library entry do not apply here)",
		"复制自「%s」（副本：之后修改库条目不影响此处）"), from)
}

func (s *serverScreen) View(a *App) string {
	inst, ok := a.instance(s.id)
	if !ok {
		return "  " + T("instance not found", "实例不存在")
	}
	sc := inst.Server
	srvIP := ""
	if p, err := core.ValidateSubnet(sc.Subnet); err == nil {
		srvIP = p.Addr().Next().String()
	}
	var b strings.Builder
	b.WriteString("  " + section(T("Server: ", "服务端：")+inst.Name) + "\n")
	if s.notice != "" {
		for _, l := range strings.Split(wrap(s.notice, a.w-4), "\n") {
			b.WriteString("  " + sWarn.Render(l) + "\n")
		}
	}
	rows := [][2]string{
		{T("Status", "状态"), statusText(a, s.id)},
		{T("Interface", "接口"), inst.Interface},
		{T("Service port", "服务端口"), fmt.Sprintf(T("%d/tcp  HTTPS (authentication + config distribution)", "%d/tcp  HTTPS（鉴权 + 配置下发）"), sc.APIPort)},
		{"WireGuard", fmt.Sprintf(T("%d/udp  subnet %s  server address %s  MTU %d", "%d/udp  网段 %s  服务端地址 %s  MTU %d"), sc.WGPort, sc.Subnet, srvIP, sc.MTU)},
		{"Xray", xrayServerDesc(sc)},
	}
	if sc.XrayEnabled {
		rows = append(rows, [2]string{T("Xray inbound", "Xray 入站"), xrayInboundSource(sc)})
	}
	rows = append(rows,
		[2]string{T("Access token", "接入令牌"), sAccent.Render(sc.Token)},
		[2]string{T("Cert fingerprint", "证书指纹"), sc.Fingerprint},
		[2]string{T("WG public key", "WG 公钥"), sc.PublicKey},
		[2]string{T("Auto-start", "自动启动"), yesNo(inst.AutoStart)},
	)
	fw := s.fw
	if fw != nil && !a.running(s.id) {
		fw = nil
	}
	if fw != nil {
		v := sOK.Render(fmt.Sprintf(T("ok (checked %s)", "正常 (检查于 %s)"), fw.CheckedAt.Local().Format("15:04:05")))
		if n := len(fw.Findings); n > 0 {
			v = sWarn.Render(fmt.Sprintf(T("%d problem(s), see below (f: check again)", "%d 个问题, 见下文 (f: 重新检查)"), n))
		}
		rows = append(rows, [2]string{T("Forwarding", "转发检查"), v})
	}
	b.WriteString(kvBlock(rows))
	if fw != nil {
		for _, f := range fw.Findings {
			b.WriteString("\n")
			for i, l := range strings.Split(wrap(f.Text, a.w-8), "\n") {
				prefix := "     "
				if i == 0 {
					prefix = "   ! "
				}
				b.WriteString("\n" + prefix + sWarn.Render(l))
			}
		}
	}
	b.WriteString("\n\n  " + section(fmt.Sprintf(T("Clients (%d)", "客户端 (%d)"), len(sc.Peers))) + "\n")
	if len(sc.Peers) == 0 {
		b.WriteString(sDim.Render(T("     No clients yet. Press i for the join info, then create a client instance on the other machine.",
			"     暂无客户端。按 i 查看接入信息，在另一台机器上新建客户端实例并填写。")))
		return b.String()
	}
	b.WriteString(sDim.Render("     "+cell(T("Name", "名称"), 22)+"  "+cell(T("VPN address", "VPN 地址"), 15)+"  "+
		cell(T("Handshake", "最近握手"), 12)+"  "+cell(T("Rx / Tx", "接收 / 发送"), 22)+"  "+T("Endpoint", "端点")) + "\n")
	if s.cursor >= len(sc.Peers) {
		s.cursor = len(sc.Peers) - 1
	}
	for i, p := range sc.Peers {
		name := cell(p.Name, 22)
		if i == s.cursor {
			name = sSel.Render(name)
		}
		hs, traffic, ep := cell("-", 12), "-", sDim.Render(T("last registered from ", "上次注册自 ")+p.RemoteAddr)
		if st, ok := s.stats[p.PublicKey]; ok {
			hs = cell(ago(st.LatestHandshake), 12)
			if !st.LatestHandshake.IsZero() && time.Since(st.LatestHandshake) < 3*time.Minute {
				hs = sOK.Render(hs)
			}
			traffic = humanBytes(st.RxBytes) + " / " + humanBytes(st.TxBytes)
			if st.Endpoint != "" {
				ep = st.Endpoint
			}
		}
		b.WriteString(cursor(i == s.cursor) + "  " + name + "  " + cell(p.IP, 15) + "  " + hs + "  " + cell(traffic, 22) + "  " + ep + "\n")
	}
	return b.String()
}

func accessInfo(inst *config.Instance) string {
	sc := inst.Server
	var b strings.Builder
	b.WriteString(T("On the client machine, run Advanced-WG, press c to create a client instance and enter:\n\n",
		"在客户端机器上运行 Advanced-WG，按 c 新建客户端实例，填写以下信息：\n\n"))
	fmt.Fprintf(&b, T("  Server address   this host's public IP or domain (local addresses: %s)\n",
		"  服务器地址   本机的公网 IP 或域名（本机地址：%s）\n"), strings.Join(core.LocalAddresses(), ", "))
	fmt.Fprintf(&b, T("  Service port     %d\n", "  服务端口     %d\n"), sc.APIPort)
	fmt.Fprintf(&b, T("  Access token     %s\n", "  接入令牌     %s\n"), sc.Token)
	fmt.Fprintf(&b, T("  Cert fingerprint %s\n", "  证书指纹     %s\n"), sc.Fingerprint)
	b.WriteString(T("                   (optional; if left empty the client trusts and pins it on first connect)\n\n",
		"               （可选；留空时客户端首次连接会自动信任并固定该指纹）\n\n"))
	join := ctl.Join{Token: sc.Token, Host: "HOST", Port: sc.APIPort, Fingerprint: sc.Fingerprint}
	b.WriteString(T("Or paste this join URL into the client's \"Server address\" field (replace HOST with this host's public IP or domain):\n\n",
		"或将以下接入串粘贴到客户端的「服务器地址」一栏（把 HOST 换成本机的公网 IP 或域名）：\n\n"))
	b.WriteString("  " + join.String() + "\n\n")
	b.WriteString(T("Open these ports in the firewall / security group:\n\n", "防火墙 / 安全组需要放行：\n\n"))
	fmt.Fprintf(&b, T("  TCP %d   config service\n", "  TCP %d   配置下发服务\n"), sc.APIPort)
	fmt.Fprintf(&b, T("  UDP %d   WireGuard (direct mode)\n", "  UDP %d   WireGuard（直连方式）\n"), sc.WGPort)
	if sc.XrayEnabled {
		fmt.Fprintf(&b, T("  TCP %d   Xray (Xray mode)\n", "  TCP %d   Xray（Xray 代理方式）\n"), sc.XrayPort)
	}
	b.WriteString(T("\nNotes:\n", "\n说明：\n"))
	b.WriteString(T("  - Clients only upload their WireGuard public key; private keys never leave the client.\n",
		"  - 客户端只上传自己的 WireGuard 公钥，私钥不会离开客户端机器。\n"))
	b.WriteString(T("  - The server assigns each client a VPN address and a preshared key (PSK).\n",
		"  - 服务端自动为每个客户端分配 VPN 地址并生成预共享密钥 (PSK)。\n"))
	b.WriteString(T("  - On networks where UDP is throttled (QoS) or unreliable, clients can use the Xray mode:\n"+
		"    WireGuard UDP goes into a local dokodemo-door, is carried over an encrypted Xray TCP tunnel\n"+
		"    (VLESS + REALITY by default; optionally through relay nodes) to this host's Xray, then to the local WireGuard port.\n",
		"  - 在 UDP 被限速 (QoS) 或不稳定的网络中，客户端可选择「Xray 代理」方式：WireGuard 的 UDP 流量\n"+
			"    进入本地 dokodemo-door，经加密的 Xray TCP 隧道（默认 VLESS + REALITY；可经中转节点）到达本机 Xray，\n"+
			"    再转发到本机 WireGuard 端口。\n"))
	if sc.XrayEnabled && sc.XrayInbound == nil && sc.XraySecurity == "none" {
		b.WriteString("  - " + core.PlainVLESSWarning() + "\n")
	}
	if sc.XrayEnabled && sc.XrayInbound != nil {
		s := sc.XrayInbound
		fmt.Fprintf(&b, T("  - Xray inbound: %s (copied from %s).\n", "  - Xray 入站：%s（复制自 %s）。\n"), xray.InboundSummary(s), orStr(sc.XrayInboundFrom, "-"))
		if c := connectDesc(s.ConnectAddress, s.ConnectPort); c != "" {
			fmt.Fprintf(&b, T("  - Clients dial %s instead of the server address (e.g. a CDN, which must forward to TCP %d on this host).\n",
				"  - 客户端改为连接 %s（例如 CDN，它须转发到本机 TCP %d）。\n"), c, sc.XrayPort)
		}
		if core.PlaintextInbound(s) {
			b.WriteString("  - " + core.PlaintextInboundWarning() + "\n")
		}
	}
	if sc.XrayEnabled && len(sc.Peers) > 0 {
		b.WriteString(T("  - After changing the Xray inbound or port, every client must fetch its config again (f on its client page).\n",
			"  - 修改 Xray 入站或端口后，每个客户端都必须重新获取配置（在其客户端页面按 f）。\n"))
	}
	return b.String()
}

// ---------------------------------------------------------------- server form

// Defaults of a new server (the engine generates the keys on create).
const (
	defAPIPort     = 7600
	defWGPort      = 51820
	defSubnet      = "10.66.0.0/24"
	defMTU         = 1420
	defXrayPort    = 8443
	defRealityDest = "www.microsoft.com:443"
	defRealitySNI  = "www.microsoft.com"
)

func serverForm(a *App, existing *config.Instance) *form {
	isNew := existing == nil
	inst := existing
	if isNew {
		inst = &config.Instance{
			Name: uniqueName(a, "server"), Interface: nextInterface(a), Kind: config.KindServer,
			Server: &config.ServerConfig{
				APIPort: defAPIPort, WGPort: defWGPort, Subnet: defSubnet, MTU: defMTU,
				XrayEnabled: true, XrayPort: defXrayPort, XraySecurity: "reality",
				RealityDest: defRealityDest, RealitySNI: defRealitySNI,
			},
		}
	}
	sc := inst.Server
	xrayOn := func(f *form) bool { return f.flag("xray") }
	auto := func(f *form) bool { return f.flag("xray") && f.choice("inbound") == inboundAuto }
	reality := func(f *form) bool { return auto(f) && f.choice("xray_sec") == "reality" }
	inOpts, inCur := inboundOptions(a, sc)

	f := &form{title: T("New server", "新建服务端")}
	if !isNew {
		f.title = T("Edit server: ", "编辑服务端：") + inst.Name
		f.note = T("Changes are applied to the running instance automatically (without interrupting the tunnel where possible).",
			"修改会自动应用到运行中的实例（尽可能不中断隧道）。")
	} else {
		f.note = T("WireGuard keys, TLS certificate, REALITY keys and the access token are generated automatically when the server is created.",
			"创建时会自动生成 WireGuard 密钥、TLS 证书、REALITY 密钥与接入令牌。")
	}
	f.fields = []*field{
		textF("name", T("Name", "实例名称"), inst.Name, T("A name to identify this instance", "用于识别该实例的名称")),
		textF("iface", T("WG interface", "WG 接口名"), inst.Interface, T("WireGuard interface/tunnel name: letters, digits and _=+.-, at most 15 characters",
			"WireGuard 接口/隧道名称：字母数字及 _=+.-，最长 15 字符")),
		numF("api_port", T("Service port", "服务端口"), sc.APIPort, T("This program's authentication / config service port (TCP, HTTPS with a self-signed certificate + fingerprint pinning)",
			"本程序的鉴权/配置下发端口（TCP，HTTPS 自签名证书 + 指纹固定）")),
		numF("wg_port", T("WireGuard port", "WireGuard 端口"), sc.WGPort, T("WireGuard listen port (UDP)", "WireGuard 监听端口（UDP）")),
		textF("subnet", T("VPN subnet", "VPN 网段"), sc.Subnet, T("The server takes the first address; clients are assigned from the second one on, e.g. 10.66.0.0/24",
			"服务端使用网段内第一个地址，客户端从第二个地址开始自动分配，如 10.66.0.0/24")),
		numF("mtu", "MTU", sc.MTU, T("WireGuard interface MTU, default 1420", "WireGuard 接口 MTU，默认 1420")),
		toggleF("xray", T("Enable Xray", "启用 Xray"), sc.XrayEnabled, T("Lets clients carry WireGuard over an encrypted Xray (VLESS) TCP tunnel, for networks where UDP is throttled or unreliable",
			"开启后客户端可通过加密的 Xray (VLESS) TCP 隧道承载 WireGuard，适用于 UDP 被限速或不稳定的网络")),
		selectF("inbound", T("Xray inbound", "Xray 入站"), inOpts, inCur, T("Auto REALITY (VLESS + REALITY, generated keys, zero config) or a profile from \"Server inbounds\". Picking a profile copies it: later edits of the profile do not change this server. A profile with its own port sets the Xray port unless you change the port below",
			"自动 REALITY（VLESS + REALITY，自动生成密钥，无需配置），或「服务端入站」中的一项。选择即复制：之后修改该条目不会影响本服务端。条目自带端口时会设置 Xray 端口（除非你同时修改了下方端口）")).when(xrayOn),
		numF("xray_port", T("Xray port", "Xray 端口"), sc.XrayPort, T("Xray inbound port (TCP). 443 is recommended with REALITY",
			"Xray 入站监听端口（TCP）。使用 REALITY 时建议 443")).when(xrayOn),
		selectF("xray_sec", T("Xray security", "Xray 安全层"), []option{{"reality", T("REALITY (recommended)", "REALITY（推荐）")}, {"none", T("none (LAN/testing only)", "无（仅内网/测试）")}},
			sc.XraySecurity, T("REALITY provides TLS 1.3 encryption without needing a certificate", "REALITY 无需证书即可提供 TLS 1.3 加密")).when(auto).
			warning(func(f *form) string {
				if f.choice("xray_sec") == "none" {
					return core.PlainVLESSWarning()
				}
				return ""
			}),
		textF("reality_dest", T("REALITY target", "REALITY 目标"), sc.RealityDest, T("host:port of a site supporting TLS 1.3 + H2, used for the REALITY handshake, e.g. www.microsoft.com:443",
			"支持 TLS1.3 + H2 的站点 host:port，用于 REALITY 握手，如 www.microsoft.com:443")).when(reality),
		textF("reality_sni", "REALITY SNI", sc.RealitySNI, T("A domain from the target site's certificate, usually the same as the target host",
			"目标网站证书中包含的域名，通常与目标 host 相同")).when(reality),
		toggleF("autostart", T("Auto-start", "自动启动"), inst.AutoStart, T("Start this instance when the service starts (or when the TUI starts in embedded mode)",
			"服务启动时（或嵌入模式下 TUI 启动时）自动启动该实例")),
	}
	id := inst.ID
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		o := ctl.ServerOptions{
			Name:        ctl.Ptr(f.str("name")),
			Interface:   ctl.Ptr(f.str("iface")),
			APIPort:     ctl.Ptr(f.num("api_port")),
			WGPort:      ctl.Ptr(f.num("wg_port")),
			Subnet:      ctl.Ptr(f.str("subnet")),
			MTU:         ctl.Ptr(f.num("mtu")),
			XrayEnabled: ctl.Ptr(f.flag("xray")),
			AutoStart:   ctl.Ptr(f.flag("autostart")),
		}
		if f.flag("xray") {
			o.XrayPort = ctl.Ptr(f.num("xray_port"))
			switch pick := f.choice("inbound"); pick {
			case inboundKeep: // keep the current copy
			case inboundAuto:
				if sc.XrayInbound != nil {
					o.Inbound = ctl.Ptr(ctl.InboundAuto)
				}
				o.XraySecurity = ctl.Ptr(f.choice("xray_sec"))
				if f.choice("xray_sec") == "reality" {
					o.RealityDest = ctl.Ptr(f.str("reality_dest"))
					o.RealitySNI = ctl.Ptr(f.str("reality_sni"))
				}
			default: // copy a library entry (by ID)
				o.Inbound = ctl.Ptr(pick)
				for _, p := range a.snap.inbounds {
					if p.ID == pick && p.Port > 0 && f.num("xray_port") == sc.XrayPort {
						o.XrayPort = nil // the port field was not changed: the profile's port applies
					}
				}
			}
		}
		var v *ctl.InstanceView
		err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
			if isNew {
				v, err = c.CreateServer(ctx, o)
			} else {
				v, err = c.UpdateServer(ctx, id, o)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		name := v.Instance.Name
		if isNew {
			a.Flash(fmt.Sprintf(T("server instance %s created, press s to start it", "已创建服务端实例 %s，按 s 启动"), name))
			return a.Replace(&serverScreen{id: v.Instance.ID}), nil
		}
		a.Pop()
		msg := T("saved ", "已保存 ") + name
		after := v.Instance.Server
		if after != nil && len(after.Peers) > 0 && core.ClientParamsChanged(sc, after) {
			// clients do not notice changed Xray parameters on their own
			notice := core.RefetchNotice(name)
			a.Flash(notice)
			if s, ok := a.top().(*serverScreen); ok && s.id == id {
				s.notice = notice
			}
		} else {
			a.Flash(msg)
		}
		return applyResult(a, id, msg), nil
	}
	return f
}

// nextInterface is the first free "awgN" interface name.
func nextInterface(a *App) string {
	return core.NextInterface(&config.Data{Instances: a.instances()})
}

// uniqueName returns base, or base-2, base-3 .. if it is taken.
func uniqueName(a *App, base string) string {
	used := map[string]bool{}
	for _, in := range a.instances() {
		used[strings.ToLower(in.Name)] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; ; i++ {
		n := base + "-" + strconv.Itoa(i)
		if !used[n] {
			return n
		}
	}
}
