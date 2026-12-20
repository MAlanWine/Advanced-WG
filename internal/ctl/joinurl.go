package ctl

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"advancedwg/internal/i18n"
)

// JoinScheme is the scheme of join URLs. ("awg" is deliberately not used: it
// is the usual abbreviation of AmneziaWG.)
const JoinScheme = "advwg"

// Join is the information a client needs to join a server.
type Join struct {
	Token       string `json:"token"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// String renders advwg://<token>@<host>:<port>?fp=<sha256>.
func (j Join) String() string {
	u := url.URL{Scheme: JoinScheme, User: url.User(j.Token), Host: net.JoinHostPort(j.Host, strconv.Itoa(j.Port))}
	if j.Fingerprint != "" {
		u.RawQuery = url.Values{"fp": {j.Fingerprint}}.Encode()
	}
	return u.String()
}

// ParseJoin parses a join URL.
func ParseJoin(s string) (Join, error) {
	var j Join
	bad := func(msg string) (Join, error) {
		return j, &Error{Code: CodeUsage, Msg: i18n.T("invalid join URL: ", "接入串无效：") + msg}
	}
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return bad(err.Error())
	}
	if u.Scheme != JoinScheme {
		return bad(i18n.T("it must start with advwg://", "必须以 advwg:// 开头"))
	}
	if u.User == nil || u.User.Username() == "" {
		return bad(i18n.T("missing access token", "缺少接入令牌"))
	}
	j.Token = u.User.Username()
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return bad(i18n.T("expected host:port", "应为 host:port"))
	}
	j.Host = strings.Trim(host, "[]")
	if j.Host == "" {
		return bad(i18n.T("missing host", "缺少主机地址"))
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return bad(i18n.T("invalid port", "端口无效"))
	}
	j.Port = p
	j.Fingerprint = strings.ToLower(strings.ReplaceAll(u.Query().Get("fp"), ":", ""))
	if j.Fingerprint != "" && len(j.Fingerprint) != 64 {
		return bad(i18n.T("fp must be a 64-character SHA-256 hex string", "fp 应为 64 位十六进制 SHA-256"))
	}
	return j, nil
}
