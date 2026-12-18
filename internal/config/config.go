// Package config defines the persistent data model and its storage.
// Everything lives in <data dir>/state.json (mode 0600, it contains private keys).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"advancedwg/internal/i18n"
)

const AppName = "advanced-wg"

// Kind is the instance type.
type Kind string

const (
	KindServer Kind = "server"
	KindClient Kind = "client"
)

// Mode is how a client reaches the server's WireGuard.
type Mode string

const (
	ModeDirect Mode = "direct" // WireGuard UDP straight to the server
	ModeXray   Mode = "xray"   // WireGuard UDP carried over Xray (dokodemo-door + VLESS over TCP)
)

// Peer is a client registered on a server.
type Peer struct {
	Name         string    `json:"name"`
	PublicKey    string    `json:"public_key"`
	PresharedKey string    `json:"preshared_key"`
	IP           string    `json:"ip"`
	RemoteAddr   string    `json:"remote_addr,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastSeen     time.Time `json:"last_seen"`
}

// ServerConfig is the configuration of a server instance.
type ServerConfig struct {
	APIPort     int    `json:"api_port"`
	WGPort      int    `json:"wg_port"`
	Subnet      string `json:"subnet"`
	MTU         int    `json:"mtu"`
	Token       string `json:"token"`
	PrivateKey  string `json:"private_key"`
	PublicKey   string `json:"public_key"`
	TLSCert     string `json:"tls_cert"`
	TLSKey      string `json:"tls_key"`
	Fingerprint string `json:"fingerprint"`

	XrayEnabled       bool   `json:"xray_enabled"`
	XrayPort          int    `json:"xray_port"`
	XraySecurity      string `json:"xray_security"` // reality | none
	XrayUUID          string `json:"xray_uuid"`
	RealityPrivateKey string `json:"reality_private_key"`
	RealityPublicKey  string `json:"reality_public_key"`
	RealityDest       string `json:"reality_dest"`
	RealitySNI        string `json:"reality_sni"`
	RealityShortID    string `json:"reality_short_id"`

	Peers []Peer `json:"peers"`
}

// XrayParams are the Xray connection parameters a server hands to its clients.
type XrayParams struct {
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`
	UUID        string `json:"uuid"`
	Security    string `json:"security"`
	PublicKey   string `json:"public_key,omitempty"`
	SNI         string `json:"sni,omitempty"`
	ShortID     string `json:"short_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ReceivedConfig is what a client obtained from the server.
type ReceivedConfig struct {
	Address         string      `json:"address"` // e.g. 10.66.0.2/24
	ServerIP        string      `json:"server_ip"`
	Subnet          string      `json:"subnet"`
	ServerPublicKey string      `json:"server_public_key"`
	PresharedKey    string      `json:"preshared_key"`
	WGPort          int         `json:"wg_port"`
	MTU             int         `json:"mtu"`
	Keepalive       int         `json:"keepalive"`
	Xray            *XrayParams `json:"xray,omitempty"`
	FetchedAt       time.Time   `json:"fetched_at"`
}

// ClientConfig is the configuration of a client instance.
type ClientConfig struct {
	ServerHost  string          `json:"server_host"`
	APIPort     int             `json:"api_port"`
	Token       string          `json:"token"`
	Fingerprint string          `json:"fingerprint"` // pinned SHA-256 of the server certificate
	Mode        Mode            `json:"mode"`
	LocalPort   int             `json:"local_port"` // local dokodemo-door UDP port
	Chain       []string        `json:"chain"`      // relay node IDs, first hop first
	PrivateKey  string          `json:"private_key"`
	PublicKey   string          `json:"public_key"`
	Received    *ReceivedConfig `json:"received,omitempty"`
}

// Instance is either a server or a client.
type Instance struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Kind      Kind          `json:"kind"`
	Interface string        `json:"interface"`
	AutoStart bool          `json:"auto_start"`
	CreatedAt time.Time     `json:"created_at"`
	Server    *ServerConfig `json:"server,omitempty"`
	Client    *ClientConfig `json:"client,omitempty"`
}

// Node is an outbound entry in the Xray node library.
type Node struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"` // vless vmess trojan shadowsocks socks http
	Address       string `json:"address"`
	Port          int    `json:"port"`
	UUID          string `json:"uuid,omitempty"`
	Password      string `json:"password,omitempty"`
	Username      string `json:"username,omitempty"`
	Method        string `json:"method,omitempty"` // shadowsocks cipher / vmess security
	AlterID       int    `json:"alter_id,omitempty"`
	Flow          string `json:"flow,omitempty"`
	Network       string `json:"network,omitempty"`  // tcp ws grpc httpupgrade xhttp
	Security      string `json:"security,omitempty"` // none tls reality
	SNI           string `json:"sni,omitempty"`
	ALPN          string `json:"alpn,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	PublicKey     string `json:"public_key,omitempty"`
	ShortID       string `json:"short_id,omitempty"`
	SpiderX       string `json:"spider_x,omitempty"`
	Path          string `json:"path,omitempty"` // ws/httpupgrade/xhttp path, or gRPC serviceName
	Host          string `json:"host,omitempty"`
	AllowInsecure bool   `json:"allow_insecure,omitempty"`
}

// Settings are global settings.
type Settings struct {
	XrayPath     string `json:"xray_path"`
	WGQuickPath  string `json:"wg_quick_path"` // Linux/macOS: wg-quick; Windows: wireguard.exe
	WGPath       string `json:"wg_path"`
	XrayLogLevel string `json:"xray_log_level"`
	Language     string `json:"language"` // en | zh
}

// Data is the full content of state.json.
type Data struct {
	Version   int         `json:"version"`
	Settings  Settings    `json:"settings"`
	Instances []*Instance `json:"instances"`
	Nodes     []*Node     `json:"nodes"`
}

// Instance looks an instance up by ID (internal pointer; use inside Update only).
func (d *Data) Instance(id string) *Instance {
	for _, in := range d.Instances {
		if in.ID == id {
			return in
		}
	}
	return nil
}

// Node looks a node up by ID.
func (d *Data) Node(id string) *Node {
	for _, n := range d.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// RemoveInstance deletes an instance.
func (d *Data) RemoveInstance(id string) {
	out := d.Instances[:0]
	for _, in := range d.Instances {
		if in.ID != id {
			out = append(out, in)
		}
	}
	d.Instances = out
}

// RemoveNode deletes a node and removes it from every client's relay chain.
func (d *Data) RemoveNode(id string) {
	out := d.Nodes[:0]
	for _, n := range d.Nodes {
		if n.ID != id {
			out = append(out, n)
		}
	}
	d.Nodes = out
	for _, in := range d.Instances {
		if in.Client == nil {
			continue
		}
		chain := in.Client.Chain[:0]
		for _, c := range in.Client.Chain {
			if c != id {
				chain = append(chain, c)
			}
		}
		in.Client.Chain = chain
	}
}

// InterfaceInUse reports whether another instance already uses the interface name.
func (d *Data) InterfaceInUse(name, exceptID string) bool {
	for _, in := range d.Instances {
		if in.ID != exceptID && in.Interface == name {
			return true
		}
	}
	return false
}

// NewID returns a random ID.
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// DefaultDir is the default data directory; ADVANCED_WG_HOME overrides it.
func DefaultDir() (string, error) {
	if d := os.Getenv("ADVANCED_WG_HOME"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, AppName), nil
}

// Store is the thread-safe persistent store. All read accessors return deep copies.
type Store struct {
	mu   sync.Mutex
	dir  string
	data Data
}

// Open opens (or initializes) a data directory.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	b, err := os.ReadFile(s.statePath())
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.data = Data{Version: 1, Settings: Settings{XrayLogLevel: "warning", Language: i18n.EN}}
		if err := s.save(); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf(i18n.T("cannot parse %s: %w", "解析 %s 失败: %w"), s.statePath(), err)
		}
	}
	return s, nil
}

func (s *Store) statePath() string { return filepath.Join(s.dir, "state.json") }

// Dir is the data directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) save() error {
	b, err := json.MarshalIndent(&s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.statePath())
}

// Update mutates the data under the lock and saves it. If fn fails, nothing is
// saved and the in-memory changes are rolled back.
func (s *Store) Update(fn func(d *Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	backup := clone(&s.data)
	if err := fn(&s.data); err != nil {
		s.data = *backup
		return err
	}
	return s.save()
}

// Instances returns copies of all instances.
func (s *Store) Instances() []*Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Instance, 0, len(s.data.Instances))
	for _, in := range s.data.Instances {
		out = append(out, clone(in))
	}
	return out
}

// Instance returns a copy of one instance.
func (s *Store) Instance(id string) (*Instance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.data.Instance(id)
	if in == nil {
		return nil, false
	}
	return clone(in), true
}

// Nodes returns copies of all nodes.
func (s *Store) Nodes() []*Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Node, 0, len(s.data.Nodes))
	for _, n := range s.data.Nodes {
		out = append(out, clone(n))
	}
	return out
}

// Node returns a copy of one node.
func (s *Store) Node(id string) (*Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.data.Node(id)
	if n == nil {
		return nil, false
	}
	return clone(n), true
}

// Settings returns the global settings.
func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

func clone[T any](v *T) *T {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	out := new(T)
	_ = json.Unmarshal(b, out)
	return out
}
