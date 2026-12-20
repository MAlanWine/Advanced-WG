// Package config defines the persistent data model and its storage.
// Everything lives in <data dir>/state.json (mode 0600, it contains private keys).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"time"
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
	Name         string    `json:"name" yaml:"name"`
	PublicKey    string    `json:"public_key" yaml:"public_key"`
	PresharedKey string    `json:"preshared_key" yaml:"preshared_key"`
	IP           string    `json:"ip" yaml:"ip"`
	RemoteAddr   string    `json:"remote_addr,omitempty" yaml:"remote_addr,omitempty"`
	CreatedAt    time.Time `json:"created_at" yaml:"created_at"`
	LastSeen     time.Time `json:"last_seen" yaml:"last_seen"`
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

	// Generation is the desired-state generation: it is incremented every time
	// a change that affects the running instance is persisted.
	Generation int64 `json:"generation,omitempty"`
	// XrayAPIPort is the local (127.0.0.1) port of this instance's xray API.
	// It is allocated once and then kept, so restarts do not change it.
	XrayAPIPort int `json:"xray_api_port,omitempty"`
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
