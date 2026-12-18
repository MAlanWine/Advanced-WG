// Package core 是运行时引擎：负责启动/停止实例，把 WireGuard、Xray 与配置下发服务串联起来。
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
	"advancedwg/internal/logbuf"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// 锁顺序约定：可以在持有 e.mu 时调用 Store，但 Store.Update 回调中绝不调用引擎方法。

// Engine 运行时引擎。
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

// Status 实例运行状态。
type Status struct {
	Running     bool
	Busy        bool
	Since       time.Time
	HasXray     bool
	XrayRunning bool
}

// New 创建引擎。
func New(st *config.Store) *Engine {
	return &Engine{Store: st, rts: map[string]*instRuntime{}, busy: map[string]bool{}, logs: map[string]*logbuf.Buffer{}}
}

// SetMirror 把所有实例日志同时输出到 w（daemon 模式）。
func (e *Engine) SetMirror(w io.Writer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mirror = w
	for id, b := range e.logs {
		b.SetMirror(w, id)
	}
}

// Logs 返回实例日志缓冲区。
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

// WGManager 根据设置构造 WireGuard 管理器。
func (e *Engine) WGManager() *wg.Manager {
	s := e.Store.Settings()
	return &wg.Manager{QuickPath: s.WGQuickPath, WGPath: s.WGPath}
}

// XrayPath 查找 xray 可执行文件。
func (e *Engine) XrayPath() (string, error) {
	s := e.Store.Settings()
	if s.XrayPath != "" {
		if _, err := os.Stat(s.XrayPath); err != nil {
			return "", fmt.Errorf("设置中的 xray 路径不存在: %s", s.XrayPath)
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
	return "", errors.New("未找到 xray：请安装 Xray-core 并加入 PATH、放在本程序同目录，或在「设置」中指定路径")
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

// Status 返回实例状态。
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

// IsRunning 实例是否运行中。
func (e *Engine) IsRunning(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rts[id] != nil
}

// RunningCount 运行中的实例数量。
func (e *Engine) RunningCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.rts)
}

func (e *Engine) acquire(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[id] {
		return errors.New("该实例正在执行其它操作，请稍候")
	}
	e.busy[id] = true
	return nil
}

func (e *Engine) release(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.busy, id)
}

// Start 启动实例。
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
		return errors.New("实例不存在")
	}
	if err := e.checkInterfaceFree(inst); err != nil {
		return err
	}
	log := e.Logs(id)
	log.Addf("正在启动实例 %s …", inst.Name)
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
		err = fmt.Errorf("未知实例类型 %q", inst.Kind)
	}
	if err != nil {
		log.Addf("启动失败: %v", err)
		return err
	}
	e.mu.Lock()
	e.rts[id] = rt
	e.mu.Unlock()
	log.Add("实例已启动")
	return nil
}

func (e *Engine) checkInterfaceFree(inst *config.Instance) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for oid, rt := range e.rts {
		if oid != inst.ID && rt.iface == inst.Interface {
			return fmt.Errorf("接口名 %s 已被另一个运行中的实例使用", inst.Interface)
		}
	}
	return nil
}

// Stop 停止实例。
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
	log.Add("正在停止实例 …")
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
		log.Addf("停止时出错: %v", err)
		return err
	}
	log.Add("实例已停止")
	return nil
}

// Restart 重启实例。
func (e *Engine) Restart(id string) error {
	if err := e.Stop(id); err != nil {
		return err
	}
	return e.Start(id)
}

// StopAll 停止所有实例。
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

// Delete 删除实例（运行中会先停止）。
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

// ---------------------------------------------------------------- 服务端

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
	log.Addf("启动 WireGuard 接口 %s (UDP %d) …", inst.Interface, sc.WGPort)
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
		log.Addf("Xray 入站已启动 (TCP %d, %s)", sc.XrayPort, sc.XraySecurity)
	}

	rt.api, err = api.Start(sc.APIPort, sc.TLSCert, sc.TLSKey, &registrar{e: e, id: inst.ID}, log.Addf)
	if err != nil {
		return rt, err
	}
	log.Addf("配置下发服务已启动 (HTTPS TCP %d)", sc.APIPort)
	return rt, nil
}

// startXray 校验并启动 xray，并在其意外退出时自动重启。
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
			log.Addf("xray 进程意外退出 (%v)，3 秒后重启", werr)
			for {
				select {
				case <-rt.stop:
					return
				case <-time.After(3 * time.Second):
				}
				np, err := xray.Start(bin, path, log)
				if err == nil {
					rt.setXray(np)
					log.Add("xray 已重启")
					break
				}
				log.Addf("xray 重启失败: %v", err)
			}
		}
	}()
	return nil
}

// registrar 实现 api.Handler。
type registrar struct {
	e  *Engine
	id string
}

func (r *registrar) Register(req api.RegisterRequest, remoteIP string) (*config.ReceivedConfig, error) {
	if !wg.ValidKey(req.PublicKey) {
		return nil, &api.BadRequestError{Msg: "无效的 WireGuard 公钥"}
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
			return errors.New("实例不存在")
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
			r.e.Logs(r.id).Addf("同步 WireGuard peer 失败: %v", err)
		}
	}
	return rc, nil
}

