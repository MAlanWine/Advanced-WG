package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// pidRecord is written to <data>/run/xray-<instance>.pid for every running
// xray child. After a crash of the service (or on macOS, which has no
// parent-death signal) the next service start uses it to find and kill
// leftover processes - but only after checking that the PID still belongs to
// that xray (same executable and config file, same start time), so a reused
// PID is never killed.
type pidRecord struct {
	PID     int    `json:"pid"`
	Exe     string `json:"exe"`
	Config  string `json:"config"`
	Started int64  `json:"started,omitempty"` // process start time (OS specific units), 0 if unknown
}

func writePidFile(path string, pid int, exe, conf string) {
	if pid <= 0 {
		return
	}
	rec := pidRecord{PID: pid, Exe: exe, Config: conf, Started: procStartTime(pid)}
	b, _ := json.Marshal(rec)
	_ = writeFile(path, b)
}

func removePidFile(path string) { _ = os.Remove(path) }

func samePath(a, b string) bool {
	if ca, err := filepath.EvalSymlinks(a); err == nil {
		a = ca
	}
	if cb, err := filepath.EvalSymlinks(b); err == nil {
		b = cb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// CleanupResult describes what CleanupOrphans did.
type CleanupResult struct {
	KilledXray []int    `json:"killed_xray,omitempty"`
	DownedWG   []string `json:"downed_wg,omitempty"`
	// KeptWG are interfaces left up for an upgrade handoff (CleanupOrphansKeep).
	KeptWG []string `json:"kept_wg,omitempty"`
	Errors []string `json:"errors,omitempty"`
}

// CleanupOrphans kills xray processes left behind by a previous run of the
// service and brings down WireGuard interfaces of this program's instances
// that are up although no instance is running. Call it at service start,
// before any instance is started.
func (e *Engine) CleanupOrphans() CleanupResult { return e.cleanupOrphans(nil) }

// cleanupOrphans: interfaces of the instances in keep (same interface name)
// are not brought down but recorded for StartAdopted.
func (e *Engine) cleanupOrphans(keep map[string]HandoffInstance) CleanupResult {
	var res CleanupResult
	files, _ := filepath.Glob(filepath.Join(e.runDir(), "xray-*.pid"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var rec pidRecord
		if json.Unmarshal(b, &rec) != nil || rec.PID <= 0 {
			os.Remove(f)
			continue
		}
		if verifyProcess(rec) {
			if p, err := os.FindProcess(rec.PID); err == nil {
				if err := p.Kill(); err != nil {
					res.Errors = append(res.Errors, err.Error())
				} else {
					res.KilledXray = append(res.KilledXray, rec.PID)
					waitGone(rec.PID, 3*time.Second)
				}
			}
		}
		os.Remove(f)
	}
	m := e.wg()
	if m.Check() == nil {
		for _, in := range e.Store.Instances() {
			if h, ok := keep[in.ID]; ok && h.Interface == in.Interface && !e.IsRunning(in.ID) {
				// upgrade handoff: StartAdopted takes it over (or rebuilds it
				// if its configuration changed); also when it is not up any
				// more, so that it is started again in any case
				e.mu.Lock()
				if e.adopt == nil {
					e.adopt = map[string]HandoffInstance{}
				}
				e.adopt[in.ID] = h
				e.mu.Unlock()
				if h.WGKey != "" && m.IsUp(in.Interface) {
					res.KeptWG = append(res.KeptWG, in.Interface)
				}
				continue
			}
			if e.IsRunning(in.ID) || !m.IsUp(in.Interface) {
				continue
			}
			if err := m.Down(in.Interface, e.wgConfPath(in.Interface)); err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				res.DownedWG = append(res.DownedWG, in.Interface)
			}
		}
	}
	return res
}

func waitGone(pid int, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) && processAlive(pid) {
		time.Sleep(100 * time.Millisecond)
	}
}

// AutoStartAll starts every instance with AutoStart set and returns the
// errors by instance name.
func (e *Engine) AutoStartAll() map[string]error {
	errs := map[string]error{}
	for _, in := range e.Store.Instances() {
		if !in.AutoStart {
			continue
		}
		if err := e.startID(in.ID); err != nil {
			errs[in.Name] = err
		}
	}
	return errs
}
