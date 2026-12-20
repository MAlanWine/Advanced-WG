package upgrade

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"advancedwg/internal/ctl"
)

// Marker phases.
const (
	// PhaseRestarting: written by the old service when it accepted the
	// upgrade. The old service (OldPID) stops with the upgrade shutdown, the
	// next service takes the interfaces over.
	PhaseRestarting = "restarting"
	// PhaseRollingBack: written by the helper before it restores the old
	// binary. The failed new service (OldPID, if known) stops with the
	// upgrade shutdown and the restored old binary takes over.
	PhaseRollingBack = "rolling_back"
	// PhaseAdopted: the new service took the interfaces over (AdoptedBy).
	PhaseAdopted = "adopted"
)

// MarkerTTL is how long a marker is valid for a takeover (and for the
// upgrade shutdown) after it was written.
const MarkerTTL = 2 * time.Minute

// StaleAfter is the age after which a leftover marker no longer blocks a
// new upgrade and is removed by the service.
const StaleAfter = 10 * time.Minute

// Instance is a running instance recorded in the marker.
type Instance struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Interface string `json:"interface"`
	// WGKey is the hash of the WireGuard configuration the interface runs
	// with (interface name and config file content). The new service takes
	// the interface over only if its own desired configuration has the same
	// hash (xray and the config service are restarted in any case). Empty
	// when the old service did not leave the interface up (e.g. its last
	// apply had failed): the new service then starts it the normal way.
	WGKey      string `json:"wg_key,omitempty"`
	Generation int64  `json:"generation"`
	// InSync: the instance had applied its desired generation before the
	// upgrade. One that was not (its last change failed) only has to be
	// running afterwards to count as healthy, see Decide.
	InSync bool `json:"in_sync"`
}

// Marker is the handoff marker <data>/run/upgrade.json.
type Marker struct {
	Format     int       `json:"format"` // 1
	WrittenAt  time.Time `json:"written_at"`
	Phase      string    `json:"phase"`
	OldVersion string    `json:"old_version"`
	NewVersion string    `json:"new_version"`
	// OldExe is the installed binary the old service ran from (it now
	// holds the new binary); Backup is where the old binary is kept.
	OldExe string `json:"old_exe"`
	Backup string `json:"backup_path"`
	Style  Style  `json:"style"` // replacement style (rename | windows)
	// OldBootID identifies the service process that must stop with the
	// upgrade shutdown (WireGuard interfaces stay up): a random ID per
	// service process (ctl.Info.BootID), so a reused PID cannot be mistaken
	// for it. Empty = none. OldPID is informational.
	OldBootID string `json:"old_boot_id,omitempty"`
	OldPID    int    `json:"old_pid"`
	// HelperRestart is set by the helper right before it restarts the
	// service: only then is a stop of OldBootID an upgrade stop (a stop by
	// the administrator before that is a normal stop).
	HelperRestart bool      `json:"helper_restart"`
	AdoptedBy     int       `json:"adopted_by,omitempty"`
	AdoptedByBoot string    `json:"adopted_by_boot,omitempty"`
	AdoptedAt     time.Time `json:"adopted_at,omitzero"`
	Endpoint      string    `json:"endpoint"`
	DataDir       string    `json:"data_dir"`
	// HelperTimeout is the health-check window of the helper.
	HelperTimeout Duration `json:"helper_timeout,omitempty"`
	// Instances were running when the upgrade started (the old service
	// refreshes the list, with WireGuard keys, when it stops).
	Instances      []Instance `json:"instances"`
	Rollbacks      int        `json:"rollbacks"`
	RollbackReason string     `json:"rollback_reason,omitempty"`
}

// Duration is a time.Duration written as a string ("30s") in JSON.
type Duration time.Duration

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// RunDir is <data>/run.
func RunDir(dataDir string) string { return filepath.Join(dataDir, "run") }

// MarkerPath is <data>/run/upgrade.json.
func MarkerPath(dataDir string) string { return filepath.Join(RunDir(dataDir), "upgrade.json") }

// ResultPath is <data>/run/upgrade-result.json.
func ResultPath(dataDir string) string { return filepath.Join(RunDir(dataDir), "upgrade-result.json") }

// LogPath is <data>/upgrade.log, the helper's own log.
func LogPath(dataDir string) string { return filepath.Join(dataDir, "upgrade.log") }

// ErrMalformed is returned for a marker or result file that cannot be parsed.
var ErrMalformed = errors.New("malformed upgrade file")

// writeJSONAtomic writes v to path through a temporary file and a rename.
func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := renameRetry(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// renameRetry renames, retrying for a moment on Windows, where the rename
// fails while another process (e.g. the service reading the result file)
// has the target open.
func renameRetry(from, to string) error {
	err := os.Rename(from, to)
	for i := 1; err != nil && runtime.GOOS == "windows" && i <= 20; i++ {
		time.Sleep(time.Duration(i) * 10 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

// ReadMarker reads the marker. It returns (nil, nil) if there is none and
// ErrMalformed if it cannot be parsed.
func ReadMarker(dataDir string) (*Marker, error) {
	b, err := os.ReadFile(MarkerPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m Marker
	if json.Unmarshal(b, &m) != nil || m.Format != 1 || m.WrittenAt.IsZero() {
		return nil, ErrMalformed
	}
	return &m, nil
}

// WriteMarker writes the marker atomically.
func WriteMarker(dataDir string, m *Marker) error {
	if m.Format == 0 {
		m.Format = 1
	}
	return writeJSONAtomic(MarkerPath(dataDir), m)
}

// RemoveMarker deletes the marker (no error if there is none).
func RemoveMarker(dataDir string) error {
	err := os.Remove(MarkerPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// age is the marker's age at now (a marker from the future counts as fresh).
func (m *Marker) age(now time.Time) time.Duration {
	a := now.Sub(m.WrittenAt)
	if a < 0 {
		return 0
	}
	return a
}

func (m *Marker) handingOver() bool {
	return m.Phase == PhaseRestarting || m.Phase == PhaseRollingBack
}

// ValidForShutdown reports whether the service process with boot ID bootID
// must stop with the upgrade shutdown (leaving WireGuard interfaces up): the
// marker names it and the helper is restarting it.
func (m *Marker) ValidForShutdown(bootID string, now time.Time) bool {
	return m != nil && m.handingOver() && m.HelperRestart && bootID != "" && m.OldBootID == bootID && m.age(now) <= MarkerTTL
}

// ValidForTakeover reports whether a service process that is starting must
// take the interfaces listed in the marker over (a starting process is never
// the one that wrote it, whatever its PID).
func (m *Marker) ValidForTakeover(now time.Time) bool {
	return m != nil && m.handingOver() && m.age(now) <= MarkerTTL
}

// Stale reports whether the marker is old enough to be removed and no longer
// block a new upgrade.
func (m *Marker) Stale(now time.Time) bool { return m == nil || m.age(now) > StaleAfter }

// ResultFile is <data>/run/upgrade-result.json.
type ResultFile struct {
	ctl.UpgradeResult
	// Reported: the service has written the result to its log.
	Reported bool `json:"reported"`
}

// ReadResult reads the result file ((nil, nil) if there is none).
func ReadResult(dataDir string) (*ResultFile, error) {
	b, err := os.ReadFile(ResultPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r ResultFile
	if json.Unmarshal(b, &r) != nil || r.Time.IsZero() {
		return nil, ErrMalformed
	}
	return &r, nil
}

// WriteResult writes the result file atomically.
func WriteResult(dataDir string, r *ResultFile) error {
	return writeJSONAtomic(ResultPath(dataDir), r)
}
