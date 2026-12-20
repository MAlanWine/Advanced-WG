package cli

import (
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// The JSON output types below are documented in doc.go. They never contain
// WireGuard private keys, TLS private keys, preshared keys, REALITY private
// keys or client tokens.

type instanceOut struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Interface string     `json:"interface"`
	AutoStart bool       `json:"auto_start"`
	Status    ctl.Status `json:"status"`
	Server    *serverOut `json:"server,omitempty"`
	Client    *clientOut `json:"client,omitempty"`
	// ForwardingCheck: `server show` of a running server on Linux.
	ForwardingCheck *ctl.ForwardCheck `json:"forwarding_check,omitempty"`
}

type serverOut struct {
	APIPort         int           `json:"api_port"`
	WGPort          int           `json:"wg_port"`
	Subnet          string        `json:"subnet"`
	MTU             int           `json:"mtu"`
	PublicKey       string        `json:"public_key"`
	Token           string        `json:"token"`
	Fingerprint     string        `json:"fingerprint"`
	Xray            serverXrayOut `json:"xray"`
	Peers           int           `json:"peers"`
	FirewallPorts   []portOut     `json:"firewall_ports"`
	JoinURLTemplate string        `json:"join_url_template"`
}

type serverXrayOut struct {
	Enabled          bool   `json:"enabled"`
	Port             int    `json:"port,omitempty"`
	Security         string `json:"security,omitempty"`
	RealityDest      string `json:"reality_dest,omitempty"`
	RealitySNI       string `json:"reality_sni,omitempty"`
	RealityPublicKey string `json:"reality_public_key,omitempty"`
	RealityShortID   string `json:"reality_short_id,omitempty"`
	// Inbound is the copied server inbound (omitted: the automatic inbound
	// described by the fields above).
	Inbound *serverInboundOut `json:"inbound,omitempty"`
}

// serverInboundOut is a server's copied inbound (no credentials, no private key).
type serverInboundOut struct {
	Protocol           string `json:"protocol"`
	Network            string `json:"network"`
	Security           string `json:"security"`
	Method             string `json:"method,omitempty"`
	Path               string `json:"path,omitempty"`
	Host               string `json:"host,omitempty"`
	SNI                string `json:"sni,omitempty"`
	Fingerprint        string `json:"fingerprint,omitempty"`
	CertFile           string `json:"cert_file,omitempty"`
	KeyFile            string `json:"key_file,omitempty"`
	ALPN               string `json:"alpn,omitempty"`
	PinCert            bool   `json:"pin_cert,omitempty"`
	RealityDest        string `json:"reality_dest,omitempty"`
	RealityServerNames string `json:"reality_server_names,omitempty"`
	RealityPublicKey   string `json:"reality_public_key,omitempty"`
	RealityShortID     string `json:"reality_short_id,omitempty"`
	ConnectAddress     string `json:"connect_address,omitempty"`
	ConnectPort        int    `json:"connect_port,omitempty"`
	CopiedFrom         string `json:"copied_from,omitempty"`
}

type portOut struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // tcp | udp
	Purpose  string `json:"purpose"`  // service | wireguard | xray
}

type clientOut struct {
	ServerHost  string       `json:"server_host"`
	APIPort     int          `json:"api_port"`
	Fingerprint string       `json:"fingerprint,omitempty"`
	HasToken    bool         `json:"has_token"`
	Mode        string       `json:"mode"`
	LocalPort   int          `json:"local_port"`
	Chain       []hopOut     `json:"chain"`
	PublicKey   string       `json:"public_key"`
	Fetched     bool         `json:"fetched"`
	Address     string       `json:"address,omitempty"`
	Received    *receivedOut `json:"received,omitempty"`
}

type hopOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type receivedOut struct {
	Address         string    `json:"address"`
	ServerIP        string    `json:"server_ip"`
	Subnet          string    `json:"subnet"`
	ServerPublicKey string    `json:"server_public_key"`
	WGPort          int       `json:"wg_port"`
	MTU             int       `json:"mtu"`
	Keepalive       int       `json:"keepalive"`
	Xray            *xrayRecv `json:"xray,omitempty"`
	FetchedAt       time.Time `json:"fetched_at,omitzero"`
}

