package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/logbuf"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// State model
//
// state.json holds the desired state and is the single source of truth. The
// WireGuard and xray config files are always regenerated from it. Every
// persisted change that affects a running instance increments the instance's
// Generation. A per-instance apply queue (debounced, only the latest
// generation is applied) brings the running instance to the desired state:
// hot where possible, otherwise by restarting the affected part from the
// already written files, so it converges in every case.

// desired is everything about an instance that matters at runtime.
type desired struct {
	id    string
	gen   int64
	kind  config.Kind
	iface string

	conf     *wg.Conf
	ifaceKey string // private key, addresses, listen port, MTU: change = rebuild interface
	// wgKey is the hash of the interface name and the whole WireGuard config:
	// an upgrade handoff keeps a running interface only if it is unchanged.
	wgKey    string
	peersKey string // peers (without the client's endpoint)
	endpoint string // client: endpoint of the server peer
	peerPub  string // client: the server's public key

	xray     []byte // nil = no xray
	layout   *xray.Layout
	xrayDesc string
	// xrayInbound is the server's copied inbound (nil = auto REALITY); its
	// certificate files are checked before xray starts.
	xrayInbound *config.InboundSpec

	apiPort int // server: config service
	apiCert string
	apiKey  string

	hash string
}

func hashOf(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// clientMTU: a client of a server that offers Xray always uses the tunnel
// MTU (<= 1280), so switching between direct and Xray mode never needs to
// rebuild the WireGuard interface.
func clientMTU(rc *config.ReceivedConfig) int {
	mtu := rc.MTU
	if rc.Xray != nil && (mtu == 0 || mtu > 1280) {
		mtu = 1280
	}
	return mtu
}

// buildDesired derives the runtime model of an instance from the data. It is
// a pure function (no I/O) so it can run inside Store.Update.
func buildDesired(d *config.Data, in *config.Instance) (*desired, error) {
	nd := &desired{id: in.ID, gen: in.Generation, kind: in.Kind, iface: in.Interface}
	lvl := d.Settings.XrayLogLevel
	switch in.Kind {
	case config.KindServer:
		sc := in.Server
		if sc == nil {
			return nil, errors.New("server config missing")
		}
		p, err := ValidateSubnet(sc.Subnet)
		if err != nil {
			return nil, err
		}
		c := &wg.Conf{
			PrivateKey: sc.PrivateKey,
			Address:    []string{serverAddr(p).String() + "/" + strconv.Itoa(p.Bits())},
			ListenPort: sc.WGPort,
			MTU:        sc.MTU,
		}
		for _, peer := range sc.Peers {
			c.Peers = append(c.Peers, wg.PeerConf{Comment: peer.Name, PublicKey: peer.PublicKey,
				PresharedKey: peer.PresharedKey, AllowedIPs: peer.IP + "/32"})
		}
		nd.conf = c
		nd.peersKey = hashOf(c.Peers)
		nd.apiPort, nd.apiCert, nd.apiKey = sc.APIPort, sc.TLSCert, sc.TLSKey
		if sc.XrayEnabled {
			cfg, err := xray.BuildServerConfig(xray.ServerParams{
				Port: sc.XrayPort, WGPort: sc.WGPort, UUID: sc.XrayUUID, Security: sc.XraySecurity,
				PrivateKey: sc.RealityPrivateKey, Dest: sc.RealityDest, SNI: sc.RealitySNI, ShortID: sc.RealityShortID,
				LogLevel: lvl, APIPort: in.XrayAPIPort, Inbound: sc.XrayInbound,
			})
			if err != nil {
				return nil, err
			}
			nd.xray = cfg
			if sc.XrayInbound != nil {
				nd.xrayInbound = sc.XrayInbound
				nd.xrayDesc = fmt.Sprintf("TCP %d, %s", sc.XrayPort, xray.InboundSummary(sc.XrayInbound))
			} else {
				nd.xrayDesc = fmt.Sprintf("TCP %d, %s", sc.XrayPort, sc.XraySecurity)
			}
		}
	case config.KindClient:
		cc := in.Client
		if cc == nil {
			return nil, errors.New("client config missing")
		}
		rc := cc.Received
		if rc == nil {
			return nil, ctl.New(ctl.CodeGeneral, T("no config from the server yet: fetch it first (TUI: f on the instance page; CLI: advanced-wg client fetch <name>)",
				"尚未从服务端获取配置，请先获取（TUI：实例详情页按 f；命令行：advanced-wg client fetch <名称>）"))
		}
		endpoint := net.JoinHostPort(cc.ServerHost, strconv.Itoa(rc.WGPort))
		if cc.Mode == config.ModeXray {
			if rc.Xray == nil {
				return nil, errors.New(T("the server has Xray disabled; the Xray connection mode is unavailable",
					"服务端未启用 Xray，无法使用 Xray 连接方式"))
			}
			if err := CheckPlaintext(rc.Xray, cc.ServerHost); err != nil {
				return nil, err
			}
			var nodes []*config.Node
			for _, id := range cc.Chain {
				n := d.Node(id)
				if n == nil {
					return nil, fmt.Errorf(T("relay node %s no longer exists", "代理链中的节点 %s 已不存在"), id)
				}
				nodes = append(nodes, n)
			}
			cfg, err := xray.BuildClientConfig(xray.ClientParams{
				LocalPort: cc.LocalPort, WGPort: rc.WGPort, ServerHost: cc.ServerHost,
				Server: *rc.Xray, Chain: nodes, LogLevel: lvl, APIPort: in.XrayAPIPort,
			})
			if err != nil {
				return nil, err
			}
			nd.xray = cfg
			desc := T("server (direct)", "直连服务端")
			if len(nodes) > 0 {
				var names []string
				for _, n := range nodes {
					names = append(names, n.Name)
				}
				desc = T("relay chain ", "代理链 ") + strings.Join(names, " -> ") + " -> " + T("server", "服务端")
			}
			nd.xrayDesc = fmt.Sprintf("127.0.0.1:%d/udp -> %s", cc.LocalPort, desc)
			endpoint = net.JoinHostPort("127.0.0.1", strconv.Itoa(cc.LocalPort))
		}
		peer := wg.PeerConf{Comment: "server " + cc.ServerHost, PublicKey: rc.ServerPublicKey,
			PresharedKey: rc.PresharedKey, AllowedIPs: rc.Subnet, Keepalive: rc.Keepalive}
		nd.peersKey = hashOf(peer)
		peer.Endpoint = endpoint
		nd.endpoint, nd.peerPub = endpoint, rc.ServerPublicKey
		nd.conf = &wg.Conf{PrivateKey: cc.PrivateKey, Address: []string{rc.Address}, MTU: clientMTU(rc), Peers: []wg.PeerConf{peer}}
	default:
		return nil, fmt.Errorf("unknown instance kind %q", in.Kind)
	}
	if err := nd.conf.Check(); err != nil {
		return nil, err
	}
	nd.ifaceKey = hashOf([]any{nd.conf.PrivateKey, nd.conf.Address, nd.conf.ListenPort, nd.conf.MTU})
	if nd.xray != nil {
		l, err := xray.ParseLayout(nd.xray)
		if err != nil {
			return nil, err
		}
		nd.layout = l
	}
	nd.wgKey = hashOf([]any{nd.kind, nd.iface, nd.conf.Render(false)})
	nd.hash = hashOf([]any{nd.kind, nd.iface, nd.conf.Render(false), string(nd.xray), nd.apiPort, nd.apiCert, nd.apiKey})
	return nd, nil
}

// runtimeKey is what generation tracking compares: the desired hash, or the
// reason the instance cannot run.
func runtimeKey(d *config.Data, in *config.Instance) string {
	nd, err := buildDesired(d, in)
	if err != nil {
		return "error:" + err.Error()
	}
	return nd.hash
}

// CheckPlainVLESS rejects VLESS without TLS/REALITY towards a public address:
// current Xray refuses such connections (it only allows private IPs / names),
// so fail early with a clear message instead of a failing xray.
func CheckPlainVLESS(security, host string) error {
	if security != "none" || IsPrivateHost(host) {
		return nil
	}
	return ctl.Errorf(ctl.CodeUsage, T(
		"the server's Xray has no security layer (none), and Xray only allows plain VLESS to private/LAN addresses, but %s is public: enable REALITY on the server (advanced-wg server set <name> --xray-security reality) or use a LAN address",
		"服务端 Xray 未启用加密层（none），而 Xray 只允许向内网/私有地址发起无加密的 VLESS 连接，%s 是公网地址：请在服务端启用 REALITY（advanced-wg server set <名称> --xray-security reality），或使用内网地址"), host)
}

// CheckPlaintext refuses plaintext towards a public address: VLESS or Trojan
// with security "none" is only allowed to private/LAN addresses (Xray
// refuses plain VLESS to public addresses, and plain Trojan would expose the
// password). Shadowsocks 2022 and VMess carry their own encryption, so
// "none" is fine for them. host is the server address the client knows; a
// connect address in the parameters is what is actually dialed.
func CheckPlaintext(p *config.XrayParams, host string) error {
	if p == nil {
		return nil
	}
	dial := xray.ServerDialHost(host, p)
	switch p.Protocol {
	case "", "vless":
		return CheckPlainVLESS(p.Security, dial)
	case "trojan":
		if p.Security != "none" || IsPrivateHost(dial) {
			return nil
		}
		return ctl.Errorf(ctl.CodeUsage, T(
			"the server's Xray inbound is Trojan without a security layer (none), which is only allowed to private/LAN addresses, but %s is public: give the server an inbound with TLS (advanced-wg server set <name> --inbound <profile>) or use a LAN address",
			"服务端 Xray 入站为无加密层（none）的 Trojan，只允许用于内网/私有地址，而 %s 是公网地址：请为服务端选用带 TLS 的入站（advanced-wg server set <名称> --inbound <入站>），或使用内网地址"), dial)
	}
	return nil
}

// PlaintextInbound reports whether a copied inbound sends its credentials
// unencrypted (VLESS or Trojan without a security layer).
func PlaintextInbound(s *config.InboundSpec) bool {
	return s != nil && s.Security == "none" && (s.Protocol == "vless" || s.Protocol == "trojan")
}

// IsPrivateHost reports whether host is a private/loopback/link-local IP or
// a name that only makes sense on a private network.
func IsPrivateHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() ||
			netip.MustParsePrefix("100.64.0.0/10").Contains(a) // CGNAT
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || !strings.Contains(h, ".") {
		return true
	}
	for _, s := range []string{".local", ".lan", ".internal", ".home.arpa", ".localdomain", ".localhost", ".intranet", ".corp", ".home"} {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- runtime

type instRuntime struct {
	id    string
	kind  config.Kind
	iface string
	conf  string // WireGuard config path
	since time.Time
	log   *logbuf.Buffer
	stop  chan struct{}
	kick  chan struct{}

	// pieces; only touched while holding the instance's busy flag
	wgUp    bool
	xr      *xrayRunner
	api     *api.Server
	xrayBin string

	mu           sync.Mutex // status fields
	applied      *desired
	appliedGen   int64
	attemptedGen int64
	method       string
	lastErr      string
	appliedAt    time.Time
	applyCount   int // number of apply passes that changed something (tests)
	listMissing  bool
}

// setXR replaces the xray runner. The apply goroutine (holding the busy
// flag) is the only writer; status readers take rt.mu.
func (rt *instRuntime) setXR(x *xrayRunner) {
	rt.mu.Lock()
	rt.xr = x
	rt.mu.Unlock()
}

func (rt *instRuntime) kickApply() {
	select {
	case rt.kick <- struct{}{}:
	default:
	}
}

func (rt *instRuntime) record(nd *desired, gen int64, method, errText string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.attemptedGen = gen
	if nd != nil {
		rt.applied = nd
		rt.appliedGen = gen
		rt.appliedAt = time.Now()
	}
	if method != "" {
		rt.method = method
	}
	rt.lastErr = errText
}

// Start implements ctl.Controller.
func (e *Engine) Start(ctx context.Context, ref string) error {
	if e.offline() {
		return errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return err
	}
	return e.startID(in.ID)
}

func (e *Engine) startID(id string) error { return e.startIDWith(id, nil) }

// startIDWith starts an instance; adopt (optional) describes the interface a
// previous service process left up for an upgrade handoff.
func (e *Engine) startIDWith(id string, adopt *HandoffInstance) error {
	if err := e.acquire(id); err != nil {
		return err
	}
	defer e.release(id)
	if e.IsRunning(id) {
		return nil
	}
	if err := e.ensureAPIPort(id); err != nil {
		return err
	}
	d := e.Store.Snapshot()
	in := d.Instance(id)
	if in == nil {
		return notFound(T("instance", "实例"), id)
	}
	if err := e.checkInterfaceFree(in); err != nil {
		return err
	}
	log := e.logBuf(id)
	log.Addf(T("starting instance %s ...", "正在启动实例 %s ..."), in.Name)
	nd, err := buildDesired(d, in)
	if err != nil {
		log.Addf(T("start failed: %v", "启动失败: %v"), err)
		return err
	}
	rt := &instRuntime{id: id, kind: in.Kind, iface: in.Interface, conf: e.wgConfPath(in.Interface),
		since: time.Now(), log: log, stop: make(chan struct{}), kick: make(chan struct{}, 1)}
	if err := e.startPieces(rt, nd, adopt); err != nil {
		log.Addf(T("start failed: %v", "启动失败: %v"), err)
		return err
	}
	rt.record(nd, nd.gen, ctl.ApplyStart, "")
	e.mu.Lock()
	e.rts[id] = rt
	e.mu.Unlock()
	go e.applier(rt)
	if cur, ok := e.Store.Instance(id); ok && cur.Generation != nd.gen {
		rt.kickApply() // changed while starting
	}
	log.Add(T("instance started", "实例已启动"))
	if in.Kind == config.KindServer && e.fwRunner() != nil {
		go e.forwardAtStart(rt) // read-only; never blocks or fails the start
	}
	return nil
}

// ensureAPIPort allocates the instance's xray API port once.
func (e *Engine) ensureAPIPort(id string) error {
	in, ok := e.Store.Instance(id)
	if !ok || in.XrayAPIPort != 0 {
		return nil
	}
	_, err := e.mutate(func(d *config.Data) error {
		allocAPIPort(d, d.Instance(id))
		return nil
	})
	return err
}

// allocAPIPort picks a free local port not used by another instance.
func allocAPIPort(d *config.Data, in *config.Instance) {
	if in == nil || in.XrayAPIPort != 0 {
		return
	}
	used := map[int]bool{}
	for _, o := range d.Instances {
		used[o.XrayAPIPort] = true
		if o.Server != nil {
			used[o.Server.APIPort], used[o.Server.WGPort], used[o.Server.XrayPort] = true, true, true
		}
		if o.Client != nil {
			used[o.Client.LocalPort] = true
		}
	}
	for i := 0; i < 50; i++ {
		p, err := freePort()
		if err == nil && !used[p] {
			in.XrayAPIPort = p
			return
		}
	}
}

func (e *Engine) checkInterfaceFree(inst *config.Instance) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for oid, rt := range e.rts {
		if oid != inst.ID && rt.iface == inst.Interface {
			return ctl.Errorf(ctl.CodeConflict, T("interface name %s is used by another running instance", "接口名 %s 已被另一个运行中的实例使用"), inst.Interface)
		}
	}
	return nil
}

// startPieces brings up WireGuard, xray and the config service. With adopt
// (upgrade handoff), an interface the previous service process left up with
// the same desired state is taken over as is: only xray and the config
// service are started.
func (e *Engine) startPieces(rt *instRuntime, nd *desired, adopt *HandoffInstance) (err error) {
	m := e.wg()
	if err := m.Check(); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			e.stopPieces(rt)
		}
	}()
	if adopt != nil {
		if adopt.WGKey != "" && adopt.WGKey == nd.wgKey && adopt.Interface == nd.iface && m.IsUp(nd.iface) {
			rt.wgUp = true
			rt.log.Addf(T("upgrade handoff: took over WireGuard interface %s from the previous service process (configuration unchanged)",
				"升级交接：已从上一个服务进程接管 WireGuard 接口 %s（配置未变）"), nd.iface)
			if nd.xray != nil {
				if err = e.startXrayFast(rt, nd, true); err != nil {
					return err
				}
			}
			if nd.kind == config.KindServer {
				if err = e.startAPI(rt, nd); err != nil {
					return err
				}
			}
			return nil
		}
		if m.IsUp(adopt.Interface) {
			rt.log.Addf(T("upgrade handoff: the configuration of %s changed (or was not recorded); rebuilding the interface",
				"升级交接：%s 的配置已变化（或未记录），重建接口"), adopt.Interface)
			if derr := m.Down(adopt.Interface, e.wgConfPath(adopt.Interface)); derr != nil {
				rt.log.Addf(T("error while stopping: %v", "停止时出错: %v"), derr)
			}
		}
	}
	if err = wg.WriteFile(rt.conf, nd.conf.Render(false)); err != nil {
		return err
	}
	if nd.kind == config.KindClient && nd.xray != nil {
		if err = e.startXray(rt, nd); err != nil {
			return err
		}
	}
	if nd.kind == config.KindServer {
		rt.log.Addf(T("bringing up WireGuard interface %s (UDP %d) ...", "启动 WireGuard 接口 %s (UDP %d) ..."), nd.iface, nd.conf.ListenPort)
	} else {
		rt.log.Addf(T("bringing up WireGuard interface %s, address %s, endpoint %s ...", "启动 WireGuard 接口 %s，地址 %s，Endpoint %s ..."),
			nd.iface, strings.Join(nd.conf.Address, ","), nd.endpoint)
	}
	if err = m.Up(nd.iface, rt.conf); err != nil {
		return err
	}
	rt.wgUp = true
	if nd.kind == config.KindServer {
		if nd.xray != nil {
			if err = e.startXray(rt, nd); err != nil {
				return err
			}
		}
		if err = e.startAPI(rt, nd); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) startAPI(rt *instRuntime, nd *desired) error {
	s, err := api.Start(nd.apiPort, nd.apiCert, nd.apiKey, &registrar{e: e, id: rt.id}, rt.log.Addf)
	if err != nil {
		return err
	}
	rt.api = s
	rt.log.Addf(T("config service started (HTTPS, TCP %d)", "配置下发服务已启动 (HTTPS TCP %d)"), nd.apiPort)
	return nil
}

