package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

// ---------------------------------------------------------------- client detail

type clientScreen struct {
	id    string
	stats map[string]wg.PeerStatus
	fetch bool // fetch the config right after being pushed
}

func (s *clientScreen) Title() string { return T("Client", "客户端") }

func (s *clientScreen) Help() string {
	return keys("s", T("connect/disconnect", "连接/断开"), "f", T("fetch config", "获取配置"),
		"m", T("switch mode", "切换连接方式"), "e", T("edit", "编辑"), "l", T("log", "日志"), "esc", T("back", "返回"))
}

func (s *clientScreen) Init(a *App) tea.Cmd {
	if s.fetch {
		s.fetch = false
		return fetchConfig(a, s.id, "")
	}
	return statsCmd(a, s.id)
}

// fetchConfig fetches the client's config in the background. A failure is
// also kept (fetchErrs) and shown in full on the client page: the status bar
// has room for one line only, and a relay-chain failure explains itself at
// length (which hop, how to test the nodes, how to clear the chain).
//
// Significant changes are not applied: the review page opens, and confirming
// there fetches again with accept = the digest of what was reviewed.
func fetchConfig(a *App, id, accept string) tea.Cmd {
	c := a.ctl
	return a.Do(T("authenticating with the server and fetching config ..", "正在连接服务端完成鉴权并获取配置 .."), func() opDoneMsg {
		ctx, cancel := ctxTimeout(time.Minute)
		defer cancel()
		res, err := c.FetchClientConfig(ctx, id, ctl.FetchOptions{Accept: accept})
		keep := func(a *App) tea.Cmd {
			if a.fetchErrs == nil {
				a.fetchErrs = map[string]string{}
			}
			if err != nil {
				a.fetchErrs[id] = err.Error()
			} else {
				delete(a.fetchErrs, id)
			}
			return nil
		}
		if err != nil {
			return opDoneMsg{err: err, after: keep}
		}
		if res.Pending {
			return opDoneMsg{after: func(a *App) tea.Cmd {
				keep(a)
				return a.Push(&reviewScreen{id: id, res: res, again: accept != ""})
			}}
		}
		return opDoneMsg{text: res.Message, after: keep}
	})
}

// fetchErrView renders the last failed fetch of a client, wrapped to the width.
func fetchErrView(a *App, id string) string {
	e := a.fetchErrs[id]
	if e == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n  " + section(T("Last fetch failed", "上次获取配置失败")) + "\n")
	for _, l := range strings.Split(wrap(e, a.w-6), "\n") {
		b.WriteString("\n    " + sErr.Render(l))
	}
	return b.String()
}

func (s *clientScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	inst, ok := a.instance(s.id)
	if !ok {
		a.Pop()
		return nil
	}
	switch m := msg.(type) {
	case tickMsg:
		if !a.running(s.id) {
			s.stats = nil
		}
		return statsCmd(a, s.id)
	case statsMsg:
		if m.id == s.id {
			s.stats = m.stats
		}
	case tea.KeyMsg:
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "s":
			return toggleInstance(a, inst)
		case "f":
			return fetchConfig(a, s.id, "")
		case "e":
			return a.Push(clientForm(a, inst))
		case "l":
			return a.Push(newLogViewer(a, s.id, inst.Name))
		case "m":
			newMode := config.ModeXray
			if inst.Client.Mode == config.ModeXray {
				newMode = config.ModeDirect
			}
			err := a.call(func(ctx context.Context, c ctl.Controller) error {
				_, err := c.UpdateClient(ctx, s.id, ctl.ClientOptions{Mode: ctl.Ptr(string(newMode))})
				return err
			})
			if err != nil {
				a.Fail(err)
				return nil
			}
			msg := fmt.Sprintf(T("connection mode: %s", "连接方式已切换为「%s」"), modeLabel(newMode))
			a.Flash(msg)
			return applyResult(a, s.id, msg)
		}
	}
	return nil
}

func modeLabel(m config.Mode) string {
	if m == config.ModeXray {
		return T("Xray tunnel", "Xray 代理")
	}
	return T("Direct", "直连")
}

func chainNames(a *App, ids []string) string {
	if len(ids) == 0 {
		return sDim.Render(T("(none - Xray connects to the server directly)", "（无，Xray 直接连接服务端）"))
	}
	var names []string
	for _, id := range ids {
		if n, ok := a.node(id); ok {
			names = append(names, n.Name)
		} else {
			names = append(names, sErr.Render(T("deleted node", "已删除节点")))
		}
	}
	return T("this host", "本机") + " " + arrow + " " + strings.Join(names, " "+arrow+" ") + " " + arrow + " " + T("server", "服务端")
}

