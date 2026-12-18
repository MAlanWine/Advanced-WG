// Package core is the runtime engine: it starts/stops instances and wires
// WireGuard, Xray and the config-distribution service together.
package core

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
	"advancedwg/internal/logbuf"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

var T = i18n.T

// Lock order: Store may be called while holding e.mu, but Store.Update
// callbacks must never call back into the engine.

// Engine is the runtime engine.
type Engine struct {
	Store *config.Store

	mu     sync.Mutex
	rts    map[string]*instRuntime
	busy   map[string]bool
	logs   map[string]*logbuf.Buffer
	mirror io.Writer
}

type instRuntime struct {
	kind   config.Kind
	iface  string
	conf   string
	since  time.Time
	api    *api.Server
	stop   chan struct{}
	xmu    sync.Mutex
	xray   *xray.Process
	xrayOK bool
}

func (r *instRuntime) getXray() *xray.Process {
	r.xmu.Lock()
	defer r.xmu.Unlock()
	return r.xray
}

func (r *instRuntime) setXray(p *xray.Process) {
	r.xmu.Lock()
	defer r.xmu.Unlock()
	r.xray = p
}

// Status is an instance's runtime status.
type Status struct {
	Running     bool
	Busy        bool
	Since       time.Time
	HasXray     bool
	XrayRunning bool
}

// New creates an engine.
func New(st *config.Store) *Engine {
	return &Engine{Store: st, rts: map[string]*instRuntime{}, busy: map[string]bool{}, logs: map[string]*logbuf.Buffer{}}
}

// SetMirror copies every instance log to w as well (daemon mode).
func (e *Engine) SetMirror(w io.Writer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mirror = w
	for id, b := range e.logs {
		b.SetMirror(w, id)
	}
}

// Logs returns an instance's log buffer.
func (e *Engine) Logs(id string) *logbuf.Buffer {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.logs[id]
	if !ok {
		b = logbuf.New(1000)
		if e.mirror != nil {
			name := id
			if in, ok := e.Store.Instance(id); ok {
				name = in.Name
			}
			b.SetMirror(e.mirror, name)
		}
		e.logs[id] = b
	}
	return b
}

// WGManager builds a WireGuard manager from the settings.
func (e *Engine) WGManager() *wg.Manager {
	s := e.Store.Settings()
	return &wg.Manager{QuickPath: s.WGQuickPath, WGPath: s.WGPath}
}

// XrayPath locates the xray executable.
func (e *Engine) XrayPath() (string, error) {
	s := e.Store.Settings()
	if s.XrayPath != "" {
		if _, err := os.Stat(s.XrayPath); err != nil {
			return "", fmt.Errorf(T("xray path from settings does not exist: %s", "设置中的 xray 路径不存在: %s"), s.XrayPath)
		}
		return s.XrayPath, nil
	}
	name := "xray"
	if runtime.GOOS == "windows" {
		name = "xray.exe"
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	cands := []string{filepath.Join(e.Store.Dir(), "bin", name)}
	if exe, err := os.Executable(); err == nil {
		cands = append([]string{filepath.Join(filepath.Dir(exe), name)}, cands...)
	}
	if runtime.GOOS != "windows" {
		cands = append(cands, "/usr/local/bin/xray", "/opt/homebrew/bin/xray", "/usr/bin/xray")
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New(T("xray not found: install Xray-core and put it in PATH or next to this program, or set its path in Settings",
		"未找到 xray：请安装 Xray-core 并加入 PATH、放在本程序同目录，或在「设置」中指定路径"))
}

func (e *Engine) wgConfPath(iface string) string {
	return filepath.Join(e.Store.Dir(), "wg", iface+".conf")
}

func (e *Engine) xrayConfPath(id, suffix string) string {
	return filepath.Join(e.Store.Dir(), "xray", id+suffix+".json")
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// Status returns an instance's status.
func (e *Engine) Status(id string) Status {
	e.mu.Lock()
	rt := e.rts[id]
	busy := e.busy[id]
	e.mu.Unlock()
	st := Status{Busy: busy}
	if rt == nil {
		return st
	}
	st.Running = true
	st.Since = rt.since
	if p := rt.getXray(); p != nil || rt.xrayOK {
		st.HasXray = true
		if p != nil {
			exited, _ := p.Exited()
			st.XrayRunning = !exited
		}
	}
	return st
}

// IsRunning reports whether the instance is running.
func (e *Engine) IsRunning(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rts[id] != nil
}

// RunningCount is the number of running instances.
func (e *Engine) RunningCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.rts)
}

func (e *Engine) acquire(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[id] {
		return errors.New(T("this instance is busy with another operation, please wait", "该实例正在执行其它操作，请稍候"))
	}
	e.busy[id] = true
	return nil
}

func (e *Engine) release(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.busy, id)
}

