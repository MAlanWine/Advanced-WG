package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// InstanceHealth is one instance as seen by the health check.
type InstanceHealth struct {
	ID, Name string
	// RunningBefore: the instance was running when the upgrade started; it
	// must be running and in sync afterwards, unless it was already out of
	// sync before (InSyncBefore false: its desired state had failed to
	// apply, and starting it again may fail for the same reason).
	RunningBefore bool
	InSyncBefore  bool
	AutoStart     bool
	Present       bool // the service still knows the instance
	Running       bool
	InSync        bool
	LastError     string
}

// HealthInput is what the rollback decision is based on.
type HealthInput struct {
	IPCErr      error  // connecting to / querying the service failed
	Version     string // version the service reports
	WantVersion string
	BootID      string // boot ID the service reports
	OldBootID   string // the process that was replaced (must not answer any more)
	Instances   []InstanceHealth
}

// Verdict is the result of Decide.
type Verdict struct {
	OK       bool
	Reason   string   // why it is not healthy (empty if OK)
	Warnings []string // problems that do not make the upgrade fail
}

// Decide is the health decision: the control endpoint answers, the expected
// version runs in a new process, and every instance that was running before
// is running and in sync. Instances that were already out of sync before
// (a failed change) and auto-start instances that were not running before
// the upgrade (the old version could not run them either) only produce a
// warning.
func Decide(in HealthInput) Verdict {
	if in.IPCErr != nil {
		return Verdict{Reason: i18n.T("the control endpoint does not answer: ", "控制端点无法连接：") + in.IPCErr.Error()}
	}
	if in.Version != in.WantVersion {
		return Verdict{Reason: fmt.Sprintf(i18n.T("the service runs version %s, expected %s", "服务运行的版本为 %s，应为 %s"), in.Version, in.WantVersion)}
	}
	if in.OldBootID != "" && in.BootID == in.OldBootID {
		return Verdict{Reason: i18n.T("the service was not restarted (still the same process)", "服务未重启（仍为同一进程）")}
	}
	var v Verdict
	var bad []string
	for _, it := range in.Instances {
		name := it.Name
		if name == "" {
			name = it.ID
		}
		var problem string
		switch {
		case !it.Present:
			problem = i18n.T("no longer exists", "已不存在")
		case !it.Running:
			problem = i18n.T("not running", "未运行")
		case !it.InSync:
			problem = i18n.T("not in sync", "未同步")
		}
		if problem == "" {
			continue
		}
		if it.LastError != "" {
			problem += " (" + it.LastError + ")"
		}
		switch {
		case it.RunningBefore && it.Present && it.InSyncBefore:
			bad = append(bad, name+": "+problem)
		case it.RunningBefore && it.Present:
			v.Warnings = append(v.Warnings, fmt.Sprintf(i18n.T("instance %s: %s (its last change had already failed to apply before the upgrade)",
				"实例 %s：%s（升级前其最近一次修改就已应用失败）"), name, problem))
		case it.AutoStart && it.Present:
			v.Warnings = append(v.Warnings, fmt.Sprintf(i18n.T("auto-start instance %s: %s (it was not running before the upgrade either)",
				"自动启动的实例 %s：%s（升级前也未运行）"), name, problem))
		}
	}
	if len(bad) > 0 {
		v.Reason = i18n.T("instances not healthy: ", "实例状态异常：") + strings.Join(bad, "; ")
		return v
	}
	v.OK = true
	return v
}

// ShouldRollback decides what to do after a failed health check: roll back
// at most once (a marker that already records a rollback never triggers
// another), and only if there is a backup to restore.
func ShouldRollback(v Verdict, m *Marker) bool {
	return !v.OK && m != nil && m.Rollbacks == 0 && m.Backup != ""
}

// Status is the subset of ctl.Controller the health check uses.
type Status interface {
	Info(ctx context.Context) (*ctl.Info, error)
	Instances(ctx context.Context) ([]ctl.InstanceView, error)
}

// Manager restarts the installed service (systemd, launchd, Windows SCM).
type Manager interface {
	Restart(ctx context.Context) error
}

// HelperOptions configure RunHelper.
type HelperOptions struct {
	DataDir string
	Manager Manager
	// Connect opens a fresh connection to the service; close releases it.
	Connect func(ctx context.Context) (s Status, close func(), err error)
	Timeout time.Duration // health-check window (0 = the marker's, else DefaultHealthTimeout)
	Delay   time.Duration // wait before the first restart (lets the service answer the request)
	Poll    time.Duration // health-check poll interval (default 250ms)
	Log     io.Writer
	Now     func() time.Time
}

type helper struct {
	o   HelperOptions
	m   *Marker
	mu  sync.Mutex
	log io.Writer
}