func (s *clientScreen) View(a *App) string {
	inst, ok := a.instance(s.id)
	if !ok {
		return "  " + T("instance not found", "实例不存在")
	}
	cc := inst.Client
	fp := cc.Fingerprint
	if fp == "" {
		fp = sDim.Render(T("not pinned (trusted and pinned on first connect)", "未固定（首次连接时自动信任并记录）"))
	}
	rows := [][2]string{
		{T("Status", "状态"), statusText(a, s.id)},
		{T("Interface", "接口"), inst.Interface},
		{T("Server", "服务器"), fmt.Sprintf(T("%s  service port %d", "%s  服务端口 %d"), cc.ServerHost, cc.APIPort)},
		{T("Cert fingerprint", "证书指纹"), fp},
		{T("Connection mode", "连接方式"), modeLabel(cc.Mode)},
	}
	if cc.Mode == config.ModeXray {
		rows = append(rows,
			[2]string{T("Local forward", "本地转发"), fmt.Sprintf("127.0.0.1:%d/udp (dokodemo-door)", cc.LocalPort)},
			[2]string{T("Relay chain", "代理链"), chainNames(a, cc.Chain)})
	}
	rows = append(rows, [2]string{T("Public key", "本机公钥"), cc.PublicKey}, [2]string{T("Auto-start", "自动启动"), yesNo(inst.AutoStart)})

	var b strings.Builder
	b.WriteString("  " + section(T("Client: ", "客户端：")+inst.Name) + "\n")
	b.WriteString(kvBlock(rows))
	b.WriteString("\n\n  " + section(T("Config from server", "服务端下发的配置")) + "\n")
	rc := cc.Received
	if rc == nil {
		b.WriteString(sWarn.Render(T("     Not fetched yet. Press f to authenticate with the server and fetch the config.",
			"     尚未获取。按 f 连接服务端完成鉴权并获取配置。")))
		b.WriteString(fetchErrView(a, s.id))
		return b.String()
	}
	x := sDim.Render(T("disabled on the server (direct only)", "服务端未启用（只能直连）"))
	if rc.Xray != nil {
		x = receivedXrayDesc(rc.Xray)
	}
	b.WriteString(kvBlock([][2]string{
		{T("VPN address", "本机 VPN 地址"), sAccent.Render(rc.Address)},
		{T("Server address", "服务端地址"), rc.ServerIP + T(" (subnet ", "（网段 ") + rc.Subnet + T(")", "）")},
		{"WireGuard", fmt.Sprintf("%d/udp  MTU %d  Keepalive %ds", rc.WGPort, rc.MTU, rc.Keepalive)},
		{T("Server Xray", "服务端 Xray"), x},
		{T("Server key", "服务端公钥"), rc.ServerPublicKey},
		{T("Fetched at", "获取时间"), rc.FetchedAt.Format("2006-01-02 15:04:05")},
	}))
	b.WriteString(fetchErrView(a, s.id))
	if !a.running(s.id) {
		hint := T("Next: e to choose the connection mode and relay chain (relay nodes), then s to connect. Press f again whenever the server's Xray settings change.",
			"下一步：按 e 选择连接方式和代理链（中转节点），再按 s 连接。服务端的 Xray 设置变化后，请再按 f 重新获取。")
		b.WriteString("\n")
		for _, l := range strings.Split(wrap(hint, a.w-4), "\n") {
			b.WriteString("\n  " + sDim.Render(l))
		}
	}

	if a.running(s.id) {
		b.WriteString("\n\n  " + section(T("Connection", "连接状态")) + "\n")
		st, ok := s.stats[rc.ServerPublicKey]
		switch {
		case !ok:
			b.WriteString(sDim.Render(T("     reading ..", "     正在读取 ..")))
		case st.LatestHandshake.IsZero():
			b.WriteString(sWarn.Render(T("     No handshake yet: check that the server is running and its ports are open, or switch the mode (m)",
				"     尚未完成握手：检查服务端是否运行、端口是否放行，或尝试切换连接方式 (m)")))
		default:
			hs := ago(st.LatestHandshake)
			if time.Since(st.LatestHandshake) < 3*time.Minute {
				hs = sOK.Render("OK  " + hs)
			} else {
				hs = sWarn.Render(hs + T(" (over 3 minutes, connection may be down)", "（超过 3 分钟，连接可能中断）"))
			}
			b.WriteString(kvBlock([][2]string{
				{T("Handshake", "最近握手"), hs},
				{T("Rx / Tx", "接收 / 发送"), humanBytes(st.RxBytes) + " / " + humanBytes(st.TxBytes)},
				{"Endpoint", orDash(st.Endpoint)},
			}))
		}
	}
	return b.String()
}

