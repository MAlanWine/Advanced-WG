package xray

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
)

// ParseLinks parses newline-separated share links (or base64-encoded subscription content).
func ParseLinks(text string) ([]*config.Node, []error) {
	text = strings.TrimSpace(text)
	if text != "" && !strings.Contains(text, "://") {
		if dec, err := decodeB64(text); err == nil {
			text = string(dec)
		}
	}
	var nodes []*config.Node
	var errs []error
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		n, err := ParseLink(line)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", shorten(line, 40), err))
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes, errs
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ParseLink parses one share link: vless:// vmess:// trojan:// ss:// socks:// http://
func ParseLink(link string) (*config.Node, error) {
	i := strings.Index(link, "://")
	if i < 0 {
		return nil, errors.New(i18n.T("not a valid share link", "不是有效的分享链接"))
	}
	var (
		n   *config.Node
		err error
	)
	switch strings.ToLower(link[:i]) {
	case "vless":
		n, err = parseURLStyle(link, "vless")
	case "trojan":
		n, err = parseURLStyle(link, "trojan")
	case "vmess":
		n, err = parseVmess(link[i+3:])
	case "ss":
		n, err = parseSS(link[i+3:])
	case "socks", "socks5":
		n, err = parseAuthURL(link, "socks")
	case "http", "https":
		n, err = parseAuthURL(link, "http")
	default:
		return nil, fmt.Errorf(i18n.T("unsupported protocol %q", "不支持的协议 %q"), link[:i])
	}
	if err != nil {
		return nil, err
	}
	n.ID = config.NewID()
	if n.Name == "" {
		n.Name = fmt.Sprintf("%s-%s", n.Protocol, n.Address)
	}
	if n.Port <= 0 || n.Port > 65535 || n.Address == "" {
		return nil, errors.New(i18n.T("invalid address or port", "地址或端口无效"))
	}
	return n, nil
}

func parseURLStyle(link, proto string) (*config.Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	n := &config.Node{Protocol: proto, Name: u.Fragment, Address: u.Hostname()}
	n.Port, _ = strconv.Atoi(u.Port())
	user := ""
	if u.User != nil {
		user = u.User.Username()
	}
	if proto == "vless" {
		n.UUID = user
		n.Flow = q.Get("flow")
	} else {
		n.Password = user
	}
	n.Network = q.Get("type")
	if n.Network == "" || n.Network == "raw" {
		n.Network = "tcp"
	}
	n.Security = q.Get("security")
	if n.Security == "" {
		if proto == "trojan" {
			n.Security = "tls"
		} else {
			n.Security = "none"
		}
	}
	n.SNI = first(q.Get("sni"), q.Get("peer"))
	n.Fingerprint = q.Get("fp")
	n.ALPN = q.Get("alpn")
	n.PublicKey = q.Get("pbk")
	n.ShortID = q.Get("sid")
	n.SpiderX = q.Get("spx")
	n.Host = q.Get("host")
	n.Path = q.Get("path")
	if n.Network == "grpc" {
		n.Path = q.Get("serviceName")
	}
	n.AllowInsecure = q.Get("allowInsecure") == "1" || q.Get("insecure") == "1"
	return n, nil
}

func parseVmess(body string) (*config.Node, error) {
	if i := strings.IndexByte(body, '#'); i >= 0 {
		body = body[:i]
	}
	dec, err := decodeB64(body)
	if err != nil {
		return nil, errors.New(i18n.T("vmess: base64 decode failed", "vmess base64 解码失败"))
	}
	var m map[string]any
	if err := json.Unmarshal(dec, &m); err != nil {
		return nil, errors.New(i18n.T("vmess: invalid JSON", "vmess JSON 解析失败"))
	}
	n := &config.Node{
		Protocol:    "vmess",
		Name:        str(m["ps"]),
		Address:     str(m["add"]),
		UUID:        str(m["id"]),
		Method:      str(m["scy"]),
		Network:     str(m["net"]),
		Host:        str(m["host"]),
		Path:        str(m["path"]),
		SNI:         str(m["sni"]),
		ALPN:        str(m["alpn"]),
		Fingerprint: str(m["fp"]),
	}
	n.Port, _ = strconv.Atoi(str(m["port"]))
	n.AlterID, _ = strconv.Atoi(str(m["aid"]))
	if n.Network == "" || n.Network == "raw" {
		n.Network = "tcp"
	}
	if str(m["tls"]) == "tls" {
		n.Security = "tls"
	} else {
		n.Security = "none"
	}
	return n, nil
}

func parseSS(body string) (*config.Node, error) {
	name := ""
	if i := strings.IndexByte(body, '#'); i >= 0 {
		name, _ = url.PathUnescape(body[i+1:])
		body = body[:i]
	}
	if i := strings.IndexByte(body, '?'); i >= 0 {
		q, _ := url.ParseQuery(body[i+1:])
		if q.Get("plugin") != "" {
			return nil, errors.New(i18n.T("shadowsocks nodes with plugins are not supported", "不支持带插件 (plugin) 的 SS 节点"))
		}
		body = body[:i]
	}
	body = strings.TrimSuffix(body, "/")
	var userinfo, hostport string
	if at := strings.LastIndexByte(body, '@'); at >= 0 {
		userinfo, hostport = body[:at], body[at+1:]
		if dec, err := decodeB64(userinfo); err == nil && strings.Contains(string(dec), ":") {
			userinfo = string(dec)
		} else if un, err := url.PathUnescape(userinfo); err == nil {
			userinfo = un
		}
	} else {
		dec, err := decodeB64(body)
		if err != nil {
			return nil, errors.New(i18n.T("ss: base64 decode failed", "ss base64 解码失败"))
		}
		s := string(dec)
		at := strings.LastIndexByte(s, '@')
		if at < 0 {
			return nil, errors.New(i18n.T("ss: malformed link", "ss 链接格式错误"))
		}
		userinfo, hostport = s[:at], s[at+1:]
	}
	method, pass, ok := strings.Cut(userinfo, ":")
	if !ok {
		return nil, errors.New(i18n.T("ss: cipher or password missing", "ss 缺少加密方式或密码"))
	}
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	n := &config.Node{Protocol: "shadowsocks", Name: name, Address: host, Method: method, Password: pass, Network: "tcp", Security: "none"}
	n.Port, _ = strconv.Atoi(port)
	return n, nil
}

func parseAuthURL(link, proto string) (*config.Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	n := &config.Node{Protocol: proto, Name: u.Fragment, Address: u.Hostname(), Network: "tcp", Security: "none"}
	n.Port, _ = strconv.Atoi(u.Port())
	if u.User != nil {
		user := u.User.Username()
		pass, hasPass := u.User.Password()
		if !hasPass {
			if dec, err := decodeB64(user); err == nil {
				if a, b, ok := strings.Cut(string(dec), ":"); ok {
					user, pass = a, b
				}
			}
		}
		n.Username, n.Password = user, pass
	}
	return n, nil
}

// ToLink exports a node as a share link.
func ToLink(n *config.Node) string {
	hp := net.JoinHostPort(n.Address, strconv.Itoa(n.Port))
	frag := ""
	if n.Name != "" {
		frag = "#" + url.PathEscape(n.Name)
	}
	switch n.Protocol {
	case "vless", "trojan":
		q := url.Values{}
		user := n.Password
		if n.Protocol == "vless" {
			user = n.UUID
			q.Set("encryption", "none")
			setIf(q, "flow", n.Flow)
		}
		q.Set("type", orDefault(n.Network, "tcp"))
		q.Set("security", orDefault(n.Security, "none"))
		setIf(q, "sni", n.SNI)
		setIf(q, "fp", n.Fingerprint)
		setIf(q, "alpn", n.ALPN)
		setIf(q, "pbk", n.PublicKey)
		setIf(q, "sid", n.ShortID)
		setIf(q, "spx", n.SpiderX)
		setIf(q, "host", n.Host)
		if n.Network == "grpc" {
			setIf(q, "serviceName", n.Path)
		} else {
			setIf(q, "path", n.Path)
		}
		if n.AllowInsecure {
			q.Set("allowInsecure", "1")
		}
		return n.Protocol + "://" + url.PathEscape(user) + "@" + hp + "?" + q.Encode() + frag
	case "vmess":
		tls := ""
		if n.Security == "tls" {
			tls = "tls"
		}
		m := map[string]string{
			"v": "2", "ps": n.Name, "add": n.Address, "port": strconv.Itoa(n.Port), "id": n.UUID,
			"aid": strconv.Itoa(n.AlterID), "scy": orDefault(n.Method, "auto"), "net": orDefault(n.Network, "tcp"),
			"type": "none", "host": n.Host, "path": n.Path, "tls": tls, "sni": n.SNI, "alpn": n.ALPN, "fp": n.Fingerprint,
		}
		b, _ := json.Marshal(m)
		return "vmess://" + base64.StdEncoding.EncodeToString(b)
	case "shadowsocks":
		var ui string
		if strings.HasPrefix(n.Method, "2022-") {
			ui = url.PathEscape(n.Method) + ":" + url.PathEscape(n.Password)
		} else {
			ui = base64.RawURLEncoding.EncodeToString([]byte(n.Method + ":" + n.Password))
		}
		return "ss://" + ui + "@" + hp + frag
	case "socks":
		auth := ""
		if n.Username != "" {
			auth = base64.RawURLEncoding.EncodeToString([]byte(n.Username+":"+n.Password)) + "@"
		}
		return "socks://" + auth + hp + frag
	case "http":
		auth := ""
		if n.Username != "" {
			auth = url.UserPassword(n.Username, n.Password).String() + "@"
		}
		return "http://" + auth + hp + frag
	}
	return ""
}

func setIf(q url.Values, k, v string) {
	if v != "" {
		q.Set(k, v)
	}
}

func first(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func decodeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New(i18n.T("base64 decode failed", "base64 解码失败"))
}

// FetchSubscription downloads subscription content (v2rayN format: base64 list of share links).
func FetchSubscription(ctx context.Context, link string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "advanced-wg")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf(i18n.T("subscription server returned HTTP %d", "订阅服务器返回 HTTP %d"), resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}
