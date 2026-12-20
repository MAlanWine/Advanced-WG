package cli

import (
	"fmt"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func (a *app) cmdServer(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"create":      a.serverCreate,
		"set":         a.serverSet,
		"show":        a.serverShow,
		"join-url":    a.serverJoinURL,
		"token":       a.serverToken,
		"peers":       a.serverPeers,
		"remove-peer": a.serverRemovePeer,
	}, map[string]string{"add": "create", "update": "set", "info": "show", "join": "join-url", "clients": "peers"})
}

func instanceName() string { return i18n.T("instance name or ID", "实例名称或 ID") }

func serverOptFlags(f *flags) {
	f.str("name")
	f.str("iface", "interface")
	f.num("api-port")
	f.num("wg-port")
	f.str("subnet")
	f.num("mtu")
	f.bool("xray")
	f.bool("no-xray")
	f.num("xray-port")
	f.str("xray-security")
	f.str("reality-dest")
	f.str("reality-sni")
	f.str("inbound")
	f.bool("autostart")
}

func serverOpts(f *flags) (ctl.ServerOptions, error) {
	if err := f.exclusive("xray", "no-xray"); err != nil {
		return ctl.ServerOptions{}, err
	}
	o := ctl.ServerOptions{
		Name: f.optS("name"), Interface: f.optS("iface"), APIPort: f.optI("api-port"), WGPort: f.optI("wg-port"),
		Subnet: f.optS("subnet"), MTU: f.optI("mtu"), XrayPort: f.optI("xray-port"), XraySecurity: f.optS("xray-security"),
		RealityDest: f.optS("reality-dest"), RealitySNI: f.optS("reality-sni"), AutoStart: f.optB("autostart"),
		Inbound: f.optS("inbound"),
	}
	if o.Inbound != nil && strings.TrimSpace(*o.Inbound) == "" {
		return o, usageMsg(i18n.T("--inbound needs a server inbound name or ID, or auto", "--inbound 需要服务端入站名称或 ID，或 auto"))
	}
	if v := f.optB("xray"); v != nil {
		o.XrayEnabled = v
	}
	if v := f.optB("no-xray"); v != nil {
		o.XrayEnabled = ctl.Ptr(!*v)
	}
	if o.XraySecurity != nil {
		s := strings.ToLower(*o.XraySecurity)
		if s != "reality" && s != "none" {
			return o, usageMsg(i18n.T("--xray-security must be reality or none", "--xray-security 只能是 reality 或 none"))
		}
		o.XraySecurity = &s
	}
	return o, nil
}

func (a *app) plainVLESSWarnings(sec *string) []string {
	if sec != nil && *sec == "none" {
		w := core.PlainVLESSWarning()
		a.warnf("%s", w)
		return []string{w}
	}
	return nil
}

// copiedInboundWarnings warns when --inbound copied a plaintext VLESS/Trojan inbound.
func (a *app) copiedInboundWarnings(o ctl.ServerOptions, v *ctl.InstanceView) []string {
	if o.Inbound == nil || v == nil || v.Instance.Server == nil || !core.PlaintextInbound(v.Instance.Server.XrayInbound) {
		return nil
	}
	w := core.PlaintextInboundWarning()
	a.warnf("%s", w)
	return []string{w}
}

// existing implements --if-not-exists: it returns the instance named name
// if it exists with the same kind (conflict if the kind differs).
func (a *app) existing(c ctl.Controller, name string, kind config.Kind) (*ctl.InstanceView, error) {
	v, err := c.Instance(a.ctx, name)
	if err != nil {
		if ctl.CodeOf(err) == ctl.CodeNotFound {
			return nil, nil
		}
		return nil, err
	}
	if v.Instance.Kind != kind {
		return nil, ctl.New(ctl.CodeConflict, i18n.T("an instance with that name exists but is a ", "同名实例已存在，但类型为")+kindText(v.Instance.Kind))
	}
	return v, nil
}

// nameArg takes the name from --name or from a single positional argument.
func nameArg(f *flags, pos []string) (*string, error) {
	if len(pos) > 1 {
		return nil, usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[1])
	}
	name := f.optS("name")
	if len(pos) == 1 {
		if name != nil {
			return nil, usageMsg(i18n.T("the name is given twice (positional and --name)", "名称重复指定（位置参数和 --name）"))
		}
		n := strings.TrimSpace(pos[0])
		name = &n
	}
	if name == nil || *name == "" {
		return nil, usageMsg(i18n.T("--name is required", "必须指定 --name"))
	}
	return name, nil
}

func (a *app) serverCreate(args []string) error {
	f := a.newFlags(a.path)
	serverOptFlags(f)
	ifNotExists := f.bool("if-not-exists")
	js := f.bool("json")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	o, err := serverOpts(f)
	if err != nil {
		return err
	}
	if o.Name, err = nameArg(f, pos); err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	if *ifNotExists {
		v, err := a.existing(c, *o.Name, config.KindServer)
		if err != nil {
			return err
		}
		if v != nil {
			if *js {
				return a.printJSON(mutationOut{Instance: toInstance(v, true, nil), Created: ctl.Ptr(false)})
			}
			a.printf(i18n.T("Server %s already exists.\n", "服务端 %s 已存在。\n"), v.Instance.Name)
			a.printServer(v, nil)
			return nil
		}
	}
	warnings := a.plainVLESSWarnings(o.XraySecurity)
	v, err := c.CreateServer(a.ctx, o)
	if err != nil {
		return err
	}
	warnings = append(warnings, a.copiedInboundWarnings(o, v)...)
	if *js {
		return a.printJSON(mutationOut{Instance: toInstance(v, true, nil), Created: ctl.Ptr(true), Warnings: warnings})
	}
	a.printf(i18n.T("Created server %s.\n", "已创建服务端 %s。\n"), v.Instance.Name)
	if c.Mode() == ctl.ModeOffline {
		a.printApply(c, nil)
	}
	a.printServer(v, nil)
	return nil
}

