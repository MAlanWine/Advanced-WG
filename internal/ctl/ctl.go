// Package ctl defines the Controller interface shared by the TUI and the
// command line, and the types that travel over the local control API (IPC).
//
// There are two implementations:
//   - core.Engine: the local implementation, used inside the service process
//     (and by the TUI's embedded mode / offline command line);
//   - ipc.Client: the remote implementation, talking to the service.
package ctl

import (
	"context"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/wg"
)

// Mode is how a Controller runs instances.
type Mode string

const (
	ModeService  Mode = "service"  // talking to the background service
	ModeEmbedded Mode = "embedded" // instances run inside this process and stop when it exits
	ModeOffline  Mode = "offline"  // no runtime: configuration only (state.json under a file lock)
)

// Apply methods reported in Status.ApplyMethod.
const (
	ApplyStart   = "start"   // applied by starting the instance
	ApplyHot     = "hot"     // applied without interrupting the tunnel
	ApplyRestart = "restart" // applied by restarting (part of) the instance
	ApplyNone    = "none"    // nothing to change at runtime
)

// Status is an instance's runtime status.
type Status struct {
	Running     bool      `json:"running"`
	Busy        bool      `json:"busy"`
	Since       time.Time `json:"since,omitzero"`
	HasXray     bool      `json:"has_xray"`
	XrayRunning bool      `json:"xray_running"`

	DesiredGeneration int64     `json:"desired_generation"`
	AppliedGeneration int64     `json:"applied_generation"`
	InSync            bool      `json:"in_sync"`
	ApplyMethod       string    `json:"apply_method,omitempty"`
	LastError         string    `json:"last_error,omitempty"`
	AppliedAt         time.Time `json:"applied_at,omitzero"`
}

// InstanceView is an instance together with its runtime status.
type InstanceView struct {
	Instance *config.Instance `json:"instance"`
	Status   Status           `json:"status"`
}

// Info describes the controller's process.
type Info struct {
	Version     string `json:"version"`
	Mode        Mode   `json:"mode"`
	DataDir     string `json:"data_dir"`
	PID         int    `json:"pid"`
	Admin       bool   `json:"admin"`
	OS          string `json:"os"`
	Lang        string `json:"lang"`
	XrayPath    string `json:"xray_path,omitempty"`
	XrayVersion string `json:"xray_version,omitempty"`
	XrayError   string `json:"xray_error,omitempty"`
	WGQuickTool string `json:"wg_quick_tool"`
	WGTool      string `json:"wg_tool"`
	WGError     string `json:"wg_error,omitempty"`
	WGBackend   string `json:"wg_backend,omitempty"` // wgctrl | wg
	Running     int    `json:"running"`
	// BootID is a random ID of the service process (service mode only): unlike
	// the PID it is never reused, so the upgrade can tell processes apart.
	BootID string `json:"boot_id,omitempty"`
	// Exe is the binary the service runs from (service mode only).
	Exe string `json:"exe,omitempty"`
	// LastUpgrade is the outcome of the last `advanced-wg upgrade` (omitted if none).
	LastUpgrade *UpgradeResult `json:"last_upgrade,omitempty"`
	// ForwardChecks are the forwarding checks of the running servers (Linux
	// only; omitted elsewhere and when no server runs).
	ForwardChecks []ForwardCheck `json:"forwarding_checks,omitempty"`
}

// ForwardCheck is the result of the read-only check for problems that block
// traffic between the clients of a running server on Linux: IP forwarding
// disabled, or the firewall (ufw, iptables, Docker, nftables) dropping
// forwarded traffic from the WireGuard interface back to it.
type ForwardCheck struct {
	InstanceID string    `json:"instance_id"`
	Name       string    `json:"name"`
	Interface  string    `json:"interface"`
	CheckedAt  time.Time `json:"checked_at"`
	// Findings lists the problems found; empty means none.
	Findings []ForwardFinding `json:"findings"`
	// Checked lists what was inspected, Skipped what could not be (and why).
	Checked []string `json:"checked,omitempty"`
	Skipped []string `json:"skipped,omitempty"`
}

