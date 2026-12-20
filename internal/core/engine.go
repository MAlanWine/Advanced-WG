// Package core is the runtime engine: it starts/stops instances and wires
// WireGuard, Xray and the config-distribution service together. Engine is the
// local implementation of ctl.Controller.
package core

import (
	"context"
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

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/fwcheck"
	"advancedwg/internal/i18n"
	"advancedwg/internal/lockfile"
	"advancedwg/internal/logbuf"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

var T = i18n.T

// Lock order: e.mu is only held for short map accesses. The Store may be
// called while holding e.mu, but Store.Update callbacks never call the engine.

// WGBackend drives WireGuard. The default is wg.Manager (system tools, with
// wgctrl for runtime changes); tests use a fake.
type WGBackend interface {
	Name() string
	Tools() (quick, wgTool string)
	Check() error
	Up(iface, confPath string) error
	Down(iface, confPath string) error
	IsUp(iface string) bool
	Show(iface string) (map[string]wg.PeerStatus, error)
	// SyncPeers makes the running interface's peers match c without
	// disturbing sessions of unchanged peers.
	SyncPeers(iface string, c *wg.Conf) error
	SetPeerEndpoint(iface, pubKey, endpoint string) error
	// SetListenPort changes the interface's UDP listen port (and so the
	// source port of its packets) without touching sessions.
	SetListenPort(iface string, port int) error
}

// Options configure an Engine.
type Options struct {
	Mode ctl.Mode // service | embedded (default) | offline
	// WG builds the WireGuard backend from the settings (nil = system tools).
	WG func(config.Settings) WGBackend
	// Mirror receives a copy of every instance log line (service mode).
	Mirror io.Writer
	// PollInterval is how often state.json is checked for changes made by
	// other processes (default 2s).
	PollInterval time.Duration
	// ReconcileInterval is how often the running xray is compared with the
	// desired state (default 60s).
	ReconcileInterval time.Duration
	// Debounce delays applying changes so that bursts are applied once (default 300ms).
	Debounce time.Duration
	// XrayAPI overrides the xray API client (tests inject failures with it).
	XrayAPI func(bin string, port int) XrayAPI
	// Firewall runs the read-only forwarding check of servers (see
	// ForwardCheck) through a fake system (tests; then on every OS). nil:
	// the real system on Linux when WG is nil too, else no check at all.
	Firewall fwcheck.Runner
}

// Engine is the runtime engine.
type Engine struct {
	Store *config.Store
	opts  Options

	opMu sync.Mutex // serializes configuration changes

	mu      sync.Mutex
	rts     map[string]*instRuntime
	busy    map[string]bool
	logs    map[string]*logbuf.Buffer
	runLock *lockfile.Lock
	quit    chan struct{}
	closed  bool
	// adopt: instances to take over from a previous service process
	// (upgrade handoff), set by CleanupOrphansKeep, consumed by StartAdopted.
	adopt map[string]HandoffInstance
	// fw caches the forwarding check per running server (forward.go).
	fw map[string]*fwEntry
}

var _ ctl.Controller = (*Engine)(nil)

// New creates an engine. In service and embedded mode it takes the runtime
// lock of the data directory, so only one process runs instances at a time.
func New(st *config.Store, o Options) (*Engine, error) {
	if o.Mode == "" {
		o.Mode = ctl.ModeEmbedded
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	if o.ReconcileInterval <= 0 {
		o.ReconcileInterval = 60 * time.Second
	}
	if o.Debounce <= 0 {
		o.Debounce = 300 * time.Millisecond
	}
	e := &Engine{Store: st, opts: o, rts: map[string]*instRuntime{}, busy: map[string]bool{},
		logs: map[string]*logbuf.Buffer{}, quit: make(chan struct{})}
	if o.Mode != ctl.ModeOffline {
		l, err := lockfile.TryAcquire(filepath.Join(st.Dir(), "run", "runtime.lock"))
		if errors.Is(err, lockfile.ErrLocked) {
			return nil, ctl.Errorf(ctl.CodeConflict, T(
				"another Advanced-WG process (the service or a TUI in embedded mode) is already running instances from %s",
				"另一个 Advanced-WG 进程（服务或嵌入模式的 TUI）已在使用 %s 运行实例"), st.Dir())
		}
		if err != nil {
			return nil, err
		}
		e.runLock = l
		go e.pollLoop()
	}
	return e, nil
}

// NewOffline returns a configuration-only engine (no runtime, no runtime lock).
func NewOffline(st *config.Store) *Engine {
	e, _ := New(st, Options{Mode: ctl.ModeOffline})
	return e
}

// Mode implements ctl.Controller.
func (e *Engine) Mode() ctl.Mode { return e.opts.Mode }

// Close stops every instance and releases the runtime lock.
func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	e.mu.Unlock()
	e.StopAll()
	close(e.quit)
	e.runLock.Release()
}

func (e *Engine) offline() bool { return e.opts.Mode == ctl.ModeOffline }

func errNotRunning() error {
	return ctl.New(ctl.CodeNotRunning, T(
		"the Advanced-WG service is not running (start it with: advanced-wg service start, or install it with: advanced-wg install)",
		"Advanced-WG 服务未运行（启动：advanced-wg service start；安装：advanced-wg install）"))
}

// pollLoop picks up changes other processes made to state.json.
func (e *Engine) pollLoop() {
	t := time.NewTicker(e.opts.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-e.quit:
			return
		case <-t.C:
		}
		changed, err := e.Store.ReloadIfChanged()
		if err != nil || !changed {
			continue
		}
		if l := e.Store.Settings().Language; l != "" && i18n.Normalize(l) != i18n.Lang() {
			i18n.SetLang(l)
		}
		e.mu.Lock()
		for _, rt := range e.rts {
			rt.kickApply()
		}
		e.mu.Unlock()
	}
}

