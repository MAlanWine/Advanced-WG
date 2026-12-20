package xray

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"advancedwg/internal/config"
)

const testUUID = "11111111-2222-4333-8444-555555555555"

// linkNodes are nodes that use every field their share link format carries,
// with non-default values and with zero values (alterId 0, no credentials,
// no certificate pin ...).
func linkNodes() []*config.Node {
	return []*config.Node{
		{Name: "vless reality", Protocol: "vless", Address: "r.example.com", Port: 443, UUID: testUUID, Flow: "xtls-rprx-vision",
			Network: "tcp", Security: "reality", SNI: "www.example.com", Fingerprint: "chrome", ALPN: "h2",
			PublicKey: "PBK", ShortID: "ab12", SpiderX: "/x y"},
		{Name: "vless tcp http header", Protocol: "vless", Address: "10.0.0.5", Port: 80, UUID: testUUID, Network: "tcp",
			HeaderType: "http", Host: "a.example.com,b.example.com", Path: "/a,/b", Security: "none"},
		{Name: "vless grpc", Protocol: "vless", Address: "2001:db8::1", Port: 443, UUID: testUUID, Network: "grpc", Path: "svc",
			Security: "tls", SNI: "g.example.com", PinCertSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{Name: "trojan ws", Protocol: "trojan", Address: "t.example.com", Port: 443, Password: "pa:ss@w#rd%/?&= x",
			Network: "ws", Path: "/p?q", Host: "h.example.com", Security: "tls", ALPN: "h2,http/1.1", Fingerprint: "firefox"},
		{Name: "trojan tcp", Protocol: "trojan", Address: "t2.example.com", Port: 8443, Password: "pw", Network: "tcp", Security: "tls"},
		{Name: "vmess aid 0", Protocol: "vmess", Address: "v.example.com", Port: 80, UUID: testUUID, AlterID: 0, Method: "auto",
			Network: "tcp", Security: "none"},
		{Name: "vmess aid 4", Protocol: "vmess", Address: "v.example.com", Port: 443, UUID: testUUID, AlterID: 4, Method: "aes-128-gcm",
			Network: "ws", Path: "/v", Host: "cdn.example.com", Security: "tls", SNI: "cdn.example.com", ALPN: "h2", Fingerprint: "safari",
			PinCertSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{Name: "vmess http header", Protocol: "vmess", Address: "v.example.com", Port: 8080, UUID: testUUID, Method: "zero",
			Network: "tcp", HeaderType: "http", Host: "h.example.com", Path: "/obfs", Security: "none"},
		{Name: "ss 2022", Protocol: "shadowsocks", Address: "1.2.3.4", Port: 8388, Method: "2022-blake3-aes-128-gcm",
			Password: "a2V5a2V5a2V5a2V5a2V5aw==", Network: "tcp", Security: "none"},
		{Name: "ss classic", Protocol: "shadowsocks", Address: "s.example.com", Port: 8388, Method: "chacha20-ietf-poly1305",
			Password: "pa:ss word", Network: "tcp", Security: "none"},
		{Name: "socks auth", Protocol: "socks", Address: "127.0.0.1", Port: 1080, Username: "u", Password: "p:w", Network: "tcp", Security: "none"},
		{Name: "socks", Protocol: "socks", Address: "127.0.0.1", Port: 1081, Network: "tcp", Security: "none"},
		{Name: "http auth", Protocol: "http", Address: "127.0.0.1", Port: 8080, Username: "u@x", Password: "p:w", Network: "tcp", Security: "none"},
		{Name: "https", Protocol: "http", Address: "proxy.example.com", Port: 443, Username: "u", Password: "p", Network: "tcp",
			Security: "tls", SNI: "sni.example.com", ALPN: "h2", Fingerprint: "chrome", PinCertSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{Name: "https bare", Protocol: "http", Address: "proxy.example.com", Port: 443, Network: "tcp", Security: "tls"},
	}
}

// TestLinkRoundTripEveryField: ToLink -> ParseLink gives the same node.
func TestLinkRoundTripEveryField(t *testing.T) {
	for _, n := range linkNodes() {
		link, err := ToLink(n)
		if err != nil {
			t.Errorf("%s: %v", n.Name, err)
			continue
		}
		got, err := ParseLink(link)
		if err != nil {
			t.Errorf("%s: %s: %v", n.Name, link, err)
			continue
		}
		got.ID = ""
		if !reflect.DeepEqual(got, n) {
			a, _ := json.Marshal(n)
			b, _ := json.Marshal(got)
			t.Errorf("%s: round trip changed the node\n link %s\n want %s\n got  %s", n.Name, link, a, b)
		}
		if _, err := NodeOutbound(got, "x"); err != nil {
			t.Errorf("%s: %v", n.Name, err)
		}
		// and again: the link of the parsed node is the same link
		if l2, _ := ToLink(got); l2 != link {
			t.Errorf("%s: link not stable\n %s\n %s", n.Name, link, l2)
		}
	}
}

func vmessLink(t *testing.T, js string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	return "vmess://" + base64.StdEncoding.EncodeToString([]byte(js))
}

// TestLinkRealWorldVariants: spellings found in the wild.
func TestLinkRealWorldVariants(t *testing.T) {
	cases := []struct {
		link  string
		check func(n *config.Node) bool
	}{
		// vmess alterId as a number, a string, empty or missing; port as a number
		{vmessLink(t, `{"v":2,"ps":"a","add":"v.example.com","port":443,"id":"`+testUUID+`","aid":0,"net":"tcp","tls":""}`),
			func(n *config.Node) bool { return n.AlterID == 0 && n.Port == 443 }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","aid":64,"net":"tcp"}`),
			func(n *config.Node) bool { return n.AlterID == 64 }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","aid":"2","net":"tcp"}`),
			func(n *config.Node) bool { return n.AlterID == 2 }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","aid":"","net":""}`),
			func(n *config.Node) bool { return n.AlterID == 0 && n.Network == "tcp" }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`"}`),
			func(n *config.Node) bool {
				return n.AlterID == 0 && n.Network == "tcp" && n.Security == "none" && n.HeaderType == ""
			}},
		// HTTP header obfuscation on tcp; "type" means the gRPC mode on grpc
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"80","id":"`+testUUID+`","net":"tcp","type":"http","host":"h.example.com","path":"/o"}`),
			func(n *config.Node) bool {
				return n.HeaderType == "http" && n.Host == "h.example.com" && n.Path == "/o"
			}},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"80","id":"`+testUUID+`","net":"tcp","type":"none"}`),
			func(n *config.Node) bool { return n.HeaderType == "" }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","net":"grpc","type":"gun","path":"svc","tls":"tls"}`),
			func(n *config.Node) bool { return n.HeaderType == "" && n.Network == "grpc" }},
		{vmessLink(t, `{"v":"2","ps":"a","add":"v.example.com","port":"443","id":"`+testUUID+`","net":"ws","tls":"tls","allowInsecure":true}`),
			func(n *config.Node) bool { return DropInsecure(n) != "" && !n.AllowInsecure }},
		// vless/trojan: headerType, allowInsecure=true, an unescaped ':' in the password
		{"vless://" + testUUID + "@v.example.com:80?type=tcp&headerType=http&host=h.example.com&path=%2Fo#a",
			func(n *config.Node) bool {
				return n.HeaderType == "http" && n.Host == "h.example.com" && n.Path == "/o"
			}},
		{"vless://" + testUUID + "@v.example.com:443?type=ws&headerType=http&security=tls&allowInsecure=true#a",
			func(n *config.Node) bool { return n.HeaderType == "" && DropInsecure(n) != "" }},
		{"trojan://pa:ss@t.example.com:443?security=tls#a",
			func(n *config.Node) bool { return n.Password == "pa:ss" }},
		{"trojan://pa%3Ass@t.example.com:443#a",
			func(n *config.Node) bool { return n.Password == "pa:ss" && n.Security == "tls" }},
		// https:// is an HTTP proxy over TLS
		{"https://user:pass@proxy.example.com:443#p",
			func(n *config.Node) bool {
				return n.Protocol == "http" && n.Security == "tls" && n.Username == "user" && n.Password == "pass" && n.SNI == ""
			}},
		{"https://proxy.example.com:8443?sni=s.example.com&allowInsecure=1#p",
			func(n *config.Node) bool {
				return n.Security == "tls" && n.SNI == "s.example.com" && DropInsecure(n) != "" && n.Port == 8443
			}},
		{"http://proxy.example.com:3128",
			func(n *config.Node) bool { return n.Protocol == "http" && n.Security == "none" }},
	}
	for _, c := range cases {
		n, err := ParseLink(c.link)
		if err != nil {
			t.Errorf("%s: %v", c.link, err)
			continue
		}
		if !c.check(n) {
			b, _ := json.Marshal(n)
			t.Errorf("%s: unexpected node %s", c.link, b)
		}
		if _, err := NodeOutbound(n, "x"); err != nil {
			t.Errorf("%s: %v", c.link, err)
		}
	}
}