// ForwardFinding is one problem found by a ForwardCheck. The texts are in the
// language of the process that ran the check.
type ForwardFinding struct {
	Kind    string   `json:"kind"`   // forwarding_off | forward_dropped | unknown
	Family  string   `json:"family"` // ipv4 | ipv6 | ipv4+ipv6
	Source  string   `json:"source"` // sysctl | ufw | iptables | ip6tables | docker | nftables
	Message string   `json:"message"`
	Fix     []string `json:"fix"`
	Note    string   `json:"note,omitempty"`
	// Text is Message, Fix and Note as one paragraph.
	Text string `json:"text"`
}

// ServerOptions creates or changes a server. nil fields are left unchanged
// (or take their defaults on create).
type ServerOptions struct {
	Name         *string `json:"name,omitempty"`
	Interface    *string `json:"interface,omitempty"`
	APIPort      *int    `json:"api_port,omitempty"`
	WGPort       *int    `json:"wg_port,omitempty"`
	Subnet       *string `json:"subnet,omitempty"`
	MTU          *int    `json:"mtu,omitempty"`
	XrayEnabled  *bool   `json:"xray_enabled,omitempty"`
	XrayPort     *int    `json:"xray_port,omitempty"`
	XraySecurity *string `json:"xray_security,omitempty"`
	RealityDest  *string `json:"reality_dest,omitempty"`
	RealitySNI   *string `json:"reality_sni,omitempty"`
	// Inbound copies a server inbound library entry (name or ID) into the
	// server, or "auto" returns to the automatic VLESS + REALITY inbound.
	// Picking an entry enables Xray unless XrayEnabled is false; a port in
	// the entry sets the Xray port unless XrayPort is given.
	Inbound   *string `json:"inbound,omitempty"`
	AutoStart *bool   `json:"auto_start,omitempty"`
}

// InboundAuto is the ServerOptions.Inbound value that selects the automatic
// VLESS + REALITY inbound.
const InboundAuto = "auto"

// InboundResult is the outcome of saving a server inbound library entry.
type InboundResult struct {
	Inbound *config.InboundProfile `json:"inbound"`
	// Warnings are non-fatal problems, e.g. a TLS certificate file that
	// cannot be read (yet).
	Warnings []string `json:"warnings,omitempty"`
}

// ClientOptions creates or changes a client. nil fields are left unchanged.
type ClientOptions struct {
	Name        *string   `json:"name,omitempty"`
	Interface   *string   `json:"interface,omitempty"`
	ServerHost  *string   `json:"server_host,omitempty"`
	APIPort     *int      `json:"api_port,omitempty"`
	Token       *string   `json:"token,omitempty"`
	Fingerprint *string   `json:"fingerprint,omitempty"`
	Mode        *string   `json:"mode,omitempty"`
	LocalPort   *int      `json:"local_port,omitempty"`
	Chain       *[]string `json:"chain,omitempty"` // node names or IDs, first hop first
	AutoStart   *bool     `json:"auto_start,omitempty"`
}

// SettingsOptions changes global settings. nil fields are left unchanged.
type SettingsOptions struct {
	XrayPath     *string `json:"xray_path,omitempty"`
	WGQuickPath  *string `json:"wg_quick_path,omitempty"`
	WGPath       *string `json:"wg_path,omitempty"`
	XrayLogLevel *string `json:"xray_log_level,omitempty"`
	Language     *string `json:"language,omitempty"`
}

// ImportResult is the outcome of importing share links.
type ImportResult struct {
	Added  []*config.Node `json:"added"`
	Errors []string       `json:"errors,omitempty"`
	// Warnings are per-node notes about imported nodes (e.g. a link asked to
	// skip the certificate check, which was dropped).
	Warnings []string `json:"warnings,omitempty"`
}