type xrayRecv struct {
	Port           int    `json:"port"`
	Protocol       string `json:"protocol"`
	Security       string `json:"security"`
	SNI            string `json:"sni,omitempty"`
	Network        string `json:"network,omitempty"`
	ConnectAddress string `json:"connect_address,omitempty"`
	ConnectPort    int    `json:"connect_port,omitempty"`
}

type peerOut struct {
	Name            string    `json:"name"`
	IP              string    `json:"ip"`
	PublicKey       string    `json:"public_key"`
	RemoteAddr      string    `json:"remote_addr,omitempty"`
	CreatedAt       time.Time `json:"created_at,omitzero"`
	LastSeen        time.Time `json:"last_seen,omitzero"`
	Endpoint        string    `json:"endpoint,omitempty"`
	LatestHandshake time.Time `json:"latest_handshake,omitzero"`
	RxBytes         int64     `json:"rx_bytes"`
	TxBytes         int64     `json:"tx_bytes"`
}

type peersOut struct {
	Instance string    `json:"instance"`
	Running  bool      `json:"running"`
	Peers    []peerOut `json:"peers"`
}

type nodeOut struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Address        string `json:"address"`
	Port           int    `json:"port"`
	Username       string `json:"username,omitempty"`
	Method         string `json:"method,omitempty"`
	AlterID        *int   `json:"alter_id,omitempty"` // VMess: always (0 is a real value); other protocols: omitted if 0
	HeaderType     string `json:"header_type,omitempty"`
	Flow           string `json:"flow,omitempty"`
	Network        string `json:"network,omitempty"`
	Security       string `json:"security,omitempty"`
	SNI            string `json:"sni,omitempty"`
	ALPN           string `json:"alpn,omitempty"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	PublicKey      string `json:"public_key,omitempty"`
	ShortID        string `json:"short_id,omitempty"`
	SpiderX        string `json:"spider_x,omitempty"`
	Path           string `json:"path,omitempty"`
	Host           string `json:"host,omitempty"`
	PinCertSHA256  string `json:"pin_cert_sha256,omitempty"`
	AllowInsecure  bool   `json:"allow_insecure,omitempty"` // only nodes saved by older versions (refused: Xray removed it)
	HasCredentials bool   `json:"has_credentials"`
}

type importOut struct {
	Added    []nodeOut `json:"added"`
	Errors   []string  `json:"errors"`
	Warnings []string  `json:"warnings"` // per-node notes (e.g. allowInsecure dropped)
}

// mutationOut is the result of a command that changes an instance.
type mutationOut struct {
	Instance *instanceOut     `json:"instance,omitempty"`
	Created  *bool            `json:"created,omitempty"`
	Fetch    *ctl.FetchResult `json:"fetch,omitempty"`
	Apply    *applyOut        `json:"apply,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
}

// actionOut is the result of start/stop/restart/delete commands.
type actionOut struct {
	Action string      `json:"action"`
	Kind   string      `json:"kind"`
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Status *ctl.Status `json:"status,omitempty"`
}

// ---------------------------------------------------------------- conversion

func toInstance(v *ctl.InstanceView, detail bool, nodes []*config.Node) *instanceOut {
	in := v.Instance
	o := &instanceOut{ID: in.ID, Name: in.Name, Kind: string(in.Kind), Interface: in.Interface,
		AutoStart: in.AutoStart, Status: v.Status}
	if !detail {
		return o
	}
	if in.Server != nil {
		o.Server = toServer(in.Server)
	}
	if in.Client != nil {
		o.Client = toClient(in.Client, nodes)
	}
	return o
}

const hostPlaceholder = "public-address-placeholder"

func joinTemplate(sc *config.ServerConfig) string {
	s := ctl.Join{Token: sc.Token, Host: hostPlaceholder, Port: sc.APIPort, Fingerprint: sc.Fingerprint}.String()
	return strings.Replace(s, hostPlaceholder, "<public-address>", 1)
}

