package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/xray"
)

// The server inbound library: Xray inbound profiles a server can copy. It is
// separate from the relay node library (nodes.go) and nothing converts one
// into the other.

// ---------------------------------------------------------------- inbound list

type inboundsScreen struct {
	cursor int
	list   []*config.InboundProfile
	notice string // warnings of the last save (shown until the next key)
}

func (s *inboundsScreen) Title() string { return T("Server inbounds", "服务端入站") }

func (s *inboundsScreen) Help() string {
	return keys("n", T("add", "添加"), "enter/e", T("edit", "编辑"), "v", T("details", "详情"),
		"d", T("delete", "删除"), "esc", T("back", "返回"))
}

func (s *inboundsScreen) refresh(a *App) {
	s.list = a.snap.inbounds
	if s.cursor >= len(s.list) {
		s.cursor = len(s.list) - 1
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
}

func (s *inboundsScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	s.refresh(a)
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	s.notice = ""
	var cur *config.InboundProfile
	if s.cursor < len(s.list) {
		cur = s.list[s.cursor]
	}
	switch km.String() {
	case "esc", "q", "left":
		a.Pop()
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.list)-1 {
			s.cursor++
		}
	case "n", "a":
		return a.Push(inboundForm(nil))
	case "enter", "e":
		if cur != nil {
			return a.Push(inboundForm(cur))
		}
	case "v":
		if cur != nil {
			p := cur
			return a.Push(newTextViewer(func() string { return T("Server inbound: ", "服务端入站：") + p.Name }, func() string {
				return inboundDetails(a, p)
			}))
		}
	case "d", "delete":
		if cur != nil {
			name, id := cur.Name, cur.ID
			users := inboundCopiedBy(a, name)
			a.Confirm(func() string {
				text := fmt.Sprintf(T("Delete server inbound %q?", "删除服务端入站「%s」？"), name)
				if len(users) > 0 {
					text += T("\n\nThese servers copied it and keep their copy unchanged:\n", "\n\n以下服务端复制过它，其副本保持不变：\n") + strings.Join(users, ", ")
				}
				return text
			}, func() tea.Cmd {
				if err := a.call(func(ctx context.Context, c ctl.Controller) error { return c.DeleteInbound(ctx, id) }); err != nil {
					a.Fail(err)
				} else {
					a.Flash(T("server inbound deleted", "已删除服务端入站"))
				}
				return nil
			})
		}
	}
	return nil
}

// inboundCopiedBy lists the servers whose inbound was copied from the library
// entry named name (informational: copies are not linked to the entry).
func inboundCopiedBy(a *App, name string) []string {
	var out []string
	for _, in := range a.instances() {
		if sc := in.Server; sc != nil && sc.XrayInbound != nil && strings.EqualFold(sc.XrayInboundFrom, name) {
			out = append(out, in.Name)
		}
	}
	return out
}

// connectDesc is the address (and port) clients dial instead of the server's, "" if none.
func connectDesc(addr string, port int) string {
	switch {
	case addr != "" && port > 0:
		if strings.Contains(addr, ":") {
			return "[" + addr + "]:" + strconv.Itoa(port)
		}
		return addr + ":" + strconv.Itoa(port)
	case addr != "":
		return addr
	case port > 0:
		return T("port ", "端口 ") + strconv.Itoa(port)
	}
	return ""
}

// maskSecret shows only the beginning of a secret.
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "****"
}

