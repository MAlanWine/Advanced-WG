package xray

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
)

type obj = map[string]any

func logSection(level string) obj {
	if level == "" {
		level = "warning"
	}
	return obj{"loglevel": level}
}

// APIServices are the xray gRPC services enabled on the local API listener.
var APIServices = []string{"HandlerService", "RoutingService", "StatsService"}

// addAPI adds the local API listener (127.0.0.1 only) used for hot updates.
func addAPI(cfg obj, port int) {
	if port <= 0 {
		return
	}
	cfg["api"] = obj{"tag": "api", "listen": fmt.Sprintf("127.0.0.1:%d", port), "services": APIServices}
	cfg["stats"] = obj{}
}

// ServerParams are the server-side Xray inbound parameters.
type ServerParams struct {
	Port       int
	WGPort     int
	UUID       string
	Security   string // reality | none
	PrivateKey string
	Dest       string
	SNI        string
	ShortID    string
	LogLevel   string
	APIPort    int // 0 = no API listener

	// Inbound is a copied server inbound library entry. nil = the automatic
	// VLESS inbound described by UUID, Security, PrivateKey, Dest, SNI and
	// ShortID.
	Inbound *config.InboundSpec
}

// BuildServerConfig builds the server config: Xray inbound -> freedom outbound
// whose redirect is pinned to the local WireGuard port. Because the redirect is
// fixed, the inbound cannot be abused as a general-purpose proxy.
func BuildServerConfig(p ServerParams) ([]byte, error) {
	protocol := "vless"
	settings := obj{
		"clients":    []any{obj{"id": p.UUID, "email": "advanced-wg"}},
		"decryption": "none",
	}
	stream := obj{"network": "tcp", "security": "none"}
	if p.Inbound != nil {
		var err error
		if settings, stream, err = inboundSettings(p.Inbound); err != nil {
			return nil, err
		}
		protocol = p.Inbound.Protocol
	} else if p.Security == "reality" {
		stream["security"] = "reality"
		stream["realitySettings"] = obj{
			"show":        false,
			"dest":        p.Dest,
			"xver":        0,
			"serverNames": []string{p.SNI},
			"privateKey":  p.PrivateKey,
			"shortIds":    []string{p.ShortID},
		}
	}
	cfg := obj{
		"log": logSection(p.LogLevel),
		"inbounds": []any{obj{
			"tag":            "wg-in",
			"listen":         "0.0.0.0",
			"port":           p.Port,
			"protocol":       protocol,
			"settings":       settings,
			"streamSettings": stream,
		}},
		"outbounds": []any{
			// The first outbound is the default one: unmatched traffic is dropped.
			obj{"tag": "block", "protocol": "blackhole"},
			obj{"tag": "to-wg", "protocol": "freedom", "settings": obj{
				"redirect": fmt.Sprintf("127.0.0.1:%d", p.WGPort),
				// Recent Xray versions make freedom block loopback/private targets by
				// default (finalRules). Allow only UDP to the local WireGuard port;
				// every other target is still blocked by the default rule.
				"finalRules": []any{obj{
					"action":  "allow",
					"network": "udp",
					"ip":      []string{"127.0.0.1/32"},
					"port":    strconv.Itoa(p.WGPort),
				}},
			}},
		},
		"routing": obj{"rules": []any{
			obj{"type": "field", "ruleTag": "wg", "inboundTag": []string{"wg-in"}, "outboundTag": "to-wg"},
		}},
	}
	addAPI(cfg, p.APIPort)
	if err := finalize(cfg); err != nil {
		return nil, err
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// ClientParams are the client-side Xray parameters.
type ClientParams struct {
	LocalPort  int
	WGPort     int
	ServerHost string
	Server     config.XrayParams
	Chain      []*config.Node // first hop first
	LogLevel   string
	APIPort    int // 0 = no API listener
}

// ServerNode converts the server-provided Xray parameters into a node. host
// is the server address the client knows; the parameters' connect address
// and port (CDN) take precedence. Parameters from servers before 0.4 (no
// protocol, no network) mean VLESS over raw TCP.
func ServerNode(host string, p config.XrayParams) *config.Node {
	fp := p.Fingerprint
	if fp == "" {
		fp = "chrome"
	}
	addr, port := host, p.Port
	if p.ConnectAddress != "" {
		addr = p.ConnectAddress
	}
	if p.ConnectPort > 0 {
		port = p.ConnectPort
	}
	return &config.Node{
		Name: "server", Protocol: orDefault(p.Protocol, "vless"), Address: addr, Port: port, UUID: p.UUID,
		Password: p.Password, Method: p.Method,
		Network: orDefault(p.Network, "tcp"), Path: p.Path, Host: p.Host,
		Security: p.Security, SNI: p.SNI, ALPN: p.ALPN, Fingerprint: fp,
		PublicKey: p.PublicKey, ShortID: p.ShortID,
	}
}

// ServerDialHost is the address a client dials to reach the server's Xray.
func ServerDialHost(host string, p *config.XrayParams) string {
	if p != nil && p.ConnectAddress != "" {
		return p.ConnectAddress
	}
	return host
}

// serverOutbound builds the outbound towards the server's Xray inbound.
func serverOutbound(host string, p config.XrayParams) (obj, error) {
	o, err := NodeOutbound(ServerNode(host, p), "to-server")
	if err != nil {
		return nil, err
	}
	if p.PinnedCertSHA256 != "" && p.Security == "tls" {
		if ss, ok := o["streamSettings"].(obj); ok {
			if ts, ok := ss["tlsSettings"].(obj); ok {
				ts["pinnedPeerCertSha256"] = p.PinnedCertSHA256
			}
		}
	}
	if o["protocol"] == "shadowsocks" {
		udpOverTCP(o)
	}
	return o, nil
}

// BuildClientConfig builds the client config:
//
//	WireGuard -> 127.0.0.1:LocalPort (dokodemo-door/udp) -> Xray outbound over TCP -> [relay chain] -> server Xray -> server WireGuard
func BuildClientConfig(p ClientParams) ([]byte, error) {
	main, err := serverOutbound(p.ServerHost, p.Server)
	if err != nil {
		return nil, err
	}
	outs, err := chainOutbounds(main, p.Chain)
	if err != nil {
		return nil, err
	}
	// The first outbound is the default one: unmatched traffic is dropped.
	outs = append([]any{obj{"tag": "block", "protocol": "blackhole"}}, outs...)
	cfg := obj{
		"log": logSection(p.LogLevel),
		"inbounds": []any{obj{
			"tag":      "wg-local",
			"listen":   "127.0.0.1",
			"port":     p.LocalPort,
			"protocol": "dokodemo-door",
			"settings": obj{"address": "127.0.0.1", "port": p.WGPort, "network": "udp"},
		}},
		"outbounds": outs,
		"routing": obj{"rules": []any{
			obj{"type": "field", "ruleTag": "wg", "inboundTag": []string{"wg-local"}, "outboundTag": "to-server"},
		}},
	}
	addAPI(cfg, p.APIPort)
	if err := finalize(cfg); err != nil {
		return nil, err
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// BuildProxyConfig builds a temporary local SOCKS5 proxy whose traffic leaves
// through the relay chain (used to fetch the config through the chain).
func BuildProxyConfig(socksPort int, chain []*config.Node, level string) ([]byte, error) {
	if len(chain) == 0 {
		return nil, errors.New(i18n.T("relay chain is empty", "代理链为空"))
	}
	last := len(chain) - 1
	main, err := NodeOutbound(chain[last], "chain-out")
	if err != nil {
		return nil, err
	}
	outs, err := chainOutbounds(main, chain[:last])
	if err != nil {
		return nil, err
	}
	cfg := obj{
		"log": logSection(level),
		"inbounds": []any{obj{
			"tag": "socks-in", "listen": "127.0.0.1", "port": socksPort, "protocol": "socks",
			"settings": obj{"auth": "noauth", "udp": false},
		}},
		"outbounds": outs,
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// chainOutbounds makes main dial through chain (first hop first):
// main -> chain[n-1] -> ... -> chain[0] -> direct.
func chainOutbounds(main obj, chain []*config.Node) ([]any, error) {
	outs := []any{main}
	if len(chain) == 0 {
		return outs, nil
	}
	setDialer(main, fmt.Sprintf("chain-%d", len(chain)))
	for i := len(chain) - 1; i >= 0; i-- {
		o, err := NodeOutbound(chain[i], fmt.Sprintf("chain-%d", i+1))
		if err != nil {
			return nil, fmt.Errorf(i18n.T("node %s: %w", "节点 %s: %w"), chain[i].Name, err)
		}
		if i > 0 {
			setDialer(o, fmt.Sprintf("chain-%d", i))
		}
		outs = append(outs, o)
	}
	return outs, nil
}

func setDialer(o obj, tag string) {
	ss, ok := o["streamSettings"].(obj)
	if !ok {
		ss = obj{}
		o["streamSettings"] = ss
	}
	so, ok := ss["sockopt"].(obj)
	if !ok {
		so = obj{}
		ss["sockopt"] = so
	}
	so["dialerProxy"] = tag
}

// NodeOutbound converts a node into an Xray outbound.
func NodeOutbound(n *config.Node, tag string) (obj, error) {
	if n.Address == "" || n.Port <= 0 || n.Port > 65535 {
		return nil, errors.New(i18n.T("invalid address or port", "地址或端口无效"))
	}
	o := obj{"tag": tag, "protocol": n.Protocol}
	switch n.Protocol {
	case "vless":
		if n.UUID == "" {
			return nil, errors.New(i18n.T("UUID is required", "缺少 UUID"))
		}
		u := obj{"id": n.UUID, "encryption": "none"}
		if n.Flow != "" {
			u["flow"] = n.Flow
		}
		o["settings"] = obj{"vnext": []any{obj{"address": n.Address, "port": n.Port, "users": []any{u}}}}
	case "vmess":
		if n.UUID == "" {
			return nil, errors.New(i18n.T("UUID is required", "缺少 UUID"))
		}
		sec := n.Method
		if sec == "" {
			sec = "auto"
		}
		o["settings"] = obj{"vnext": []any{obj{"address": n.Address, "port": n.Port,
			"users": []any{obj{"id": n.UUID, "alterId": n.AlterID, "security": sec}}}}}
	case "trojan":
		if n.Password == "" {
			return nil, errors.New(i18n.T("password is required", "缺少密码"))
		}
		o["settings"] = obj{"servers": []any{obj{"address": n.Address, "port": n.Port, "password": n.Password}}}
	case "shadowsocks":
		if n.Password == "" || n.Method == "" {
			return nil, errors.New(i18n.T("cipher and password are required", "缺少加密方式或密码"))
		}
		o["settings"] = obj{"servers": []any{obj{"address": n.Address, "port": n.Port, "method": n.Method, "password": n.Password}}}
	case "socks", "http":
		srv := obj{"address": n.Address, "port": n.Port}
		if n.Username != "" {
			srv["users"] = []any{obj{"user": n.Username, "pass": n.Password}}
		}
		o["settings"] = obj{"servers": []any{srv}}
	default:
		return nil, fmt.Errorf(i18n.T("unsupported protocol %q", "不支持的协议 %q"), n.Protocol)
	}

	network := n.Network
	if network == "" || network == "raw" {
		network = "tcp"
	}
	ss := obj{"network": network}
	switch network {
	case "tcp":
		switch n.HeaderType {
		case "", "none":
		case "http":
			// HTTP header obfuscation: requests carry the node's Host and path
			// (both comma-separated lists, as in share links)
			paths := splitList(n.Path)
			if len(paths) == 0 {
				paths = []string{"/"}
			}
			req := obj{"path": paths}
			if hosts := splitList(n.Host); len(hosts) > 0 {
				req["headers"] = obj{"Host": hosts}
			}
			ss["tcpSettings"] = obj{"header": obj{"type": "http", "request": req}}
		default:
			return nil, fmt.Errorf(i18n.T("unsupported TCP header type %q (use none or http)", "不支持的 TCP 伪装类型 %q（可用 none 或 http）"), n.HeaderType)
		}
	case "ws":
		ss["wsSettings"] = withHost(obj{"path": orDefault(n.Path, "/")}, n.Host)
	case "httpupgrade":
		ss["httpupgradeSettings"] = withHost(obj{"path": orDefault(n.Path, "/")}, n.Host)
	case "xhttp":
		ss["xhttpSettings"] = withHost(obj{"path": orDefault(n.Path, "/"), "mode": "auto"}, n.Host)
	case "grpc":
		ss["grpcSettings"] = obj{"serviceName": n.Path}
	default:
		return nil, fmt.Errorf(i18n.T("unsupported transport %q", "不支持的传输方式 %q"), network)
	}

	switch n.Security {
	case "", "none":
	case "tls":
		ts := obj{}
		if n.SNI != "" {
			ts["serverName"] = n.SNI
		}
		if n.Fingerprint != "" {
			ts["fingerprint"] = n.Fingerprint
		}
		if n.ALPN != "" {
			ts["alpn"] = splitList(n.ALPN)
		}
		// allowInsecure is never written: Xray removed it (a config with it
		// does not load). A node still carrying it (state from an older
		// version) is refused with an explanation instead.
		if n.AllowInsecure {
			return nil, AllowInsecureError(n)
		}
		if n.PinCertSHA256 != "" {
			pin, err := NormalizeCertPin(n.PinCertSHA256)
			if err != nil {
				return nil, err
			}
			ts["pinnedPeerCertSha256"] = pin
		}
		ss["security"] = "tls"
		ss["tlsSettings"] = ts
	case "reality":
		if n.PublicKey == "" {
			return nil, errors.New(i18n.T("REALITY public key is required", "REALITY 缺少公钥"))
		}
		rs := obj{
			"serverName":  n.SNI,
			"fingerprint": orDefault(n.Fingerprint, "chrome"),
			"publicKey":   n.PublicKey,
			"shortId":     n.ShortID,
		}
		if n.SpiderX != "" {
			rs["spiderX"] = n.SpiderX
		}
		ss["security"] = "reality"
		ss["realitySettings"] = rs
	default:
		return nil, fmt.Errorf(i18n.T("unsupported security layer %q", "不支持的安全层 %q"), n.Security)
	}
	o["streamSettings"] = ss
	return o, nil
}

func withHost(o obj, host string) obj {
	if host != "" {
		o["host"] = host
	}
	return o
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