func firewallPorts(sc *config.ServerConfig) []portOut {
	ps := []portOut{{sc.APIPort, "tcp", "service"}, {sc.WGPort, "udp", "wireguard"}}
	if sc.XrayEnabled {
		ps = append(ps, portOut{sc.XrayPort, "tcp", "xray"})
	}
	return ps
}

func toServer(sc *config.ServerConfig) *serverOut {
	o := &serverOut{APIPort: sc.APIPort, WGPort: sc.WGPort, Subnet: sc.Subnet, MTU: sc.MTU,
		PublicKey: sc.PublicKey, Token: sc.Token, Fingerprint: sc.Fingerprint, Peers: len(sc.Peers),
		FirewallPorts: firewallPorts(sc), JoinURLTemplate: joinTemplate(sc)}
	o.Xray.Enabled = sc.XrayEnabled
	if sc.XrayEnabled && sc.XrayInbound != nil {
		s := sc.XrayInbound
		o.Xray.Port = sc.XrayPort
		o.Xray.Security = s.Security
		o.Xray.Inbound = &serverInboundOut{Protocol: s.Protocol, Network: s.Network, Security: s.Security, Method: s.Method,
			Path: s.Path, Host: s.Host, SNI: s.SNI, Fingerprint: s.Fingerprint, CertFile: s.CertFile, KeyFile: s.KeyFile, ALPN: s.ALPN, PinCert: s.PinCert,
			RealityDest: s.RealityDest, RealityServerNames: s.RealityServerNames, RealityPublicKey: s.RealityPublicKey,
			RealityShortID: s.RealityShortID, ConnectAddress: s.ConnectAddress, ConnectPort: s.ConnectPort,
			CopiedFrom: sc.XrayInboundFrom}
	} else if sc.XrayEnabled {
		o.Xray.Port = sc.XrayPort
		o.Xray.Security = sc.XraySecurity
		if sc.XraySecurity == "reality" {
			o.Xray.RealityDest = sc.RealityDest
			o.Xray.RealitySNI = sc.RealitySNI
			o.Xray.RealityPublicKey = sc.RealityPublicKey
			o.Xray.RealityShortID = sc.RealityShortID
		}
	}
	return o
}

func toClient(cc *config.ClientConfig, nodes []*config.Node) *clientOut {
	o := &clientOut{ServerHost: cc.ServerHost, APIPort: cc.APIPort, Fingerprint: cc.Fingerprint,
		HasToken: cc.Token != "", Mode: string(cc.Mode), LocalPort: cc.LocalPort, Chain: []hopOut{},
		PublicKey: cc.PublicKey}
	names := map[string]string{}
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	for _, id := range cc.Chain {
		o.Chain = append(o.Chain, hopOut{ID: id, Name: names[id]})
	}
	if r := cc.Received; r != nil {
		o.Fetched = true
		o.Address = r.Address
		o.Received = &receivedOut{Address: r.Address, ServerIP: r.ServerIP, Subnet: r.Subnet,
			ServerPublicKey: r.ServerPublicKey, WGPort: r.WGPort, MTU: r.MTU, Keepalive: r.Keepalive, FetchedAt: r.FetchedAt}
		if r.Xray != nil {
			o.Received.Xray = &xrayRecv{Port: r.Xray.Port, Protocol: r.Xray.Protocol, Security: r.Xray.Security, SNI: r.Xray.SNI,
				Network: r.Xray.Network, ConnectAddress: r.Xray.ConnectAddress, ConnectPort: r.Xray.ConnectPort}
		}
	}
	return o
}

func toPeer(p config.Peer, st map[string]wg.PeerStatus) peerOut {
	o := peerOut{Name: p.Name, IP: p.IP, PublicKey: p.PublicKey, RemoteAddr: p.RemoteAddr,
		CreatedAt: p.CreatedAt, LastSeen: p.LastSeen}
	if s, ok := st[p.PublicKey]; ok {
		o.Endpoint = s.Endpoint
		o.LatestHandshake = s.LatestHandshake
		o.RxBytes = s.RxBytes
		o.TxBytes = s.TxBytes
	}
	return o
}

func toNode(n *config.Node) nodeOut {
	o := nodeOut{ID: n.ID, Name: n.Name, Protocol: n.Protocol, Address: n.Address, Port: n.Port,
		Username: n.Username, Method: n.Method, HeaderType: n.HeaderType, Flow: n.Flow, Network: n.Network,
		Security: n.Security, SNI: n.SNI, ALPN: n.ALPN, Fingerprint: n.Fingerprint, PublicKey: n.PublicKey,
		ShortID: n.ShortID, SpiderX: n.SpiderX, Path: n.Path, Host: n.Host, PinCertSHA256: n.PinCertSHA256, AllowInsecure: n.AllowInsecure,
		HasCredentials: n.UUID != "" || n.Password != ""}
	if n.AlterID != 0 || n.Protocol == "vmess" { // a VMess alterId of 0 is shown, not left out
		o.AlterID = &n.AlterID
	}
	return o
}

// ---------------------------------------------------------------- text

func kindText(k config.Kind) string {
	if k == config.KindClient {
		return i18n.T("client", "客户端")
	}
	return i18n.T("server", "服务端")
}

func yesNo(b bool) string {
	if b {
		return i18n.T("yes", "是")
	}
	return i18n.T("no", "否")
}

// stateText summarizes a status in a few words.
func stateText(st ctl.Status) string {
	if !st.Running {
		if st.Busy {
			return i18n.T("busy", "处理中")
		}
		return i18n.T("stopped", "已停止")
	}
	s := i18n.T("running", "运行中")
	if st.HasXray && !st.XrayRunning {
		s += i18n.T(" (xray down)", "（xray 未运行）")
	}
	return s
}

func syncText(st ctl.Status) string {
	if !st.Running {
		return "-"
	}
	switch {
	case st.InSync && st.LastError == "":
		return i18n.T("in sync", "已同步")
	case st.InSync:
		return i18n.T("in sync (with errors)", "已同步（有错误）")
	case st.LastError != "":
		return i18n.T("error", "错误")
	}
	return i18n.T("applying", "应用中")
}

func statusLine(st ctl.Status) string {
	s := stateText(st)
	if st.Running {
		s += fmt.Sprintf(", %s, %s %d/%d", syncText(st), i18n.T("generation", "代数"), st.AppliedGeneration, st.DesiredGeneration)
		if st.ApplyMethod != "" {
			s += ", " + i18n.T("last apply: ", "上次应用：") + methodText(st.ApplyMethod)
		}
		if !st.Since.IsZero() {
			s += ", " + i18n.T("since ", "启动于 ") + st.Since.Local().Format("2006-01-02 15:04:05")
		}
	}
	return s
}

func (a *app) table() *tabwriter.Writer {
	return tabwriter.NewWriter(a.out(), 0, 4, 2, ' ', 0)
}

func (a *app) printInstanceList(vs []ctl.InstanceView) {
	if len(vs) == 0 {
		a.println(i18n.T("No instances.", "没有实例。"))
		return
	}
	w := a.table()
	fmt.Fprintln(w, strings.Join([]string{i18n.T("NAME", "名称"), i18n.T("KIND", "类型"), i18n.T("INTERFACE", "接口"),
		i18n.T("STATE", "状态"), i18n.T("SYNC", "同步"), i18n.T("AUTOSTART", "自动启动"), "ID"}, "\t"))
	for _, v := range vs {
		in := v.Instance
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", in.Name, kindText(in.Kind), in.Interface,
			stateText(v.Status), syncText(v.Status), yesNo(in.AutoStart), in.ID)
	}
	w.Flush()
}

func (a *app) printInstanceStatus(v *ctl.InstanceView) {
	in := v.Instance
	st := v.Status
	w := a.table()
	fmt.Fprintf(w, "%s\t%s (%s)\n", i18n.T("Instance:", "实例："), in.Name, kindText(in.Kind))
	fmt.Fprintf(w, "ID:\t%s\n", in.ID)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Interface:", "接口："), in.Interface)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("State:", "状态："), stateText(st))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Auto-start:", "自动启动："), yesNo(in.AutoStart))
	if st.Running {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Sync:", "同步："), syncText(st))
		fmt.Fprintf(w, "%s\t%d / %d\n", i18n.T("Generation (applied/desired):", "代数（已应用/期望）："), st.AppliedGeneration, st.DesiredGeneration)
		if st.ApplyMethod != "" {
			fmt.Fprintf(w, "%s\t%s\n", i18n.T("Last apply:", "上次应用："), methodText(st.ApplyMethod))
		}
		if !st.Since.IsZero() {
			fmt.Fprintf(w, "%s\t%s\n", i18n.T("Running since:", "启动时间："), st.Since.Local().Format("2006-01-02 15:04:05"))
		}
		if st.HasXray {
			fmt.Fprintf(w, "%s\t%s\n", i18n.T("Xray running:", "Xray 运行："), yesNo(st.XrayRunning))
		}
	}
	if st.LastError != "" {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Last error:", "最后错误："), st.LastError)
	}
	w.Flush()
}

// forwardSummary is the one-line result of a forwarding check.
func forwardSummary(fc *ctl.ForwardCheck) string {
	if n := len(fc.Findings); n > 0 {
		return fmt.Sprintf(i18n.T("%d problem(s), see below", "%d 个问题, 见下文"), n)
	}
	return fmt.Sprintf(i18n.T("ok (checked %s)", "正常 (检查于 %s)"), fc.CheckedAt.Local().Format("15:04:05"))
}

// printForwardFindings prints the findings of a forwarding check, one
// paragraph each.
func (a *app) printForwardFindings(fc *ctl.ForwardCheck) {
	for _, f := range fc.Findings {
		a.printf("  - %s\n", f.Text)
	}
}

// printServer prints a server; fc (optional) is its forwarding check.
func (a *app) printServer(v *ctl.InstanceView, fc *ctl.ForwardCheck) {
	in := v.Instance
	sc := in.Server
	w := a.table()
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Server:", "服务端："), in.Name)
	fmt.Fprintf(w, "ID:\t%s\n", in.ID)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Interface:", "接口："), in.Interface)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Status:", "状态："), statusLine(v.Status))
	if v.Status.LastError != "" {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Last error:", "最后错误："), v.Status.LastError)
	}
	if fc != nil {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Forwarding check:", "转发检查："), forwardSummary(fc))
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Auto-start:", "自动启动："), yesNo(in.AutoStart))
	fmt.Fprintf(w, "%s\t%d/tcp\n", i18n.T("Service port:", "服务端口："), sc.APIPort)
	fmt.Fprintf(w, "%s\t%d/udp\n", i18n.T("WireGuard port:", "WireGuard 端口："), sc.WGPort)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Subnet:", "网段："), sc.Subnet)
	fmt.Fprintf(w, "MTU:\t%d\n", sc.MTU)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Public key:", "公钥："), sc.PublicKey)
	if sc.XrayEnabled && sc.XrayInbound != nil {
		fmt.Fprintf(w, "Xray:\t%s\n", copiedInboundText(sc))
	} else if sc.XrayEnabled {
		x := fmt.Sprintf("%s, %d/tcp, %s %s", i18n.T("enabled", "已启用"), sc.XrayPort, i18n.T("security", "安全层"), sc.XraySecurity)
		if sc.XraySecurity == "reality" {
			x += fmt.Sprintf(" (%s %s, SNI %s)", i18n.T("target", "目标"), sc.RealityDest, sc.RealitySNI)
		}
		fmt.Fprintf(w, "Xray:\t%s\n", x)
	} else {
		fmt.Fprintf(w, "Xray:\t%s\n", i18n.T("disabled", "未启用"))
	}
	fmt.Fprintf(w, "%s\t%d\n", i18n.T("Clients:", "客户端数："), len(sc.Peers))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Access token:", "接入令牌："), sc.Token)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Certificate fingerprint:", "证书指纹："), sc.Fingerprint)
	var fw []string
	for _, p := range firewallPorts(sc) {
		fw = append(fw, strconv.Itoa(p.Port)+"/"+p.Protocol)
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Open in the firewall:", "防火墙需放行："), strings.Join(fw, ", "))
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Join URL:", "接入串："), joinTemplate(sc))
	w.Flush()
	a.printf(i18n.T("  (get the real URL with: advanced-wg server join-url %s --host <public address>)\n",
		"  （生成实际接入串：advanced-wg server join-url %s --host <公网地址>）\n"), in.Name)
	if fc != nil && len(fc.Findings) > 0 {
		a.println()
		a.printf(i18n.T("Forwarding check (%s):\n", "转发检查 (%s):\n"), fc.CheckedAt.Local().Format("2006-01-02 15:04:05"))
		a.printForwardFindings(fc)
	}
}

// copiedInboundText summarizes a server's copied inbound, e.g.
// "enabled, 8443/tcp, vless + ws + tls, path /x, clients connect to cdn.example.com (copied from: cdn-ws)".
func copiedInboundText(sc *config.ServerConfig) string {
	s := sc.XrayInbound
	parts := []string{i18n.T("enabled", "已启用"), fmt.Sprintf("%d/tcp", sc.XrayPort), xray.InboundSummary(s)}
	switch {
	case s.Network == "grpc":
		parts = append(parts, i18n.T("service ", "服务名 ")+s.Path)
	case s.Path != "":
		parts = append(parts, i18n.T("path ", "路径 ")+s.Path)
	}
	if s.Host != "" {
		parts = append(parts, "Host "+s.Host)
	}
	if s.Security == "reality" {
		parts = append(parts, fmt.Sprintf("%s %s, SNI %s", i18n.T("target", "目标"), s.RealityDest, s.RealityServerNames))
	}
	if s.Security == "tls" {
		parts = append(parts, i18n.T("certificate ", "证书 ")+s.CertFile)
	}
	if c := connectText(s); c != "" {
		parts = append(parts, i18n.T("clients connect to ", "客户端连接 ")+c)
	}
	out := strings.Join(parts, ", ")
	if sc.XrayInboundFrom != "" {
		out += fmt.Sprintf(i18n.T(" (copied from: %s)", "（复制自：%s）"), sc.XrayInboundFrom)
	}
	return out
}

func (a *app) printClient(v *ctl.InstanceView, nodes []*config.Node) {
	in := v.Instance
	cc := in.Client
	co := toClient(cc, nodes)
	w := a.table()
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Client:", "客户端："), in.Name)
	fmt.Fprintf(w, "ID:\t%s\n", in.ID)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Interface:", "接口："), in.Interface)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Status:", "状态："), statusLine(v.Status))
	if v.Status.LastError != "" {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Last error:", "最后错误："), v.Status.LastError)
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Auto-start:", "自动启动："), yesNo(in.AutoStart))
	fmt.Fprintf(w, "%s\t%s:%d\n", i18n.T("Server:", "服务器："), cc.ServerHost, cc.APIPort)
	fp := cc.Fingerprint
	if fp == "" {
		fp = i18n.T("(not pinned yet: trusted on first fetch)", "（尚未固定：首次获取时信任）")
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Certificate fingerprint:", "证书指纹："), fp)
	mode := string(cc.Mode)
	if cc.Mode == config.ModeXray {
		mode += fmt.Sprintf(" (%s %d/udp)", i18n.T("local port", "本地端口"), cc.LocalPort)
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Mode:", "连接方式："), mode)
	var hops []string
	for _, h := range co.Chain {
		if h.Name != "" {
			hops = append(hops, h.Name)
		} else {
			hops = append(hops, h.ID)
		}
	}
	chain := strings.Join(hops, " -> ")
	if chain == "" {
		chain = i18n.T("(none: connect to the server directly)", "（无：直连服务端）")
	}
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Relay chain:", "代理链："), chain)
	fmt.Fprintf(w, "%s\t%s\n", i18n.T("Public key:", "公钥："), cc.PublicKey)
	if r := cc.Received; r != nil {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Address:", "分配地址："), r.Address)
		fmt.Fprintf(w, "%s\t%s, %s %d/udp, MTU %d\n", i18n.T("Server VPN IP:", "服务端 VPN IP："), r.ServerIP, "WireGuard", r.WGPort, r.MTU)
		if !r.FetchedAt.IsZero() {
			fmt.Fprintf(w, "%s\t%s\n", i18n.T("Fetched at:", "获取时间："), r.FetchedAt.Local().Format("2006-01-02 15:04:05"))
		}
	} else {
		fmt.Fprintf(w, "%s\t%s\n", i18n.T("Address:", "分配地址："), i18n.T("(config not fetched yet: run advanced-wg client fetch "+in.Name+")",
			"（尚未获取配置：运行 advanced-wg client fetch "+in.Name+"）"))
	}
	w.Flush()
}

func (a *app) printNodes(ns []*config.Node) {
	if len(ns) == 0 {
		a.println(i18n.T("No nodes.", "没有节点。"))
		return
	}
	w := a.table()
	fmt.Fprintln(w, strings.Join([]string{i18n.T("NAME", "名称"), i18n.T("PROTOCOL", "协议"), i18n.T("ADDRESS", "地址"),
		i18n.T("NETWORK", "传输"), i18n.T("SECURITY", "安全层"), "ID"}, "\t"))
	for _, n := range ns {
		fmt.Fprintf(w, "%s\t%s\t%s:%d\t%s\t%s\t%s\n", n.Name, n.Protocol, n.Address, n.Port,
			dash(n.Network), dash(n.Security), n.ID)
	}
	w.Flush()
	for _, n := range ns {
		if n.AllowInsecure {
			a.warnf("%s", xray.AllowInsecureError(n))
		}
	}
}

func (a *app) printNode(n *config.Node) {
	o := toNode(n)
	w := a.table()
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%s\t%s\n", k, v)
		}
	}
	row("ID:", o.ID)
	row(i18n.T("Name:", "名称："), o.Name)
	row(i18n.T("Protocol:", "协议："), o.Protocol)
	row(i18n.T("Address:", "地址："), o.Address+":"+strconv.Itoa(o.Port))
	row(i18n.T("Username:", "用户名："), o.Username)
	row(i18n.T("Method:", "加密方式："), o.Method)
	if o.AlterID != nil {
		row("AlterID:", strconv.Itoa(*o.AlterID))
	}
	row("Flow:", o.Flow)
	row(i18n.T("Network:", "传输："), o.Network)
	row(i18n.T("TCP header:", "TCP 伪装："), o.HeaderType)
	row(i18n.T("Security:", "安全层："), o.Security)
	row("SNI:", o.SNI)
	row("ALPN:", o.ALPN)
	row(i18n.T("TLS fingerprint:", "TLS 指纹："), o.Fingerprint)
	row(i18n.T("Public key:", "公钥："), o.PublicKey)
	row("Short ID:", o.ShortID)
	row("SpiderX:", o.SpiderX)
	row(i18n.T("Path:", "路径："), o.Path)
	row("Host:", o.Host)
	row(i18n.T("Pinned cert SHA-256:", "固定证书 SHA-256："), o.PinCertSHA256)
	if o.AllowInsecure {
		row(i18n.T("Allow insecure:", "允许不安全："), i18n.T("yes (removed by Xray: this node cannot be used, see the warning)", "是（Xray 已移除：此节点无法使用，见警告）"))
		defer a.warnf("%s", xray.AllowInsecureError(n))
	}
	if o.HasCredentials {
		row(i18n.T("Credentials:", "凭据："), i18n.T("set (shown only by: advanced-wg node link)", "已设置（仅 advanced-wg node link 显示）"))
	}
	w.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func (a *app) printApply(c ctl.Controller, ap *applyOut) {
	if s := describeApply(c, ap); s != "" {
		a.println(s)
	}
}
