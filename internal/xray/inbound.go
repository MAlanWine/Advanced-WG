package xray

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
)

// Server inbound library: which protocol x transport x security combinations
// exist, how a spec is normalized and validated, how it becomes an xray
// inbound and which parameters clients receive.
//
// WireGuard UDP always travels inside a TCP-based stream: only TCP-based
// transports are offered (no kcp/quic, xhttp never with h3), a Shadowsocks
// inbound accepts TCP only and its clients carry UDP over TCP (Mux.Cool /
// XUDP), and VLESS, VMess and Trojan carry UDP inside their TCP stream.

// Inbound protocols.
var InboundProtocols = []string{"vless", "vmess", "trojan", "shadowsocks"}

// SS2022Methods are the accepted Shadowsocks 2022 methods (the first is the default).
var SS2022Methods = []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305"}

// Fingerprints are the accepted uTLS client fingerprints.
var Fingerprints = []string{"chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"}

// ALPNValues are the accepted ALPN values of a TLS inbound (h3 would need QUIC).
var ALPNValues = []string{"h2", "http/1.1"}

// Default REALITY target of a library entry that does not set one.
const (
	DefaultRealityDest = "www.microsoft.com:443"
	DefaultRealitySNI  = "www.microsoft.com"
)

// InboundSecurities returns the security layers allowed for a protocol (the
// first one is the default).
func InboundSecurities(protocol string) []string {
	switch protocol {
	case "vless":
		return []string{"reality", "tls", "none"}
	case "trojan":
		return []string{"tls", "none"}
	case "vmess":
		return []string{"none", "tls"}
	case "shadowsocks":
		return []string{"none"}
	}
	return nil
}

// InboundTransports returns the transports allowed for a protocol and
// security layer (the first one is the default).
func InboundTransports(protocol, security string) []string {
	switch protocol {
	case "vless":
		if security == "reality" {
			return []string{"tcp", "xhttp", "grpc"}
		}
		return []string{"tcp", "ws", "httpupgrade", "xhttp", "grpc"}
	case "trojan":
		return []string{"tcp", "ws", "httpupgrade", "xhttp", "grpc"}
	case "vmess":
		return []string{"tcp", "ws", "xhttp"}
	case "shadowsocks":
		return []string{"tcp"}
	}
	return nil
}

// SSKeyLen is the key length in bytes of a Shadowsocks 2022 method (0 if unknown).
func SSKeyLen(method string) int {
	switch method {
	case "2022-blake3-aes-128-gcm":
		return 16
	case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		return 32
	}
	return 0
}

