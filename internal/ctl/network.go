package ctl

import "advancedwg/internal/config"

// Network is the declarative description used by `apply` and `export`
// (network.yaml). Entries are matched by name. A field that is left out is
// not changed (or takes its default when the entry is created), so applying
// the same file again changes nothing.
//
// Secret fields (keys, tokens, node credentials) are only written by
// `export --include-secrets`; when they are absent from a file the existing
// values are kept.
type Network struct {
	Settings *NetSettings `yaml:"settings,omitempty" json:"settings,omitempty"`
	Servers  []NetServer  `yaml:"servers,omitempty" json:"servers,omitempty"`
	Clients  []NetClient  `yaml:"clients,omitempty" json:"clients,omitempty"`
	Nodes    []NetNode    `yaml:"nodes,omitempty" json:"nodes,omitempty"`
}

// NetSettings are the global settings.
type NetSettings struct {
	XrayPath     *string `yaml:"xray_path,omitempty" json:"xray_path,omitempty"`
	WGQuickPath  *string `yaml:"wg_quick_path,omitempty" json:"wg_quick_path,omitempty"`
	WGPath       *string `yaml:"wg_path,omitempty" json:"wg_path,omitempty"`
	XrayLogLevel *string `yaml:"xray_log_level,omitempty" json:"xray_log_level,omitempty"`
	Language     *string `yaml:"language,omitempty" json:"language,omitempty"`
}

// NetServer is a server instance.
type NetServer struct {
	Name      string         `yaml:"name" json:"name"`
	Interface *string        `yaml:"interface,omitempty" json:"interface,omitempty"`
	APIPort   *int           `yaml:"api_port,omitempty" json:"api_port,omitempty"`
	WGPort    *int           `yaml:"wg_port,omitempty" json:"wg_port,omitempty"`
	Subnet    *string        `yaml:"subnet,omitempty" json:"subnet,omitempty"`
	MTU       *int           `yaml:"mtu,omitempty" json:"mtu,omitempty"`
	Xray      *NetServerXray `yaml:"xray,omitempty" json:"xray,omitempty"`
	AutoStart *bool          `yaml:"autostart,omitempty" json:"autostart,omitempty"`

	// secrets
	Token             *string        `yaml:"token,omitempty" json:"token,omitempty"`
	PrivateKey        *string        `yaml:"private_key,omitempty" json:"private_key,omitempty"`
	TLSCert           *string        `yaml:"tls_cert,omitempty" json:"tls_cert,omitempty"`
	TLSKey            *string        `yaml:"tls_key,omitempty" json:"tls_key,omitempty"`
	XrayUUID          *string        `yaml:"xray_uuid,omitempty" json:"xray_uuid,omitempty"`
	RealityPrivateKey *string        `yaml:"reality_private_key,omitempty" json:"reality_private_key,omitempty"`
	RealityShortID    *string        `yaml:"reality_short_id,omitempty" json:"reality_short_id,omitempty"`
	Peers             *[]config.Peer `yaml:"peers,omitempty" json:"peers,omitempty"` // [] = no peers
}

// NetServerXray is the server's Xray inbound.
type NetServerXray struct {
	Enabled     *bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Port        *int    `yaml:"port,omitempty" json:"port,omitempty"`
	Security    *string `yaml:"security,omitempty" json:"security,omitempty"` // reality | none
	RealityDest *string `yaml:"reality_dest,omitempty" json:"reality_dest,omitempty"`
	RealitySNI  *string `yaml:"reality_sni,omitempty" json:"reality_sni,omitempty"`
}

