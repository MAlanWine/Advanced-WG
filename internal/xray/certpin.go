package xray

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
)

// NormalizeCertPin normalizes the SHA-256 of a certificate to the form Xray's
// pinnedPeerCertSha256 expects: 64 lower-case hex digits. Colons and spaces
// (as printed by openssl: AB:CD:...) are removed. Empty stays empty.
func NormalizeCertPin(s string) (string, error) {
	s = strings.ToLower(strings.NewReplacer(":", "", " ", "", "\t", "").Replace(strings.TrimSpace(s)))
	if s == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(s); err != nil || len(b) != 32 {
		return "", errors.New(i18n.T("the pinned certificate SHA-256 must be 64 hex digits (colons allowed, e.g. as printed by openssl)",
			"固定证书的 SHA-256 必须是 64 位十六进制（可带冒号，例如 openssl 的输出）"))
	}
	return s, nil
}

// certPinHint tells how to get the SHA-256 of the certificate a node presents.
func certPinHint(n *config.Node) string {
	host, port := "HOST", "PORT"
	if n != nil && n.Address != "" {
		host = n.Address
	}
	if n != nil && n.Port > 0 {
		port = strconv.Itoa(n.Port)
	}
	sni := host
	if n != nil && n.SNI != "" {
		sni = n.SNI
	}
	return fmt.Sprintf("openssl s_client -connect %s -servername %s </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256",
		net.JoinHostPort(host, port), sni)
}

func nodeLabel(n *config.Node) string {
	if n == nil || n.Name == "" {
		return "?"
	}
	return n.Name
}

// AllowInsecureError explains why a node with allowInsecure cannot be used
// and what to do instead.
func AllowInsecureError(n *config.Node) error {
	name := nodeLabel(n)
	return fmt.Errorf(i18n.T(
		"node %q: Xray removed allowInsecure (skipping the server certificate check), so it cannot be used any more. Pin the server certificate instead: --pin-cert-sha256 <SHA-256 of the server certificate> (network.yaml: pin_cert_sha256; TUI: \"Pinned cert SHA-256\"). A node saved with it by an older version is fixed with: advanced-wg node set %s --allow-insecure=false --pin-cert-sha256 <SHA-256>. Get the SHA-256 with: %s",
		"节点「%s」：Xray 已移除 allowInsecure（跳过服务器证书验证），不能再使用。请改为固定服务器证书：--pin-cert-sha256 <服务器证书的 SHA-256>（network.yaml：pin_cert_sha256；TUI：「固定证书 SHA-256」）。旧版本保存的带此选项的节点可用以下命令修正：advanced-wg node set %s --allow-insecure=false --pin-cert-sha256 <SHA-256>。获取 SHA-256：%s"),
		name, shellQuote(name), certPinHint(n))
}

// InsecureLinkWarning is the import warning for a share link that asks to
// skip the certificate check: the node is imported with verification on.
func InsecureLinkWarning(n *config.Node) string {
	name := nodeLabel(n)
	return fmt.Sprintf(i18n.T(
		"node %q: the link asks to skip the certificate check (allowInsecure), which Xray no longer supports; it was imported with certificate verification on. If the server uses a self-signed certificate, pin it: advanced-wg node set %s --pin-cert-sha256 <SHA-256> (get it with: %s)",
		"节点「%s」：链接要求跳过证书验证（allowInsecure），Xray 已不再支持；已按开启证书验证导入。如果服务器使用自签名证书，请固定该证书：advanced-wg node set %s --pin-cert-sha256 <SHA-256>（获取方法：%s）"),
		name, shellQuote(name), certPinHint(n))
}

// shellQuote quotes s for a command line shown to the user when needed.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'$`\\;&|<>()*?#") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// DropInsecure clears the AllowInsecure a share link set (Xray no longer
// supports it) and returns the warning to show, "" if there was none.
func DropInsecure(n *config.Node) string {
	if n == nil || !n.AllowInsecure {
		return ""
	}
	n.AllowInsecure = false
	return InsecureLinkWarning(n)
}
