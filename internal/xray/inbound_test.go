package xray

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"advancedwg/internal/config"
)

func TestNormalizeInboundDefaultsAndIdempotent(t *testing.T) {
	for _, proto := range InboundProtocols {
		for _, sec := range InboundSecurities(proto) {
			for _, nw := range InboundTransports(proto, sec) {
				s := config.InboundSpec{Protocol: strings.ToUpper(proto), Security: sec, Network: nw,
					CertFile: "/etc/c.pem", KeyFile: "/etc/k.pem"}
				if err := NormalizeInbound(&s); err != nil {
					t.Fatalf("%s/%s/%s: %v", proto, sec, nw, err)
				}
				again := s
				if err := NormalizeInbound(&again); err != nil || !reflect.DeepEqual(s, again) {
					t.Fatalf("%s: not idempotent: %v\n%+v\n%+v", InboundSummary(&s), err, s, again)
				}
				switch proto {
				case "vless", "vmess":
					if !ValidID(s.UUID) || s.Password != "" {
						t.Fatalf("%s: credentials %+v", InboundSummary(&s), s)
					}
				case "trojan":
					if s.Password == "" || s.UUID != "" {
						t.Fatalf("%s: credentials %+v", InboundSummary(&s), s)
					}
				case "shadowsocks":
					k, err := base64.StdEncoding.DecodeString(s.Password)
					if err != nil || len(k) != 16 || s.Method != SS2022Methods[0] {
						t.Fatalf("ss key %q method %q", s.Password, s.Method)
					}
				}
				if sec != "tls" && (s.CertFile != "" || s.KeyFile != "") {
					t.Fatalf("%s: TLS fields not cleared", InboundSummary(&s))
				}
				if sec == "reality" && (s.RealityPublicKey == "" || s.RealityShortID == "" || s.RealityServerNames != DefaultRealitySNI) {
					t.Fatalf("reality defaults: %+v", s)
				}
				if (nw == "ws" || nw == "xhttp" || nw == "httpupgrade") && !strings.HasPrefix(s.Path, "/") {
					t.Fatalf("path %q", s.Path)
				}
			}
		}
	}
	// defaults: vless -> reality/tcp, trojan -> tls, shadowsocks -> none/tcp
	s := config.InboundSpec{Protocol: "vless"}
	if err := NormalizeInbound(&s); err != nil || s.Security != "reality" || s.Network != "tcp" {
		t.Fatalf("vless defaults: %v %+v", err, s)
	}
	// AES-256 and ChaCha20 keys are 32 bytes
	for _, m := range SS2022Methods[1:] {
		s := config.InboundSpec{Protocol: "shadowsocks", Method: m}
		if err := NormalizeInbound(&s); err != nil {
			t.Fatal(err)
		}
		if k, _ := base64.StdEncoding.DecodeString(s.Password); len(k) != 32 {
			t.Fatalf("%s: key length %d", m, len(k))
		}
	}
	// REALITY: the public key is derived from a given private key; names default to the target host
	priv, pub, _ := RealityKeyPair()
	s = config.InboundSpec{Protocol: "vless", Security: "reality", RealityPrivateKey: priv, RealityDest: "www.example.com:443"}
	if err := NormalizeInbound(&s); err != nil || s.RealityPublicKey != pub || s.RealityServerNames != "www.example.com" {
		t.Fatalf("reality: %v %+v", err, s)
	}
}