// receivedXrayDesc describes the Xray parameters a client received. Params
// from servers before 0.4 have no protocol/transport (VLESS over raw TCP).
func receivedXrayDesc(p *config.XrayParams) string {
	proto, nw, sec := orStr(p.Protocol, "vless"), orStr(p.Network, "tcp"), orStr(p.Security, "none")
	if proto == "vless" && nw == "tcp" && sec != "tls" && p.ConnectAddress == "" && p.ConnectPort == 0 {
		x := fmt.Sprintf("%d/tcp  VLESS", p.Port)
		if sec == "reality" {
			x += " + REALITY  SNI=" + p.SNI
		}
		return x
	}
	x := fmt.Sprintf("%d/tcp  %s + %s + %s", p.Port, proto, nw, sec)
	if p.SNI != "" {
		x += "  SNI=" + p.SNI
	}
	if c := connectDesc(p.ConnectAddress, p.ConnectPort); c != "" {
		x += "  " + T("connect to ", "连接 ") + c
	}
	if p.PinnedCertSHA256 != "" {
		x += "  " + T("(pinned certificate)", "（固定证书）")
	}
	return x
}

// ---------------------------------------------------------------- client form

func nodeOptions(a *App) []option {
	var o []option
	for _, n := range a.snap.nodes {
		o = append(o, option{n.ID, fmt.Sprintf("%s  (%s %s:%d)", n.Name, n.Protocol, n.Address, n.Port)})
	}
	return o
}

