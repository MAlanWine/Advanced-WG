package ctl

import "time"

// UpgradeRequest asks the service to replace its own binary with the file at
// Path and restart through the service manager (see package upgrade).
type UpgradeRequest struct {
	Path   string `json:"path"`              // absolute path of the new binary
	Force  bool   `json:"force,omitempty"`   // allow the same version or a downgrade
	DryRun bool   `json:"dry_run,omitempty"` // validate and return the plan, change nothing
}

// UpgradeInstance is a running instance named in an upgrade plan.
type UpgradeInstance struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Interface string `json:"interface"`
}

// UpgradePlan is what an upgrade does (or did: Accepted).
type UpgradePlan struct {
	// Accepted: the binary was replaced and the helper started; the service
	// restarts in the background. False for a dry run.
	Accepted   bool              `json:"accepted"`
	DryRun     bool              `json:"dry_run"`
	Offline    bool              `json:"offline"` // the service was not running: file replaced only
	OS         string            `json:"os"`      // goos/goarch
	Exe        string            `json:"exe"`     // installed binary that is replaced
	Backup     string            `json:"backup"`  // where the current binary is kept
	NewFile    string            `json:"new_file"`
	OldVersion string            `json:"old_version"`
	NewVersion string            `json:"new_version"`
	Instances  []UpgradeInstance `json:"instances"` // running instances (handed over)
	Steps      []string          `json:"steps"`
	Notes      []string          `json:"notes,omitempty"`
}

// UpgradeResult is the outcome of the last upgrade, written by the upgrade
// helper to <data>/run/upgrade-result.json.
type UpgradeResult struct {
	Time       time.Time `json:"time"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	OK         bool      `json:"ok"`
	RolledBack bool      `json:"rolled_back"`
	Reason     string    `json:"reason,omitempty"`   // why the upgrade failed
	Warnings   []string  `json:"warnings,omitempty"` // e.g. an auto-start instance that was not running before either
	// RollbackError is set when restoring or restarting the old binary failed too.
	RollbackError string `json:"rollback_error,omitempty"`
}
