package xray

import (
	"encoding/json"
	"strings"
	"testing"

	"advancedwg/internal/config"
)

const testPin = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestNormalizeCertPin(t *testing.T) {
	upper := strings.ToUpper(testPin)
	var colons []string
	for i := 0; i < len(upper); i += 2 {
		colons = append(colons, upper[i:i+2])
	}
	for _, in := range []string{testPin, upper, strings.Join(colons, ":"), " " + strings.Join(colons, ":") + " "} {
		if got, err := NormalizeCertPin(in); err != nil || got != testPin {
			t.Errorf("%q -> %q, %v", in, got, err)
		}
	}
	if got, err := NormalizeCertPin(""); err != nil || got != "" {
		t.Errorf("empty: %q %v", got, err)
	}
	for _, bad := range []string{"abc", testPin + "00", "zz" + testPin[2:]} {
		if _, err := NormalizeCertPin(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestNodeOutboundNeverAllowInsecure: Xray removed allowInsecure; a TLS node
// pins with pinnedPeerCertSha256, and a node still carrying allowInsecure is
// refused with an explanation instead of producing a config xray rejects.
func TestNodeOutboundNeverAllowInsecure(t *testing.T) {
	n := &config.Node{Name: "t", Protocol: "trojan", Address: "t.example.com", Port: 443, Password: "p", Network: "tcp", Security: "tls",
		PinCertSHA256: testPin}
	o, err := NodeOutbound(n, "x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), "allowInsecure") || !strings.Contains(string(b), `"pinnedPeerCertSha256":"`+testPin+`"`) {
		t.Fatalf("outbound: %s", b)
	}
	n.AllowInsecure = true
	_, err = NodeOutbound(n, "x")
	if err == nil || !strings.Contains(err.Error(), "allowInsecure") || !strings.Contains(err.Error(), "--pin-cert-sha256") ||
		!strings.Contains(err.Error(), "openssl s_client -connect t.example.com:443") {
		t.Fatalf("legacy allowInsecure: %v", err)
	}
	n.PinCertSHA256, n.AllowInsecure = "nope", false
	if _, err := NodeOutbound(n, "x"); err == nil {
		t.Fatal("invalid pin accepted")
	}
}

// TestLinkPin: the pin travels in links as pcs (normalized when read).
func TestLinkPin(t *testing.T) {
	l := "vless://" + testUUID + "@v.example.com:443?type=tcp&security=tls&pcs=" + strings.ToUpper(testPin) + "#a"
	n, err := ParseLink(l)
	if err != nil || n.PinCertSHA256 != testPin {
		t.Fatalf("%v %+v", err, n)
	}
	if _, err := ParseLink("trojan://p@t.example.com:443?pcs=xyz#a"); err == nil {
		t.Fatal("invalid pcs accepted")
	}
	n, err = ParseLink(vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","net":"ws","tls":"tls","skip-cert-verify":true}`))
	if err != nil || !n.AllowInsecure {
		t.Fatalf("skip-cert-verify: %v %+v", err, n)
	}
	if w := DropInsecure(n); n.AllowInsecure || !strings.Contains(w, "verification on") || !strings.Contains(w, "--pin-cert-sha256") {
		t.Fatalf("DropInsecure: %q %+v", w, n)
	}
	if w := DropInsecure(n); w != "" {
		t.Fatalf("second DropInsecure: %q", w)
	}
}

// TestToLinkRefusesWhatLinksCannotCarry: no link that silently drops a setting.
func TestToLinkRefusesWhatLinksCannotCarry(t *testing.T) {
	base := func(proto string) *config.Node {
		return &config.Node{Name: "n", Protocol: proto, Address: "h.example.com", Port: 1080, UUID: testUUID, Password: "p",
			Method: "aes-256-gcm", Network: "tcp", Security: "none"}
	}
	bad := map[string]func(n *config.Node){
		"socks+tls":        func(n *config.Node) { n.Protocol, n.Security = "socks", "tls" },
		"socks+ws":         func(n *config.Node) { n.Protocol, n.Network = "socks", "ws" },
		"socks pass only":  func(n *config.Node) { n.Protocol, n.Username = "socks", "" },
		"http+reality":     func(n *config.Node) { n.Protocol, n.Security = "http", "reality" },
		"http+grpc":        func(n *config.Node) { n.Protocol, n.Network = "http", "grpc" },
		"ss+tls":           func(n *config.Node) { n.Protocol, n.Security = "shadowsocks", "tls" },
		"ss+ws":            func(n *config.Node) { n.Protocol, n.Network = "shadowsocks", "ws" },
		"vmess+reality":    func(n *config.Node) { n.Protocol, n.Security = "vmess", "reality" },
		"legacy insecure":  func(n *config.Node) { n.Protocol, n.Security, n.AllowInsecure = "trojan", "tls", true },
		"unknown protocol": func(n *config.Node) { n.Protocol = "wireguard" },
	}
	for name, mod := range bad {
		n := base("")
		mod(n)
		if l, err := ToLink(n); err == nil {
			t.Errorf("%s: got link %s, want an error", name, l)
		} else if name == "socks+tls" && !strings.Contains(err.Error(), "advanced-wg export") {
			t.Errorf("%s: %v", name, err)
		}
	}
	good := base("socks")
	good.Username = "u"
	if _, err := ToLink(good); err != nil {
		t.Errorf("socks: %v", err)
	}
	https := base("http")
	https.Security, https.Username = "tls", "u"
	if l, err := ToLink(https); err != nil || !strings.HasPrefix(l, "https://") {
		t.Errorf("https: %s %v", l, err)
	}
}