func clientForm(a *App, existing *config.Instance) *form {
	isNew := existing == nil
	inst := existing
	if isNew {
		inst = &config.Instance{
			Name: uniqueName(a, "client"), Interface: nextInterface(a), Kind: config.KindClient,
			Client: &config.ClientConfig{APIPort: defAPIPort, Mode: config.ModeDirect, LocalPort: 51821},
		}
	}
	cc := inst.Client
	isXray := func(f *form) bool { return f.choice("mode") == string(config.ModeXray) }

	f := &form{title: T("New client", "新建客户端")}
	if isNew {
		f.note = T("After saving, the client immediately authenticates with the server using the access token and fetches its WireGuard / Xray config. A join URL (advwg://..) can be pasted into the server address field.",
			"保存后会立即连接服务端，用接入令牌完成鉴权并获取 WireGuard / Xray 配置。可将接入串（advwg://..）直接粘贴到服务器地址一栏。")
	} else {
		f.title = T("Edit client: ", "编辑客户端：") + inst.Name
		f.note = T("Changes are applied to the running connection automatically.", "修改会自动应用到运行中的连接。")
	}
	f.fields = []*field{
		textF("name", T("Name", "实例名称"), inst.Name, T("A name for this instance (also reported to the server as the client name)",
			"用于识别该实例的名称（也会作为客户端名称上报给服务端）")),
		textF("iface", T("WG interface", "WG 接口名"), inst.Interface, T("WireGuard interface/tunnel name: letters, digits and _=+.-, at most 15 characters",
			"WireGuard 接口/隧道名称：字母数字及 _=+.-，最长 15 字符")),
		textF("host", T("Server address", "服务器地址"), cc.ServerHost, T("The server's public IP or domain name, or a join URL advwg://TOKEN@HOST:PORT?fp=.. (fills port, token and fingerprint)",
			"服务端的公网 IP 或域名，或接入串 advwg://令牌@主机:端口?fp=..（自动填写端口、令牌和指纹）")).
			placeholder(T("e.g. 203.0.113.10 or vpn.example.com", "例如 203.0.113.10 或 vpn.example.com")),
		numF("api_port", T("Service port", "服务端口"), cc.APIPort, T("The server's Advanced-WG service port (default 7600)", "服务端 Advanced-WG 的服务端口（默认 7600）")),
		textF("token", T("Access token", "接入令牌"), cc.Token, T("The access token shown on the server's instance page", "服务端详情页显示的接入令牌（鉴权信息）")),
		textF("fp", T("Cert fingerprint", "证书指纹"), cc.Fingerprint, T("Optional: the server certificate's SHA-256 fingerprint. If empty, it is trusted and pinned on first connect",
			"可选：服务端证书 SHA-256 指纹。留空则首次连接时自动信任并固定")).
			placeholder(T("empty = trust on first connect", "留空 = 首次连接时信任")),
		selectF("mode", T("Connection mode", "连接方式"), []option{{string(config.ModeDirect), T("Direct", "直连")}, {string(config.ModeXray), T("Xray tunnel", "Xray 代理")}}, string(cc.Mode),
			T("Direct: WireGuard talks to the server's UDP port. Xray tunnel: WireGuard UDP is carried over the server's encrypted Xray TCP tunnel (optionally via relay nodes), for networks where UDP is throttled (QoS) or unreliable",
				"直连：WireGuard 直接连接服务端 UDP 端口；Xray 代理：WireGuard 的 UDP 经服务端提供的加密 Xray TCP 隧道（可经中转节点）传输，适合 UDP 被限速 (QoS) 或不稳定的网络")),
		numF("local_port", T("Local port", "本地转发端口"), cc.LocalPort, T("UDP port of the local dokodemo-door on 127.0.0.1; the WireGuard endpoint points to it",
			"dokodemo-door 在 127.0.0.1 上监听的 UDP 端口，WireGuard 的 Endpoint 将指向它")).when(isXray),
		multiF("chain", T("Relay chain", "代理链"), nodeOptions(a), cc.Chain, T("up/down to move, space to toggle; selection order forms the chain: this host -> [1] -> [2] -> ... -> server. Config fetching also goes through this chain",
			"上/下 移动，空格选择/取消；按选择顺序组成链：本机 -> [1] -> [2] -> ... -> 服务端。获取配置时也会经由该代理链")).when(isXray),
		toggleF("autostart", T("Auto-start", "自动启动"), inst.AutoStart, T("Connect automatically when the service starts (or when the TUI starts in embedded mode)",
			"服务启动时（或嵌入模式下 TUI 启动时）自动连接")),
	}
	id := inst.ID
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		host, port, token, fp := f.str("host"), f.num("api_port"), f.str("token"), f.str("fp")
		if strings.HasPrefix(strings.ToLower(host), ctl.JoinScheme+"://") {
			j, err := ctl.ParseJoin(host)
			if err != nil {
				return nil, err
			}
			host, port, token = j.Host, j.Port, j.Token
			if j.Fingerprint != "" {
				fp = j.Fingerprint
			}
		}
		host = strings.Trim(host, "[]")
		changedServer := !isNew && (host != cc.ServerHost || port != cc.APIPort)
		if changedServer && fp == cc.Fingerprint {
			fp = "" // different server: the old pin no longer applies
		}
		mode := f.choice("mode")
		o := ctl.ClientOptions{
			Name:        ctl.Ptr(f.str("name")),
			Interface:   ctl.Ptr(f.str("iface")),
			ServerHost:  ctl.Ptr(host),
			APIPort:     ctl.Ptr(port),
			Token:       ctl.Ptr(token),
			Fingerprint: ctl.Ptr(fp),
			Mode:        ctl.Ptr(mode),
			AutoStart:   ctl.Ptr(f.flag("autostart")),
		}
		if mode == string(config.ModeXray) {
			o.LocalPort = ctl.Ptr(f.num("local_port"))
			if isNew || f.get("chain").changed() {
				// an empty list clears the chain; an untouched chain is not
				// sent (a no-op save keeps it exactly as stored)
				o.Chain = ctl.Ptr(f.list("chain"))
			}
		}
		var v *ctl.InstanceView
		err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
			if isNew {
				v, err = c.CreateClient(ctx, o)
			} else {
				v, err = c.UpdateClient(ctx, id, o)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if isNew {
			return a.Replace(&clientScreen{id: v.Instance.ID, fetch: true}), nil
		}
		a.Pop()
		msg := T("saved ", "已保存 ") + v.Instance.Name
		if changedServer {
			msg += T("; server changed, press f to fetch the config again", "；服务器已更改，请按 f 重新获取配置")
		}
		a.Flash(msg)
		return applyResult(a, id, msg), nil
	}
	return f
}