// ---------------------------------------------------------------- logs

func (e *Engine) logBuf(id string) *logbuf.Buffer {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.logs[id]
	if !ok {
		b = logbuf.New(1000)
		if e.opts.Mirror != nil {
			name := id
			if in, ok := e.Store.Instance(id); ok {
				name = in.Name
			}
			b.SetMirror(e.opts.Mirror, name)
		}
		e.logs[id] = b
	}
	return b
}

// Logs implements ctl.Controller.
func (e *Engine) Logs(ctx context.Context, ref string, lines int) ([]string, error) {
	if e.offline() {
		return nil, errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return nil, err
	}
	return e.logBuf(in.ID).Tail(lines), nil
}

// FollowLogs implements ctl.Controller.
func (e *Engine) FollowLogs(ctx context.Context, ref string, lines int, fn func(string)) error {
	if e.offline() {
		return errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return err
	}
	hist, ch, cancel := e.logBuf(in.ID).Subscribe(lines)
	defer cancel()
	for _, l := range hist {
		fn(l)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case l := <-ch:
			fn(l)
		}
	}
}

// ---------------------------------------------------------------- tools

// wg returns the WireGuard backend for the current settings.
func (e *Engine) wg() WGBackend {
	s := e.Store.Settings()
	if e.opts.WG != nil {
		return e.opts.WG(s)
	}
	return wg.NewManager(s.WGQuickPath, s.WGPath)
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

func (e *Engine) runDir() string { return filepath.Join(e.Store.Dir(), "run") }

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// writeFileAtomic writes via a temporary file and a rename.
func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := writeFile(tmp, b); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Info implements ctl.Controller.
func (e *Engine) Info(ctx context.Context) (*ctl.Info, error) {
	m := e.wg()
	q, w := m.Tools()
	in := &ctl.Info{
		Version: Version, Mode: e.opts.Mode, DataDir: e.Store.Dir(), PID: os.Getpid(),
		Admin: wg.IsAdmin(), OS: runtime.GOOS + "/" + runtime.GOARCH, Lang: i18n.Lang(),
		WGQuickTool: q, WGTool: w, WGBackend: m.Name(), Running: e.RunningCount(),
	}
	if err := m.Check(); err != nil {
		in.WGError = err.Error()
	}
	if p, err := e.XrayPath(); err != nil {
		in.XrayError = err.Error()
	} else {
		in.XrayPath = p
		if v, err := xray.Version(p); err == nil {
			in.XrayVersion = v
		}
	}
	in.ForwardChecks = e.forwardChecks(ctx)
	return in, nil
}

// ---------------------------------------------------------------- refs

func notFound(what, ref string) error {
	return ctl.Errorf(ctl.CodeNotFound, T("%s %q not found", "%s「%s」不存在"), what, ref)
}

// findInstance resolves a name or ID inside data.
func findInstance(d *config.Data, ref string) (*config.Instance, error) {
	for _, in := range d.Instances {
		if in.ID == ref {
			return in, nil
		}
	}
	var m []*config.Instance
	for _, in := range d.Instances {
		if strings.EqualFold(in.Name, ref) {
			m = append(m, in)
		}
	}
	switch len(m) {
	case 0:
		return nil, notFound(T("instance", "实例"), ref)
	case 1:
		return m[0], nil
	}
	return nil, ctl.Errorf(ctl.CodeUsage, T("name %q matches %d instances; use the ID instead", "名称「%s」匹配到 %d 个实例，请改用 ID"), ref, len(m))
}

// findNode resolves a node name or ID inside data.
func findNode(d *config.Data, ref string) (*config.Node, error) {
	for _, n := range d.Nodes {
		if n.ID == ref {
			return n, nil
		}
	}
	var m []*config.Node
	for _, n := range d.Nodes {
		if strings.EqualFold(n.Name, ref) {
			m = append(m, n)
		}
	}
	switch len(m) {
	case 0:
		return nil, notFound(T("node", "节点"), ref)
	case 1:
		return m[0], nil
	}
	return nil, ctl.Errorf(ctl.CodeUsage, T("name %q matches %d nodes; use the ID instead", "名称「%s」匹配到 %d 个节点，请改用 ID"), ref, len(m))
}

// findInbound resolves a server inbound library entry name or ID inside data.
func findInbound(d *config.Data, ref string) (*config.InboundProfile, error) {
	ref = strings.TrimSpace(ref)
	for _, p := range d.Inbounds {
		if p.ID == ref {
			return p, nil
		}
	}
	var m []*config.InboundProfile
	for _, p := range d.Inbounds {
		if strings.EqualFold(p.Name, ref) {
			m = append(m, p)
		}
	}
	switch len(m) {
	case 0:
		return nil, notFound(T("server inbound", "服务端入站"), ref)
	case 1:
		return m[0], nil
	}
	return nil, ctl.Errorf(ctl.CodeUsage, T("name %q matches %d server inbounds; use the ID instead", "名称「%s」匹配到 %d 个服务端入站，请改用 ID"), ref, len(m))
}

func (e *Engine) resolve(ref string) (*config.Instance, error) {
	return findInstance(e.Store.Snapshot(), ref)
}

// ---------------------------------------------------------------- status

// status returns the runtime status of an instance.
func (e *Engine) status(in *config.Instance) ctl.Status {
	e.mu.Lock()
	rt := e.rts[in.ID]
	busy := e.busy[in.ID]
	e.mu.Unlock()
	st := ctl.Status{Busy: busy, DesiredGeneration: in.Generation}
	if rt == nil {
		st.InSync = true
		st.AppliedGeneration = in.Generation
		return st
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	st.Running = true
	st.Since = rt.since
	st.AppliedGeneration = rt.appliedGen
	st.InSync = rt.appliedGen >= in.Generation
	st.ApplyMethod = rt.method
	st.LastError = rt.lastErr
	st.AppliedAt = rt.appliedAt
	if rt.xr != nil {
		st.HasXray = true
		st.XrayRunning = rt.xr.running()
	}
	return st
}

func (e *Engine) view(in *config.Instance) *ctl.InstanceView {
	return &ctl.InstanceView{Instance: in, Status: e.status(in)}
}

// Instances implements ctl.Controller.
func (e *Engine) Instances(ctx context.Context) ([]ctl.InstanceView, error) {
	var out []ctl.InstanceView
	for _, in := range e.Store.Instances() {
		out = append(out, *e.view(in))
	}
	return out, nil
}

// Instance implements ctl.Controller.
func (e *Engine) Instance(ctx context.Context, ref string) (*ctl.InstanceView, error) {
	in, err := e.resolve(ref)
	if err != nil {
		return nil, err
	}
	return e.view(in), nil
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
		return ctl.New(ctl.CodeConflict, T("this instance is busy with another operation, please wait", "该实例正在执行其它操作，请稍候"))
	}
	e.busy[id] = true
	return nil
}

func (e *Engine) release(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.busy, id)
}