// NewSSKey returns a random base64 key for a Shadowsocks 2022 method.
func NewSSKey(method string) string {
	n := SSKeyLen(method)
	if n == 0 {
		n = 32
	}
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func lowerTrim(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func inList(list []string, s string) bool { return slices.Contains(list, s) }

func invalid(format string, a ...any) error { return fmt.Errorf(format, a...) }

// ValidID accepts a UUID, or (like xray) a short string of 1-30 bytes that
// xray maps to a UUID.
func ValidID(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	if len(s) <= 30 {
		return true
	}
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}

// normList trims, lower-cases (if lower) and de-duplicates a comma-separated list.
func normList(s string, lower bool) []string {
	var out []string
	for _, p := range splitList(s) {
		if lower {
			p = strings.ToLower(p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func validHostName(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " \t\r\n/\\@?#[]") {
		return false
	}
	return true
}

// cleanAddress trims a connect address and strips IPv6 brackets.
func cleanAddress(s string) string { return strings.Trim(strings.TrimSpace(s), "[]") }

// NormalizeInbound fills the defaults of a spec (generated credentials, keys,
// paths) and validates it. Fields that do not apply to the chosen protocol,
// transport and security layer are cleared, so the result only holds what is
// used. It is idempotent: a normalized spec is returned unchanged. Library
// entries are normalized when they are saved, and again when a server copies
// one. The returned errors are plain (callers classify them as usage errors).
func NormalizeInbound(s *config.InboundSpec) error {
	s.Protocol = lowerTrim(s.Protocol)
	if s.Protocol == "" {
		return errors.New(i18n.T("the protocol is required (vless, vmess, trojan or shadowsocks)", "必须指定协议（vless、vmess、trojan 或 shadowsocks）"))
	}
	if !inList(InboundProtocols, s.Protocol) {
		return invalid(i18n.T("unsupported inbound protocol %q (use vless, vmess, trojan or shadowsocks)", "不支持的入站协议「%s」（可用 vless、vmess、trojan、shadowsocks）"), s.Protocol)
	}
	if s.Port < 0 || s.Port > 65535 {
		return errors.New(i18n.T("port must be between 1 and 65535 (or 0 to keep the server's port)", "端口必须在 1~65535 之间（0 表示沿用服务端的端口）"))
	}

	// security layer
	s.Security = lowerTrim(s.Security)
	secs := InboundSecurities(s.Protocol)
	if s.Security == "" {
		s.Security = secs[0]
	}
	if !inList(secs, s.Security) {
		return invalid(i18n.T("%s does not support the security layer %q (allowed: %s)", "%s 不支持安全层「%s」（可用：%s）"),
			s.Protocol, s.Security, strings.Join(secs, ", "))
	}

	// transport
	s.Network = lowerTrim(s.Network)
	if s.Network == "raw" {
		s.Network = "tcp"
	}
	nets := InboundTransports(s.Protocol, s.Security)
	if s.Network == "" {
		s.Network = nets[0]
	}
	if !inList(nets, s.Network) {
		if inList([]string{"kcp", "mkcp", "quic", "h3"}, s.Network) {
			return invalid(i18n.T("transport %q is UDP-based; WireGuard must travel over TCP (allowed: %s)", "传输方式「%s」基于 UDP；WireGuard 必须经 TCP 传输（可用：%s）"),
				s.Network, strings.Join(nets, ", "))
		}
		return invalid(i18n.T("%s + %s does not support the transport %q (allowed: %s)", "%s + %s 不支持传输方式「%s」（可用：%s）"),
			s.Protocol, s.Security, s.Network, strings.Join(nets, ", "))
	}

	// credentials
	switch s.Protocol {
	case "vless", "vmess":
		s.UUID = strings.TrimSpace(s.UUID)
		if s.UUID == "" {
			s.UUID = NewUUID()
		}
		if !ValidID(s.UUID) {
			return errors.New(i18n.T("invalid UUID", "UUID 无效"))
		}
		s.Password, s.Method = "", ""
	case "trojan":
		if strings.TrimSpace(s.Password) == "" {
			s.Password = RandomHex(16)
		}
		if strings.ContainsAny(s.Password, "\r\n") {
			return errors.New(i18n.T("the password must be a single line", "密码不能包含换行"))
		}
		s.UUID, s.Method = "", ""
	case "shadowsocks":
		s.Method = lowerTrim(s.Method)
		if s.Method == "" {
			s.Method = SS2022Methods[0]
		}
		if !inList(SS2022Methods, s.Method) {
			return invalid(i18n.T("unsupported Shadowsocks method %q (allowed: %s)", "不支持的 Shadowsocks 加密方式「%s」（可用：%s）"),
				s.Method, strings.Join(SS2022Methods, ", "))
		}
		s.Password = strings.TrimSpace(s.Password)
		if s.Password == "" {
			s.Password = NewSSKey(s.Method)
		}
		if k, err := base64.StdEncoding.DecodeString(s.Password); err != nil || len(k) != SSKeyLen(s.Method) {
			return invalid(i18n.T("the Shadowsocks key of %s must be %d random bytes in base64 (leave it empty to generate one)",
				"%s 的 Shadowsocks 密钥必须是 base64 编码的 %d 字节随机数（留空则自动生成）"), s.Method, SSKeyLen(s.Method))
		}
		s.UUID = ""
	}

	// transport fields
	s.Path, s.Host = strings.TrimSpace(s.Path), strings.TrimSpace(s.Host)
	switch s.Network {
	case "tcp":
		s.Path, s.Host = "", ""
	case "ws", "httpupgrade", "xhttp":
		if s.Path == "" {
			s.Path = "/" + RandomHex(6)
		}
		if !strings.HasPrefix(s.Path, "/") {
			s.Path = "/" + s.Path
		}
		if strings.ContainsAny(s.Path, " \t\r\n?#") {
			return errors.New(i18n.T("invalid path", "路径无效"))
		}
		if s.Host != "" && !validHostName(s.Host) {
			return errors.New(i18n.T("invalid Host", "Host 无效"))
		}
	case "grpc":
		s.Path = strings.TrimPrefix(s.Path, "/")
		if s.Path == "" {
			s.Path = "grpc-" + RandomHex(4)
		}
		if strings.ContainsAny(s.Path, " \t\r\n?#") {
			return errors.New(i18n.T("invalid gRPC service name", "gRPC 服务名无效"))
		}
		s.Host = ""
	}

	// security fields
	s.SNI = strings.TrimSpace(s.SNI)
	s.Fingerprint = lowerTrim(s.Fingerprint)
	switch s.Security {
	case "none":
		s.CertFile, s.KeyFile, s.ALPN, s.PinCert = "", "", "", false
		clearReality(s)
		s.SNI, s.Fingerprint = "", ""
	case "tls":
		clearReality(s)
		s.CertFile, s.KeyFile = strings.TrimSpace(s.CertFile), strings.TrimSpace(s.KeyFile)
		if s.CertFile == "" || s.KeyFile == "" {
			return errors.New(i18n.T("TLS needs the certificate and private key files on the server (cert_file, key_file)",
				"TLS 需要服务器上的证书和私钥文件（cert_file、key_file）"))
		}
		alpn := normList(s.ALPN, true)
		for _, a := range alpn {
			if a == "h3" {
				return errors.New(i18n.T("ALPN h3 is not allowed: HTTP/3 runs over QUIC (UDP), and WireGuard must travel over TCP",
					"不允许 ALPN h3：HTTP/3 基于 QUIC（UDP），而 WireGuard 必须经 TCP 传输"))
			}
			if !inList(ALPNValues, a) {
				return invalid(i18n.T("unsupported ALPN %q (allowed: h2, http/1.1)", "不支持的 ALPN「%s」（可用：h2、http/1.1）"), a)
			}
		}
		s.ALPN = strings.Join(alpn, ",")
		if s.SNI != "" && !validHostName(s.SNI) {
			return errors.New(i18n.T("invalid SNI", "SNI 无效"))
		}
	case "reality":
		s.CertFile, s.KeyFile, s.ALPN, s.PinCert = "", "", "", false
		if err := normalizeReality(s); err != nil {
			return err
		}
	}
	if s.Fingerprint != "" && !inList(Fingerprints, s.Fingerprint) {
		return invalid(i18n.T("unsupported fingerprint %q (allowed: %s)", "不支持的指纹「%s」（可用：%s）"), s.Fingerprint, strings.Join(Fingerprints, ", "))
	}

	// client-facing address
	s.ConnectAddress = cleanAddress(s.ConnectAddress)
	if s.ConnectAddress != "" && net.ParseIP(s.ConnectAddress) == nil &&
		(!validHostName(s.ConnectAddress) || strings.Contains(s.ConnectAddress, ":")) {
		return errors.New(i18n.T("invalid connect address: give a host name or IP address without a port",
			"连接地址无效：请填写不带端口的域名或 IP 地址"))
	}
	if s.ConnectPort < 0 || s.ConnectPort > 65535 {
		return errors.New(i18n.T("connect port must be between 1 and 65535 (or 0 for the server's port)", "连接端口必须在 1~65535 之间（0 表示服务端端口）"))
	}
	return nil
}

func clearReality(s *config.InboundSpec) {
	s.RealityPrivateKey, s.RealityPublicKey, s.RealityDest, s.RealityServerNames, s.RealityShortID = "", "", "", "", ""
}

func normalizeReality(s *config.InboundSpec) error {
	s.RealityDest = strings.TrimSpace(s.RealityDest)
	names := normList(s.RealityServerNames, true)
	if s.RealityDest == "" {
		s.RealityDest = DefaultRealityDest
		if len(names) == 0 {
			names = []string{DefaultRealitySNI}
		}
	}
	host, port, err := net.SplitHostPort(s.RealityDest)
	if err != nil || host == "" {
		return errors.New(i18n.T("REALITY target must be host:port, e.g. www.microsoft.com:443", "REALITY 目标需为 host:port 格式，如 www.microsoft.com:443"))
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return errors.New(i18n.T("REALITY target must be host:port, e.g. www.microsoft.com:443", "REALITY 目标需为 host:port 格式，如 www.microsoft.com:443"))
	}
	if len(names) == 0 && net.ParseIP(host) == nil {
		names = []string{strings.ToLower(host)}
	}
	if len(names) == 0 {
		return errors.New(i18n.T("REALITY server names are required (domains from the target's certificate)", "必须填写 REALITY 服务器名（目标网站证书中的域名）"))
	}
	for _, n := range names {
		if !validHostName(n) {
			return invalid(i18n.T("invalid REALITY server name %q", "REALITY 服务器名「%s」无效"), n)
		}
	}
	s.RealityServerNames = strings.Join(names, ",")
	s.RealityPrivateKey = strings.TrimSpace(s.RealityPrivateKey)
	if s.RealityPrivateKey == "" {
		priv, pub, err := RealityKeyPair()
		if err != nil {
			return err
		}
		s.RealityPrivateKey, s.RealityPublicKey = priv, pub
	} else {
		pub, err := RealityPublicKey(s.RealityPrivateKey)
		if err != nil {
			return err
		}
		s.RealityPublicKey = pub
	}
	s.RealityShortID = lowerTrim(s.RealityShortID)
	if s.RealityShortID == "" {
		s.RealityShortID = RandomHex(8)
	}
	if _, err := hex.DecodeString(s.RealityShortID); err != nil || len(s.RealityShortID) > 16 {
		return errors.New(i18n.T("REALITY short ID must be hex with an even length of at most 16 characters",
			"REALITY short ID 需为偶数长度、最多 16 位的十六进制"))
	}
	if s.SNI != "" {
		s.SNI = strings.ToLower(s.SNI)
		if !slices.Contains(names, s.SNI) {
			return invalid(i18n.T("the SNI %q must be one of the REALITY server names (%s)", "SNI「%s」必须是 REALITY 服务器名之一（%s）"),
				s.SNI, s.RealityServerNames)
		}
	}
	return nil
}

// InboundFileProblems lists the TLS certificate and key files of a spec that
// cannot be read (empty when there are none, or the spec does not use TLS).
func InboundFileProblems(s *config.InboundSpec) []string {
	if s == nil || s.Security != "tls" {
		return nil
	}
	var out []string
	for _, f := range []struct{ label, path string }{
		{i18n.T("TLS certificate", "TLS 证书"), s.CertFile},
		{i18n.T("TLS private key", "TLS 私钥"), s.KeyFile},
	} {
		if f.path == "" {
			continue
		}
		fh, err := os.Open(f.path)
		if err != nil {
			out = append(out, fmt.Sprintf(i18n.T("%s file %s cannot be read: %v", "%s文件 %s 无法读取：%v"), f.label, f.path, err))
			continue
		}
		fh.Close()
	}
	return out
}

// CertSHA256 returns the hex SHA-256 of the first certificate in a PEM file
// (the value xray's pinnedPeerCertSha256 expects).
func CertSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return "", fmt.Errorf(i18n.T("no certificate in %s", "%s 中没有证书"), path)
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
			return "", err
		}
		h := sha256.Sum256(blk.Bytes)
		return hex.EncodeToString(h[:]), nil
	}
}

// InboundSummary describes a spec in a few words, e.g. "vless + ws + tls".
func InboundSummary(s *config.InboundSpec) string {
	if s == nil {
		return "vless + tcp + reality"
	}
	return s.Protocol + " + " + s.Network + " + " + s.Security
}

// InboundClientParams are the connection parameters a server whose Xray inbound
// is spec (listening on port) hands to its clients. The certificate pin is
// not filled in (it needs the certificate file: see CertSHA256).
func InboundClientParams(port int, s *config.InboundSpec) config.XrayParams {
	p := config.XrayParams{
		Port: port, Protocol: s.Protocol, UUID: s.UUID, Security: s.Security, Network: s.Network,
		Path: s.Path, Host: s.Host, Password: s.Password, Method: s.Method,
		ConnectAddress: s.ConnectAddress, ConnectPort: s.ConnectPort,
	}
	switch s.Security {
	case "tls":
		p.SNI, p.ALPN = s.SNI, s.ALPN
		if p.SNI == "" && s.Host != "" {
			p.SNI = s.Host
		}
		p.Fingerprint = orDefault(s.Fingerprint, "chrome")
	case "reality":
		p.PublicKey, p.ShortID = s.RealityPublicKey, s.RealityShortID
		p.SNI = s.SNI
		if p.SNI == "" {
			if names := splitList(s.RealityServerNames); len(names) > 0 {
				p.SNI = names[0]
			}
		}
		p.Fingerprint = orDefault(s.Fingerprint, "chrome")
	}
	return p
}

// inboundSettings builds the protocol settings and stream settings of a
// server inbound from a (normalized) spec.
func inboundSettings(s *config.InboundSpec) (settings, stream obj, err error) {
	switch s.Protocol {
	case "vless":
		settings = obj{"clients": []any{obj{"id": s.UUID, "email": "advanced-wg"}}, "decryption": "none"}
	case "vmess":
		settings = obj{"clients": []any{obj{"id": s.UUID, "email": "advanced-wg"}}}
	case "trojan":
		settings = obj{"clients": []any{obj{"password": s.Password, "email": "advanced-wg"}}}
	case "shadowsocks":
		// TCP only: native Shadowsocks UDP is disabled, clients carry
		// WireGuard's UDP inside the TCP stream.
		settings = obj{"method": s.Method, "password": s.Password, "network": "tcp"}
	default:
		return nil, nil, fmt.Errorf(i18n.T("unsupported protocol %q", "不支持的协议 %q"), s.Protocol)
	}
	stream = obj{"network": s.Network, "security": "none"}
	switch s.Network {
	case "tcp":
	case "ws":
		stream["wsSettings"] = withHost(obj{"path": s.Path}, s.Host)
	case "httpupgrade":
		stream["httpupgradeSettings"] = withHost(obj{"path": s.Path}, s.Host)
	case "xhttp":
		stream["xhttpSettings"] = withHost(obj{"path": s.Path, "mode": "auto"}, s.Host)
	case "grpc":
		stream["grpcSettings"] = obj{"serviceName": s.Path}
	default:
		return nil, nil, fmt.Errorf(i18n.T("unsupported transport %q", "不支持的传输方式 %q"), s.Network)
	}
	switch s.Security {
	case "none":
	case "tls":
		ts := obj{"certificates": []any{obj{"certificateFile": s.CertFile, "keyFile": s.KeyFile}}}
		if s.ALPN != "" {
			ts["alpn"] = splitList(s.ALPN)
		}
		stream["security"] = "tls"
		stream["tlsSettings"] = ts
	case "reality":
		stream["security"] = "reality"
		stream["realitySettings"] = obj{
			"show":        false,
			"dest":        s.RealityDest,
			"xver":        0,
			"serverNames": splitList(s.RealityServerNames),
			"privateKey":  s.RealityPrivateKey,
			"shortIds":    []string{s.RealityShortID},
		}
	default:
		return nil, nil, fmt.Errorf(i18n.T("unsupported security layer %q", "不支持的安全层 %q"), s.Security)
	}
	return settings, stream, nil
}

// udpOverTCP makes a Shadowsocks outbound carry UDP inside its TCP stream.
// Xray 26 has no Shadowsocks "uot" option (unknown fields are ignored and
// UDP would be sent as native Shadowsocks UDP, which the TCP-only server
// inbound refuses), so Mux.Cool with XUDP is used: TCP is not multiplexed
// (concurrency -1), UDP always goes through the mux connection.
func udpOverTCP(o obj) {
	o["mux"] = obj{"enabled": true, "concurrency": -1, "xudpConcurrency": 8, "xudpProxyUDP443": "allow"}
}
