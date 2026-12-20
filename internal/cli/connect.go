package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
)

// cmdKind decides what happens when the service is not running.
type cmdKind int

const (
	// kindRun needs the service (start, stop, status, logs, peers): exit 6 without it.
	kindRun cmdKind = iota
	// kindWrite changes the configuration: edits state.json under its file lock.
	kindWrite
	// kindRead only reads the configuration: like kindWrite, but never
	// creates a data directory that does not exist yet.
	kindRead
)

const (
	connectTimeout = 3 * time.Second
	waitTimeout    = 60 * time.Second
)

func notRunningHint() string {
	return i18n.T("start it with: advanced-wg service start (or install it with: advanced-wg install)",
		"启动服务：advanced-wg service start（或安装：advanced-wg install）")
}

// controller connects to the service, or falls back to the offline
// configuration-only engine for configuration commands.
func (a *app) controller(kind cmdKind) (ctl.Controller, error) {
	if a.ctrl != nil {
		return a.ctrl, nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, connectTimeout)
	c, err := ipc.Connect(ctx, a.endpoint())
	cancel()
	if err == nil {
		a.cleanup = append(a.cleanup, c.Close)
		a.ctrl = c
		if !a.langFixed {
			if s, err := c.Settings(a.ctx); err == nil && s.Language != "" {
				i18n.SetLang(s.Language)
			}
		}
		return c, nil
	}
	switch ctl.CodeOf(err) {
	case ctl.CodePermission:
		return nil, err
	case ctl.CodeNotRunning:
	default:
		return nil, err
	}
	if kind == kindRun {
		return nil, &ctl.Error{Code: ctl.CodeNotRunning, Err: err, Msg: err.Error() + "; " + notRunningHint()}
	}
	return a.offline(kind)
}

// offline opens the data directory for configuration-only access.
func (a *app) offline(kind cmdKind) (ctl.Controller, error) {
	dir := a.dataDirPath()
	if !a.dataDirExplicit() && !config.HasState(dir) {
		if leg := config.LegacyDir(); leg != "" && leg != dir && config.HasState(leg) {
			a.notef(i18n.T("found data of an older version in %s: use --data %s, or import it into the service with: advanced-wg install --import-from %s",
				"在 %s 发现旧版本数据：可使用 --data %s，或用 advanced-wg install --import-from %s 导入到服务"), leg, leg, leg)
		}
	}
	if kind == kindRead && !config.HasState(dir) {
		// nothing configured yet: read an empty configuration instead of
		// creating the data directory as a side effect of a query
		tmp, err := os.MkdirTemp("", "advanced-wg-empty-")
		if err != nil {
			return nil, err
		}
		a.cleanup = append(a.cleanup, func() { _ = os.RemoveAll(tmp) })
		dir = tmp
	}
	st, err := config.Open(dir)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, &ctl.Error{Code: ctl.CodePermission, Err: err, Msg: err.Error() + "; " + i18n.T(
				"the service is not running, and the data directory needs Administrator/root (or use --data DIR)",
				"服务未运行，且数据目录需要管理员/root 权限（或使用 --data 指定目录）")}
		}
		return nil, err
	}
	e := core.NewOffline(st)
	a.cleanup = append(a.cleanup, e.Close)
	a.ctrl = e
	if !a.langFixed {
		if l := st.Settings().Language; l != "" {
			i18n.SetLang(l)
		}
	}
	return e, nil
}

// applyOut is the outcome of a change for one instance (see doc.go).
type applyOut struct {
	Instance          string `json:"instance"`
	Running           bool   `json:"running"`
	Waited            bool   `json:"waited"`
	InSync            bool   `json:"in_sync"`
	DesiredGeneration int64  `json:"desired_generation"`
	AppliedGeneration int64  `json:"applied_generation"`
	ApplyMethod       string `json:"apply_method,omitempty"`
	LastError         string `json:"last_error,omitempty"`
}

// waitApplied waits until the running instance has applied its desired
// state (unless noWait) and reports how. It returns nil for a controller
// without a runtime (offline). The error is set if applying failed.
func (a *app) waitApplied(c ctl.Controller, ref string, noWait bool) (*applyOut, error) {
	if c.Mode() == ctl.ModeOffline {
		return nil, nil
	}
	out := &applyOut{Instance: ref}
	var st *ctl.Status
	var werr error
	if !noWait {
		ctx, cancel := context.WithTimeout(a.ctx, waitTimeout)
		st, werr = c.WaitSynced(ctx, ref)
		cancel()
		out.Waited = werr == nil
	}
	if st == nil {
		v, err := c.Instance(a.ctx, ref)
		if err != nil {
			return nil, err
		}
		st = &v.Status
	}
	out.Running = st.Running
	out.InSync = st.InSync
	out.DesiredGeneration = st.DesiredGeneration
	out.AppliedGeneration = st.AppliedGeneration
	out.ApplyMethod = st.ApplyMethod
	out.LastError = st.LastError
	switch {
	case werr != nil && !errors.Is(werr, context.DeadlineExceeded):
		return out, werr
	case werr != nil:
		return out, ctl.New(ctl.CodeGeneral, i18n.T("the change was saved, but the running instance did not apply it within ",
			"更改已保存，但运行中的实例未能在规定时间内应用：")+waitTimeout.String())
	case out.Running && !out.InSync && out.LastError != "" && out.Waited:
		return out, ctl.New(ctl.CodeGeneral, i18n.T("the change was saved, but applying it failed: ", "更改已保存，但应用失败：")+out.LastError)
	}
	return out, nil
}

// describeApply is the human-readable line for an applyOut.
func describeApply(c ctl.Controller, ap *applyOut) string {
	if c.Mode() == ctl.ModeOffline {
		return i18n.T("Saved to state.json (the service is not running; changes take effect when it starts the instance).",
			"已保存到 state.json（服务未运行，实例启动时生效）。")
	}
	if ap == nil {
		return ""
	}
	switch {
	case !ap.Running:
		return ""
	case ap.InSync:
		return i18n.T("Applied to the running instance (method: ", "已应用到运行中的实例（方式：") + methodText(ap.ApplyMethod) + i18n.T(").", "）。")
	case !ap.Waited:
		return i18n.T("Saved; the running instance is applying it.", "已保存，运行中的实例正在应用。")
	}
	return ""
}

func methodText(m string) string {
	switch m {
	case ctl.ApplyHot:
		return i18n.T("hot update", "热更新")
	case ctl.ApplyRestart:
		return i18n.T("restart", "重启")
	case ctl.ApplyStart:
		return i18n.T("start", "启动")
	case ctl.ApplyNone, "":
		return i18n.T("no runtime change", "无需运行时变更")
	}
	return m
}
