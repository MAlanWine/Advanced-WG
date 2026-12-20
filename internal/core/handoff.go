package core

import (
	"context"
	"sort"
	"sync"
	"time"

	"advancedwg/internal/ctl"
)

// Upgrade handoff
//
// `advanced-wg upgrade` restarts the service without taking the tunnels
// down: the old process stops only its control plane (StopForUpgrade: the
// config services and xray stop, WireGuard interfaces stay up) and reports
// what it left running; the new process keeps those interfaces when it
// cleans up (CleanupOrphansKeep) and takes them over (StartAdopted): when an
// instance's WireGuard configuration still has the recorded hash, WireGuard is
// not touched and only xray and the config service are started.

// HandoffInstance is an instance that was running when a service process
// stopped for an upgrade. WGKey is set when its WireGuard interface was left
// up for the successor to take over; empty when the interface was brought
// down (the successor then starts the instance the normal way).
type HandoffInstance struct {
	ID         string
	Name       string
	Interface  string
	WGKey      string // hash of the WireGuard configuration the interface runs with
	Generation int64  // applied generation
	InSync     bool   // the desired generation was applied
}

// Upgrade implements ctl.Controller: only the service can upgrade itself
// (package service wraps the engine and overrides this method).
func (e *Engine) Upgrade(ctx context.Context, r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	if e.offline() {
		return nil, errNotRunning()
	}
	return nil, ctl.New(ctl.CodeUsage, T(
		"upgrade is only available through the service (in embedded mode, quit the TUI and replace the binary)",
		"只有服务可以执行升级（嵌入模式下请退出 TUI 后直接替换程序）"))
}