func inboundDetails(a *App, p *config.InboundProfile) string {
	s := &p.InboundSpec
	rows := [][2]string{
		{T("Name", "名称"), p.Name},
		{"ID", p.ID},
		{T("Protocol / transport / security", "协议 / 传输 / 安全层"), xray.InboundSummary(s)},
	}
	port := T("(keeps the server's Xray port)", "（沿用服务端的 Xray 端口）")
	if s.Port > 0 {
		port = strconv.Itoa(s.Port) + "/tcp"
	}
	rows = append(rows, [2]string{T("Port", "端口"), port})
	add := func(k, v string) {
		if v != "" {
			rows = append(rows, [2]string{k, v})
		}
	}
	add("UUID", maskSecret(s.UUID))
	switch s.Protocol {
	case "trojan":
		add(T("Password", "密码"), maskSecret(s.Password))
	case "shadowsocks":
		add(T("Method", "加密方式"), s.Method)
		add(T("Key", "密钥"), maskSecret(s.Password))
	}
	if s.Network == "grpc" {
		add(T("gRPC service", "gRPC 服务名"), s.Path)
	} else {
		add(T("Path", "路径"), s.Path)
	}
	add("Host", s.Host)
	add(T("Certificate file", "证书文件"), s.CertFile)
	add(T("Key file", "私钥文件"), s.KeyFile)
	add("ALPN", s.ALPN)
	if s.Security == "tls" {
		add(T("Pin certificate", "固定证书"), yesNo(s.PinCert))
	}
	add(T("REALITY target", "REALITY 目标"), s.RealityDest)
	add(T("REALITY server names", "REALITY 服务器名"), s.RealityServerNames)
	add(T("REALITY public key", "REALITY 公钥"), s.RealityPublicKey)
	add(T("REALITY private key", "REALITY 私钥"), maskSecret(s.RealityPrivateKey))
	add("REALITY shortId", maskSecret(s.RealityShortID))
	add("SNI", s.SNI)
	add(T("uTLS fingerprint", "uTLS 指纹"), s.Fingerprint)
	add(T("Clients connect to", "客户端连接地址"), connectDesc(s.ConnectAddress, s.ConnectPort))
	if users := inboundCopiedBy(a, p.Name); len(users) > 0 {
		add(T("Copied by servers", "已复制到的服务端"), strings.Join(users, ", "))
	}
	out := kvBlock(rows)
	out += "\n\n  " + T("Secrets are shortened here; edit the profile (e) to see them in full.",
		"此处只显示密钥的开头；编辑该条目 (e) 可查看完整内容。")
	out += "\n  " + T("Picking this profile in a server form copies it: later edits here do not change servers that already copied it.",
		"在服务端表单中选择此条目会复制它：之后在这里修改不会影响已复制它的服务端。")
	return out
}