func TestNormalizeInboundRejects(t *testing.T) {
	tls := func(s config.InboundSpec) config.InboundSpec {
		s.Security, s.CertFile, s.KeyFile = "tls", "c.pem", "k.pem"
		return s
	}
	cases := map[string]config.InboundSpec{
		"no protocol":            {},
		"socks":                  {Protocol: "socks"},
		"kcp":                    {Protocol: "vless", Security: "none", Network: "kcp"},
		"quic":                   {Protocol: "vmess", Network: "quic"},
		"h3 alpn":                tls(config.InboundSpec{Protocol: "vless", Network: "xhttp", ALPN: "h3,h2"}),
		"bad alpn":               tls(config.InboundSpec{Protocol: "vless", ALPN: "spdy/3"}),
		"reality ws":             {Protocol: "vless", Security: "reality", Network: "ws"},
		"trojan reality":         {Protocol: "trojan", Security: "reality"},
		"vmess grpc":             {Protocol: "vmess", Network: "grpc"},
		"ss tls":                 {Protocol: "shadowsocks", Security: "tls"},
		"ss ws":                  {Protocol: "shadowsocks", Network: "ws"},
		"ss legacy method":       {Protocol: "shadowsocks", Method: "aes-256-gcm"},
		"ss short key":           {Protocol: "shadowsocks", Password: base64.StdEncoding.EncodeToString(make([]byte, 8))},
		"tls without cert":       {Protocol: "trojan", Security: "tls"},
		"bad uuid":               {Protocol: "vless", Security: "none", UUID: strings.Repeat("x", 40)},
		"bad reality dest":       {Protocol: "vless", Security: "reality", RealityDest: "example.com"},
		"bad reality key":        {Protocol: "vless", Security: "reality", RealityPrivateKey: "nope"},
		"bad short id":           {Protocol: "vless", Security: "reality", RealityShortID: "xyz"},
		"sni not a server name":  {Protocol: "vless", Security: "reality", RealityServerNames: "a.example.com", RealityDest: "a.example.com:443", SNI: "b.example.com"},
		"connect address w/port": {Protocol: "vmess", ConnectAddress: "cdn.example.com:443"},
		"port":                   {Protocol: "vmess", Port: 70000},
		"fingerprint":            tls(config.InboundSpec{Protocol: "vless", Fingerprint: "netscape"}),
	}
	for name, s := range cases {
		if err := NormalizeInbound(&s); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
	// h3 is rejected with a clear reason
	s := tls(config.InboundSpec{Protocol: "vless", Network: "xhttp", ALPN: "h3"})
	if err := NormalizeInbound(&s); err == nil || !strings.Contains(err.Error(), "h3") {
		t.Fatalf("h3: %v", err)
	}
}

func TestServerConfigFromInbound(t *testing.T) {
	s := config.InboundSpec{Protocol: "shadowsocks", Method: "2022-blake3-aes-256-gcm"}
	if err := NormalizeInbound(&s); err != nil {
		t.Fatal(err)
	}
	b, err := BuildServerConfig(ServerParams{Port: 8388, WGPort: 51820, Inbound: &s})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Inbounds []struct {
			Protocol string         `json:"protocol"`
			Settings map[string]any `json:"settings"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Inbounds[0].Protocol != "shadowsocks" || cfg.Inbounds[0].Settings["network"] != "tcp" {
		t.Fatalf("shadowsocks inbound must accept TCP only:\n%s", b)
	}
	if !strings.Contains(string(b), `"redirect": "127.0.0.1:51820"`) {
		t.Fatalf("freedom outbound must be pinned to the WG port:\n%s", b)
	}
	// the client carries UDP over TCP (XUDP)
	c, err := BuildClientConfig(ClientParams{LocalPort: 51821, WGPort: 51820, ServerHost: "198.51.100.1", Server: InboundClientParams(8388, &s)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c), `"xudpConcurrency"`) || !strings.Contains(string(c), `"concurrency": -1`) {
		t.Fatalf("shadowsocks client without UDP over TCP:\n%s", c)
	}
}

func TestAutoRealityConfigUnchanged(t *testing.T) {
	// a server without a copied inbound builds exactly the same config as before
	p := ServerParams{Port: 8443, WGPort: 51820, UUID: "u", Security: "reality", PrivateKey: "k",
		Dest: "www.microsoft.com:443", SNI: "www.microsoft.com", ShortID: "ab", APIPort: 10085}
	b, err := BuildServerConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"protocol": "vless"`, `"decryption": "none"`, `"serverNames": [`, `"network": "tcp"`, `"security": "reality"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s:\n%s", want, b)
		}
	}
	// parameters of a pre-0.4 server (no protocol, no network) still mean VLESS over raw TCP
	n := ServerNode("srv.example.com", config.XrayParams{Port: 8443, UUID: "u", Security: "reality", PublicKey: "pk", SNI: "s", ShortID: "ab"})
	if n.Protocol != "vless" || n.Network != "tcp" || n.Address != "srv.example.com" || n.Fingerprint != "chrome" {
		t.Fatalf("old params: %+v", n)
	}
}

func TestInboundClientParams(t *testing.T) {
	s := config.InboundSpec{Protocol: "vless", Security: "tls", Network: "ws", CertFile: "c", KeyFile: "k",
		Host: "cdn.example.com", ConnectAddress: "cdn.example.com", ConnectPort: 443}
	if err := NormalizeInbound(&s); err != nil {
		t.Fatal(err)
	}
	p := InboundClientParams(8443, &s)
	if p.SNI != "cdn.example.com" || p.Fingerprint != "chrome" || p.Network != "ws" || p.Path != s.Path || p.Port != 8443 {
		t.Fatalf("params: %+v", p)
	}
	n := ServerNode("203.0.113.5", p)
	if n.Address != "cdn.example.com" || n.Port != 443 || n.Host != "cdn.example.com" {
		t.Fatalf("connect address not used: %+v", n)
	}
	if ServerDialHost("203.0.113.5", &p) != "cdn.example.com" || ServerDialHost("203.0.113.5", nil) != "203.0.113.5" {
		t.Fatal("ServerDialHost")
	}
	// REALITY: SNI defaults to the first server name, the public key is handed out, never the private key
	r := config.InboundSpec{Protocol: "vless", Security: "reality", Network: "grpc", RealityDest: "a.example.com:443", RealityServerNames: "a.example.com,b.example.com"}
	if err := NormalizeInbound(&r); err != nil {
		t.Fatal(err)
	}
	rp := InboundClientParams(8443, &r)
	b, _ := json.Marshal(rp)
	if rp.SNI != "a.example.com" || rp.PublicKey != r.RealityPublicKey || strings.Contains(string(b), r.RealityPrivateKey) {
		t.Fatalf("reality params: %s", b)
	}
}