// NetClient is a client instance.
type NetClient struct {
	Name      string  `yaml:"name" json:"name"`
	Interface *string `yaml:"interface,omitempty" json:"interface,omitempty"`
	// Join is an advwg:// join URL; it fills server, api_port, token and fingerprint.
	Join        *string   `yaml:"join,omitempty" json:"join,omitempty"`
	Server      *string   `yaml:"server,omitempty" json:"server,omitempty"`
	APIPort     *int      `yaml:"api_port,omitempty" json:"api_port,omitempty"`
	Fingerprint *string   `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
	Mode        *string   `yaml:"mode,omitempty" json:"mode,omitempty"` // direct | xray
	LocalPort   *int      `yaml:"local_port,omitempty" json:"local_port,omitempty"`
	Chain       *[]string `yaml:"chain,omitempty" json:"chain,omitempty"` // node names, first hop first
	AutoStart   *bool     `yaml:"autostart,omitempty" json:"autostart,omitempty"`
	// Fetch fetches the config from the server when the client has none yet.
	Fetch *bool `yaml:"fetch,omitempty" json:"fetch,omitempty"`

	// The token can be given inline (secret), read from a file (relative to
	// the YAML file) or from an environment variable. token_file / token_env
	// are resolved by the command line before the file is sent to the service.
	Token     *string `yaml:"token,omitempty" json:"token,omitempty"`
	TokenFile *string `yaml:"token_file,omitempty" json:"token_file,omitempty"`
	TokenEnv  *string `yaml:"token_env,omitempty" json:"token_env,omitempty"`

	// secret
	PrivateKey *string `yaml:"private_key,omitempty" json:"private_key,omitempty"`
}

// NetNode is a node of the library: either a share link or explicit fields.
type NetNode struct {
	Name          string  `yaml:"name" json:"name"`
	Link          *string `yaml:"link,omitempty" json:"link,omitempty"`
	Protocol      *string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	Address       *string `yaml:"address,omitempty" json:"address,omitempty"`
	Port          *int    `yaml:"port,omitempty" json:"port,omitempty"`
	UUID          *string `yaml:"uuid,omitempty" json:"uuid,omitempty"`         // secret
	Password      *string `yaml:"password,omitempty" json:"password,omitempty"` // secret
	Username      *string `yaml:"username,omitempty" json:"username,omitempty"`
	Method        *string `yaml:"method,omitempty" json:"method,omitempty"`
	AlterID       *int    `yaml:"alter_id,omitempty" json:"alter_id,omitempty"`
	Flow          *string `yaml:"flow,omitempty" json:"flow,omitempty"`
	Network       *string `yaml:"network,omitempty" json:"network,omitempty"`
	Security      *string `yaml:"security,omitempty" json:"security,omitempty"`
	SNI           *string `yaml:"sni,omitempty" json:"sni,omitempty"`
	ALPN          *string `yaml:"alpn,omitempty" json:"alpn,omitempty"`
	Fingerprint   *string `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
	PublicKey     *string `yaml:"public_key,omitempty" json:"public_key,omitempty"`
	ShortID       *string `yaml:"short_id,omitempty" json:"short_id,omitempty"`
	SpiderX       *string `yaml:"spider_x,omitempty" json:"spider_x,omitempty"`
	Path          *string `yaml:"path,omitempty" json:"path,omitempty"`
	Host          *string `yaml:"host,omitempty" json:"host,omitempty"`
	AllowInsecure *bool   `yaml:"allow_insecure,omitempty" json:"allow_insecure,omitempty"`
}

// ApplyOptions control Apply.
type ApplyOptions struct {
	DryRun bool `json:"dry_run"`
	// Prune deletes instances and nodes that are not in the file.
	Prune bool `json:"prune"`
}

// Change is one planned (or performed) change.
type Change struct {
	Action string   `json:"action"` // create | update | delete | fetch
	Kind   string   `json:"kind"`   // server | client | node | settings
	Name   string   `json:"name"`
	Fields []string `json:"fields,omitempty"`
}

// ApplyResult is the outcome of Apply.
type ApplyResult struct {
	DryRun  bool     `json:"dry_run"`
	Changes []Change `json:"changes"`
	// Warnings are non-fatal problems (for example a config fetch that failed).
	Warnings []string `json:"warnings,omitempty"`
}