func (a *app) serverSet(args []string) error {
	f := a.newFlags(a.path)
	serverOptFlags(f)
	js := f.bool("json")
	noWait := f.bool("no-wait")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	o, err := serverOpts(f)
	if err != nil {
		return err
	}
	if o == (ctl.ServerOptions{}) {
		return usageMsg(i18n.T("nothing to change: give at least one option", "没有要修改的内容：请至少指定一个参数"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	before, err := a.serverView(c, ref)
	if err != nil {
		return err
	}
	warnings := a.plainVLESSWarnings(o.XraySecurity)
	v, err := c.UpdateServer(a.ctx, ref, o)
	if err != nil {
		return err
	}
	warnings = append(warnings, a.copiedInboundWarnings(o, v)...)
	// Clients do not notice changed Xray parameters on their own.
	if sc := v.Instance.Server; sc != nil && len(sc.Peers) > 0 && core.ClientParamsChanged(before.Instance.Server, sc) {
		n := core.RefetchNotice(v.Instance.Name)
		a.notef("%s", n)
		warnings = append(warnings, n)
	}
	return a.finishMutation(c, v, nil, *js, *noWait, warnings, i18n.T("Updated server %s.\n", "已更新服务端 %s。\n"))
}

// finishMutation waits for the change to be applied and prints the result.
func (a *app) finishMutation(c ctl.Controller, v *ctl.InstanceView, fr *ctl.FetchResult, js, noWait bool, warnings []string, textFmt string) error {
	ap, aerr := a.waitApplied(c, v.Instance.ID, noWait)
	if ap != nil {
		ap.Instance = v.Instance.Name
		if nv, err := c.Instance(a.ctx, v.Instance.ID); err == nil {
			v = nv
		}
	}
	if js {
		var nodes []*config.Node
		if v.Instance.Client != nil {
			nodes, _ = c.Nodes(a.ctx)
		}
		if err := a.printJSON(mutationOut{Instance: toInstance(v, true, nodes), Fetch: fr, Apply: ap, Warnings: warnings}); err != nil {
			return err
		}
		return aerr
	}
	a.printf(textFmt, v.Instance.Name)
	if fr != nil {
		a.println(fr.Message)
	}
	a.printApply(c, ap)
	return aerr
}

// serverView resolves ref and checks that it is a server.
func (a *app) serverView(c ctl.Controller, ref string) (*ctl.InstanceView, error) {
	v, err := c.Instance(a.ctx, ref)
	if err != nil {
		return nil, err
	}
	if v.Instance.Kind != config.KindServer || v.Instance.Server == nil {
		return nil, usageErr(i18n.T("%q is not a server instance", "「%s」不是服务端实例"), v.Instance.Name)
	}
	return v, nil
}

func (a *app) serverShow(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	v, err := a.serverView(c, ref)
	if err != nil {
		return err
	}
	var fc *ctl.ForwardCheck
	if v.Status.Running {
		// optional: an older service, or a failure, just shows nothing
		fc, _ = c.ForwardCheck(a.ctx, v.Instance.ID, false)
	}
	if *js {
		o := toInstance(v, true, nil)
		o.ForwardingCheck = fc
		return a.printJSON(o)
	}
	a.printServer(v, fc)
	return nil
}

// joinOut is the JSON shape of `server join-url --json`.
type joinOut struct {
	URL         string `json:"url"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint"`
}

func (a *app) serverJoinURL(args []string) error {
	f := a.newFlags(a.path)
	host := f.str("host")
	port := f.num("port")
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	h := strings.Trim(strings.TrimSpace(*host), "[]")
	if h == "" {
		msg := i18n.T("--host is required (the address clients use to reach this server)", "必须指定 --host（客户端访问本服务端使用的地址）")
		if addrs := core.LocalAddresses(); len(addrs) > 0 {
			msg += i18n.T("; local addresses: ", "；本机地址：") + strings.Join(addrs, ", ")
		}
		return usageErr("%s", msg)
	}
	if f.has("port") && (*port < 1 || *port > 65535) {
		return usageMsg(i18n.T("--port must be between 1 and 65535", "--port 必须在 1~65535 之间"))
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	v, err := a.serverView(c, ref)
	if err != nil {
		return err
	}
	sc := v.Instance.Server
	j := ctl.Join{Token: sc.Token, Host: h, Port: sc.APIPort, Fingerprint: sc.Fingerprint}
	if f.has("port") {
		j.Port = *port
	}
	if *js {
		return a.printJSON(joinOut{URL: j.String(), Host: j.Host, Port: j.Port, Fingerprint: j.Fingerprint})
	}
	a.println(j.String())
	return nil
}

// tokenOut is the JSON shape of `server token --json`.
type tokenOut struct {
	Token       string `json:"token"`
	Regenerated bool   `json:"regenerated"`
}

func (a *app) serverToken(args []string) error {
	f := a.newFlags(a.path)
	regen := f.bool("regenerate")
	yes := f.bool("yes", "y")
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	if *regen {
		if err := requireYes(*yes, i18n.T("regenerating the access token", "重新生成接入令牌")); err != nil {
			return err
		}
	}
	kind := kindRead
	if *regen {
		kind = kindWrite
	}
	c, err := a.controller(kind)
	if err != nil {
		return err
	}
	v, err := a.serverView(c, ref)
	if err != nil {
		return err
	}
	tok := v.Instance.Server.Token
	if *regen {
		if tok, err = c.RegenerateToken(a.ctx, v.Instance.ID); err != nil {
			return err
		}
	}
	if *js {
		return a.printJSON(tokenOut{Token: tok, Regenerated: *regen})
	}
	a.println(tok)
	if *regen {
		a.notef("%s", i18n.T("new token generated; clients that already registered are not affected, the old join URL no longer works",
			"已生成新令牌；已注册的客户端不受影响，旧接入串失效"))
	}
	return nil
}

func (a *app) serverPeers(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRun)
	if err != nil {
		return err
	}
	v, err := a.serverView(c, ref)
	if err != nil {
		return err
	}
	stats, err := c.PeerStats(a.ctx, v.Instance.ID)
	if err != nil {
		return err
	}
	out := peersOut{Instance: v.Instance.Name, Running: v.Status.Running, Peers: []peerOut{}}
	for _, p := range v.Instance.Server.Peers {
		out.Peers = append(out.Peers, toPeer(p, stats))
	}
	if *js {
		return a.printJSON(out)
	}
	if !out.Running {
		a.notef(i18n.T("server %s is not running: no live statistics", "服务端 %s 未运行：没有实时统计"), out.Instance)
	}
	if len(out.Peers) == 0 {
		a.println(i18n.T("No clients registered.", "没有已注册的客户端。"))
		return nil
	}
	w := a.table()
	header := []string{i18n.T("NAME", "名称"), "IP", i18n.T("ENDPOINT", "端点"), i18n.T("HANDSHAKE", "握手"),
		i18n.T("RX", "接收"), i18n.T("TX", "发送"), i18n.T("PUBLIC KEY", "公钥")}
	fmt.Fprintln(w, strings.Join(header, "\t"))
	for _, p := range out.Peers {
		hs := "-"
		if !p.LatestHandshake.IsZero() {
			hs = p.LatestHandshake.Local().Format("2006-01-02 15:04:05")
		}
		fmt.Fprintln(w, strings.Join([]string{p.Name, p.IP, dash(p.Endpoint), hs, bytesText(p.RxBytes), bytesText(p.TxBytes), p.PublicKey}, "\t"))
	}
	return w.Flush()
}

// removedPeerOut is the JSON shape of `server remove-peer --json`.
type removedPeerOut struct {
	Removed peerOut   `json:"removed"`
	Apply   *applyOut `json:"apply,omitempty"`
}

func (a *app) serverRemovePeer(args []string) error {
	f := a.newFlags(a.path)
	yes := f.bool("yes", "y")
	js := f.bool("json")
	noWait := f.bool("no-wait")
	pos, err := f.parseN(args, instanceName(), i18n.T("client (name, VPN IP or public key)", "客户端（名称、VPN IP 或公钥）"))
	if err != nil {
		return err
	}
	if err := requireYes(*yes, i18n.T("removing a client", "移除客户端")); err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	v, err := a.serverView(c, pos[0])
	if err != nil {
		return err
	}
	p, err := c.RemovePeer(a.ctx, v.Instance.ID, pos[1])
	if err != nil {
		return err
	}
	ap, aerr := a.waitApplied(c, v.Instance.ID, *noWait)
	if ap != nil {
		ap.Instance = v.Instance.Name
	}
	if *js {
		if err := a.printJSON(removedPeerOut{Removed: toPeer(*p, nil), Apply: ap}); err != nil {
			return err
		}
		return aerr
	}
	a.printf(i18n.T("Removed client %s (%s) from %s.\n", "已从 %[3]s 移除客户端 %[1]s（%[2]s）。\n"), p.Name, p.IP, v.Instance.Name)
	a.printApply(c, ap)
	return aerr
}

func bytesText(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
