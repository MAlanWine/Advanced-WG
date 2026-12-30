package core

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/logbuf"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// mutate persists a change (under the store's file lock), increments the
// Generation of every instance whose runtime model changed and wakes the
// apply queues of those that are running.
func (e *Engine) mutate(fn func(d *config.Data) error) ([]string, error) {
	var changed []string
	err := e.Store.Update(func(d *config.Data) error {
		before := map[string]string{}
		for _, in := range d.Instances {
			before[in.ID] = runtimeKey(d, in)
		}
		if err := fn(d); err != nil {
			return err
		}
		for _, in := range d.Instances {
			if k := runtimeKey(d, in); k != before[in.ID] {
				in.Generation++
				changed = append(changed, in.ID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range changed {
		e.mu.Lock()
		rt := e.rts[id]
		e.mu.Unlock()
		if rt != nil {
			rt.kickApply()
		}
	}
	return changed, nil
}

func usage(format string, a ...any) error { return ctl.Errorf(ctl.CodeUsage, format, a...) }
func usageMsg(msg string) error           { return ctl.New(ctl.CodeUsage, msg) }
func conflictMsg(msg string) error        { return ctl.New(ctl.CodeConflict, msg) }
func conflict(format string, a ...any) error {
	return ctl.Errorf(ctl.CodeConflict, format, a...)
}

func validPort(v int, label string) error {
	if v < 1 || v > 65535 {
		return usage(T("%s must be between 1 and 65535", "%s 必须在 1~65535 之间"), label)
	}
	return nil
}

// NextInterface returns the first free "awgN" interface name.
func NextInterface(d *config.Data) string {
	used := map[string]bool{}
	for _, in := range d.Instances {
		used[in.Interface] = true
	}
	for i := 0; ; i++ {
		n := "awg" + strconv.Itoa(i)
		if !used[n] {
			return n
		}
	}
}

func checkNameAndIface(d *config.Data, in *config.Instance) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return usageMsg(T("name must not be empty", "实例名称不能为空"))
	}
	for _, o := range d.Instances {
		if o.ID != in.ID && strings.EqualFold(o.Name, in.Name) {
			return conflict(T("an instance named %q already exists", "已存在名为「%s」的实例"), in.Name)
		}
	}
	if in.Interface == "" {
		in.Interface = NextInterface(d)
	}
	if !wg.ValidInterfaceName(in.Interface) {
		return usage(T("invalid interface name %q: letters, digits and _=+.- only, at most 15 characters",
			"WG 接口名「%s」无效：仅限字母数字及 _=+.-，最长 15 字符"), in.Interface)
	}
	if d.InterfaceInUse(in.Interface, in.ID) {
		return conflict(T("interface name %s is already used by another instance", "接口名 %s 已被其它实例使用"), in.Interface)
	}
	return nil
}

// portConflicts checks the ports of in against every other instance.
func portConflicts(d *config.Data, in *config.Instance) error {
	type use struct{ proto, what string }
	var mine []struct {
		port int
		u    use
	}
	add := func(p int, proto, what string) {
		if p > 0 {
			mine = append(mine, struct {
				port int
				u    use
			}{p, use{proto, what}})
		}
	}
	collect := func(o *config.Instance, f func(p int, proto, what string)) {
		if o.Server != nil {
			f(o.Server.APIPort, "tcp", T("service port", "服务端口"))
			f(o.Server.WGPort, "udp", T("WireGuard port", "WireGuard 端口"))
			if o.Server.XrayEnabled {
				f(o.Server.XrayPort, "tcp", T("Xray port", "Xray 端口"))
			}
		}
		if o.Client != nil && o.Client.Mode == config.ModeXray {
			f(o.Client.LocalPort, "udp", T("local port", "本地转发端口"))
		}
	}
	collect(in, add)
	for i := range mine {
		for j := i + 1; j < len(mine); j++ {
			if mine[i].port == mine[j].port && mine[i].u.proto == mine[j].u.proto {
				return conflict(T("%s and %s use the same %s port %d", "%s 与 %s 使用了相同的 %s 端口 %d"),
					mine[i].u.what, mine[j].u.what, strings.ToUpper(mine[i].u.proto), mine[i].port)
			}
		}
	}
	for _, o := range d.Instances {
		if o.ID == in.ID {
			continue
		}
		var err error
		collect(o, func(p int, proto, what string) {
			for _, m := range mine {
				if err == nil && m.port == p && m.u.proto == proto {
					err = conflict(T("%s %d (%s) is already used by instance %q", "%s %d（%s）已被实例「%s」使用"),
						m.u.what, p, strings.ToUpper(proto), o.Name)
				}
			}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// applyServerOptions validates and applies o to a server instance in d.
func applyServerOptions(d *config.Data, in *config.Instance, o ctl.ServerOptions) error {
	return applyServerOptionsWith(d, in, o, nil)
}

// copyInbound copies a server inbound library entry into sc ("auto" or ""
// returns to the automatic REALITY inbound).
func copyInbound(d *config.Data, sc *config.ServerConfig, ref string, o ctl.ServerOptions) error {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, ctl.InboundAuto) {
		sc.XrayInbound, sc.XrayInboundFrom = nil, ""
		return nil
	}
	p, err := findInbound(d, ref)
	if err != nil {
		return err
	}
	spec := p.InboundSpec
	if err := xray.NormalizeInbound(&spec); err != nil {
		return usage(T("server inbound %q: %v", "服务端入站「%s」：%v"), p.Name, err)
	}
	if spec.Port > 0 && o.XrayPort == nil {
		sc.XrayPort = spec.Port
	}
	spec.Port = 0
	sc.XrayInbound, sc.XrayInboundFrom = &spec, p.Name
	if o.XrayEnabled == nil {
		sc.XrayEnabled = true
	}
	return nil
}

// applyServerOptionsWith is applyServerOptions; inline (optional) changes
// the copied inbound after the options and before the final validation
// (used by network.yaml for an inline inbound copy).
func applyServerOptionsWith(d *config.Data, in *config.Instance, o ctl.ServerOptions, inline func(sc *config.ServerConfig) error) error {
	sc := in.Server
	if o.Name != nil {
		in.Name = *o.Name
	}
	if o.Interface != nil {
		in.Interface = strings.TrimSpace(*o.Interface)
	}
	if err := checkNameAndIface(d, in); err != nil {
		return err
	}
	if o.APIPort != nil {
		if err := validPort(*o.APIPort, T("service port", "服务端口")); err != nil {
			return err
		}
		sc.APIPort = *o.APIPort
	}
	if o.WGPort != nil {
		if err := validPort(*o.WGPort, T("WireGuard port", "WireGuard 端口")); err != nil {
			return err
		}
		sc.WGPort = *o.WGPort
	}
	if o.Subnet != nil {
		pfx, err := ValidateSubnet(strings.TrimSpace(*o.Subnet))
		if err != nil {
			return ctl.Wrap(ctl.CodeUsage, err)
		}
		if len(sc.Peers) > 0 && sc.Subnet != pfx.String() {
			if old, err := netip.ParsePrefix(sc.Subnet); err != nil || old.Masked() != pfx {
				return conflictMsg(T("the subnet cannot be changed while clients exist; remove all clients first",
					"已有客户端时不能修改网段，请先移除所有客户端"))
			}
		}
		sc.Subnet = pfx.String()
	}
	if o.MTU != nil {
		mtu := *o.MTU
		if mtu == 0 {
			mtu = 1420
		}
		if mtu < 1280 || mtu > 9000 {
			return usageMsg(T("MTU must be between 1280 and 9000", "MTU 必须在 1280~9000 之间"))
		}
		sc.MTU = mtu
	}
	if o.XrayEnabled != nil {
		sc.XrayEnabled = *o.XrayEnabled
	}
	if o.Inbound != nil {
		if err := copyInbound(d, sc, *o.Inbound, o); err != nil {
			return err
		}
	}
	if o.XrayPort != nil {
		if err := validPort(*o.XrayPort, T("Xray port", "Xray 端口")); err != nil {
			return err
		}
		sc.XrayPort = *o.XrayPort
	}
	if o.XraySecurity != nil {
		s := strings.ToLower(strings.TrimSpace(*o.XraySecurity))
		if s != "reality" && s != "none" {
			return usageMsg(T("Xray security must be reality or none", "Xray 安全层只能是 reality 或 none"))
		}
		sc.XraySecurity = s
	}
	if o.RealityDest != nil {
		sc.RealityDest = strings.TrimSpace(*o.RealityDest)
	}
	if o.RealitySNI != nil {
		sc.RealitySNI = strings.TrimSpace(*o.RealitySNI)
	}
	if o.AutoStart != nil {
		in.AutoStart = *o.AutoStart
	}
	if inline != nil {
		if err := inline(sc); err != nil {
			return err
		}
	}
	if sc.XrayInbound != nil {
		// a copy is validated again (normalizing a normalized spec changes nothing)
		if err := xray.NormalizeInbound(sc.XrayInbound); err != nil {
			return usage(T("Xray inbound: %v", "Xray 入站：%v"), err)
		}
		sc.XrayInbound.Port = 0
	}
	if sc.XrayEnabled {
		if sc.XrayPort == sc.APIPort {
			return conflictMsg(T("Xray port conflicts with the service port (both TCP)", "Xray 端口与服务端口冲突（都是 TCP）"))
		}
		if sc.XraySecurity == "reality" {
			if _, _, err := net.SplitHostPort(sc.RealityDest); err != nil {
				return usageMsg(T("REALITY target must be host:port, e.g. www.microsoft.com:443", "REALITY 目标需为 host:port 格式，如 www.microsoft.com:443"))
			}
			if sc.RealitySNI == "" {
				return usageMsg(T("REALITY SNI must not be empty", "REALITY SNI 不能为空"))
			}
		}
	}
	return portConflicts(d, in)
}

// PlainVLESSWarning is shown when a server's Xray uses no security layer.
func PlainVLESSWarning() string {
	return T("Xray security \"none\" is only suitable for a LAN or for testing: Xray refuses plain VLESS to public addresses, so clients on the Internet must use REALITY",
		"Xray 安全层「无」仅适用于内网或测试：Xray 拒绝向公网地址发起无加密的 VLESS 连接，经互联网连接的客户端必须使用 REALITY")
}

// CreateServer implements ctl.Controller.
func (e *Engine) CreateServer(ctx context.Context, o ctl.ServerOptions) (*ctl.InstanceView, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	in, err := NewServerInstance()
	if err != nil {
		return nil, err
	}
	if _, err := e.mutate(func(d *config.Data) error {
		if err := applyServerOptions(d, in, o); err != nil {
			return err
		}
		allocAPIPort(d, in)
		d.Instances = append(d.Instances, in)
		return nil
	}); err != nil {
		return nil, err
	}
	cur, _ := e.Store.Instance(in.ID)
	return e.view(cur), nil
}

// UpdateServer implements ctl.Controller.
func (e *Engine) UpdateServer(ctx context.Context, ref string, o ctl.ServerOptions) (*ctl.InstanceView, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	var id string
	if _, err := e.mutate(func(d *config.Data) error {
		in, err := findInstance(d, ref)
		if err != nil {
			return err
		}
		if in.Kind != config.KindServer {
			return usage(T("%q is not a server instance", "「%s」不是服务端实例"), in.Name)
		}
		id = in.ID
		return applyServerOptions(d, in, o)
	}); err != nil {
		return nil, err
	}
	cur, _ := e.Store.Instance(id)
	return e.view(cur), nil
}

// applyClientOptions validates and applies o to a client instance in d.
func applyClientOptions(d *config.Data, in *config.Instance, o ctl.ClientOptions, isNew bool) error {
	cc := in.Client
	if o.Name != nil {
		in.Name = *o.Name
	}
	if o.Interface != nil {
		in.Interface = strings.TrimSpace(*o.Interface)
	}
	if err := checkNameAndIface(d, in); err != nil {
		return err
	}
	oldHost, oldPort := cc.ServerHost, cc.APIPort
	if o.ServerHost != nil {
		cc.ServerHost = strings.Trim(strings.TrimSpace(*o.ServerHost), "[]")
	}
	if cc.ServerHost == "" {
		return usageMsg(T("server address must not be empty", "服务器地址不能为空"))
	}
	if hasControl(cc.ServerHost) || strings.ContainsRune(cc.ServerHost, ' ') {
		return usage(T("invalid server address %q", "服务器地址无效：%q"), cc.ServerHost)
	}
	if o.APIPort != nil {
		if err := validPort(*o.APIPort, T("service port", "服务端口")); err != nil {
			return err
		}
		cc.APIPort = *o.APIPort
	}
	if o.Token != nil {
		cc.Token = strings.TrimSpace(*o.Token)
	}
	if cc.Token == "" {
		return usageMsg(T("access token must not be empty", "接入令牌不能为空"))
	}
	serverChanged := !isNew && (oldHost != cc.ServerHost || oldPort != cc.APIPort)
	if serverChanged {
		cc.Received = nil
		cc.Fingerprint = "" // the old pin belongs to the old server
	}
	if o.Fingerprint != nil {
		fp := api.NormalizeFingerprint(*o.Fingerprint)
		if fp != "" && len(fp) != 64 {
			return usageMsg(T("the fingerprint must be 64 hex characters (SHA-256), or empty", "证书指纹应为 64 位十六进制（SHA-256），或留空"))
		}
		cc.Fingerprint = fp
	}
	if o.Mode != nil {
		m := config.Mode(strings.ToLower(strings.TrimSpace(*o.Mode)))
		if m != config.ModeDirect && m != config.ModeXray {
			return usageMsg(T("mode must be direct or xray", "连接方式只能是 direct 或 xray"))
		}
		cc.Mode = m
	}
	if o.LocalPort != nil {
		if err := validPort(*o.LocalPort, T("local port", "本地转发端口")); err != nil {
			return err
		}
		cc.LocalPort = *o.LocalPort
	}
	if o.Chain != nil {
		ids := []string{}
		for _, ref := range *o.Chain {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			n, err := findNode(d, ref)
			if err != nil {
				return err
			}
			ids = append(ids, n.ID)
		}
		if !slices.Equal(cc.Chain, ids) { // an empty chain stays as it is stored (nil or [])
			cc.Chain = ids
		}
	}
	if o.AutoStart != nil {
		in.AutoStart = *o.AutoStart
	}
	if cc.Mode == config.ModeXray && cc.Received != nil && cc.Received.Xray != nil {
		if err := CheckPlaintext(cc.Received.Xray, cc.ServerHost); err != nil {
			return err
		}
	}
	return portConflicts(d, in)
}

// CreateClient implements ctl.Controller.
func (e *Engine) CreateClient(ctx context.Context, o ctl.ClientOptions) (*ctl.InstanceView, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	in, err := NewClientInstance()
	if err != nil {
		return nil, err
	}
	if _, err := e.mutate(func(d *config.Data) error {
		if err := applyClientOptions(d, in, o, true); err != nil {
			return err
		}
		allocAPIPort(d, in)
		d.Instances = append(d.Instances, in)
		return nil
	}); err != nil {
		return nil, err
	}
	cur, _ := e.Store.Instance(in.ID)
	return e.view(cur), nil
}

// UpdateClient implements ctl.Controller.
func (e *Engine) UpdateClient(ctx context.Context, ref string, o ctl.ClientOptions) (*ctl.InstanceView, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	var id string
	if _, err := e.mutate(func(d *config.Data) error {
		in, err := findInstance(d, ref)
		if err != nil {
			return err
		}
		if in.Kind != config.KindClient {
			return usage(T("%q is not a client instance", "「%s」不是客户端实例"), in.Name)
		}
		id = in.ID
		return applyClientOptions(d, in, o, false)
	}); err != nil {
		return nil, err
	}
	cur, _ := e.Store.Instance(id)
	return e.view(cur), nil
}

// SetAutoStart implements ctl.Controller.
func (e *Engine) SetAutoStart(ctx context.Context, ref string, on bool) (*ctl.InstanceView, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	var id string
	if _, err := e.mutate(func(d *config.Data) error {
		in, err := findInstance(d, ref)
		if err != nil {
			return err
		}
		id = in.ID
		in.AutoStart = on
		return nil
	}); err != nil {
		return nil, err
	}
	cur, _ := e.Store.Instance(id)
	return e.view(cur), nil
}

// DeleteInstance implements ctl.Controller.
func (e *Engine) DeleteInstance(ctx context.Context, ref string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	in, err := e.resolve(ref)
	if err != nil {
		return err
	}
	if !e.offline() {
		if err := e.stopID(in.ID); err != nil {
			return err
		}
	}
	if _, err := e.mutate(func(d *config.Data) error { d.RemoveInstance(in.ID); return nil }); err != nil {
		return err
	}
	_ = os.Remove(e.wgConfPath(in.Interface))
	_ = os.Remove(e.xrayConfPath(in.ID, ""))
	e.mu.Lock()
	delete(e.logs, in.ID)
	e.mu.Unlock()
	return nil
}

// ---------------------------------------------------------------- server ops

// registrar implements api.Handler.
type registrar struct {
	e  *Engine
	id string
}

func (r *registrar) Register(req api.RegisterRequest, remoteIP string) (*config.ReceivedConfig, error) {
	if !wg.ValidKey(req.PublicKey) {
		return nil, &api.BadRequestError{Msg: "invalid WireGuard public key"}
	}
	name := strings.TrimSpace(req.Name)
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = remoteIP
	}
	var rc *config.ReceivedConfig
	var pinFile string
	_, err := r.e.mutate(func(d *config.Data) error {
		inst := d.Instance(r.id)
		if inst == nil || inst.Server == nil {
			return errors.New("instance not found")
		}
		sc := inst.Server
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(sc.Token)) != 1 {
			return api.ErrUnauthorized
		}
		pfx, err := ValidateSubnet(sc.Subnet)
		if err != nil {
			return err
		}
		var peer *config.Peer
		for i := range sc.Peers {
			if sc.Peers[i].PublicKey == req.PublicKey {
				peer = &sc.Peers[i]
			}
		}
		now := time.Now()
		if peer == nil {
			used := map[string]bool{}
			for _, p := range sc.Peers {
				used[p.IP] = true
			}
			ip, err := allocateIP(pfx, used)
			if err != nil {
				return err
			}
			psk, err := wg.GeneratePSK()
			if err != nil {
				return err
			}
			sc.Peers = append(sc.Peers, config.Peer{Name: name, PublicKey: req.PublicKey, PresharedKey: psk, IP: ip.String(), CreatedAt: now})
			peer = &sc.Peers[len(sc.Peers)-1]
		} else {
			peer.Name = name
		}
		peer.LastSeen = now
		peer.RemoteAddr = remoteIP
		rc = &config.ReceivedConfig{
			Address:         peer.IP + "/" + strconv.Itoa(pfx.Bits()),
			ServerIP:        serverAddr(pfx).String(),
			Subnet:          pfx.String(),
			ServerPublicKey: sc.PublicKey,
			PresharedKey:    peer.PresharedKey,
			WGPort:          sc.WGPort,
			MTU:             sc.MTU,
			Keepalive:       25,
		}
		rc.Xray = XrayClientParams(sc)
		if rc.Xray != nil && sc.XrayInbound != nil && sc.XrayInbound.PinCert && sc.XrayInbound.Security == "tls" {
			pinFile = sc.XrayInbound.CertFile
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pinFile != "" {
		// read at every fetch: a renewed certificate is picked up by fetching again
		pin, err := xray.CertSHA256(pinFile)
		if err != nil {
			return nil, fmt.Errorf(T("cannot pin the Xray TLS certificate: %v", "无法固定 Xray TLS 证书：%v"), err)
		}
		rc.Xray.PinnedCertSHA256 = pin
	}
	return rc, nil
}

// XrayClientParams returns the Xray connection parameters a server hands to
// its clients (nil when Xray is disabled). The certificate pin of a TLS
// inbound with pin_cert is not filled in (it is read from the certificate
// file when a client fetches).
func XrayClientParams(sc *config.ServerConfig) *config.XrayParams {
	if sc == nil || !sc.XrayEnabled {
		return nil
	}
	if sc.XrayInbound != nil {
		p := xray.InboundClientParams(sc.XrayPort, sc.XrayInbound)
		return &p
	}
	return &config.XrayParams{
		Port: sc.XrayPort, Protocol: "vless", UUID: sc.XrayUUID, Security: sc.XraySecurity,
		PublicKey: sc.RealityPublicKey, SNI: sc.RealitySNI, ShortID: sc.RealityShortID, Fingerprint: "chrome",
	}
}

// ClientParamsChanged reports whether a change of a server (before -> after)
// changes what its clients receive, so that they must fetch their config
// again. Clients do not notice such changes on their own.
func ClientParamsChanged(before, after *config.ServerConfig) bool {
	a, _ := json.Marshal(XrayClientParams(before))
	b, _ := json.Marshal(XrayClientParams(after))
	if string(a) != string(b) {
		return true
	}
	pin := func(sc *config.ServerConfig) bool {
		return sc != nil && sc.XrayInbound != nil && sc.XrayInbound.PinCert
	}
	return pin(before) != pin(after)
}

// RefetchNotice tells the user that clients must fetch their config again.
func RefetchNotice(server string) string {
	return fmt.Sprintf(T("the Xray connection parameters of %s changed: every client must fetch its config again (advanced-wg client fetch <name>, or f on the client page of the TUI); clients do not notice this on their own",
		"%s 的 Xray 连接参数已变化：每个客户端都必须重新获取配置（advanced-wg client fetch <名称>，或在 TUI 客户端页面按 f）；客户端不会自动察觉此变化"), server)
}

func matchPeer(p config.Peer, ref string) bool {
	return p.PublicKey == ref || p.IP == ref || strings.EqualFold(p.Name, ref)
}

// RemovePeer implements ctl.Controller (peer = name, VPN IP or public key).
func (e *Engine) RemovePeer(ctx context.Context, ref, peer string) (*config.Peer, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	var removed *config.Peer
	_, err := e.mutate(func(d *config.Data) error {
		in, err := findInstance(d, ref)
		if err != nil {
			return err
		}
		if in.Server == nil {
			return usage(T("%q is not a server instance", "「%s」不是服务端实例"), in.Name)
		}
		var hits []int
		for i, p := range in.Server.Peers {
			if matchPeer(p, peer) {
				hits = append(hits, i)
			}
		}
		switch len(hits) {
		case 0:
			return notFound(T("client", "客户端"), peer)
		case 1:
		default:
			return usage(T("%q matches %d clients; use the VPN IP or public key", "「%s」匹配到 %d 个客户端，请改用 VPN IP 或公钥"), peer, len(hits))
		}
		p := in.Server.Peers[hits[0]]
		removed = &p
		in.Server.Peers = append(in.Server.Peers[:hits[0]], in.Server.Peers[hits[0]+1:]...)
		return nil
	})
	return removed, err
}

// RegenerateToken implements ctl.Controller (registered clients are unaffected).
func (e *Engine) RegenerateToken(ctx context.Context, ref string) (string, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	tok := NewToken()
	_, err := e.mutate(func(d *config.Data) error {
		in, err := findInstance(d, ref)
		if err != nil {
			return err
		}
		if in.Server == nil {
			return usage(T("%q is not a server instance", "「%s」不是服务端实例"), in.Name)
		}
		in.Server.Token = tok
		return nil
	})
	return tok, err
}

// ---------------------------------------------------------------- client ops

func classifyFetch(err error) error {
	switch {
	case errors.Is(err, api.ErrAuthFailed), errors.Is(err, api.ErrFingerprint):
		return ctl.Wrap(ctl.CodeAuth, err)
	case errors.Is(err, api.ErrNetwork):
		return ctl.Wrap(ctl.CodeNetwork, err)
	}
	return err
}

// FetchClientConfig implements ctl.Controller. It authenticates with the
// server and stores the config; a running instance applies it automatically.
// An invalid config is refused; one with significant changes is stored only
// when o.Accept names it.
func (e *Engine) FetchClientConfig(ctx context.Context, ref string, o ctl.FetchOptions) (*ctl.FetchResult, error) {
	d := e.Store.Snapshot()
	inst, err := findInstance(d, ref)
	if err != nil {
		return nil, err
	}
	if inst.Client == nil {
		return nil, usage(T("%q is not a client instance", "「%s」不是客户端实例"), inst.Name)
	}
	id := inst.ID
	cc := inst.Client
	log := e.logBuf(id)
	if cc.ServerHost == "" || cc.Token == "" {
		return nil, usageMsg(T("fill in the server address and access token first", "请先填写服务器地址和接入令牌"))
	}
	serverAddr := net.JoinHostPort(cc.ServerHost, strconv.Itoa(cc.APIPort))
	var dial api.DialFunc
	var nodes []*config.Node
	if cc.Mode == config.ModeXray && len(cc.Chain) > 0 {
		for _, nid := range cc.Chain {
			n := d.Node(nid)
			if n == nil {
				return nil, ctl.Errorf(ctl.CodeNotFound, T("relay node %s in the chain of %s no longer exists; clear the chain with: advanced-wg client set %s --chain \"\"",
					"%[2]s 的代理链中的节点 %[1]s 已不存在；可用以下命令清空代理链：advanced-wg client set %[3]s --chain \"\""), nid, inst.Name, shellArg(inst.Name))
			}
			nodes = append(nodes, n)
		}
		log.Addf(T("fetching config through the relay chain: %s", "经由代理链获取配置：%s"), chainPath(nodes, serverAddr))
		dd, cleanup, err := e.chainDialer(id, nodes, log)
		if err != nil {
			log.Addf(T("cannot start the temporary xray for the relay chain: %v", "无法启动代理链所用的临时 xray: %v"), err)
			return nil, err
		}
		defer cleanup()
		dial = dd
	}
	host, _ := os.Hostname()
	req := api.RegisterRequest{Token: cc.Token, Name: inst.Name + "@" + host, PublicKey: cc.PublicKey, Version: Version}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	log.Addf(T("fetching config from %s ...", "连接 %s 获取配置 ..."), serverAddr)
	rc, fp, err := api.Register(cctx, cc.ServerHost, cc.APIPort, cc.Fingerprint, req, dial)
	if err != nil {
		log.Addf(T("fetching config failed: %v", "获取配置失败: %v"), err)
		if dial != nil && errors.Is(err, api.ErrNetwork) {
			cerr := chainFetchError(inst.Name, nodes, serverAddr, err)
			log.Add(cerr.Error())
			return nil, cerr
		}
		return nil, classifyFetch(err)
	}
	if err := checkReceived(rc); err != nil {
		log.Add(err.Error())
		return nil, err
	}
	if cc.Mode == config.ModeXray && rc.Xray != nil {
		if err := CheckPlaintext(rc.Xray, cc.ServerHost); err != nil {
			log.Add(err.Error())
		}
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	res := &ctl.FetchResult{Address: rc.Address, Digest: receivedDigest(rc)}
	errPending := errors.New("pending")
	_, err = e.mutate(func(d *config.Data) error {
		in := d.Instance(id)
		if in == nil || in.Client == nil {
			return notFound(T("instance", "实例"), ref)
		}
		var significant bool
		res.Changes, significant = diffReceived(in.Client.Received, rc)
		if significant && o.Accept != res.Digest {
			res.Pending, res.Fingerprint = true, fp
			return errPending // keep the saved config
		}
		in.Client.Received = rc
		if in.Client.Fingerprint == "" {
			in.Client.Fingerprint = fp
			res.Pinned = true
		}
		res.Fingerprint = in.Client.Fingerprint
		return nil
	})
	if res.Pending {
		res.Message = fmt.Sprintf(T("the server sent a config with significant changes (%s). It was NOT applied, the current config stays in use. Review the changes and confirm them: advanced-wg client fetch %s, or f on the client page of the TUI",
			"服务端下发的配置有重大变动（%s）。尚未应用，继续使用当前配置。请查看并确认变动：advanced-wg client fetch %s，或在 TUI 客户端页面按 f"),
			strings.Join(ctl.SignificantFields(res.Changes), ", "), shellArg(inst.Name))
		log.Add(res.Message)
		return res, nil
	}
	if err != nil {
		return nil, err
	}
	msg := T("config received, assigned address ", "已获取配置，分配地址 ") + rc.Address
	if rc.Xray == nil {
		msg += T(" (server has Xray disabled)", "（服务端未启用 Xray）")
	}
	if res.Pinned {
		msg += T("; server certificate fingerprint trusted and pinned: ", "；已信任并固定服务端证书指纹 ") + api.ShortFingerprint(fp)
	}
	if e.IsRunning(id) {
		msg += T("; the running connection applies it automatically", "；运行中的连接会自动应用")
	}
	log.Add(msg)
	res.Message = msg
	return res, nil
}

// prefixWriter writes a child process's output to a log buffer line by line,
// with a prefix that tells where the lines come from.
type prefixWriter struct {
	mu      sync.Mutex
	b       *logbuf.Buffer
	prefix  string
	partial string
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.partial + strings.ReplaceAll(string(p), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	w.partial = lines[len(lines)-1]
	for _, l := range lines[:len(lines)-1] {
		if strings.TrimSpace(l) != "" {
			w.b.Add(w.prefix + logbuf.StripXrayTime(l))
		}
	}
	if len(w.partial) > 4096 {
		w.b.Add(w.prefix + w.partial)
		w.partial = ""
	}
	return len(p), nil
}

// shellArg quotes s for a command line shown to the user when it needs it.
func shellArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'$`\\;&|<>()*?") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// hopDesc describes a relay node: name [protocol address:port].
func hopDesc(n *config.Node) string {
	return fmt.Sprintf("%s [%s %s]", n.Name, n.Protocol, net.JoinHostPort(n.Address, strconv.Itoa(n.Port)))
}

// chainPath is "this host -> hop1 [...] -> hop2 [...] -> server host:port".
func chainPath(nodes []*config.Node, serverAddr string) string {
	parts := []string{T("this host", "本机")}
	for _, n := range nodes {
		parts = append(parts, hopDesc(n))
	}
	parts = append(parts, T("server ", "服务端 ")+serverAddr)
	return strings.Join(parts, " -> ")
}

// chainFetchError explains a network failure of a fetch that went through the
// relay chain: the failure can be at any hop, not only at the server (a dead
// relay node shows up as an EOF from the server's address). It probes the
// first hop with a plain TCP connect to narrow it down.
func chainFetchError(client string, nodes []*config.Node, serverAddr string, err error) error {
	first := nodes[0]
	clause := func(e error) string { return strings.TrimRight(e.Error(), ". \r\n") } // no ".." before the next sentence
	var probe string
	if d, perr := TestNodeLatency(first); perr != nil {
		probe = fmt.Sprintf(T("The first hop %s does not accept TCP connections: %s.", "第一跳 %s 无法建立 TCP 连接：%s。"), hopDesc(first), clause(perr))
	} else {
		probe = fmt.Sprintf(T("The first hop %s accepts TCP connections (%.0f ms), so the problem is the node's settings or credentials, a later hop, or the server.",
			"第一跳 %s 可以建立 TCP 连接（%.0f 毫秒），问题可能在该节点的参数或凭据、后面的某一跳，或服务端。"),
			hopDesc(first), float64(d.Microseconds())/1000)
	}
	msg := fmt.Sprintf(T("cannot fetch the config through the relay chain (%s): %s. The connection went through the relay chain, so the failure can be at any hop, not only at the server. %s Check the nodes with: advanced-wg node test %s; or clear the relay chain and connect to the server directly with: advanced-wg client set %s --chain \"\" (TUI: e, untick every relay node). The temporary xray's log is in the instance log: advanced-wg logs %s",
		"经由代理链获取配置失败（%s）：%s。本次连接经过代理链，失败可能发生在链上任意一跳，不一定是服务端的问题。%s 可用以下命令检查节点：advanced-wg node test %s；或清空代理链、直连服务端：advanced-wg client set %s --chain \"\"（TUI：按 e，取消所有中转节点的勾选）。临时 xray 的日志在该实例的日志中：advanced-wg logs %s"),
		chainPath(nodes, serverAddr), clause(err), probe, shellArg(first.Name), shellArg(client), shellArg(client))
	return &ctl.Error{Code: ctl.CodeNetwork, Msg: msg, Err: err}
}

// chainDialer starts a temporary xray (local SOCKS5 -> relay chain) and returns
// a dial function that goes through it. Its output goes to the instance log
// (and so to the service log), at least at info level, where xray reports why
// an outbound failed.
func (e *Engine) chainDialer(id string, nodes []*config.Node, log *logbuf.Buffer) (api.DialFunc, func(), error) {
	bin, err := e.XrayPath()
	if err != nil {
		return nil, nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, nil, err
	}
	level := e.Store.Settings().XrayLogLevel
	if level != "debug" {
		level = "info"
	}
	cfg, err := xray.BuildProxyConfig(port, nodes, level)
	if err != nil {
		return nil, nil, err
	}
	path := e.xrayConfPath(id, ".fetch")
	if err := writeFile(path, cfg); err != nil {
		return nil, nil, err
	}
	if err := xray.Test(bin, path); err != nil {
		os.Remove(path)
		return nil, nil, err
	}
	p, err := xray.Start(bin, path, &prefixWriter{b: log, prefix: T("[relay-chain xray] ", "[代理链 xray] ")})
	if err != nil {
		os.Remove(path)
		return nil, nil, err
	}
	log.Addf(T("temporary xray for the relay chain started (local SOCKS5 127.0.0.1:%d)", "代理链所用的临时 xray 已启动（本地 SOCKS5 127.0.0.1:%d）"), port)
	cleanup := func() {
		p.Stop()
		os.Remove(path)
		log.Add(T("temporary xray for the relay chain stopped", "代理链所用的临时 xray 已停止"))
	}
	d, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), nil, proxy.Direct)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		cleanup()
		return nil, nil, errors.New("SOCKS5 dialer does not support context")
	}
	return cd.DialContext, cleanup, nil
}

// ---------------------------------------------------------------- nodes

// Nodes implements ctl.Controller.
func (e *Engine) Nodes(ctx context.Context) ([]*config.Node, error) { return e.Store.Nodes(), nil }

// Node implements ctl.Controller.
func (e *Engine) Node(ctx context.Context, ref string) (*config.Node, error) {
	return findNode(e.Store.Snapshot(), ref)
}

// ValidateNode checks that a node converts into a valid xray outbound. A node
// with allowInsecure is refused whatever its security layer: Xray removed it,
// and no path may store it any more.
func ValidateNode(n *config.Node) error {
	if n.AllowInsecure {
		return ctl.Wrap(ctl.CodeUsage, xray.AllowInsecureError(n))
	}
	if _, err := xray.NodeOutbound(n, "check"); err != nil {
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	return nil
}

// normalizeNode normalizes the fields of a node that is about to be saved.
func normalizeNode(n *config.Node) error {
	pin, err := xray.NormalizeCertPin(n.PinCertSHA256)
	if err != nil {
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	n.PinCertSHA256 = pin
	return nil
}

// LegacyInsecureNodes lists the nodes that still carry allowInsecure (saved
// by an older version). They cannot be used until it is replaced by a pin.
func LegacyInsecureNodes(d *config.Data) []*config.Node {
	var out []*config.Node
	for _, n := range d.Nodes {
		if n.AllowInsecure {
			out = append(out, n)
		}
	}
	return out
}

// LegacyInsecureNotice is the service's startup note about such nodes ("" if none).
func LegacyInsecureNotice(d *config.Data) string {
	nodes := LegacyInsecureNodes(d)
	if len(nodes) == 0 {
		return ""
	}
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	return fmt.Sprintf(T("relay nodes with allowInsecure, which Xray removed: %s; clients whose relay chain uses them cannot start until it is replaced by a certificate pin (advanced-wg node set NAME --allow-insecure=false --pin-cert-sha256 SHA256; see advanced-wg node show NAME)",
		"以下中转节点带有 Xray 已移除的 allowInsecure：%s；代理链使用它们的客户端在改为固定证书之前无法启动（advanced-wg node set 名称 --allow-insecure=false --pin-cert-sha256 SHA256；详见 advanced-wg node show 名称）"),
		strings.Join(names, ", "))
}

// SaveNode implements ctl.Controller.
func (e *Engine) SaveNode(ctx context.Context, n *config.Node) (*config.Node, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	out := config.Clone(n)
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = out.Address
	}
	if err := normalizeNode(out); err != nil {
		return nil, err
	}
	if err := ValidateNode(out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		out.ID = config.NewID()
	}
	if _, err := e.mutate(func(d *config.Data) error {
		if cur := d.Node(out.ID); cur != nil {
			*cur = *out
		} else {
			d.Nodes = append(d.Nodes, out)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// ImportNodes implements ctl.Controller.
func (e *Engine) ImportNodes(ctx context.Context, text string) (*ctl.ImportResult, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	nodes, errs := xray.ParseLinks(text)
	res := &ctl.ImportResult{Added: []*config.Node{}}
	for _, err := range errs {
		res.Errors = append(res.Errors, err.Error())
	}
	for _, n := range nodes {
		if w := xray.DropInsecure(n); w != "" { // imported with verification on, never silently
			res.Warnings = append(res.Warnings, w)
		}
	}
	if len(nodes) == 0 {
		if len(errs) == 0 {
			return nil, usageMsg(T("nothing to import", "没有可导入的内容"))
		}
		return res, ctl.Errorf(ctl.CodeUsage, T("no recognizable share links: %v", "没有可识别的分享链接：%v"), errs[0])
	}
	if _, err := e.mutate(func(d *config.Data) error {
		d.Nodes = append(d.Nodes, nodes...)
		return nil
	}); err != nil {
		return nil, err
	}
	res.Added = nodes
	return res, nil
}

// DeleteNode implements ctl.Controller; the node is also removed from every
// client's relay chain.
func (e *Engine) DeleteNode(ctx context.Context, ref string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	_, err := e.mutate(func(d *config.Data) error {
		n, err := findNode(d, ref)
		if err != nil {
			return err
		}
		d.RemoveNode(n.ID)
		return nil
	})
	return err
}

// ---------------------------------------------------------------- server inbounds

// Inbounds implements ctl.Controller.
func (e *Engine) Inbounds(ctx context.Context) ([]*config.InboundProfile, error) {
	return e.Store.Inbounds(), nil
}

// Inbound implements ctl.Controller.
func (e *Engine) Inbound(ctx context.Context, ref string) (*config.InboundProfile, error) {
	p, err := findInbound(e.Store.Snapshot(), ref)
	if err != nil {
		return nil, err
	}
	return config.Clone(p), nil
}

// checkInboundName validates the name of a server inbound library entry.
func checkInboundName(d *config.Data, p *config.InboundProfile) error {
	if p.Name == "" {
		return usageMsg(T("the server inbound needs a name", "服务端入站需要名称"))
	}
	if strings.EqualFold(p.Name, ctl.InboundAuto) {
		return usage(T("%q is reserved (it selects the automatic REALITY inbound)", "「%s」为保留名称（表示自动 REALITY 入站）"), p.Name)
	}
	for _, o := range d.Inbounds {
		if o.ID != p.ID && strings.EqualFold(o.Name, p.Name) {
			return conflict(T("a server inbound named %q already exists", "已存在名为「%s」的服务端入站"), p.Name)
		}
	}
	return nil
}

// InboundWarnings are the non-fatal problems of a server inbound spec.
func InboundWarnings(s *config.InboundSpec) []string {
	w := xray.InboundFileProblems(s)
	if PlaintextInbound(s) {
		w = append(w, PlaintextInboundWarning())
	}
	return w
}

// PlaintextInboundWarning is shown for VLESS or Trojan without a security layer.
func PlaintextInboundWarning() string {
	return T("security \"none\" sends VLESS/Trojan unencrypted: it is only suitable for a LAN or for testing, and clients refuse it towards public addresses",
		"安全层「无」会以明文传输 VLESS/Trojan：仅适用于内网或测试，客户端会拒绝向公网地址使用它")
}

// SaveInbound implements ctl.Controller. The entry is normalized (missing
// credentials, keys and paths are generated) and validated. Servers that
// copied an earlier version of it are not changed.
func (e *Engine) SaveInbound(ctx context.Context, p *config.InboundProfile) (*ctl.InboundResult, error) {
	if p == nil {
		return nil, usageMsg(T("no server inbound given", "未提供服务端入站"))
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	out := config.Clone(p)
	out.Name = strings.TrimSpace(out.Name)
	if err := xray.NormalizeInbound(&out.InboundSpec); err != nil {
		return nil, ctl.Wrap(ctl.CodeUsage, err)
	}
	if out.ID == "" {
		out.ID = config.NewID()
	}
	if _, err := e.mutate(func(d *config.Data) error {
		if err := checkInboundName(d, out); err != nil {
			return err
		}
		if cur := d.Inbound(out.ID); cur != nil {
			*cur = *out
		} else {
			d.Inbounds = append(d.Inbounds, config.Clone(out)) // never alias the returned value
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &ctl.InboundResult{Inbound: out, Warnings: InboundWarnings(&out.InboundSpec)}, nil
}

// DeleteInbound implements ctl.Controller. Servers that copied the entry
// keep their copy.
func (e *Engine) DeleteInbound(ctx context.Context, ref string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	_, err := e.mutate(func(d *config.Data) error {
		p, err := findInbound(d, ref)
		if err != nil {
			return err
		}
		d.RemoveInbound(p.ID)
		return nil
	})
	return err
}

// ---------------------------------------------------------------- settings

// Settings implements ctl.Controller.
func (e *Engine) Settings(ctx context.Context) (*config.Settings, error) {
	s := e.Store.Settings()
	return &s, nil
}

// LogLevels are the accepted xray log levels.
var LogLevels = []string{"warning", "info", "debug", "error", "none"}

// UpdateSettings implements ctl.Controller.
func (e *Engine) UpdateSettings(ctx context.Context, o ctl.SettingsOptions) (*config.Settings, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	var s config.Settings
	_, err := e.mutate(func(d *config.Data) error {
		if err := setToolPaths(ctx, &d.Settings, o.XrayPath, o.WGQuickPath, o.WGPath); err != nil {
			return err
		}
		if o.XrayLogLevel != nil {
			lv := strings.ToLower(strings.TrimSpace(*o.XrayLogLevel))
			ok := false
			for _, l := range LogLevels {
				ok = ok || l == lv
			}
			if !ok {
				return usage(T("log level must be one of: %s", "日志级别只能是：%s"), strings.Join(LogLevels, ", "))
			}
			d.Settings.XrayLogLevel = lv
		}
		if o.Language != nil {
			l := strings.ToLower(strings.TrimSpace(*o.Language))
			if l != i18n.EN && l != i18n.ZH {
				return usageMsg(T("language must be en or zh", "语言只能是 en 或 zh"))
			}
			d.Settings.Language = l
		}
		s = d.Settings
		return nil
	})
	if err != nil {
		return nil, err
	}
	if o.Language != nil && e.opts.Mode != ctl.ModeOffline {
		i18n.SetLang(s.Language)
	}
	return &s, nil
}

// setToolPaths changes the paths of the programs the engine runs (nil =
// unchanged). The service runs them as root/SYSTEM, so a restricted caller
// (see ctl.WithRestriction) cannot change them, not even back to auto-detect;
// giving the current value again is fine, so such a caller can still apply a
// network.yaml that contains them.
func setToolPaths(ctx context.Context, s *config.Settings, xrayPath, wgQuickPath, wgPath *string) error {
	for _, f := range []struct {
		given *string
		cur   *string
		label string
	}{
		{xrayPath, &s.XrayPath, T("xray path", "xray 路径")},
		{wgQuickPath, &s.WGQuickPath, T("wg-quick path", "wg-quick 路径")},
		{wgPath, &s.WGPath, T("wg path", "wg 路径")},
	} {
		if f.given == nil {
			continue
		}
		v := cleanPath(strings.TrimSpace(*f.given))
		if v == *f.cur {
			continue
		}
		// before looking at the file: do not tell a restricted caller which
		// files exist
		if err := ctl.Restriction(ctx); err != nil {
			return ctl.Wrap(ctl.CodePermission, fmt.Errorf(T("cannot change the %s, a program the service runs with full rights: %w",
				"不能修改%s（服务会以最高权限运行该程序）：%w"), f.label, err))
		}
		if v != "" {
			if _, err := os.Stat(v); err != nil {
				return ctl.Errorf(ctl.CodeNotFound, T("%s: file does not exist: %s", "%s：文件不存在: %s"), f.label, v)
			}
		}
		*f.cur = v
	}
	return nil
}

func cleanPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}
