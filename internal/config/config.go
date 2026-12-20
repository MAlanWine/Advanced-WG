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
	ModeXray   Mode = "xray"   // WireGuard UDP carried over Xray (dokodemo-door + the server's Xray protocol over TCP)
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

	// XrayInbound is a copy of a server inbound library entry. nil = the
	// automatic VLESS + REALITY inbound built from the fields above. The copy
	// never follows later edits of the library entry; its Port is always 0
	// (the server's port is XrayPort).
	XrayInbound *InboundSpec `json:"xray_inbound,omitempty"`
	// XrayInboundFrom is the name of the library entry XrayInbound was copied
	// from (informational only, never a link).
	XrayInboundFrom string `json:"xray_inbound_from,omitempty"`

	Peers []Peer `json:"peers"`
}

// InboundSpec is a server-side Xray inbound: the body of a server inbound
// library entry and the copy stored on a server. Server inbounds are never
// converted to or from relay nodes (Node).
type InboundSpec struct {
	Protocol string `json:"protocol"`           // vless | vmess | trojan | shadowsocks
	Port     int    `json:"port,omitempty"`     // library: port applied to a server that copies it (0 = keep the server's)
	UUID     string `json:"uuid,omitempty"`     // vless, vmess
	Password string `json:"password,omitempty"` // trojan password; shadowsocks 2022 key (base64)
	Method   string `json:"method,omitempty"`   // shadowsocks 2022 method

	Network string `json:"network,omitempty"` // tcp | ws | httpupgrade | xhttp | grpc
	Path    string `json:"path,omitempty"`    // ws/httpupgrade/xhttp path, gRPC service name
	Host    string `json:"host,omitempty"`    // HTTP Host (ws/httpupgrade/xhttp)

	Security string `json:"security,omitempty"`  // none | tls | reality
	CertFile string `json:"cert_file,omitempty"` // tls: certificate (PEM) path on the server
	KeyFile  string `json:"key_file,omitempty"`  // tls: private key (PEM) path on the server
	ALPN     string `json:"alpn,omitempty"`      // tls: comma-separated, h2 and/or http/1.1 (never h3)
	PinCert  bool   `json:"pin_cert,omitempty"`  // tls: clients pin the certificate's SHA-256 (self-signed certificates)

	RealityPrivateKey  string `json:"reality_private_key,omitempty"`
	RealityPublicKey   string `json:"reality_public_key,omitempty"`
	RealityDest        string `json:"reality_dest,omitempty"`         // host:port
	RealityServerNames string `json:"reality_server_names,omitempty"` // comma-separated
	RealityShortID     string `json:"reality_short_id,omitempty"`

	// Client-facing fields (handed to clients with the connection parameters).
	ConnectAddress string `json:"connect_address,omitempty"` // address clients dial instead of the server address (CDN domain)
	ConnectPort    int    `json:"connect_port,omitempty"`    // port clients dial (0 = the server's Xray port)
	SNI            string `json:"sni,omitempty"`             // TLS server name clients send (tls, reality)
	Fingerprint    string `json:"fingerprint,omitempty"`     // uTLS fingerprint of clients (tls, reality; default chrome)
}

// InboundProfile is an entry of the server inbound library.
type InboundProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	InboundSpec
}

// XrayParams are the Xray connection parameters a server hands to its clients.
// Parameters from servers before 0.4 only fill the first group (VLESS over
// raw TCP); an empty Protocol means vless and an empty Network means tcp.
type XrayParams struct {
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`
	UUID        string `json:"uuid"`
	Security    string `json:"security"`
	PublicKey   string `json:"public_key,omitempty"`
	SNI         string `json:"sni,omitempty"`
	ShortID     string `json:"short_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`

	Network          string `json:"network,omitempty"`            // tcp | ws | httpupgrade | xhttp | grpc
	Path             string `json:"path,omitempty"`               // path or gRPC service name
	Host             string `json:"host,omitempty"`               // HTTP Host
	ALPN             string `json:"alpn,omitempty"`               // comma-separated
	Password         string `json:"password,omitempty"`           // trojan password, shadowsocks key
	Method           string `json:"method,omitempty"`             // shadowsocks method
	ConnectAddress   string `json:"connect_address,omitempty"`    // dial this instead of the server host (CDN)
	ConnectPort      int    `json:"connect_port,omitempty"`       // dial this port instead of Port
	PinnedCertSHA256 string `json:"pinned_cert_sha256,omitempty"` // hex SHA-256 of the server certificate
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
	ID          string `json:"id"`
	Name        string `json:"name"`
	Protocol    string `json:"protocol"` // vless vmess trojan shadowsocks socks http
	Address     string `json:"address"`
	Port        int    `json:"port"`
	UUID        string `json:"uuid,omitempty"`
	Password    string `json:"password,omitempty"`
	Username    string `json:"username,omitempty"`
	Method      string `json:"method,omitempty"` // shadowsocks cipher / vmess security
	AlterID     int    `json:"alter_id,omitempty"`
	Flow        string `json:"flow,omitempty"`
	Network     string `json:"network,omitempty"`     // tcp ws grpc httpupgrade xhttp
	HeaderType  string `json:"header_type,omitempty"` // tcp header obfuscation: "" (= none), none, http (Host and Path are the request's)
	Security    string `json:"security,omitempty"`    // none tls reality
	SNI         string `json:"sni,omitempty"`
	ALPN        string `json:"alpn,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	PublicKey   string `json:"public_key,omitempty"`
	ShortID     string `json:"short_id,omitempty"`
	SpiderX     string `json:"spider_x,omitempty"`
	Path        string `json:"path,omitempty"` // ws/httpupgrade/xhttp path, or gRPC serviceName
	Host        string `json:"host,omitempty"`
	// PinCertSHA256 pins the server certificate (tls): hex SHA-256 of the
	// certificate, as Xray's pinnedPeerCertSha256 expects.
	PinCertSHA256 string `json:"pin_cert_sha256,omitempty"`
	// AllowInsecure is only read from state written by older versions: Xray
	// removed allowInsecure, so nothing sets it any more and a node that
	// still has it is refused with an explanation (see PinCertSHA256).
	AllowInsecure bool `json:"allow_insecure,omitempty"`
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
	// Inbounds is the server inbound library (separate from the relay node library).
	Inbounds []*InboundProfile `json:"inbounds,omitempty"`
}

// Inbound looks a server inbound library entry up by ID.
func (d *Data) Inbound(id string) *InboundProfile {
	for _, p := range d.Inbounds {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// RemoveInbound deletes a server inbound library entry. Servers that copied
// it keep their copy.
func (d *Data) RemoveInbound(id string) {
	out := d.Inbounds[:0]
	for _, p := range d.Inbounds {
		if p.ID != id {
			out = append(out, p)
		}
	}
	d.Inbounds = out
	if len(d.Inbounds) == 0 {
		d.Inbounds = nil
	}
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
