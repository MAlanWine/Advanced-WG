package cli

import (
	"fmt"
	"strconv"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// The server inbound library: Xray inbound profiles a server can copy
// (server create|set --inbound). It is separate from the relay node library
// and there is no conversion between the two.

func (a *app) cmdInbound(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"add":    a.inboundAdd,
		"set":    a.inboundSet,
		"list":   a.inboundList,
		"show":   a.inboundShow,
		"delete": a.inboundDelete,
	}, map[string]string{"ls": "list", "rm": "delete", "remove": "delete", "create": "add", "update": "set", "info": "show"})
}

func inboundName() string { return i18n.T("server inbound name or ID", "服务端入站名称或 ID") }

// inboundFlags are the fields of a server inbound (flag name -> config.InboundSpec field).
func inboundFlags(f *flags) {
	for _, n := range []string{"name", "protocol", "uuid", "password", "method", "network", "path", "host", "security",
		"cert-file", "key-file", "alpn", "reality-private-key", "reality-dest", "reality-server-names", "reality-short-id",
		"connect-address", "sni", "fingerprint"} {
		f.str(n)
	}
	f.num("port")
	f.num("connect-port")
	f.bool("pin-cert")
}

// applyInboundFlags copies the given flags into p; it reports whether anything was set.
func applyInboundFlags(f *flags, p *config.InboundProfile) bool {
	strs := map[string]*string{
		"name": &p.Name, "protocol": &p.Protocol, "uuid": &p.UUID, "password": &p.Password, "method": &p.Method,
		"network": &p.Network, "path": &p.Path, "host": &p.Host, "security": &p.Security, "cert-file": &p.CertFile,
		"key-file": &p.KeyFile, "alpn": &p.ALPN, "reality-private-key": &p.RealityPrivateKey, "reality-dest": &p.RealityDest,
		"reality-server-names": &p.RealityServerNames, "reality-short-id": &p.RealityShortID,
		"connect-address": &p.ConnectAddress, "sni": &p.SNI, "fingerprint": &p.Fingerprint,
	}
	changed := false
	for name, ptr := range strs {
		v := f.optS(name)
		if name == "cert-file" || name == "key-file" {
			if pv, err := f.optPath(name); err == nil {
				v = pv // read by the service and by xray: never relative
			}
		}
		if v != nil {
			*ptr = *v
			changed = true
		}
	}
	for name, ptr := range map[string]*int{"port": &p.Port, "connect-port": &p.ConnectPort} {
		if v := f.optI(name); v != nil {
			*ptr = *v
			changed = true
		}
	}
	if v := f.optB("pin-cert"); v != nil {
		p.PinCert = *v
		changed = true
	}
	return changed
}

// inboundOut is the JSON shape of a server inbound (credentials and the
// REALITY private key are never shown).
type inboundOut struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Protocol           string `json:"protocol"`
	Port               int    `json:"port,omitempty"`
	Method             string `json:"method,omitempty"`
	Network            string `json:"network"`
	Path               string `json:"path,omitempty"`
	Host               string `json:"host,omitempty"`
	Security           string `json:"security"`
	CertFile           string `json:"cert_file,omitempty"`
	KeyFile            string `json:"key_file,omitempty"`
	ALPN               string `json:"alpn,omitempty"`
	PinCert            bool   `json:"pin_cert,omitempty"`
	RealityPublicKey   string `json:"reality_public_key,omitempty"`
	RealityDest        string `json:"reality_dest,omitempty"`
	RealityServerNames string `json:"reality_server_names,omitempty"`
	RealityShortID     string `json:"reality_short_id,omitempty"`
	ConnectAddress     string `json:"connect_address,omitempty"`
	ConnectPort        int    `json:"connect_port,omitempty"`
	SNI                string `json:"sni,omitempty"`
	Fingerprint        string `json:"fingerprint,omitempty"`
	HasCredentials     bool   `json:"has_credentials"`
}

func toInbound(p *config.InboundProfile) inboundOut {
	s := &p.InboundSpec
	return inboundOut{ID: p.ID, Name: p.Name, Protocol: s.Protocol, Port: s.Port, Method: s.Method, Network: s.Network,
		Path: s.Path, Host: s.Host, Security: s.Security, CertFile: s.CertFile, KeyFile: s.KeyFile, ALPN: s.ALPN,
		PinCert: s.PinCert, RealityPublicKey: s.RealityPublicKey, RealityDest: s.RealityDest,
		RealityServerNames: s.RealityServerNames, RealityShortID: s.RealityShortID, ConnectAddress: s.ConnectAddress,
		ConnectPort: s.ConnectPort, SNI: s.SNI, Fingerprint: s.Fingerprint,
		HasCredentials: s.UUID != "" || s.Password != ""}
}