func (s *inboundsScreen) View(a *App) string {
	s.refresh(a)
	var b strings.Builder
	b.WriteString("  " + section(fmt.Sprintf(T("Server inbounds (%d)", "服务端入站 (%d)"), len(s.list))) + "\n")
	intro := T("Xray inbound profiles for servers. Pick one in a server's form (Xray inbound) to copy it into that server; later edits here do not change servers that copied it. Servers without a pick keep the automatic VLESS + REALITY inbound. These are not relay nodes and cannot be turned into relay nodes.",
		"供服务端使用的 Xray 入站配置。在服务端表单的「Xray 入站」中选择一项即复制到该服务端；之后在这里修改不会影响已复制的服务端。未选择的服务端保持自动 VLESS + REALITY 入站。它们不是中转节点，也不能转换为中转节点。")
	for _, l := range strings.Split(wrap(intro, a.w-4), "\n") {
		b.WriteString("  " + sDim.Render(l) + "\n")
	}
	b.WriteString("\n")
	if len(s.list) == 0 {
		b.WriteString(sDim.Render(T("     The library is empty. Press n to add a profile.", "     入站库为空。按 n 添加。")) + "\n")
	} else {
		b.WriteString(sDim.Render("     "+cell(T("Name", "名称"), 20)+"  "+cell(T("Protocol", "协议"), 11)+"  "+cell(T("Transport", "传输/安全"), 18)+"  "+
			cell(T("Port", "端口"), 6)+"  "+cell(T("Clients connect to", "客户端连接"), 26)+"  "+T("Copied by", "已复制到")) + "\n")
		for i, p := range s.list {
			name := cell(p.Name, 20)
			if i == s.cursor {
				name = sSel.Render(name)
			}
			port := "-"
			if p.Port > 0 {
				port = strconv.Itoa(p.Port)
			}
			b.WriteString(cursor(i == s.cursor) + "  " + name + "  " + cell(p.Protocol, 11) + "  " + cell(p.Network+"/"+p.Security, 18) + "  " +
				cell(port, 6) + "  " + cell(orStr(connectDesc(p.ConnectAddress, p.ConnectPort), "-"), 26) + "  " +
				sDim.Render(strings.Join(inboundCopiedBy(a, p.Name), ", ")) + "\n")
		}
	}
	if s.notice != "" {
		b.WriteString("\n")
		for _, l := range strings.Split(wrap(s.notice, a.w-4), "\n") {
			b.WriteString("  " + sWarn.Render(l) + "\n")
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- inbound form

func securityLabel(proto, sec string) string {
	switch sec {
	case "reality":
		return T("REALITY (recommended)", "REALITY（推荐）")
	case "tls":
		return "TLS"
	case "none":
		if proto == "vless" || proto == "trojan" {
			return T("none (LAN/testing only)", "无（仅内网/测试）")
		}
		return T("none (the protocol encrypts)", "无（协议自带加密）")
	}
	return sec
}

func transportLabel(n string) string {
	if n == "tcp" {
		return "tcp (raw)"
	}
	return n
}

// inboundForm adds (existing == nil) or edits a server inbound library entry.
// Only the fields of the chosen protocol, security layer and transport are
// shown; the allowed combinations come from the xray package.
func inboundForm(existing *config.InboundProfile) *form {
	p := existing
	isNew := p == nil
	if isNew {
		p = &config.InboundProfile{InboundSpec: config.InboundSpec{Protocol: xray.InboundProtocols[0]}}
	}
	in := func(v string, set ...string) bool { return slices.Contains(set, v) }
	protoIs := func(ps ...string) func(f *form) bool {
		return func(f *form) bool { return in(f.choice("protocol"), ps...) }
	}
	secKey := func(proto string) string { return "sec_" + proto }
	netKey := func(list []string) string { return "net_" + strings.Join(list, "_") }
	curSec := func(f *form) string {
		proto := f.choice("protocol")
		secs := xray.InboundSecurities(proto)
		if len(secs) == 1 {
			return secs[0]
		}
		return f.choice(secKey(proto))
	}
	curNet := func(f *form) string {
		nets := xray.InboundTransports(f.choice("protocol"), curSec(f))
		if len(nets) == 1 {
			return nets[0]
		}
		return f.choice(netKey(nets))
	}
	secIs := func(ss ...string) func(f *form) bool {
		return func(f *form) bool { return in(curSec(f), ss...) }
	}
	netIs := func(ns ...string) func(f *form) bool {
		return func(f *form) bool { return in(curNet(f), ns...) }
	}
	ifProto := func(proto, v string) string {
		if p.Protocol == proto {
			return v
		}
		return ""
	}

	f := &form{title: T("Add server inbound", "添加服务端入站"),
		note: T("Empty credentials, keys and paths are generated on save. Servers copy a profile when you pick it in their form; editing it here later does not change them.",
			"凭据、密钥和路径留空时会在保存时自动生成。服务端在其表单中选择时复制此配置；之后在这里修改不会影响它们。")}
	if !isNew {
		f.title = T("Edit server inbound: ", "编辑服务端入站：") + p.Name
	}
	protoOpts := opts(xray.InboundProtocols...)
	for i, o := range protoOpts {
		if o.Value == "shadowsocks" {
			protoOpts[i].Label = "shadowsocks 2022"
		}
	}
	f.fields = []*field{
		textF("name", T("Name", "名称"), p.Name, T("A unique name; \"auto\" is reserved for the automatic REALITY inbound", "唯一名称；\"auto\" 为保留名称（表示自动 REALITY 入站）")),
		selectF("protocol", T("Protocol", "协议"), protoOpts, p.Protocol, T("Inbound protocol. WireGuard UDP always travels inside its TCP stream",
			"入站协议。WireGuard 的 UDP 始终在其 TCP 流内传输")),
		numF("port", T("Port", "端口"), p.Port, T("Xray port (TCP) set on a server that copies this profile; empty = keep the server's Xray port",
			"复制此配置的服务端将使用的 Xray 端口（TCP）；留空 = 沿用服务端的 Xray 端口")),
		textF("uuid", "UUID", ifProto("vless", p.UUID)+ifProto("vmess", p.UUID), T("User ID; empty = generate one", "用户 ID；留空自动生成")).when(protoIs("vless", "vmess")),
		textF("password", T("Password", "密码"), ifProto("trojan", p.Password), T("Trojan password; empty = generate one", "Trojan 密码；留空自动生成")).when(protoIs("trojan")),
		selectF("method", T("Cipher", "加密方式"), opts(xray.SS2022Methods...), orStr(p.Method, xray.SS2022Methods[0]),
			T("Shadowsocks 2022 method", "Shadowsocks 2022 加密方式")).when(protoIs("shadowsocks")),
		textF("ss_key", T("Key", "密钥"), ifProto("shadowsocks", p.Password), T("Base64 key of the method's length (16 bytes for aes-128, 32 otherwise); empty = generate one. Clients carry UDP over TCP (mux/XUDP)",
			"base64 编码、长度与加密方式匹配的密钥（aes-128 为 16 字节，其余 32 字节）；留空自动生成。客户端经 TCP 承载 UDP（mux/XUDP）")).when(protoIs("shadowsocks")),
	}
	// One security select per protocol (each offers that protocol's layers).
	for _, proto := range xray.InboundProtocols {
		secs := xray.InboundSecurities(proto)
		if len(secs) < 2 {
			continue
		}
		var o []option
		for _, s := range secs {
			o = append(o, option{s, securityLabel(proto, s)})
		}
		cur := secs[0]
		if p.Protocol == proto && in(p.Security, secs...) {
			cur = p.Security
		}
		f.fields = append(f.fields, selectF(secKey(proto), T("Security", "安全层"), o, cur,
			T("REALITY needs no certificate; TLS needs a certificate and key file on the server", "REALITY 无需证书；TLS 需要服务器上的证书和私钥文件")).
			when(protoIs(proto)).
			warning(func(f *form) string {
				if core.PlaintextInbound(&config.InboundSpec{Protocol: f.choice("protocol"), Security: curSec(f)}) {
					return core.PlaintextInboundWarning()
				}
				return ""
			}))
	}
	// One transport select per distinct list of allowed transports.
	var lists [][]string
	for _, proto := range xray.InboundProtocols {
		for _, sec := range xray.InboundSecurities(proto) {
			nets := xray.InboundTransports(proto, sec)
			if len(nets) > 1 && !slices.ContainsFunc(lists, func(l []string) bool { return slices.Equal(l, nets) }) {
				lists = append(lists, nets)
			}
		}
	}
	for _, nets := range lists {
		var o []option
		for _, n := range nets {
			o = append(o, option{n, transportLabel(n)})
		}
		cur := nets[0]
		if slices.Equal(xray.InboundTransports(p.Protocol, p.Security), nets) && in(p.Network, nets...) {
			cur = p.Network
		}
		f.fields = append(f.fields, selectF(netKey(nets), T("Transport", "传输方式"), o, cur,
			T("TCP-based transports only (no kcp/quic, xhttp never uses h3). ws, httpupgrade and xhttp can sit behind a CDN",
				"只提供基于 TCP 的传输（无 kcp/quic，xhttp 不使用 h3）。ws、httpupgrade、xhttp 可放在 CDN 后面")).
			when(func(f *form) bool {
				return slices.Equal(xray.InboundTransports(f.choice("protocol"), curSec(f)), nets)
			}))
	}
	alpnOpts := []option{{"", T("(default)", "（默认）")}, {"h2,http/1.1", "h2,http/1.1"}, {"h2", "h2"}, {"http/1.1", "http/1.1"}}
	fpOpts := []option{{"", T("(default: chrome)", "（默认：chrome）")}}
	fpOpts = append(fpOpts, opts(xray.Fingerprints...)...)
	f.fields = append(f.fields,
		textF("path", T("Path / service", "路径/服务名"), p.Path, T("Path for ws/httpupgrade/xhttp, or the gRPC service name; empty = random",
			"ws/httpupgrade/xhttp 的路径，或 gRPC 服务名；留空随机生成")).when(netIs("ws", "httpupgrade", "xhttp", "grpc")),
		textF("host", "Host", p.Host, T("HTTP Host header (optional); behind a CDN use the CDN domain",
			"HTTP Host 头（可选）；放在 CDN 后面时填 CDN 域名")).when(netIs("ws", "httpupgrade", "xhttp")),
		textF("cert_file", T("Certificate file", "证书文件"), p.CertFile, T("Path of the PEM certificate (full chain) on the server. Xray reads it at start: after renewing it, restart the instance",
			"服务器上 PEM 证书（完整证书链）的路径。Xray 启动时读取：续期后请重启实例")).when(secIs("tls")),
		textF("key_file", T("Key file", "私钥文件"), p.KeyFile, T("Path of the PEM private key on the server", "服务器上 PEM 私钥的路径")).when(secIs("tls")),
		selectF("alpn", "ALPN", alpnOpts, p.ALPN, T("TLS ALPN; h3 is never offered because WireGuard must travel over TCP",
			"TLS ALPN；不提供 h3，因为 WireGuard 必须经 TCP 传输")).when(secIs("tls")),
		toggleF("pin_cert", T("Pin certificate", "固定证书"), p.PinCert, T("Clients pin the certificate's SHA-256 (for self-signed certificates). Clients must fetch again after the certificate changes; not usable behind a CDN",
			"客户端固定证书的 SHA-256（用于自签名证书）。证书变更后客户端必须重新获取配置；不能用于 CDN 后面")).when(secIs("tls")),
		textF("reality_dest", T("REALITY target", "REALITY 目标"), p.RealityDest, T("host:port of a site supporting TLS 1.3 + H2; empty = www.microsoft.com:443",
			"支持 TLS1.3 + H2 的站点 host:port；留空 = www.microsoft.com:443")).when(secIs("reality")),
		textF("reality_names", T("REALITY names", "REALITY 服务器名"), p.RealityServerNames, T("Comma-separated domains from the target's certificate; empty = the target host",
			"目标网站证书中的域名，逗号分隔；留空 = 目标 host")).when(secIs("reality")),
		textF("reality_sid", "REALITY shortId", p.RealityShortID, T("Hex, even length, at most 16 characters; empty = generate one",
			"十六进制、偶数长度、最多 16 位；留空自动生成")).when(secIs("reality")),
		textF("reality_key", T("REALITY private key", "REALITY 私钥"), p.RealityPrivateKey, T("x25519 private key; empty = generate a new key pair (clients must fetch again)",
			"x25519 私钥；留空则生成新密钥对（客户端须重新获取配置）")).when(secIs("reality")),
		textF("sni", "SNI", p.SNI, T("Server name clients send. TLS: empty = Host, else the address they dial. REALITY: one of the server names, empty = the first",
			"客户端发送的服务器名。TLS：留空 = Host，否则为所连地址。REALITY：须为服务器名之一，留空 = 第一个")).when(secIs("tls", "reality")),
		selectF("fp", T("uTLS fingerprint", "uTLS 指纹"), fpOpts, p.Fingerprint, T("TLS client fingerprint clients present", "客户端模拟的 TLS 指纹")).when(secIs("tls", "reality")),
		textF("connect_address", T("Connect address", "连接地址"), p.ConnectAddress, T("Address clients dial instead of the server's, e.g. a CDN domain (optional, no port)",
			"客户端改为连接的地址，例如 CDN 域名（可选，不带端口）")),
		numF("connect_port", T("Connect port", "连接端口"), p.ConnectPort, T("Port clients dial, e.g. 443 at the CDN; empty = the server's Xray port",
			"客户端连接的端口，例如 CDN 的 443；留空 = 服务端的 Xray 端口")),
	)

	oldName := p.Name
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		port, err := f.intIn("port", 0, 65535)
		if err != nil {
			return nil, err
		}
		cport, err := f.intIn("connect_port", 0, 65535)
		if err != nil {
			return nil, err
		}
		// Built from the shown fields only, on purpose: stored entries are
		// normalized (xray.NormalizeInbound clears every field that does not
		// apply to the protocol / transport / security layer, and derives the
		// REALITY public key from the private key), so a hidden field never
		// holds data. Empty credentials, keys and paths are generated on save
		// (documented in the field help).
		out := &config.InboundProfile{ID: p.ID, Name: f.str("name")}
		s := &out.InboundSpec
		s.Protocol, s.Port, s.Security, s.Network = f.choice("protocol"), port, curSec(f), curNet(f)
		switch s.Protocol {
		case "vless", "vmess":
			s.UUID = f.str("uuid")
		case "trojan":
			// verbatim while unchanged: Trojan passwords are not trimmed by the
			// engine (network.yaml / CLI may store one with spaces)
			s.Password = f.keep("password", p.Password, p.Protocol == "trojan")
		case "shadowsocks":
			s.Method, s.Password = f.choice("method"), f.str("ss_key")
			if p.Protocol == "shadowsocks" && p.Method != s.Method && s.Password == p.Password {
				s.Password = "" // the old key has the old method's length: generate a new one
			}
		}
		if s.Network != "tcp" {
			s.Path = f.str("path")
		}
		if in(s.Network, "ws", "httpupgrade", "xhttp") {
			s.Host = f.str("host")
		}
		switch s.Security {
		case "tls":
			s.CertFile, s.KeyFile, s.ALPN, s.PinCert = f.str("cert_file"), f.str("key_file"), f.choice("alpn"), f.flag("pin_cert")
		case "reality":
			s.RealityDest, s.RealityServerNames = f.str("reality_dest"), f.str("reality_names")
			s.RealityShortID, s.RealityPrivateKey = f.str("reality_sid"), f.str("reality_key")
		}
		if s.Security != "none" {
			s.SNI, s.Fingerprint = f.str("sni"), f.choice("fp")
		}
		s.ConnectAddress, s.ConnectPort = f.str("connect_address"), cport

		var res *ctl.InboundResult
		if err := a.call(func(ctx context.Context, c ctl.Controller) (err error) {
			res, err = c.SaveInbound(ctx, out)
			return err
		}); err != nil {
			return nil, err
		}
		var notes []string
		for _, w := range res.Warnings {
			notes = append(notes, T("Warning: ", "注意：")+w)
		}
		if !isNew {
			if users := inboundCopiedBy(a, oldName); len(users) > 0 {
				notes = append(notes, fmt.Sprintf(T("Servers that copied the earlier version keep it (%s): pick the profile again in their form to copy this version.",
					"复制过旧版本的服务端保持不变（%s）：在其表单中重新选择此条目即可复制新版本。"), strings.Join(users, ", ")))
			}
		}
		a.Pop()
		msg := T("saved server inbound ", "已保存服务端入站 ") + res.Inbound.Name
		if len(res.Warnings) > 0 {
			msg += "; " + T("warning: ", "注意：") + res.Warnings[0]
		}
		a.Flash(msg)
		if ls, ok := a.top().(*inboundsScreen); ok {
			ls.notice = strings.Join(notes, "\n")
		}
		return nil, nil
	}
	return f
}

// ---------------------------------------------------------------- server form helpers

// Special values of the server form's "Xray inbound" select (library
// entries use their IDs).
const (
	inboundKeep = "@keep" // keep the server's current copy
	inboundAuto = "@auto" // automatic VLESS + REALITY
)

// inboundOptions are the choices of the server form's "Xray inbound" select:
// the current copy (if any), auto REALITY, then the library entries.
func inboundOptions(a *App, sc *config.ServerConfig) (o []option, cur string) {
	cur = inboundAuto
	if sc.XrayInbound != nil {
		from := sc.XrayInboundFrom
		if from == "" {
			from = "-"
		}
		o = append(o, option{inboundKeep, fmt.Sprintf(T("keep current copy (%s, copied from %s)", "保留当前副本（%s，复制自 %s）"), xray.InboundSummary(sc.XrayInbound), from)})
		cur = inboundKeep
	}
	o = append(o, option{inboundAuto, T("Auto REALITY (default)", "自动 REALITY（默认）")})
	for _, p := range a.snap.inbounds {
		o = append(o, option{p.ID, fmt.Sprintf("%s  (%s)", p.Name, xray.InboundSummary(&p.InboundSpec))})
	}
	return o, cur
}

// inboundDesc describes a copied inbound in one line.
func inboundDesc(s *config.InboundSpec) string {
	parts := []string{xray.InboundSummary(s)}
	switch {
	case s.Network == "grpc":
		parts = append(parts, T("service ", "服务名 ")+s.Path)
	case s.Path != "":
		parts = append(parts, T("path ", "路径 ")+s.Path)
	}
	if s.Host != "" {
		parts = append(parts, "Host "+s.Host)
	}
	if s.Security == "reality" {
		parts = append(parts, "SNI="+s.RealityServerNames, T("target=", "目标=")+s.RealityDest)
	}
	if s.Security == "tls" && s.SNI != "" {
		parts = append(parts, "SNI="+s.SNI)
	}
	if c := connectDesc(s.ConnectAddress, s.ConnectPort); c != "" {
		parts = append(parts, T("clients connect to ", "客户端连接 ")+c)
	}
	return strings.Join(parts, "  ")
}
