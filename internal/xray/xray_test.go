package xray

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"advancedwg/internal/config"
)

func TestParseVlessReality(t *testing.T) {
	n, err := ParseLink("vless://11111111-2222-4333-8444-555555555555@hk.example.com:443?encryption=none&flow=xtls-rprx-vision&security=reality&sni=www.apple.com&fp=chrome&pbk=PUBKEY&sid=abcd&type=tcp#HK%2001")
	if err != nil {
		t.Fatal(err)
	}
	if n.Name != "HK 01" || n.Address != "hk.example.com" || n.Port != 443 || n.UUID != "11111111-2222-4333-8444-555555555555" ||
		n.Security != "reality" || n.PublicKey != "PUBKEY" || n.ShortID != "abcd" || n.Flow != "xtls-rprx-vision" || n.SNI != "www.apple.com" {
		t.Fatalf("unexpected node: %+v", n)
	}
}

func TestParseVmess(t *testing.T) {
	js := `{"v":"2","ps":"JP","add":"jp.example.com","port":"8443","id":"abc","aid":0,"scy":"auto","net":"ws","host":"h.example.com","path":"/ws","tls":"tls","sni":"jp.example.com"}`
	n, err := ParseLink("vmess://" + base64.StdEncoding.EncodeToString([]byte(js)))
	if err != nil {
		t.Fatal(err)
	}
	if n.Port != 8443 || n.Network != "ws" || n.Path != "/ws" || n.Security != "tls" || n.Host != "h.example.com" {
		t.Fatalf("unexpected node: %+v", n)
	}
}

func TestParseSS(t *testing.T) {
	cases := []string{
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pa:ss")) + "@1.2.3.4:8388#SS",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:pa:ss@1.2.3.4:8388")) + "#SS",
		"ss://aes-256-gcm:pa%3Ass@1.2.3.4:8388#SS",
	}
	for _, c := range cases {
		n, err := ParseLink(c)
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		if n.Method != "aes-256-gcm" || n.Password != "pa:ss" || n.Address != "1.2.3.4" || n.Port != 8388 || n.Name != "SS" {
			t.Fatalf("%s: unexpected node %+v", c, n)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	nodes := []*config.Node{
		{Name: "a b", Protocol: "vless", Address: "x.com", Port: 443, UUID: "u", Network: "grpc", Path: "svc", Security: "tls", SNI: "x.com", Fingerprint: "chrome"},
		{Name: "t", Protocol: "trojan", Address: "2001:db8::1", Port: 443, Password: "p@ss", Network: "ws", Path: "/p", Host: "h", Security: "tls"},
		{Name: "v", Protocol: "vmess", Address: "v.com", Port: 80, UUID: "id", Method: "auto", Network: "tcp", Security: "none"},
		{Name: "s", Protocol: "shadowsocks", Address: "s.com", Port: 1, Method: "2022-blake3-aes-128-gcm", Password: "k/+=", Network: "tcp", Security: "none"},
		{Name: "so", Protocol: "socks", Address: "so.com", Port: 1080, Username: "u", Password: "p", Network: "tcp", Security: "none"},
	}
	for _, n := range nodes {
		link, _ := ToLink(n)
		got, err := ParseLink(link)
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		got.ID = ""
		if got.Name != n.Name || got.Address != n.Address || got.Port != n.Port || got.UUID != n.UUID ||
			got.Password != n.Password || got.Path != n.Path || got.Network != n.Network || got.Security != n.Security {
			t.Fatalf("round trip mismatch\n link %s\n want %+v\n got  %+v", link, n, got)
		}
	}
}

func TestParseLinksSubscription(t *testing.T) {
	body := "trojan://pw@a.com:443#A\nvless://id@b.com:443?security=tls#B\nbogus://x\n"
	nodes, errs := ParseLinks(base64.StdEncoding.EncodeToString([]byte(body)))
	if len(nodes) != 2 || len(errs) != 1 {
		t.Fatalf("got %d nodes %d errs", len(nodes), len(errs))
	}
}

func TestClientConfigChain(t *testing.T) {
	chain := []*config.Node{
		{Name: "first", Protocol: "shadowsocks", Address: "1.1.1.1", Port: 1, Method: "aes-128-gcm", Password: "p"},
		{Name: "second", Protocol: "trojan", Address: "2.2.2.2", Port: 2, Password: "p", Security: "tls"},
	}
	b, err := BuildClientConfig(ClientParams{
		LocalPort: 51821, WGPort: 51820, ServerHost: "srv.example.com",
		Server: config.XrayParams{Port: 8443, UUID: "uuid", Security: "reality", PublicKey: "pk", SNI: "www.microsoft.com", ShortID: "ab"},
		Chain:  chain,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Inbounds  []map[string]any `json:"inbounds"`
		Outbounds []struct {
			Tag            string         `json:"tag"`
			Protocol       string         `json:"protocol"`
			StreamSettings map[string]any `json:"streamSettings"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Inbounds[0]["protocol"] != "dokodemo-door" {
		t.Fatal("inbound should be dokodemo-door")
	}
	dialer := map[string]string{}
	for _, o := range cfg.Outbounds {
		if so, ok := o.StreamSettings["sockopt"].(map[string]any); ok {
			dialer[Logical(o.Tag)] = Logical(so["dialerProxy"].(string))
		}
	}
	// this host -> first(chain-1) -> second(chain-2) -> server; the default
	// (first) outbound is the blackhole.
	if Logical(cfg.Outbounds[0].Tag) != "block" || Logical(cfg.Outbounds[1].Tag) != "to-server" ||
		dialer["to-server"] != "chain-2" || dialer["chain-2"] != "chain-1" || dialer["chain-1"] != "" {
		t.Fatalf("unexpected chain wiring: %v\n%s", dialer, b)
	}
}

func TestServerConfigRedirect(t *testing.T) {
	b, err := BuildServerConfig(ServerParams{Port: 8443, WGPort: 51820, UUID: "u", Security: "reality", PrivateKey: "k", Dest: "www.microsoft.com:443", SNI: "www.microsoft.com", ShortID: "ab"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"redirect": "127.0.0.1:51820"`) {
		t.Fatalf("freedom outbound must be pinned to WG port:\n%s", b)
	}
}