// Start starts an instance.
func (e *Engine) Start(id string) error {
	if err := e.acquire(id); err != nil {
		return err
	}
	defer e.release(id)
	if e.IsRunning(id) {
		return nil
	}
	inst, ok := e.Store.Instance(id)
	if !ok {
		return errors.New(T("instance not found", "实例不存在"))
	}
	if err := e.checkInterfaceFree(inst); err != nil {
		return err
	}
	log := e.Logs(id)
	log.Addf(T("starting instance %s ...", "正在启动实例 %s ..."), inst.Name)
	var (
		rt  *instRuntime
		err error
	)
	switch inst.Kind {
	case config.KindServer:
		rt, err = e.startServer(inst, log)
	case config.KindClient:
		rt, err = e.startClient(inst, log)
	default:
		err = fmt.Errorf("unknown instance kind %q", inst.Kind)
	}
	if err != nil {
		log.Addf(T("start failed: %v", "启动失败: %v"), err)
		return err
	}
	e.mu.Lock()
	e.rts[id] = rt
	e.mu.Unlock()
	log.Add(T("instance started", "实例已启动"))
	return nil
}

func (e *Engine) checkInterfaceFree(inst *config.Instance) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for oid, rt := range e.rts {
		if oid != inst.ID && rt.iface == inst.Interface {
			return fmt.Errorf(T("interface name %s is used by another running instance", "接口名 %s 已被另一个运行中的实例使用"), inst.Interface)
		}
	}
	return nil
}

// Stop stops an instance.
func (e *Engine) Stop(id string) error {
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
	e.mu.Unlock()
	if rt == nil {
		return nil
	}
	log := e.Logs(id)
	log.Add(T("stopping instance ...", "正在停止实例 ..."))
	close(rt.stop)
	var errs []string
	if rt.api != nil {
		_ = rt.api.Close()
	}
	if err := e.WGManager().Down(rt.iface, rt.conf); err != nil {
		errs = append(errs, err.Error())
	}
	if p := rt.getXray(); p != nil {
		p.Stop()
	}
	if len(errs) > 0 {
		err := errors.New(strings.Join(errs, "; "))
		log.Addf(T("error while stopping: %v", "停止时出错: %v"), err)
		return err
	}
	log.Add(T("instance stopped", "实例已停止"))
	return nil
}

// Restart restarts an instance.
func (e *Engine) Restart(id string) error {
	if err := e.Stop(id); err != nil {
		return err
	}
	return e.Start(id)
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
			_ = e.Stop(id)
		}(id)
	}
	wgp.Wait()
}

// Delete removes an instance (stopping it first if running).
func (e *Engine) Delete(id string) error {
	inst, ok := e.Store.Instance(id)
	if !ok {
		return nil
	}
	if err := e.Stop(id); err != nil {
		return err
	}
	if err := e.Store.Update(func(d *config.Data) error { d.RemoveInstance(id); return nil }); err != nil {
		return err
	}
	_ = os.Remove(e.wgConfPath(inst.Interface))
	_ = os.Remove(e.xrayConfPath(id, ""))
	e.mu.Lock()
	delete(e.logs, id)
	e.mu.Unlock()
	return nil
}