// writeXrayConfig validates the config with `xray run -test` on a temporary
// file and then atomically replaces the instance's config file, so the file
// always equals a valid desired state.
func (e *Engine) writeXrayConfig(bin, path string, cfg []byte) error {
	// xray picks the config format from the extension: keep ".json"
	tmp := strings.TrimSuffix(path, ".json") + ".new.json"
	if err := writeFile(tmp, cfg); err != nil {
		return err
	}
	if err := xray.Test(bin, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// checkXrayFiles fails clearly when a server's TLS certificate or key file
// cannot be read (xray reads them when it starts).
func checkXrayFiles(nd *desired) error {
	if p := xray.InboundFileProblems(nd.xrayInbound); len(p) > 0 {
		return errors.New(T("cannot start xray: ", "无法启动 xray：") + strings.Join(p, "; "))
	}
	return nil
}

func (e *Engine) startXray(rt *instRuntime, nd *desired) error { return e.startXrayFast(rt, nd, false) }

// startXrayFast starts xray; with reuse, a config file that already has the
// desired content (written and tested by the previous service process) is
// used as is, skipping the `xray run -test` round trip (upgrade handoff).
func (e *Engine) startXrayFast(rt *instRuntime, nd *desired, reuse bool) error {
	bin, err := e.XrayPath()
	if err != nil {
		return err
	}
	rt.xrayBin = bin
	if err := checkXrayFiles(nd); err != nil {
		return err
	}
	path := e.xrayConfPath(rt.id, "")
	if cur, rerr := os.ReadFile(path); !reuse || rerr != nil || !bytes.Equal(cur, nd.xray) {
		if err := e.writeXrayConfig(bin, path, nd.xray); err != nil {
			return err
		}
	}
	if rt.xr != nil { // left over from a failed apply pass
		rt.xr.stop()
		rt.setXR(nil)
	}
	x := &xrayRunner{bin: bin, path: path, pidFile: filepath.Join(e.runDir(), "xray-"+rt.id+".pid"), log: rt.log}
	if err := x.start(); err != nil {
		return err
	}
	rt.setXR(x)
	rt.log.Add(T("Xray started: ", "Xray 已启动：") + nd.xrayDesc)
	return nil
}

// stopPieces tears everything down (errors are logged and returned).
func (e *Engine) stopPieces(rt *instRuntime) error {
	var errs []string
	if rt.api != nil {
		_ = rt.api.Close()
		rt.api = nil
	}
	if rt.wgUp {
		if err := e.wg().Down(rt.iface, rt.conf); err != nil {
			errs = append(errs, err.Error())
		}
		rt.wgUp = false
	}
	if rt.xr != nil {
		rt.xr.stop()
		rt.setXR(nil)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Stop implements ctl.Controller.
func (e *Engine) Stop(ctx context.Context, ref string) error {
	if e.offline() {
		return errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return err
	}
	return e.stopID(in.ID)
}

func (e *Engine) stopID(id string) error {
	if err := e.acquire(id); err != nil {
		return err
	}
	defer e.release(id)
	return e.stopLocked(id)
}

func (e *Engine) stopLocked(id string) error {
	e.mu.Lock()
	rt := e.rts[id]
	delete(e.rts, id)
	delete(e.fw, id)
	e.mu.Unlock()
	if rt == nil {
		return nil
	}
	rt.log.Add(T("stopping instance ...", "正在停止实例 ..."))
	close(rt.stop)
	if err := e.stopPieces(rt); err != nil {
		rt.log.Addf(T("error while stopping: %v", "停止时出错: %v"), err)
		return err
	}
	rt.log.Add(T("instance stopped", "实例已停止"))
	return nil
}

// Restart implements ctl.Controller.
func (e *Engine) Restart(ctx context.Context, ref string) error {
	if e.offline() {
		return errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return err
	}
	if err := e.stopID(in.ID); err != nil {
		return err
	}
	return e.startID(in.ID)
}

// StopAll stops every instance.
func (e *Engine) StopAll() {
	e.mu.Lock()
	ids := make([]string, 0, len(e.rts))
	for id := range e.rts {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	var wgp sync.WaitGroup
	for _, id := range ids {
		wgp.Add(1)
		go func(id string) {
			defer wgp.Done()
			for i := 0; i < 100; i++ { // wait for a running apply pass
				if err := e.stopID(id); ctl.CodeOf(err) != ctl.CodeConflict {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}(id)
	}
	wgp.Wait()
}

// ---------------------------------------------------------------- apply queue

// applier runs once per running instance: it applies desired-state changes
// (debounced) and periodically checks the running xray against the model.
func (e *Engine) applier(rt *instRuntime) {
	tick := time.NewTicker(e.opts.ReconcileInterval)
	defer tick.Stop()
	for {
		select {
		case <-rt.stop:
			return
		case <-tick.C:
			e.periodic(rt)
			continue
		case <-rt.kick:
		}
		timer := time.NewTimer(e.opts.Debounce)
	debounce:
		for {
			select {
			case <-rt.stop:
				timer.Stop()
				return
			case <-rt.kick:
				timer.Reset(e.opts.Debounce)
			case <-timer.C:
				break debounce
			}
		}
		e.applyLatest(rt)
	}
}

// lockForApply takes the instance's busy flag for an apply pass; it gives up
// when the instance is being stopped.
func (e *Engine) lockForApply(rt *instRuntime) bool {
	for {
		e.mu.Lock()
		cur := e.rts[rt.id]
		if cur != rt {
			e.mu.Unlock()
			return false
		}
		if !e.busy[rt.id] {
			e.busy[rt.id] = true
			e.mu.Unlock()
			return true
		}
		e.mu.Unlock()
		select {
		case <-rt.stop:
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// applyLatest applies the latest desired generation.
func (e *Engine) applyLatest(rt *instRuntime) {
	if !e.lockForApply(rt) {
		return
	}
	defer e.release(rt.id)
	d := e.Store.Snapshot()
	in := d.Instance(rt.id)
	if in == nil {
		return
	}
	nd, err := buildDesired(d, in)
	if err != nil {
		rt.log.Addf(T("cannot apply changes: %v", "无法应用修改: %v"), err)
		rt.record(nil, in.Generation, "", err.Error())
		return
	}
	rt.mu.Lock()
	od := rt.applied
	rt.mu.Unlock()
	if od != nil && od.hash == nd.hash {
		rt.record(nd, in.Generation, "", "")
		return
	}
	rt.mu.Lock()
	rt.applyCount++
	rt.mu.Unlock()
	method, note, err := e.applyDiff(rt, od, nd)
	if err != nil {
		rt.log.Addf(T("applying generation %d failed: %v", "应用第 %d 代配置失败: %v"), in.Generation, err)
		rt.record(nil, in.Generation, method, err.Error())
		if !rt.wgUp {
			// a restart failed half-way: the next attempt starts from scratch
			rt.mu.Lock()
			rt.applied = nil
			rt.mu.Unlock()
		}
		return
	}
	rt.log.Addf(T("generation %d applied (%s)", "第 %d 代配置已应用（%s）"), in.Generation, method)
	rt.record(nd, in.Generation, method, note)
}

var methodRank = map[string]int{"": 0, ctl.ApplyNone: 0, ctl.ApplyHot: 1, ctl.ApplyRestart: 2}

// applyDiff moves the running instance from od to nd. It returns the apply
// method, an optional note (an error that was recovered by restarting) and
// an error if the instance could not be brought to nd.
func (e *Engine) applyDiff(rt *instRuntime, od, nd *desired) (method, note string, err error) {
	method = ctl.ApplyNone
	up := func(m string) {
		if methodRank[m] > methodRank[method] {
			method = m
		}
	}
	full := func(reason string) (string, string, error) {
		rt.log.Add(T("restarting the instance: ", "重启实例：") + reason)
		_ = e.stopPieces(rt)
		if rt.iface != nd.iface { // renamed: wg-quick and the tunnel service take the name from the file
			e.mu.Lock()
			rt.iface, rt.conf = nd.iface, e.wgConfPath(nd.iface)
			e.mu.Unlock()
		}
		if err := e.startPieces(rt, nd, nil); err != nil {
			return ctl.ApplyRestart, "", err
		}
		return ctl.ApplyRestart, note, nil
	}
	if od == nil || od.kind != nd.kind || od.iface != nd.iface || od.ifaceKey != nd.ifaceKey {
		return full(T("interface parameters changed", "接口参数已变化"))
	}
	m := e.wg()
	// 1. the WireGuard config file always reflects the desired state
	if err := wg.WriteFile(rt.conf, nd.conf.Render(false)); err != nil {
		return method, "", err
	}
	// 2. xray
	stopXrayAfter, rotate := false, false
	switch {
	case od.xray == nil && nd.xray != nil:
		if err := e.startXray(rt, nd); err != nil {
			return method, "", err
		}
		up(ctl.ApplyHot)
	case od.xray != nil && nd.xray == nil:
		stopXrayAfter = true // after the endpoint no longer points at it
	case !bytes.Equal(od.xray, nd.xray):
		mm, n, err := e.updateXray(rt, od, nd)
		if err != nil {
			return mm, "", err
		}
		note = n
		up(mm)
		// xray keeps an existing UDP session on the outbound it started
		// with, even after a hot update removed that outbound: move the
		// client's WireGuard to a new source port so its flow becomes a new
		// session through the new chain (a restarted xray has no old sessions)
		rotate = mm == ctl.ApplyHot && nd.kind == config.KindClient && wgOutboundChanged(od.layout, nd.layout)
	}
	// 3. peers
	if od.peersKey != nd.peersKey {
		if err := m.SyncPeers(nd.iface, nd.conf); err != nil {
			note = err.Error()
			return full(T("updating peers failed: ", "更新 peer 失败：") + err.Error())
		}
		rt.log.Add(T("WireGuard peers updated", "WireGuard peer 已更新"))
		up(ctl.ApplyHot)
	}
	// 4. client endpoint (direct <-> Xray, local port)
	if od.endpoint != nd.endpoint {
		if err := m.SetPeerEndpoint(nd.iface, nd.peerPub, nd.endpoint); err != nil {
			rt.log.Addf(T("changing the endpoint failed (%v); reconnecting the interface", "修改 Endpoint 失败（%v），重建接口"), err)
			note = err.Error()
			_ = m.Down(nd.iface, rt.conf)
			if err := m.Up(nd.iface, rt.conf); err != nil {
				rt.wgUp = false
				return ctl.ApplyRestart, "", err
			}
			up(ctl.ApplyRestart)
		} else {
			rt.log.Add(T("WireGuard endpoint -> ", "WireGuard Endpoint -> ") + nd.endpoint)
			up(ctl.ApplyHot)
		}
	} else if rotate {
		// (a changed endpoint already starts a new session)
		mm, err := e.rotateListenPort(rt, nd)
		if err != nil {
			return mm, "", err
		}
		up(mm)
	}
	if stopXrayAfter && rt.xr != nil {
		rt.xr.stop()
		rt.setXR(nil)
		rt.log.Add(T("Xray stopped", "Xray 已停止"))
		up(ctl.ApplyHot)
	}
	// 5. config service
	if nd.kind == config.KindServer && (od.apiPort != nd.apiPort || od.apiCert != nd.apiCert || od.apiKey != nd.apiKey) {
		if rt.api != nil {
			_ = rt.api.Close()
			rt.api = nil
		}
		if err := e.startAPI(rt, nd); err != nil {
			return ctl.ApplyRestart, "", err
		}
		up(ctl.ApplyRestart)
	}
	return method, note, nil
}

// updateXray applies a changed xray config: the file is replaced first, then
// outbounds/rules are reconciled through the API (hot). A change of the parts
// that cannot be reconciled, or any failure, restarts xray from the file.
func (e *Engine) updateXray(rt *instRuntime, od, nd *desired) (method, note string, err error) {
	if rt.xr == nil {
		if err := e.startXray(rt, nd); err != nil {
			return ctl.ApplyRestart, "", err
		}
		return ctl.ApplyRestart, "", nil
	}
	if err := checkXrayFiles(nd); err != nil {
		return ctl.ApplyNone, "", err
	}
	path := e.xrayConfPath(rt.id, "")
	if err := e.writeXrayConfig(rt.xr.bin, path, nd.xray); err != nil {
		return ctl.ApplyNone, "", err
	}
	restart := func(reason string) (string, string, error) {
		rt.log.Add(T("restarting xray: ", "重启 xray：") + reason)
		if err := rt.xr.restart(); err != nil {
			return ctl.ApplyRestart, "", err
		}
		return ctl.ApplyRestart, "", nil
	}
	if od.layout == nil || nd.layout == nil || od.layout.Static != nd.layout.Static {
		return restart(T("listener, log or API settings changed", "监听、日志或 API 设置已变化"))
	}
	if err := e.reconcileXray(rt, nd.layout, true); err != nil {
		m, _, rerr := restart(T("hot update failed: ", "热更新失败：") + err.Error())
		return m, T("hot update failed, restarted xray: ", "热更新失败，已重启 xray：") + err.Error(), rerr
	}
	return ctl.ApplyHot, "", nil
}

// wgOutboundChanged reports whether the outbounds the routing rules send
// traffic to differ between two layouts. Tags contain a hash of the whole
// chain behind an outbound, so any change of the relay chain shows up here.
func wgOutboundChanged(a, b *xray.Layout) bool {
	if a == nil || b == nil {
		return a != b
	}
	targets := func(l *xray.Layout) string {
		var t []string
		for _, r := range l.Rules {
			t = append(t, r.Deps...)
		}
		sort.Strings(t)
		return strings.Join(t, ",")
	}
	return targets(a) != targets(b)
}

// freeUDPPort returns a currently unused UDP port (all addresses).
func freeUDPPort() (int, error) {
	c, err := net.ListenPacket("udp", ":0")
	if err != nil {
		return 0, err
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port, nil
}

// rotateListenPort moves a client's WireGuard interface to a new random
// listen port after a hot change of the relay chain. xray's dokodemo-door
// keeps one UDP session per source address bound to the outbound chosen when
// it started, and removing that outbound does not end the session: without a
// new source port the tunnel would keep using the old relay indefinitely
// (WireGuard keepalives never let it idle out). The server peer follows the
// new port (roaming), so the WireGuard session survives. If the port cannot
// be changed the interface is reconnected instead.
func (e *Engine) rotateListenPort(rt *instRuntime, nd *desired) (string, error) {
	m := e.wg()
	var err error
	for i := 0; i < 3; i++ {
		var port int
		if port, err = freeUDPPort(); err != nil {
			continue
		}
		if err = m.SetListenPort(nd.iface, port); err == nil {
			rt.log.Addf(T("WireGuard listen port -> %d (moves the tunnel to the new relay chain)", "WireGuard 监听端口 -> %d（使隧道改走新的代理链）"), port)
			return ctl.ApplyHot, nil
		}
	}
	rt.log.Addf(T("changing the WireGuard listen port failed (%v); reconnecting the interface", "修改 WireGuard 监听端口失败（%v），重建接口"), err)
	_ = m.Down(nd.iface, rt.conf)
	if err := m.Up(nd.iface, rt.conf); err != nil {
		rt.wgUp = false
		return ctl.ApplyRestart, err
	}
	return ctl.ApplyRestart, nil
}

// XrayAPI is the subset of the xray API used for hot updates.
type XrayAPI interface {
	AddOutbounds(ctx context.Context, items []json.RawMessage) error
	RemoveOutbounds(ctx context.Context, tags []string) error
	AddRules(ctx context.Context, rules []json.RawMessage) error
	RemoveRules(ctx context.Context, tags []string) error
	List(ctx context.Context) (*xray.Actual, error)
}

func (e *Engine) xrayAPI(rt *instRuntime) XrayAPI {
	port := 0
	if in, ok := e.Store.Instance(rt.id); ok {
		port = in.XrayAPIPort
	}
	if e.opts.XrayAPI != nil {
		return e.opts.XrayAPI(rt.xrayBin, port)
	}
	return xray.NewAPIClient(rt.xrayBin, port)
}

func actualFromLayout(l *xray.Layout) *xray.Actual {
	a := &xray.Actual{Inbounds: l.Inbounds}
	for _, it := range l.Outbounds {
		a.Outbounds = append(a.Outbounds, xray.Item{Tag: it.Tag, Deps: it.Deps})
	}
	for _, it := range l.Rules {
		a.Rules = append(a.Rules, it.Tag)
	}
	return a
}

// reconcileXray brings the running xray's outbounds and rules to `want`
// (make-before-break order) and verifies the result.
func (e *Engine) reconcileXray(rt *instRuntime, want *xray.Layout, verbose bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := e.xrayAPI(rt)
	act, err := c.List(ctx)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "unknown command") {
			return err
		}
		// listing is not supported by this xray: trust the in-memory model
		rt.mu.Lock()
		rt.listMissing = true
		prev := rt.applied
		rt.mu.Unlock()
		if prev == nil || prev.layout == nil {
			return err
		}
		act = actualFromLayout(prev.layout)
	}
	if !xray.InboundsMatch(want, act) {
		return errors.New(T("running inbounds differ from the config", "运行中的入站与配置不一致"))
	}
	ops := xray.Reconcile(want, act)
	if ops.Empty() {
		return nil
	}
	raws := func(items []xray.Item) []json.RawMessage {
		var r []json.RawMessage
		for _, it := range items {
			r = append(r, it.Raw)
		}
		return r
	}
	if err := c.AddOutbounds(ctx, raws(ops.AddOutbounds)); err != nil {
		return err
	}
	if err := c.AddRules(ctx, raws(ops.AddRules)); err != nil {
		return err
	}
	if err := c.RemoveRules(ctx, ops.RemoveRules); err != nil {
		return err
	}
	if err := c.RemoveOutbounds(ctx, ops.RemoveOutbounds); err != nil {
		return err
	}
	rt.mu.Lock()
	listMissing := rt.listMissing
	rt.mu.Unlock()
	if !listMissing {
		after, err := c.List(ctx)
		if err != nil {
			return err
		}
		if rest := xray.Reconcile(want, after); !rest.Empty() {
			return errors.New(T("xray state does not match after the update", "更新后 xray 状态与期望不一致"))
		}
	}
	if verbose {
		rt.log.Addf(T("xray hot update: +%d/-%d outbound(s), +%d/-%d rule(s)", "xray 热更新：出站 +%d/-%d，路由规则 +%d/-%d"),
			len(ops.AddOutbounds), len(ops.RemoveOutbounds), len(ops.AddRules), len(ops.RemoveRules))
	} else {
		rt.log.Addf(T("xray drifted from the config and was repaired: +%d/-%d outbound(s), +%d/-%d rule(s)", "xray 与配置不一致，已修复：出站 +%d/-%d，路由规则 +%d/-%d"),
			len(ops.AddOutbounds), len(ops.RemoveOutbounds), len(ops.AddRules), len(ops.RemoveRules))
	}
	return nil
}

// periodic checks the running xray against the applied model (every
// ReconcileInterval) and repairs drift, restarting xray if that fails.
func (e *Engine) periodic(rt *instRuntime) {
	if !e.lockForApply(rt) {
		return
	}
	defer e.release(rt.id)
	rt.mu.Lock()
	prev, listMissing, appliedGen := rt.applied, rt.listMissing, rt.appliedGen
	rt.mu.Unlock()
	if in, ok := e.Store.Instance(rt.id); ok && (prev == nil || appliedGen < in.Generation) {
		// the last apply failed (or is pending): retry it instead of
		// repairing towards an outdated model
		rt.kickApply()
		return
	}
	if listMissing || prev == nil || prev.layout == nil || rt.xr == nil || !rt.xr.running() {
		return
	}
	if err := e.reconcileXray(rt, prev.layout, false); err != nil {
		rt.log.Addf(T("xray check failed (%v); restarting xray", "xray 核对失败（%v），重启 xray"), err)
		note := T("xray check failed, restarted xray: ", "xray 核对失败，已重启 xray：") + err.Error()
		if rerr := rt.xr.restart(); rerr != nil {
			note += "; " + rerr.Error()
		}
		rt.mu.Lock()
		rt.method, rt.lastErr = ctl.ApplyRestart, note
		rt.mu.Unlock()
	}
}

// ReconcileNow runs the periodic xray check immediately (tests, diagnostics).
func (e *Engine) ReconcileNow(id string) {
	e.mu.Lock()
	rt := e.rts[id]
	e.mu.Unlock()
	if rt != nil {
		e.periodic(rt)
	}
}