// TestTCPHeaderOutbound: an HTTP header node becomes tcpSettings.header.
func TestTCPHeaderOutbound(t *testing.T) {
	n := &config.Node{Protocol: "vmess", Address: "v.example.com", Port: 80, UUID: testUUID, Network: "tcp", HeaderType: "http",
		Host: "a.example.com, b.example.com", Path: "/x,/y"}
	o, err := NodeOutbound(n, "x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(o["streamSettings"])
	want := `{"network":"tcp","tcpSettings":{"header":{"request":{"headers":{"Host":["a.example.com","b.example.com"]},"path":["/x","/y"]},"type":"http"}}}`
	if string(b) != want {
		t.Fatalf("stream settings:\n got  %s\n want %s", b, want)
	}
	n.Host, n.Path = "", ""
	o, _ = NodeOutbound(n, "x")
	b, _ = json.Marshal(o["streamSettings"])
	if want := `{"network":"tcp","tcpSettings":{"header":{"request":{"path":["/"]},"type":"http"}}}`; string(b) != want {
		t.Fatalf("defaults: %s", b)
	}
	for _, h := range []string{"", "none"} {
		n.HeaderType = h
		o, _ = NodeOutbound(n, "x")
		if b, _ = json.Marshal(o["streamSettings"]); string(b) != `{"network":"tcp"}` {
			t.Fatalf("header %q: %s", h, b)
		}
	}
	n.HeaderType = "srtp"
	if _, err := NodeOutbound(n, "x"); err == nil {
		t.Fatal("unknown header type accepted")
	}
}

// TestIntegrationLinkNodesConfig: xray accepts the outbounds of every link
// node, the HTTP header ones included (needs XRAY_BIN).
func TestIntegrationLinkNodesConfig(t *testing.T) {
	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		t.Skip("XRAY_BIN not set")
	}
	for _, n := range linkNodes() {
		if n.Security == "reality" {
			n.PublicKey = "Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw" // a valid key
		}
		cfg, err := BuildProxyConfig(10800, []*config.Node{n}, "warning")
		if err != nil {
			t.Fatalf("%s: %v", n.Name, err)
		}
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, cfg, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Test(bin, p); err != nil {
			t.Errorf("%s: %v", n.Name, err)
		}
	}
}
