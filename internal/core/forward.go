package core

import (
	"context"
	"net/netip"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/fwcheck"
)

// Forwarding check: on Linux, a running server is checked for problems that
// block traffic between its clients (IP forwarding off, a firewall dropping
// forwarded traffic from the WireGuard interface back to it). The check is
// read-only. It runs in the background when the server starts (findings are
// logged as warnings) and on demand (ctl.Controller.ForwardCheck, Info); the
// result is cached per running instance.

// forwardTTL is how long a cached result is reused.
const forwardTTL = 60 * time.Second

// forwardRefreshTTL is the age below which an explicit refresh still reuses a
// result (one that a concurrent check has just produced).
const forwardRefreshTTL = 2 * time.Second

// forwardStartTimeout bounds the background check at start.
const forwardStartTimeout = 30 * time.Second

type fwEntry struct {
	run sync.Mutex // held while a check runs (one check at a time per instance)
	mu  sync.Mutex // rep, rt
	rep *ctl.ForwardCheck
	rt  *instRuntime // the run of the instance the result belongs to
}

// fwRunner returns the Runner of the forwarding check, or nil when the check
// is disabled: it runs with Options.Firewall (tests), or with the real
// system on Linux when WireGuard is the real one too.
func (e *Engine) fwRunner() fwcheck.Runner {
	if e.opts.Firewall != nil {
		return e.opts.Firewall
	}
	if e.opts.WG == nil && runtime.GOOS == "linux" {
		return fwcheck.OSRunner{}
	}
	return nil
}

func (e *Engine) fwEntryFor(id string) *fwEntry {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fw == nil {
		e.fw = map[string]*fwEntry{}
	}
	ent := e.fw[id]
	if ent == nil {
		ent = &fwEntry{}
		e.fw[id] = ent
	}
	return ent
}

// dropForward forgets the cached result of an instance (it stopped).
func (e *Engine) dropForward(id string) {
	e.mu.Lock()
	delete(e.fw, id)
	e.mu.Unlock()
}

// forwardTarget returns the runtime and interface of a running server.
func (e *Engine) forwardTarget(id string) (*instRuntime, string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rt := e.rts[id]
	if rt == nil || rt.kind != config.KindServer {
		return nil, "", false
	}
	return rt, rt.iface, true
}

// subnetFamilies tells which address families a server subnet uses.
func subnetFamilies(subnet string) (v4, v6 bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(subnet))
	if err != nil {
		return true, false
	}
	return p.Addr().Is4(), p.Addr().Is6()
}

// runForward returns the check of a running server, from the cache when it is
// younger than maxAge, else by running it. nil: the check does not apply.
func (e *Engine) runForward(ctx context.Context, id string, maxAge time.Duration) *ctl.ForwardCheck {
	r := e.fwRunner()
	if r == nil {
		return nil
	}
	if _, _, ok := e.forwardTarget(id); !ok {
		return nil
	}
	ent := e.fwEntryFor(id)
	ent.run.Lock()
	defer ent.run.Unlock()
	rt, iface, ok := e.forwardTarget(id)
	if !ok {
		return nil
	}
	ent.mu.Lock()
	cached, same := ent.rep, ent.rt == rt
	ent.mu.Unlock()
	if cached != nil && same && cached.Interface == iface && time.Since(cached.CheckedAt) < maxAge {
		return copyForward(cached)
	}
	in, ok := e.Store.Instance(id)
	if !ok || in.Server == nil {
		return nil
	}
	v4, v6 := subnetFamilies(in.Server.Subnet)
	rep := fwcheck.CheckWith(ctx, r, iface, v4, v6)
	fc := &ctl.ForwardCheck{InstanceID: id, Name: in.Name, Interface: iface, CheckedAt: time.Now(),
		Findings: []ctl.ForwardFinding{}, Checked: rep.Checked, Skipped: rep.Skipped}
	for _, f := range rep.Findings {
		fc.Findings = append(fc.Findings, ctl.ForwardFinding{Kind: string(f.Kind), Family: f.Family, Source: f.Source,
			Message: f.Message, Fix: f.Fix, Note: f.Note, Text: f.Text()})
	}
	if cur, _, ok := e.forwardTarget(id); !ok || cur != rt {
		return nil // stopped (or restarted) meanwhile
	}
	ent.mu.Lock()
	ent.rep, ent.rt = fc, rt
	ent.mu.Unlock()
	return copyForward(fc)
}

func copyForward(fc *ctl.ForwardCheck) *ctl.ForwardCheck {
	c := *fc
	c.Findings = append([]ctl.ForwardFinding{}, fc.Findings...)
	c.Checked = append([]string(nil), fc.Checked...)
	c.Skipped = append([]string(nil), fc.Skipped...)
	return &c
}

// forwardAtStart runs the check in the background after a server started and
// logs what it found. It never affects the start itself.
func (e *Engine) forwardAtStart(rt *instRuntime) {
	ctx, cancel := context.WithTimeout(context.Background(), forwardStartTimeout)
	defer cancel()
	fc := e.runForward(ctx, rt.id, 0)
	if fc == nil {
		return
	}
	for _, f := range fc.Findings {
		rt.log.Addf(T("warning: %s", "警告: %s"), f.Text)
	}
	line := T("forwarding check: no problem found", "转发检查: 未发现问题")
	if n := len(fc.Findings); n > 0 {
		line = T("forwarding check: problems found: ", "转发检查: 发现问题: ") + strconv.Itoa(n)
	}
	if len(fc.Checked) > 0 {
		line += T(" (checked: ", " (已检查: ") + strings.Join(fc.Checked, ", ") + ")"
	}
	if len(fc.Skipped) > 0 {
		line += T("; not checked: ", "; 未检查: ") + strings.Join(fc.Skipped, "; ")
	}
	rt.log.Add(line)
}

// ForwardCheck implements ctl.Controller.
func (e *Engine) ForwardCheck(ctx context.Context, ref string, refresh bool) (*ctl.ForwardCheck, error) {
	if e.offline() {
		return nil, nil
	}
	in, err := e.resolve(ref)
	if err != nil {
		return nil, err
	}
	age := forwardTTL
	if refresh {
		age = forwardRefreshTTL
	}
	return e.runForward(ctx, in.ID, age), nil
}

// forwardChecks returns the checks of every running server, sorted by name.
func (e *Engine) forwardChecks(ctx context.Context) []ctl.ForwardCheck {
	if e.offline() || e.fwRunner() == nil {
		return nil
	}
	var out []ctl.ForwardCheck
	for _, in := range e.Store.Instances() {
		if in.Kind != config.KindServer {
			continue
		}
		if fc := e.runForward(ctx, in.ID, forwardTTL); fc != nil {
			out = append(out, *fc)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