// SyncServerPeers 重写服务端 WG 配置；若实例在运行则用 wg syncconf 热更新 peer。
func (e *Engine) SyncServerPeers(id string) error {
	inst, ok := e.Store.Instance(id)
	if !ok || inst.Server == nil {
		return errors.New("实例不存在")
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

// RemovePeer 删除服务端的一个客户端。
func (e *Engine) RemovePeer(id, pubKey string) error {
	err := e.Store.Update(func(d *config.Data) error {
		inst := d.Instance(id)
		if inst == nil || inst.Server == nil {
			return errors.New("实例不存在")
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

// RegenerateToken 重新生成接入令牌（已注册的客户端不受影响）。
func (e *Engine) RegenerateToken(id string) (string, error) {
	tok := NewToken()
	err := e.Store.Update(func(d *config.Data) error {
		inst := d.Instance(id)
		if inst == nil || inst.Server == nil {
			return errors.New("实例不存在")
		}
		inst.Server.Token = tok
		return nil
	})
	return tok, err
}

// PeerStats 查询运行中实例的 WireGuard peer 状态。
func (e *Engine) PeerStats(id string) (map[string]wg.PeerStatus, error) {
	e.mu.Lock()
	rt := e.rts[id]
	e.mu.Unlock()
	if rt == nil {
		return nil, nil
	}
	return e.WGManager().Show(rt.iface)
}

// ---------------------------------------------------------------- 客户端

func (e *Engine) chainNodes(ids []string) ([]*config.Node, error) {
	var out []*config.Node
	for _, id := range ids {
		n, ok := e.Store.Node(id)
		if !ok {
			return nil, fmt.Errorf("代理链中的节点 %s 已不存在", id)
		}
		out = append(out, n)
	}
	return out, nil
}

func (e *Engine) startClient(inst *config.Instance, log *logbuf.Buffer) (rt *instRuntime, err error) {
	cc := inst.Client
	rc := cc.Received
	if rc == nil {
		return nil, errors.New("尚未从服务端获取配置，请先在实例详情中按 f 获取配置")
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
			return rt, errors.New("服务端未启用 Xray，无法使用 Xray 连接方式")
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
		desc := "直连服务端"
		if len(nodes) > 0 {
			var names []string
			for _, n := range nodes {
				names = append(names, n.Name)
			}
			desc = "代理链 " + strings.Join(names, " → ") + " → 服务端"
		}
		log.Addf("Xray 已启动：127.0.0.1:%d/udp → %s", cc.LocalPort, desc)
		endpoint = net.JoinHostPort("127.0.0.1", strconv.Itoa(cc.LocalPort))
		if mtu == 0 || mtu > 1280 {
			mtu = 1280 // 经过 Xray 隧道需要更小的 MTU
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
	log.Addf("启动 WireGuard 接口 %s，地址 %s，Endpoint %s …", inst.Interface, rc.Address, endpoint)
	if err = m.Up(inst.Interface, rt.conf); err != nil {
		return rt, err
	}
	return rt, nil
}

// FetchClientConfig 连接服务端完成鉴权并获取配置。若实例在运行则自动重启以应用新配置。
func (e *Engine) FetchClientConfig(id string) (string, error) {
	inst, ok := e.Store.Instance(id)
	if !ok || inst.Client == nil {
		return "", errors.New("实例不存在")
	}
	cc := inst.Client
	log := e.Logs(id)
	if cc.ServerHost == "" || cc.Token == "" {
		return "", errors.New("请先填写服务器地址和接入令牌")
	}

	var dial api.DialFunc
	if cc.Mode == config.ModeXray && len(cc.Chain) > 0 {
		d, cleanup, err := e.chainDialer(id, cc.Chain, log)
		if err != nil {
			return "", err
		}
		defer cleanup()
		dial = d
		log.Add("经由代理链连接服务端 …")
	}

	host, _ := os.Hostname()
	req := api.RegisterRequest{Token: cc.Token, Name: inst.Name + "@" + host, PublicKey: cc.PublicKey, Version: Version}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	log.Addf("连接 %s 获取配置 …", net.JoinHostPort(cc.ServerHost, strconv.Itoa(cc.APIPort)))
	rc, fp, err := api.Register(ctx, cc.ServerHost, cc.APIPort, cc.Fingerprint, req, dial)
	if err != nil {
		log.Addf("获取配置失败: %v", err)
		return "", err
	}
	pinned := false
	err = e.Store.Update(func(d *config.Data) error {
		in := d.Instance(id)
		if in == nil || in.Client == nil {
			return errors.New("实例不存在")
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
	msg := "已获取配置，分配地址 " + rc.Address
	if rc.Xray == nil {
		msg += "（服务端未启用 Xray）"
	}
	if pinned {
		msg += "；已信任并固定服务端证书指纹 " + api.ShortFingerprint(fp)
	}
	log.Add(msg)
	if e.IsRunning(id) {
		if err := e.Restart(id); err != nil {
			return msg, fmt.Errorf("配置已更新，但重启失败: %w", err)
		}
		msg += "，已重启连接"
	}
	return msg, nil
}

// chainDialer 启动临时 xray（本地 SOCKS5 → 代理链），返回经由它拨号的函数。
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
		return nil, nil, errors.New("SOCKS5 拨号器不支持 context")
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

// ---------------------------------------------------------------- 工具

// TestNodeLatency 测试到节点的 TCP 连接耗时。
func TestNodeLatency(n *config.Node) (time.Duration, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", net.JoinHostPort(n.Address, strconv.Itoa(n.Port)), 5*time.Second)
	if err != nil {
		return 0, err
	}
	c.Close()
	return time.Since(start), nil
}

// LocalAddresses 列出本机非回环 IP（用于提示客户端填写的服务器地址）。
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