func (h *helper) logf(format string, a ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintf(h.log, "%s [upgrade] %s\n", h.o.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}

// check polls the service until it is healthy (running want) or the window ends.
func (h *helper) check(ctx context.Context, want, oldBoot string) Verdict {
	deadline := time.Now().Add(h.o.Timeout)
	var last Verdict
	for {
		last = h.probe(ctx, want, oldBoot)
		if last.OK || !time.Now().Before(deadline) || ctx.Err() != nil {
			return last
		}
		select {
		case <-ctx.Done():
		case <-time.After(h.o.Poll):
		}
	}
}

// probe takes one health sample.
func (h *helper) probe(ctx context.Context, want, oldBoot string) Verdict {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	in := HealthInput{WantVersion: want, OldBootID: oldBoot}
	s, closeFn, err := h.o.Connect(cctx)
	if err != nil {
		in.IPCErr = err
		return Decide(in)
	}
	defer closeFn()
	info, err := s.Info(cctx)
	if err != nil {
		in.IPCErr = err
		return Decide(in)
	}
	in.Version, in.BootID = info.Version, info.BootID
	views, err := s.Instances(cctx)
	if err != nil {
		in.IPCErr = err
		return Decide(in)
	}
	in.Instances = instanceHealth(h.m.Instances, views)
	return Decide(in)
}

// instanceHealth merges the instances running before the upgrade with what
// the service reports now.
func instanceHealth(before []Instance, views []ctl.InstanceView) []InstanceHealth {
	byID := map[string]ctl.InstanceView{}
	for _, v := range views {
		if v.Instance != nil {
			byID[v.Instance.ID] = v
		}
	}
	var out []InstanceHealth
	seen := map[string]bool{}
	for _, b := range before {
		ih := InstanceHealth{ID: b.ID, Name: b.Name, RunningBefore: true, InSyncBefore: b.InSync}
		if v, ok := byID[b.ID]; ok {
			ih.Present, ih.Name, ih.AutoStart = true, v.Instance.Name, v.Instance.AutoStart
			ih.Running, ih.InSync, ih.LastError = v.Status.Running, v.Status.InSync, v.Status.LastError
		}
		seen[b.ID] = true
		out = append(out, ih)
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := byID[id]
		if seen[id] || !v.Instance.AutoStart {
			continue
		}
		out = append(out, InstanceHealth{ID: id, Name: v.Instance.Name, AutoStart: true, Present: true,
			Running: v.Status.Running, InSync: v.Status.InSync, LastError: v.Status.LastError})
	}
	return out
}

// current asks the service who it is (nil if it does not answer).
func (h *helper) current(ctx context.Context) *ctl.Info {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	s, closeFn, err := h.o.Connect(cctx)
	if err != nil {
		return nil
	}
	defer closeFn()
	info, err := s.Info(cctx)
	if err != nil {
		return nil
	}
	return info
}

// sameResult reports whether two results say the same (Reported aside).
func sameResult(a, b *ResultFile) bool {
	x, y := *a, *b
	x.Reported, y.Reported = false, false
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

func (h *helper) writeResult(r *ResultFile) {
	r.Reported = false
	if prev, err := ReadResult(h.o.DataDir); err == nil && prev != nil && sameResult(prev, r) {
		r.Reported = prev.Reported // unchanged: do not log it twice
	}
	if err := WriteResult(h.o.DataDir, r); err != nil {
		h.logf(i18n.T("cannot write %s: %v", "无法写入 %s：%v"), ResultPath(h.o.DataDir), err)
	}
}

// refreshInstances takes the instance list from the marker on disk: the old
// service rewrites it (with WireGuard keys and sync state) when it stops.
func (h *helper) refreshInstances() {
	if cur, err := ReadMarker(h.o.DataDir); err == nil && cur != nil && len(cur.Instances) > 0 {
		h.m.Instances = cur.Instances
	}
}

// ErrNoMarker is returned by RunHelper when there is no upgrade in progress.
var ErrNoMarker = errors.New("no upgrade in progress (no handoff marker)")

// RunHelper is the body of `advanced-wg upgrade-helper`: restart the
// service, check it, roll back once on failure, record the result.
//
// If the service that accepted the upgrade no longer answers when the helper
// is about to restart it (an administrator stopped or restarted it), the
// helper does nothing: the new binary is installed and runs from the next
// start, without a health check. A manual stop during the health check is
// not distinguished from a failure: it is rolled back.
func RunHelper(ctx context.Context, o HelperOptions) (*ResultFile, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.Poll <= 0 {
		o.Poll = 250 * time.Millisecond
	}
	m, err := ReadMarker(o.DataDir)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrNoMarker
	}
	if o.Timeout <= 0 {
		o.Timeout = time.Duration(m.HelperTimeout)
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultHealthTimeout
	}
	h := &helper{o: o, m: m, log: o.Log}
	res := &ResultFile{UpgradeResult: ctl.UpgradeResult{Time: o.Now().UTC(), From: m.OldVersion, To: m.NewVersion}}
	h.logf(i18n.T("upgrade %s -> %s: restarting the service (helper pid %d)", "升级 %s -> %s：正在重启服务（辅助进程 pid %d）"),
		m.OldVersion, m.NewVersion, os.Getpid())

	if o.Delay > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(o.Delay):
		}
	}
	if info := h.current(ctx); info == nil || (m.OldBootID != "" && info.BootID != m.OldBootID) {
		res.Reason = i18n.T(
			"the service was stopped or restarted by someone else before the upgrade restart: not restarted, not checked; the new binary is installed and runs from the next start",
			"在升级重启之前服务已被他人停止或重启：未重启、未检查；新程序已安装，将在下次启动时运行")
		h.logf("%s", res.Reason)
		_ = RemoveMarker(o.DataDir)
		h.writeResult(res)
		return res, nil
	}
	h.refreshInstances()
	m.HelperRestart, m.WrittenAt = true, o.Now().UTC()
	if err := WriteMarker(o.DataDir, m); err != nil {
		h.logf(i18n.T("cannot update the marker: %v", "无法更新交接标记：%v"), err)
	}
	var v Verdict
	if err := o.Manager.Restart(ctx); err != nil {
		v = Verdict{Reason: i18n.T("restarting the service failed: ", "重启服务失败：") + err.Error()}
		h.logf("%s", v.Reason)
		h.refreshInstances()
		// it may still have come up (e.g. a timeout of the manager): check anyway
		if again := h.check(ctx, m.NewVersion, m.OldBootID); again.OK {
			v = again
		}
	} else {
		h.logf("%s", i18n.T("service restarted; checking its health", "服务已重启，正在检查健康状态"))
		h.refreshInstances()
		v = h.check(ctx, m.NewVersion, m.OldBootID)
	}
	res.Warnings = v.Warnings
	for _, w := range v.Warnings {
		h.logf(i18n.T("warning: %s", "警告：%s"), w)
	}
	if v.OK {
		res.OK = true
		if err := RemoveMarker(o.DataDir); err != nil {
			h.logf(i18n.T("cannot remove the marker: %v", "无法删除交接标记：%v"), err)
		}
		if m.Style == StyleWindows && m.Backup != "" {
			if err := os.Remove(m.Backup); err != nil && !errors.Is(err, os.ErrNotExist) {
				h.logf(i18n.T("cannot delete %s yet (%v); the service deletes it at its next start",
					"暂时无法删除 %s（%v）；服务下次启动时会删除"), m.Backup, err)
			}
		}
		h.logf(i18n.T("upgrade to %s succeeded", "升级到 %s 成功"), m.NewVersion)
		h.writeResult(res)
		return res, nil
	}

	res.Reason = v.Reason
	h.logf(i18n.T("the new service is not healthy: %s", "新服务状态异常：%s"), v.Reason)
	if !ShouldRollback(v, m) {
		h.logf("%s", i18n.T("no automatic rollback (already rolled back once, or no backup)", "不自动回滚（已回滚过一次，或没有备份）"))
		_ = RemoveMarker(o.DataDir)
		h.writeResult(res)
		return res, nil
	}

	// roll back: the failed service (if it answers as the new version)
	// stops with the upgrade shutdown, the restored binary takes the
	// interfaces over; otherwise it stops normally
	failedBoot, failedPID := "", 0
	if info := h.current(ctx); info != nil && info.Version == m.NewVersion && info.BootID != "" {
		failedBoot, failedPID = info.BootID, info.PID
	}
	h.refreshInstances() // the new service's instances and keys, not the accept-time copy
	m.Phase, m.OldBootID, m.OldPID, m.HelperRestart = PhaseRollingBack, failedBoot, failedPID, true
	m.Rollbacks, m.RollbackReason = m.Rollbacks+1, v.Reason
	m.AdoptedBy, m.AdoptedByBoot, m.AdoptedAt = 0, "", time.Time{}
	m.WrittenAt = o.Now().UTC()
	if err := WriteMarker(o.DataDir, m); err != nil {
		h.logf(i18n.T("cannot update the marker: %v", "无法更新交接标记：%v"), err)
	}
	h.logf(i18n.T("rolling back: restoring %s from %s", "正在回滚：从 %s 恢复 %s"), m.OldExe, m.Backup)
	if err := Restore(m.OldExe, m.Backup, m.Style); err != nil {
		res.RollbackError = err.Error()
		h.logf(i18n.T("rollback failed: %v", "回滚失败：%v"), err)
		_ = RemoveMarker(o.DataDir)
		h.writeResult(res)
		return res, nil
	}
	res.RolledBack = true
	h.writeResult(res) // before the restart, so the restored service logs the reason
	if err := o.Manager.Restart(ctx); err != nil {
		res.RollbackError = i18n.T("restarting the restored service failed: ", "重启已恢复的服务失败：") + err.Error()
		h.logf("%s", res.RollbackError)
	}
	rv := h.check(ctx, m.OldVersion, failedBoot)
	if !rv.OK && res.RollbackError == "" {
		res.RollbackError = i18n.T("the restored service is not healthy either: ", "恢复后的服务状态也异常：") + rv.Reason
	}
	if res.RollbackError != "" {
		h.logf("%s", res.RollbackError)
	} else {
		h.logf(i18n.T("rolled back to %s", "已回滚到 %s"), m.OldVersion)
	}
	_ = RemoveMarker(o.DataDir)
	h.writeResult(res) // a changed result (rollback error) is logged again by the service
	return res, nil
}
