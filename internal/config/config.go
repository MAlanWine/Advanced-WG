// Package config 定义 Advanced-WG 的持久化数据模型与存储。
// 所有数据保存在数据目录下的 state.json 中（权限 0600，包含私钥）。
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
)

const AppName = "advanced-wg"

// Kind 实例类型。
type Kind string

const (
	KindServer Kind = "server"
	KindClient Kind = "client"
)

// Mode 客户端连接方式。
type Mode string

const (
	ModeDirect Mode = "direct" // 直连 WireGuard 端口
	ModeXray   Mode = "xray"   // 经由 Xray (dokodemo-door + VLESS) 转发
)

// Peer 服务端记录的一个已注册客户端。
type Peer struct {
	Name         string    `json:"name"`
	PublicKey    string    `json:"public_key"`
	PresharedKey string    `json:"preshared_key"`
	IP           string    `json:"ip"`
	RemoteAddr   string    `json:"remote_addr,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastSeen     time.Time `json:"last_seen"`
}

// ServerConfig 服务端实例配置。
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

// XrayParams 服务端下发给客户端的 Xray 连接参数。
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

// ReceivedConfig 客户端从服务端获取到的连接配置。
type ReceivedConfig struct {
	Address         string      `json:"address"` // 例如 10.66.0.2/24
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

// ClientConfig 客户端实例配置。
type ClientConfig struct {
	ServerHost  string          `json:"server_host"`
	APIPort     int             `json:"api_port"`
	Token       string          `json:"token"`
	Fingerprint string          `json:"fingerprint"` // 服务端证书 SHA-256 指纹（固定）
	Mode        Mode            `json:"mode"`
	LocalPort   int             `json:"local_port"` // dokodemo-door 本地 UDP 端口
	Chain       []string        `json:"chain"`      // 代理链节点 ID，顺序：第一跳 → 最后一跳
	PrivateKey  string          `json:"private_key"`
	PublicKey   string          `json:"public_key"`
	Received    *ReceivedConfig `json:"received,omitempty"`
}

// Instance 一个服务端或客户端实例。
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

// Node Xray 节点库中的一个出站节点。
type Node struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"` // vless vmess trojan shadowsocks socks http
	Address       string `json:"address"`
	Port          int    `json:"port"`
	UUID          string `json:"uuid,omitempty"`
	Password      string `json:"password,omitempty"`
	Username      string `json:"username,omitempty"`
	Method        string `json:"method,omitempty"` // ss 加密方式 / vmess security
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
	Path          string `json:"path,omitempty"` // ws/httpupgrade/xhttp 路径，或 grpc serviceName
	Host          string `json:"host,omitempty"`
	AllowInsecure bool   `json:"allow_insecure,omitempty"`
}

// Settings 全局设置。
type Settings struct {
	XrayPath     string `json:"xray_path"`
	WGQuickPath  string `json:"wg_quick_path"` // Linux/macOS: wg-quick；Windows: wireguard.exe
	WGPath       string `json:"wg_path"`
	XrayLogLevel string `json:"xray_log_level"`
}

// Data 是 state.json 的完整内容。
type Data struct {
	Version   int         `json:"version"`
	Settings  Settings    `json:"settings"`
	Instances []*Instance `json:"instances"`
	Nodes     []*Node     `json:"nodes"`
}

// Instance 按 ID 查找（返回内部指针，仅在 Update 回调中使用）。
func (d *Data) Instance(id string) *Instance {
	for _, in := range d.Instances {
		if in.ID == id {
			return in
		}
	}
	return nil
}

// Node 按 ID 查找。
func (d *Data) Node(id string) *Node {
	for _, n := range d.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// RemoveInstance 删除实例。
func (d *Data) RemoveInstance(id string) {
	out := d.Instances[:0]
	for _, in := range d.Instances {
		if in.ID != id {
			out = append(out, in)
		}
	}
	d.Instances = out
}

// RemoveNode 删除节点，并从所有客户端代理链中移除。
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

// InterfaceInUse 判断接口名是否已被其它实例使用。
func (d *Data) InterfaceInUse(name, exceptID string) bool {
	for _, in := range d.Instances {
		if in.ID != exceptID && in.Interface == name {
			return true
		}
	}
	return false
}

// NextInterfaceName 返回一个未被使用的接口名 awgN。
func (d *Data) NextInterfaceName() string {
	for i := 0; ; i++ {
		name := fmt.Sprintf("awg%d", i)
		if !d.InterfaceInUse(name, "") {
			return name
		}
	}
}

// NewID 生成随机 ID。
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// DefaultDir 返回默认数据目录，可用环境变量 ADVANCED_WG_HOME 覆盖。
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

// Store 线程安全的持久化存储。对外读取接口均返回深拷贝。
type Store struct {
	mu   sync.Mutex
	dir  string
	data Data
}

// Open 打开（或初始化）数据目录。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	b, err := os.ReadFile(s.statePath())
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.data = Data{Version: 1, Settings: Settings{XrayLogLevel: "warning"}}
		if err := s.save(); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", s.statePath(), err)
		}
	}
	return s, nil
}

func (s *Store) statePath() string { return filepath.Join(s.dir, "state.json") }

// Dir 数据目录。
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

// Update 在锁内修改数据并保存。fn 返回错误时不保存（内存中的修改也会被回滚）。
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

// Instances 返回所有实例的拷贝。
func (s *Store) Instances() []*Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Instance, 0, len(s.data.Instances))
	for _, in := range s.data.Instances {
		out = append(out, clone(in))
	}
	return out
}

// Instance 返回指定实例的拷贝。
func (s *Store) Instance(id string) (*Instance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.data.Instance(id)
	if in == nil {
		return nil, false
	}
	return clone(in), true
}

// Nodes 返回所有节点的拷贝。
func (s *Store) Nodes() []*Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Node, 0, len(s.data.Nodes))
	for _, n := range s.data.Nodes {
		out = append(out, clone(n))
	}
	return out
}

// Node 返回指定节点的拷贝。
func (s *Store) Node(id string) (*Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.data.Node(id)
	if n == nil {
		return nil, false
	}
	return clone(n), true
}

// Settings 返回全局设置。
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