// WaitSynced implements ctl.Controller.
func (e *Engine) WaitSynced(ctx context.Context, ref string) (*ctl.Status, error) {
	if e.offline() {
		return nil, errNotRunning()
	}
	for {
		in, err := e.resolve(ref)
		if err != nil {
			return nil, err
		}
		st := e.status(in)
		if !st.Running || st.InSync {
			return &st, nil
		}
		e.mu.Lock()
		rt := e.rts[in.ID]
		e.mu.Unlock()
		if rt != nil {
			rt.mu.Lock()
			failed := rt.attemptedGen >= in.Generation && rt.lastErr != ""
			rt.mu.Unlock()
			if failed {
				// the attempt finished after st was taken (with an error, or
				// applied with a note): report the state that goes with it
				st = e.status(in)
				return &st, nil
			}
		}
		select {
		case <-ctx.Done():
			return &st, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// PeerStats implements ctl.Controller.
func (e *Engine) PeerStats(ctx context.Context, ref string) (map[string]wg.PeerStatus, error) {
	if e.offline() {
		return nil, errNotRunning()
	}
	in, err := e.resolve(ref)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	rt := e.rts[in.ID]
	iface := ""
	if rt != nil {
		iface = rt.iface // renames update it under e.mu
	}
	e.mu.Unlock()
	if rt == nil {
		return map[string]wg.PeerStatus{}, nil
	}
	return e.wg().Show(iface)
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

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