// ---------------------------------------------------------------- server

func serverWGConf(inst *config.Instance) (*wg.Conf, error) {
	sc := inst.Server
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
		c.Peers = append(c.Peers, wg.PeerConf{
			Comment: peer.Name, PublicKey: peer.PublicKey, PresharedKey: peer.PresharedKey,
			AllowedIPs: peer.IP + "/32",
		})
	}
	return c, nil
}

func (e *Engine) startServer(inst *config.Instance, log *logbuf.Buffer) (rt *instRuntime, err error) {
	sc := inst.Server
	m := e.WGManager()
	if err := m.Check(); err != nil {
		return nil, err
	}
	rt = &instRuntime{kind: inst.Kind, iface: inst.Interface, conf: e.wgConfPath(inst.Interface), since: time.Now(), stop: make(chan struct{})}
	defer func() {
		if err != nil {
			close(rt.stop)
			if rt.api != nil {
				_ = rt.api.Close()
			}
			if p := rt.getXray(); p != nil {
				p.Stop()
			}
			_ = m.Down(rt.iface, rt.conf)
		}
	}()

	conf, err := serverWGConf(inst)
	if err != nil {
		return rt, err
	}
	if err = wg.WriteFile(rt.conf, conf.Render(false)); err != nil {
		return rt, err
	}
	log.Addf(T("bringing up WireGuard interface %s (UDP %d) ...", "启动 WireGuard 接口 %s (UDP %d) ..."), inst.Interface, sc.WGPort)
	if err = m.Up(inst.Interface, rt.conf); err != nil {
		return rt, err
	}

	if sc.XrayEnabled {
		var bin string
		if bin, err = e.XrayPath(); err != nil {
			return rt, err
		}
		cfg, cerr := xray.BuildServerConfig(xray.ServerParams{
			Port: sc.XrayPort, WGPort: sc.WGPort, UUID: sc.XrayUUID, Security: sc.XraySecurity,
			PrivateKey: sc.RealityPrivateKey, Dest: sc.RealityDest, SNI: sc.RealitySNI, ShortID: sc.RealityShortID,
			LogLevel: e.Store.Settings().XrayLogLevel,
		})
		if cerr != nil {
			return rt, cerr
		}
		path := e.xrayConfPath(inst.ID, "")
		if err = writeFile(path, cfg); err != nil {
			return rt, err
		}
		if err = e.startXray(rt, bin, path, log); err != nil {
			return rt, err
		}
		log.Addf(T("Xray inbound started (TCP %d, %s)", "Xray 入站已启动 (TCP %d, %s)"), sc.XrayPort, sc.XraySecurity)
	}

	rt.api, err = api.Start(sc.APIPort, sc.TLSCert, sc.TLSKey, &registrar{e: e, id: inst.ID}, log.Addf)
	if err != nil {
		return rt, err
	}
	log.Addf(T("config service started (HTTPS, TCP %d)", "配置下发服务已启动 (HTTPS TCP %d)"), sc.APIPort)
	return rt, nil
}

// startXray validates and starts xray, and restarts it if it exits unexpectedly.
func (e *Engine) startXray(rt *instRuntime, bin, path string, log *logbuf.Buffer) error {
	if err := xray.Test(bin, path); err != nil {
		return err
	}
	p, err := xray.Start(bin, path, log)
	if err != nil {
		return err
	}
	rt.setXray(p)
	rt.xrayOK = true
	go func() {
		for {
			cur := rt.getXray()
			select {
			case <-rt.stop:
				return
			case <-cur.Done():
			}
			_, werr := cur.Exited()
			log.Addf(T("xray exited unexpectedly (%v), restarting in 3s", "xray 进程意外退出 (%v)，3 秒后重启"), werr)
			for {
				select {
				case <-rt.stop:
					return
				case <-time.After(3 * time.Second):
				}
				np, err := xray.Start(bin, path, log)
				if err == nil {
					rt.setXray(np)
					log.Add(T("xray restarted", "xray 已重启"))
					break
				}
				log.Addf(T("xray restart failed: %v", "xray 重启失败: %v"), err)
			}
		}
	}()
	return nil
}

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
	changed := false
	err := r.e.Store.Update(func(d *config.Data) error {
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
			changed = true
		} else if peer.Name != name {
			peer.Name = name
			changed = true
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
		if sc.XrayEnabled {
			rc.Xray = &config.XrayParams{
				Port: sc.XrayPort, Protocol: "vless", UUID: sc.XrayUUID, Security: sc.XraySecurity,
				PublicKey: sc.RealityPublicKey, SNI: sc.RealitySNI, ShortID: sc.RealityShortID, Fingerprint: "chrome",
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		if err := r.e.SyncServerPeers(r.id); err != nil {
			r.e.Logs(r.id).Addf(T("failed to sync WireGuard peers: %v", "同步 WireGuard peer 失败: %v"), err)
		}
	}
	return rc, nil
}

// SyncServerPeers rewrites the server's WireGuard config and, if running,
// hot-applies the peers with `wg syncconf`.
func (e *Engine) SyncServerPeers(id string) error {
	inst, ok := e.Store.Instance(id)
	if !ok || inst.Server == nil {
		return errors.New(T("instance not found", "实例不存在"))
	}
	conf, err := serverWGConf(inst)
	if err != nil {
		return err
	}
	path := e.wgConfPath(inst.Interface)
	if err := wg.WriteFile(path, conf.Render(false)); err != nil {
		return err
	}
	if !e.IsRunning(id) {
		return nil
	}
	stripped := filepath.Join(e.Store.Dir(), "wg", inst.Interface+".sync")
	if err := wg.WriteFile(stripped, conf.Render(true)); err != nil {
		return err
	}
	defer os.Remove(stripped)
	return e.WGManager().SyncConf(inst.Interface, stripped)
}

// RemovePeer removes a client from a server.
func (e *Engine) RemovePeer(id, pubKey string) error {
	err := e.Store.Update(func(d *config.Data) error {
		inst := d.Instance(id)
		if inst == nil || inst.Server == nil {
			return errors.New(T("instance not found", "实例不存在"))
		}
		out := inst.Server.Peers[:0]
		for _, p := range inst.Server.Peers {
			if p.PublicKey != pubKey {
				out = append(out, p)
			}
		}
		inst.Server.Peers = out
		return nil
	})
	if err != nil {
		return err
	}
	return e.SyncServerPeers(id)
}

// RegenerateToken issues a new access token (already-registered clients are unaffected).
func (e *Engine) RegenerateToken(id string) (string, error) {
	tok := NewToken()
	err := e.Store.Update(func(d *config.Data) error {
		inst := d.Instance(id)
		if inst == nil || inst.Server == nil {
			return errors.New(T("instance not found", "实例不存在"))
		}
		inst.Server.Token = tok
		return nil
	})
	return tok, err
}

// PeerStats queries the WireGuard peer state of a running instance.
func (e *Engine) PeerStats(id string) (map[string]wg.PeerStatus, error) {
	e.mu.Lock()
	rt := e.rts[id]
	e.mu.Unlock()
	if rt == nil {
		return nil, nil
	}
	return e.WGManager().Show(rt.iface)
}

// ---------------------------------------------------------------- client

func (e *Engine) chainNodes(ids []string) ([]*config.Node, error) {
	var out []*config.Node
	for _, id := range ids {
		n, ok := e.Store.Node(id)
		if !ok {
			return nil, fmt.Errorf(T("relay node %s no longer exists", "代理链中的节点 %s 已不存在"), id)
		}
		out = append(out, n)
	}
	return out, nil
}

func (e *Engine) startClient(inst *config.Instance, log *logbuf.Buffer) (rt *instRuntime, err error) {
	cc := inst.Client
	rc := cc.Received
	if rc == nil {
		return nil, errors.New(T("no config from the server yet; press f on the instance page to fetch it",
			"尚未从服务端获取配置，请先在实例详情中按 f 获取配置"))
	}
	m := e.WGManager()
	if err := m.Check(); err != nil {
		return nil, err
	}
	rt = &instRuntime{kind: inst.Kind, iface: inst.Interface, conf: e.wgConfPath(inst.Interface), since: time.Now(), stop: make(chan struct{})}
	defer func() {
		if err != nil {
			close(rt.stop)
			_ = m.Down(rt.iface, rt.conf)
			if p := rt.getXray(); p != nil {
				p.Stop()
			}
		}
	}()

	endpoint := net.JoinHostPort(cc.ServerHost, strconv.Itoa(rc.WGPort))
	mtu := rc.MTU
	if cc.Mode == config.ModeXray {
		if rc.Xray == nil {
			return rt, errors.New(T("the server has Xray disabled; the Xray connection mode is unavailable",
				"服务端未启用 Xray，无法使用 Xray 连接方式"))
		}
		nodes, cerr := e.chainNodes(cc.Chain)
		if cerr != nil {
			return rt, cerr
		}
		bin, cerr := e.XrayPath()
		if cerr != nil {
			return rt, cerr
		}
		cfg, cerr := xray.BuildClientConfig(xray.ClientParams{
			LocalPort: cc.LocalPort, WGPort: rc.WGPort, ServerHost: cc.ServerHost,
			Server: *rc.Xray, Chain: nodes, LogLevel: e.Store.Settings().XrayLogLevel,
		})
		if cerr != nil {
			return rt, cerr
		}
		path := e.xrayConfPath(inst.ID, "")
		if err = writeFile(path, cfg); err != nil {
			return rt, err
		}
		if err = e.startXray(rt, bin, path, log); err != nil {
			return rt, err
		}
		desc := T("server (direct)", "直连服务端")
		if len(nodes) > 0 {
			var names []string
			for _, n := range nodes {
				names = append(names, n.Name)
			}
			desc = T("relay chain ", "代理链 ") + strings.Join(names, " -> ") + " -> " + T("server", "服务端")
		}
		log.Addf(T("Xray started: 127.0.0.1:%d/udp -> %s", "Xray 已启动：127.0.0.1:%d/udp -> %s"), cc.LocalPort, desc)
		endpoint = net.JoinHostPort("127.0.0.1", strconv.Itoa(cc.LocalPort))
		if mtu == 0 || mtu > 1280 {
			mtu = 1280 // smaller MTU inside the Xray tunnel
		}
	}

	conf := &wg.Conf{
		PrivateKey: cc.PrivateKey,
		Address:    []string{rc.Address},
		MTU:        mtu,
		Peers: []wg.PeerConf{{
			Comment: "server " + cc.ServerHost, PublicKey: rc.ServerPublicKey, PresharedKey: rc.PresharedKey,
			AllowedIPs: rc.Subnet, Endpoint: endpoint, Keepalive: rc.Keepalive,
		}},
	}
	if err = wg.WriteFile(rt.conf, conf.Render(false)); err != nil {
		return rt, err
	}
	log.Addf(T("bringing up WireGuard interface %s, address %s, endpoint %s ...", "启动 WireGuard 接口 %s，地址 %s，Endpoint %s ..."),
		inst.Interface, rc.Address, endpoint)
	if err = m.Up(inst.Interface, rt.conf); err != nil {
		return rt, err
	}
	return rt, nil
}

// FetchClientConfig authenticates with the server and fetches the config. If the
// instance is running it is restarted to apply the new config.
func (e *Engine) FetchClientConfig(id string) (string, error) {
	inst, ok := e.Store.Instance(id)
	if !ok || inst.Client == nil {
		return "", errors.New(T("instance not found", "实例不存在"))
	}
	cc := inst.Client
	log := e.Logs(id)
	if cc.ServerHost == "" || cc.Token == "" {
		return "", errors.New(T("fill in the server address and access token first", "请先填写服务器地址和接入令牌"))
	}

	var dial api.DialFunc
	if cc.Mode == config.ModeXray && len(cc.Chain) > 0 {
		d, cleanup, err := e.chainDialer(id, cc.Chain, log)
		if err != nil {
			return "", err
		}
		defer cleanup()
		dial = d
		log.Add(T("connecting to the server through the relay chain ...", "经由代理链连接服务端 ..."))
	}

	host, _ := os.Hostname()
	req := api.RegisterRequest{Token: cc.Token, Name: inst.Name + "@" + host, PublicKey: cc.PublicKey, Version: Version}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	log.Addf(T("fetching config from %s ...", "连接 %s 获取配置 ..."), net.JoinHostPort(cc.ServerHost, strconv.Itoa(cc.APIPort)))
	rc, fp, err := api.Register(ctx, cc.ServerHost, cc.APIPort, cc.Fingerprint, req, dial)
	if err != nil {
		log.Addf(T("fetching config failed: %v", "获取配置失败: %v"), err)
		return "", err
	}
	pinned := false
	err = e.Store.Update(func(d *config.Data) error {
		in := d.Instance(id)
		if in == nil || in.Client == nil {
			return errors.New(T("instance not found", "实例不存在"))
		}
		in.Client.Received = rc
		if in.Client.Fingerprint == "" {
			in.Client.Fingerprint = fp
			pinned = true
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	msg := T("config received, assigned address ", "已获取配置，分配地址 ") + rc.Address
	if rc.Xray == nil {
		msg += T(" (server has Xray disabled)", "（服务端未启用 Xray）")
	}
	if pinned {
		msg += T("; server certificate fingerprint trusted and pinned: ", "；已信任并固定服务端证书指纹 ") + api.ShortFingerprint(fp)
	}
	log.Add(msg)
	if e.IsRunning(id) {
		if err := e.Restart(id); err != nil {
			return msg, fmt.Errorf(T("config updated, but restart failed: %w", "配置已更新，但重启失败: %w"), err)
		}
		msg += T(", connection restarted", "，已重启连接")
	}
	return msg, nil
}

// chainDialer starts a temporary xray (local SOCKS5 -> relay chain) and returns
// a dial function that goes through it.
func (e *Engine) chainDialer(id string, chain []string, log *logbuf.Buffer) (api.DialFunc, func(), error) {
	nodes, err := e.chainNodes(chain)
	if err != nil {
		return nil, nil, err
	}
	bin, err := e.XrayPath()
	if err != nil {
		return nil, nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, nil, err
	}
	cfg, err := xray.BuildProxyConfig(port, nodes, e.Store.Settings().XrayLogLevel)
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
	p, err := xray.Start(bin, path, log)
	if err != nil {
		os.Remove(path)
		return nil, nil, err
	}
	cleanup := func() { p.Stop(); os.Remove(path) }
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

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// ---------------------------------------------------------------- helpers

// TestNodeLatency measures the TCP connect time to a node.
func TestNodeLatency(n *config.Node) (time.Duration, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", net.JoinHostPort(n.Address, strconv.Itoa(n.Port)), 5*time.Second)
	if err != nil {
		return 0, err
	}
	c.Close()
	return time.Since(start), nil
}

// LocalAddresses lists non-loopback local IPs (a hint for the server address clients should use).
func LocalAddresses() []string {
	var out []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}