// inboundSaveOut is the JSON shape of `inbound add|set --json`.
type inboundSaveOut struct {
	Inbound  inboundOut `json:"inbound"`
	Warnings []string   `json:"warnings"`
	// CopiedBy lists the servers that copied an entry of this name earlier
	// (set only); they keep their copy until it is picked again.
	CopiedBy []string `json:"copied_by,omitempty"`
}

func (a *app) inboundAdd(args []string) error {
	f := a.newFlags(a.path)
	inboundFlags(f)
	js := f.bool("json")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	p := &config.InboundProfile{}
	applyInboundFlags(f, p)
	if len(pos) > 1 || (len(pos) == 1 && f.has("name")) {
		return usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[len(pos)-1])
	}
	if len(pos) == 1 {
		p.Name = pos[0]
	}
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Protocol) == "" {
		return usageMsg(i18n.T("--name and --protocol are required", "必须指定 --name 和 --protocol"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	res, err := c.SaveInbound(a.ctx, p)
	if err != nil {
		return err
	}
	return a.printInboundSaved(res, nil, *js, i18n.T("Added server inbound %s (id %s).\n", "已添加服务端入站 %s（ID %s）。\n"))
}

func (a *app) printInboundSaved(res *ctl.InboundResult, copiedBy []string, js bool, textFmt string) error {
	out := inboundSaveOut{Inbound: toInbound(res.Inbound), Warnings: append([]string{}, res.Warnings...), CopiedBy: copiedBy}
	if js {
		return a.printJSON(out)
	}
	for _, w := range out.Warnings {
		a.warnf("%s", w)
	}
	a.printf(textFmt, res.Inbound.Name, res.Inbound.ID)
	a.printInbound(res.Inbound)
	if len(copiedBy) > 0 {
		a.notef(i18n.T("servers that copied this inbound earlier keep their copy: %s; to use the new parameters pick it again: advanced-wg server set <name> --inbound %s",
			"之前复制了此入站的服务端保留各自的副本：%s；要使用新参数，请重新选用：advanced-wg server set <名称> --inbound %s"),
			strings.Join(copiedBy, ", "), res.Inbound.Name)
	}
	return nil
}

func (a *app) inboundSet(args []string) error {
	f := a.newFlags(a.path)
	inboundFlags(f)
	js := f.bool("json")
	ref, err := f.parseOne(args, inboundName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	p, err := c.Inbound(a.ctx, ref)
	if err != nil {
		return err
	}
	p = config.Clone(p)
	oldName := p.Name
	if !applyInboundFlags(f, p) {
		return usageMsg(i18n.T("nothing to change: give at least one option", "没有要修改的内容：请至少指定一个参数"))
	}
	res, err := c.SaveInbound(a.ctx, p)
	if err != nil {
		return err
	}
	var copiedBy []string
	if vs, err := c.Instances(a.ctx); err == nil {
		for _, v := range vs {
			if sc := v.Instance.Server; sc != nil && sc.XrayInbound != nil && strings.EqualFold(sc.XrayInboundFrom, oldName) {
				copiedBy = append(copiedBy, v.Instance.Name)
			}
		}
	}
	return a.printInboundSaved(res, copiedBy, *js, i18n.T("Updated server inbound %s (id %s).\n", "已更新服务端入站 %s（ID %s）。\n"))
}

func (a *app) inboundList(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	ps, err := c.Inbounds(a.ctx)
	if err != nil {
		return err
	}
	if *js {
		out := []inboundOut{}
		for _, p := range ps {
			out = append(out, toInbound(p))
		}
		return a.printJSON(out)
	}
	if len(ps) == 0 {
		a.println(i18n.T("No server inbounds. Servers use the automatic VLESS + REALITY inbound unless one is picked (server set <name> --inbound <inbound>).",
			"没有服务端入站。未选用入站的服务端使用自动 VLESS + REALITY 入站（server set <名称> --inbound <入站>）。"))
		return nil
	}
	w := a.table()
	fmt.Fprintln(w, strings.Join([]string{i18n.T("NAME", "名称"), i18n.T("PROTOCOL", "协议"), i18n.T("NETWORK", "传输"),
		i18n.T("SECURITY", "安全层"), i18n.T("PORT", "端口"), i18n.T("CONNECT ADDRESS", "连接地址"), "ID"}, "\t"))
	for _, p := range ps {
		port := "-"
		if p.Port > 0 {
			port = strconv.Itoa(p.Port)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, p.Protocol, p.Network, p.Security, port,
			dash(connectText(&p.InboundSpec)), p.ID)
	}
	return w.Flush()
}

// connectText is the connect address (and port) of a spec, "" if none.
func connectText(s *config.InboundSpec) string {
	switch {
	case s.ConnectAddress != "" && s.ConnectPort > 0:
		return hostPort(s.ConnectAddress, s.ConnectPort)
	case s.ConnectAddress != "":
		return s.ConnectAddress
	case s.ConnectPort > 0:
		return i18n.T("port ", "端口 ") + strconv.Itoa(s.ConnectPort)
	}
	return ""
}

func hostPort(h string, p int) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]:" + strconv.Itoa(p)
	}
	return h + ":" + strconv.Itoa(p)
}