// FetchResult is the outcome of fetching a client's config.
type FetchResult struct {
	Message     string `json:"message"`
	Address     string `json:"address"`
	Pinned      bool   `json:"pinned"`
	Fingerprint string `json:"fingerprint"`
}

// Controller is every query and operation the TUI and the command line use.
// Instance and node references (ref) are a name or an ID.
type Controller interface {
	Mode() Mode
	Info(ctx context.Context) (*Info, error)

	Instances(ctx context.Context) ([]InstanceView, error)
	Instance(ctx context.Context, ref string) (*InstanceView, error)
	CreateServer(ctx context.Context, o ServerOptions) (*InstanceView, error)
	UpdateServer(ctx context.Context, ref string, o ServerOptions) (*InstanceView, error)
	CreateClient(ctx context.Context, o ClientOptions) (*InstanceView, error)
	UpdateClient(ctx context.Context, ref string, o ClientOptions) (*InstanceView, error)
	SetAutoStart(ctx context.Context, ref string, on bool) (*InstanceView, error)
	DeleteInstance(ctx context.Context, ref string) error

	Start(ctx context.Context, ref string) error
	Stop(ctx context.Context, ref string) error
	Restart(ctx context.Context, ref string) error
	// WaitSynced blocks until the running instance has applied its desired
	// generation (or ctx ends) and returns the final status.
	WaitSynced(ctx context.Context, ref string) (*Status, error)

	FetchClientConfig(ctx context.Context, ref string) (*FetchResult, error)
	PeerStats(ctx context.Context, ref string) (map[string]wg.PeerStatus, error)
	RemovePeer(ctx context.Context, ref, peer string) (*config.Peer, error)
	RegenerateToken(ctx context.Context, ref string) (string, error)
	// ForwardCheck returns the forwarding check of a running server (see
	// ForwardCheck). The result is cached: it is run when the server starts
	// and again when the cached result is older than a minute, or at once
	// with refresh. It returns nil (no error) when the check does not apply:
	// not Linux, offline, not a server, or not running.
	ForwardCheck(ctx context.Context, ref string, refresh bool) (*ForwardCheck, error)

	Logs(ctx context.Context, ref string, lines int) ([]string, error)
	// FollowLogs sends the last `lines` lines and then every new line to fn
	// until ctx is cancelled.
	FollowLogs(ctx context.Context, ref string, lines int, fn func(line string)) error

	Nodes(ctx context.Context) ([]*config.Node, error)
	Node(ctx context.Context, ref string) (*config.Node, error)
	SaveNode(ctx context.Context, n *config.Node) (*config.Node, error) // create (empty or unknown ID) or replace
	ImportNodes(ctx context.Context, text string) (*ImportResult, error)
	DeleteNode(ctx context.Context, ref string) error

	// Server inbound library (separate from the relay nodes; entries are
	// copied into servers with ServerOptions.Inbound). Names are unique.
	Inbounds(ctx context.Context) ([]*config.InboundProfile, error)
	Inbound(ctx context.Context, ref string) (*config.InboundProfile, error)
	SaveInbound(ctx context.Context, p *config.InboundProfile) (*InboundResult, error) // create (empty or unknown ID) or replace
	DeleteInbound(ctx context.Context, ref string) error

	Settings(ctx context.Context) (*config.Settings, error)
	UpdateSettings(ctx context.Context, o SettingsOptions) (*config.Settings, error)

	Apply(ctx context.Context, n *Network, o ApplyOptions) (*ApplyResult, error)
	Export(ctx context.Context, includeSecrets bool) (*Network, error)

	// Upgrade replaces the service binary and restarts the service with a
	// handoff (WireGuard interfaces stay up). Only the service implements it:
	// offline it fails with CodeNotRunning, embedded with CodeUsage.
	Upgrade(ctx context.Context, r UpgradeRequest) (*UpgradePlan, error)
}

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }
