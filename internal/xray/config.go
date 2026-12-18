package xray

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"advancedwg/internal/config"
)

type obj = map[string]any

func logSection(level string) obj {
	if level == "" {
		level = "warning"
	}
	return obj{"loglevel": level}
}

// ServerParams 服务端 Xray 入站参数。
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
}

// BuildServerConfig 生成服务端配置：VLESS 入站 → freedom 出站（redirect 固定到本机 WG 端口）。
// 由于 redirect 被固定，该入站无法被当作开放代理使用。
func BuildServerConfig(p ServerParams) ([]byte, error) {
	stream := obj{"network": "tcp", "security": "none"}
	if p.Security == "reality" {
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
			"tag":      "wg-in",
			"listen":   "0.0.0.0",
			"port":     p.Port,
			"protocol": "vless",
			"settings": obj{
				"clients":    []any{obj{"id": p.UUID, "email": "advanced-wg"}},
				"decryption": "none",
			},
			"streamSettings": stream,
		}},
		"outbounds": []any{
			obj{"tag": "to-wg", "protocol": "freedom", "settings": obj{
				"redirect": fmt.Sprintf("127.0.0.1:%d", p.WGPort),
				// 新版 Xray 的 freedom 默认阻止访问回环/私有地址（finalRules），
				// 这里只放行发往本机 WG 端口的 UDP，其它目标仍被默认规则拦截。
				"finalRules": []any{obj{
					"action":  "allow",
					"network": "udp",
					"ip":      []string{"127.0.0.1/32"},
					"port":    strconv.Itoa(p.WGPort),
				}},
			}},
		},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// ClientParams 客户端 Xray 参数。
type ClientParams struct {
	LocalPort  int
	WGPort     int
	ServerHost string
	Server     config.XrayParams
	Chain      []*config.Node // 第一跳在前
	LogLevel   string
}

// ServerNode 把服务端下发的 Xray 参数转换为节点。
func ServerNode(host string, p config.XrayParams) *config.Node {
	fp := p.Fingerprint
	if fp == "" {
		fp = "chrome"
	}
	return &config.Node{
		Name: "server", Protocol: "vless", Address: host, Port: p.Port, UUID: p.UUID,
		Network: "tcp", Security: p.Security, SNI: p.SNI, Fingerprint: fp,
		PublicKey: p.PublicKey, ShortID: p.ShortID,
	}
}

// BuildClientConfig 生成客户端配置：
//
//	WireGuard → 127.0.0.1:LocalPort (dokodemo-door/udp) → VLESS → [代理链] → 服务端 Xray → 服务端 WG
func BuildClientConfig(p ClientParams) ([]byte, error) {
	main, err := NodeOutbound(ServerNode(p.ServerHost, p.Server), "to-server")
	if err != nil {
		return nil, err
	}
	outs, err := chainOutbounds(main, p.Chain)
	if err != nil {
		return nil, err
	}
	outs = append(outs, obj{"tag": "direct", "protocol": "freedom"})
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
			obj{"type": "field", "inboundTag": []string{"wg-local"}, "outboundTag": "to-server"},
		}},
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// BuildProxyConfig 生成一个临时的本地 SOCKS5 代理配置，流量经代理链出站（用于经代理链获取配置）。
func BuildProxyConfig(socksPort int, chain []*config.Node, level string) ([]byte, error) {
	if len(chain) == 0 {
		return nil, fmt.Errorf("代理链为空")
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

// chainOutbounds 让 main 经由 chain（第一跳在前）拨号：main → chain[n-1] → … → chain[0] → 直连。
func chainOutbounds(main obj, chain []*config.Node) ([]any, error) {
	outs := []any{main}
	if len(chain) == 0 {
		return outs, nil
	}
	setDialer(main, fmt.Sprintf("chain-%d", len(chain)))
	for i := len(chain) - 1; i >= 0; i-- {
		o, err := NodeOutbound(chain[i], fmt.Sprintf("chain-%d", i+1))
		if err != nil {
			return nil, fmt.Errorf("节点 %s: %w", chain[i].Name, err)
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

// NodeOutbound 把节点转换为 Xray 出站配置。
func NodeOutbound(n *config.Node, tag string) (obj, error) {
	if n.Address == "" || n.Port <= 0 || n.Port > 65535 {
		return nil, fmt.Errorf("地址或端口无效")
	}
	o := obj{"tag": tag, "protocol": n.Protocol}
	switch n.Protocol {
	case "vless":
		if n.UUID == "" {
			return nil, fmt.Errorf("缺少 UUID")
		}
		u := obj{"id": n.UUID, "encryption": "none"}
		if n.Flow != "" {
			u["flow"] = n.Flow
		}
		o["settings"] = obj{"vnext": []any{obj{"address": n.Address, "port": n.Port, "users": []any{u}}}}
	case "vmess":
		if n.UUID == "" {
			return nil, fmt.Errorf("缺少 UUID")
		}
		sec := n.Method
		if sec == "" {
			sec = "auto"
		}
		o["settings"] = obj{"vnext": []any{obj{"address": n.Address, "port": n.Port,
			"users": []any{obj{"id": n.UUID, "alterId": n.AlterID, "security": sec}}}}}
	case "trojan":
		if n.Password == "" {
			return nil, fmt.Errorf("缺少密码")
		}
		o["settings"] = obj{"servers": []any{obj{"address": n.Address, "port": n.Port, "password": n.Password}}}
	case "shadowsocks":
		if n.Password == "" || n.Method == "" {
			return nil, fmt.Errorf("缺少加密方式或密码")
		}
		o["settings"] = obj{"servers": []any{obj{"address": n.Address, "port": n.Port, "method": n.Method, "password": n.Password}}}
	case "socks", "http":
		srv := obj{"address": n.Address, "port": n.Port}
		if n.Username != "" {
			srv["users"] = []any{obj{"user": n.Username, "pass": n.Password}}
		}
		o["settings"] = obj{"servers": []any{srv}}
	default:
		return nil, fmt.Errorf("不支持的协议 %q", n.Protocol)
	}

	network := n.Network
	if network == "" || network == "raw" {
		network = "tcp"
	}
	ss := obj{"network": network}
	switch network {
	case "tcp":
	case "ws":
		ss["wsSettings"] = withHost(obj{"path": orDefault(n.Path, "/")}, n.Host)
	case "httpupgrade":
		ss["httpupgradeSettings"] = withHost(obj{"path": orDefault(n.Path, "/")}, n.Host)
	case "xhttp":
		ss["xhttpSettings"] = withHost(obj{"path": orDefault(n.Path, "/"), "mode": "auto"}, n.Host)
	case "grpc":
		ss["grpcSettings"] = obj{"serviceName": n.Path}
	default:
		return nil, fmt.Errorf("不支持的传输方式 %q", network)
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
		if n.AllowInsecure {
			ts["allowInsecure"] = true
		}
		ss["security"] = "tls"
		ss["tlsSettings"] = ts
	case "reality":
		if n.PublicKey == "" {
			return nil, fmt.Errorf("REALITY 缺少公钥")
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
		return nil, fmt.Errorf("不支持的安全层 %q", n.Security)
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