func (a *app) inboundShow(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, inboundName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	p, err := c.Inbound(a.ctx, ref)
	if err != nil {
		return err
	}
	if *js {
		return a.printJSON(toInbound(p))
	}
	a.printInbound(p)
	return nil
}

func (a *app) printInbound(p *config.InboundProfile) {
	o := toInbound(p)
	w := a.table()
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "%s\t%s\n", k, v)
		}
	}
	row("ID:", o.ID)
	row(i18n.T("Name:", "名称："), o.Name)
	row(i18n.T("Protocol:", "协议："), o.Protocol)
	if o.Port > 0 {
		row(i18n.T("Port:", "端口："), strconv.Itoa(o.Port)+"/tcp")
	} else {
		row(i18n.T("Port:", "端口："), i18n.T("(the server's Xray port)", "（沿用服务端的 Xray 端口）"))
	}
	row(i18n.T("Method:", "加密方式："), o.Method)
	row(i18n.T("Network:", "传输："), o.Network)
	label := i18n.T("Path:", "路径：")
	if o.Network == "grpc" {
		label = i18n.T("Service name:", "服务名：")
	}
	row(label, o.Path)
	row("Host:", o.Host)
	row(i18n.T("Security:", "安全层："), o.Security)
	row(i18n.T("Certificate file:", "证书文件："), o.CertFile)
	row(i18n.T("Key file:", "私钥文件："), o.KeyFile)
	row("ALPN:", o.ALPN)
	if o.PinCert {
		row(i18n.T("Pin certificate:", "固定证书："), i18n.T("yes (clients pin its SHA-256)", "是（客户端固定其 SHA-256）"))
	}
	row(i18n.T("REALITY target:", "REALITY 目标："), o.RealityDest)
	row(i18n.T("REALITY server names:", "REALITY 服务器名："), o.RealityServerNames)
	row(i18n.T("REALITY public key:", "REALITY 公钥："), o.RealityPublicKey)
	row("REALITY short ID:", o.RealityShortID)
	row(i18n.T("Connect address:", "连接地址："), connectText(&p.InboundSpec))
	row("SNI:", o.SNI)
	row(i18n.T("TLS fingerprint:", "TLS 指纹："), o.Fingerprint)
	if o.HasCredentials {
		row(i18n.T("Credentials:", "凭据："), i18n.T("set (handed to clients when they fetch their config)", "已设置（客户端获取配置时下发）"))
	}
	w.Flush()
}

func (a *app) inboundDelete(args []string) error {
	f := a.newFlags(a.path)
	yes := f.bool("yes", "y")
	js := f.bool("json")
	ref, err := f.parseOne(args, inboundName())
	if err != nil {
		return err
	}
	if err := requireYes(*yes, i18n.T("deleting a server inbound", "删除服务端入站")); err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	p, err := c.Inbound(a.ctx, ref)
	if err != nil {
		return err
	}
	if err := c.DeleteInbound(a.ctx, p.ID); err != nil {
		return err
	}
	if *js {
		return a.printJSON(actionOut{Action: "delete", Kind: "inbound", ID: p.ID, Name: p.Name})
	}
	a.printf(i18n.T("Deleted server inbound %s (servers that copied it keep their copy).\n", "已删除服务端入站 %s（复制过它的服务端保留各自的副本）。\n"), p.Name)
	return nil
}