// handoffOf describes a running instance (rt.mu is taken here). keep: the
// interface stays up and can be taken over (its last apply succeeded).
func (e *Engine) handoffOf(id string, rt *instRuntime) (h HandoffInstance, keep bool) {
	h = HandoffInstance{ID: id, Name: id}
	var gen int64 = -1
	if in, ok := e.Store.Instance(id); ok {
		h.Name, h.Interface, gen = in.Name, in.Interface, in.Generation
	}
	if rt == nil {
		return h, false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	h.Interface = rt.iface
	h.Generation = rt.appliedGen
	h.InSync = gen >= 0 && rt.appliedGen >= gen
	if rt.applied != nil && rt.attemptedGen == rt.appliedGen {
		return h, true
	}
	return h, false
}

// HandoffSnapshot describes every running instance with the WireGuard key
// of its applied state (what StopForUpgrade would leave up), without
// stopping anything. The upgrade writes it into the marker when it accepts,
// so the marker is complete even if the old process is killed later.
func (e *Engine) HandoffSnapshot() []HandoffInstance {
	e.mu.Lock()
	rts := make(map[string]*instRuntime, len(e.rts))
	for id, rt := range e.rts {
		rts[id] = rt
	}
	e.mu.Unlock()
	out := make([]HandoffInstance, 0, len(rts))
	for id, rt := range rts {
		h, keep := e.handoffOf(id, rt)
		if keep {
			rt.mu.Lock()
			h.WGKey = rt.applied.wgKey
			rt.mu.Unlock()
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Interface < out[j].Interface })
	return out
}

// StopForUpgrade stops every instance for an upgrade handoff: config
// services and xray are stopped, WireGuard interfaces stay up (their conf
// files are kept). It returns every instance that was running; WGKey is set
// for those whose interface was left up. An instance whose last apply
// failed is stopped normally (interface down, empty WGKey), since its
// interface state is not known; the successor starts it again the normal
// way. Call Close afterwards (it then only releases the runtime lock).
func (e *Engine) StopForUpgrade() []HandoffInstance {
	e.mu.Lock()
	ids := make([]string, 0, len(e.rts))
	for id := range e.rts {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	var (
		mu  sync.Mutex
		out []HandoffInstance
		wgp sync.WaitGroup
	)
	for _, id := range ids {
		wgp.Add(1)
		go func(id string) {
			defer wgp.Done()
			var h HandoffInstance
			locked := false
			for i := 0; i < 100; i++ { // wait for a running apply pass
				if e.acquire(id) == nil {
					locked = true
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if locked {
				h = e.stopKeepingWG(id)
				e.release(id)
			} else {
				// still busy: Close stops it normally; the successor restarts it
				e.mu.Lock()
				rt := e.rts[id]
				e.mu.Unlock()
				h, _ = e.handoffOf(id, rt)
			}
			mu.Lock()
			out = append(out, h)
			mu.Unlock()
		}(id)
	}
	wgp.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Interface < out[j].Interface })
	return out
}

// stopKeepingWG stops an instance's xray and config service but leaves its
// WireGuard interface up if its last apply succeeded. The caller holds the
// busy flag.
func (e *Engine) stopKeepingWG(id string) HandoffInstance {
	e.mu.Lock()
	rt := e.rts[id]
	delete(e.rts, id)
	e.mu.Unlock()
	h, keep := e.handoffOf(id, rt)
	if rt == nil {
		return h
	}
	close(rt.stop)
	if !keep || !rt.wgUp {
		rt.log.Add(T("upgrade: the last change of this instance had failed; stopping it completely (the new service starts it again)",
			"升级：该实例最近一次修改应用失败；完全停止它（新服务会重新启动它）"))
		if err := e.stopPieces(rt); err != nil {
			rt.log.Addf(T("error while stopping: %v", "停止时出错: %v"), err)
		}
		return h
	}
	rt.log.Add(T("upgrade: stopping xray and the config service; the WireGuard interface stays up",
		"升级：停止 xray 和配置下发服务；WireGuard 接口保持运行"))
	if rt.api != nil {
		_ = rt.api.Close()
		rt.api = nil
	}
	if rt.xr != nil {
		rt.xr.stop()
		rt.setXR(nil)
	}
	rt.wgUp = false // no longer this process's: Close must not bring it down
	rt.mu.Lock()
	h.WGKey = rt.applied.wgKey
	rt.mu.Unlock()
	return h
}

// CleanupOrphansKeep is CleanupOrphans for a service start that takes over
// from a previous process: the WireGuard interfaces of the instances in keep
// are left up (and recorded for StartAdopted) instead of being brought down.
// Leftover xray processes are killed in any case.
func (e *Engine) CleanupOrphansKeep(keep []HandoffInstance) CleanupResult {
	e.mu.Lock()
	e.adopt = map[string]HandoffInstance{}
	e.mu.Unlock()
	if len(keep) == 0 {
		return e.cleanupOrphans(nil)
	}
	byID := map[string]HandoffInstance{}
	for _, h := range keep {
		byID[h.ID] = h
	}
	return e.cleanupOrphans(byID)
}

// StartAdopted starts the instances recorded by CleanupOrphansKeep, in
// parallel and before anything else, taking their interfaces over. It
// returns the started instances' names and the errors by name.
func (e *Engine) StartAdopted() ([]string, map[string]error) {
	e.mu.Lock()
	list := make([]HandoffInstance, 0, len(e.adopt))
	for _, h := range e.adopt {
		list = append(list, h)
	}
	e.adopt = nil
	e.mu.Unlock()
	var (
		mu      sync.Mutex
		started []string
		errs    = map[string]error{}
		wgp     sync.WaitGroup
	)
	for _, h := range list {
		wgp.Add(1)
		go func(h HandoffInstance) {
			defer wgp.Done()
			name := h.Name
			if in, ok := e.Store.Instance(h.ID); ok {
				name = in.Name
			}
			err := e.startIDWith(h.ID, &h)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[name] = err
			} else {
				started = append(started, name)
			}
		}(h)
	}
	wgp.Wait()
	sort.Strings(started)
	return started, errs
}
