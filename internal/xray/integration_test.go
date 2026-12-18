package xray

// 集成测试：需要真实的 xray 可执行文件，通过环境变量 XRAY_BIN 指定，否则跳过。
//   XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
// 可选环境变量：
//   XRAY_REALITY=1        额外测试 REALITY（服务端需能访问 www.microsoft.com:443）
//   XRAY_REALITY_CHAIN=1  REALITY 测试同时经过代理链
//   XRAY_LOGLEVEL=debug   隧道测试中 xray 的日志级别

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"advancedwg/internal/config"
)

func xrayBin(t *testing.T) string {
	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		t.Skip("未设置 XRAY_BIN，跳过 xray 集成测试")
	}
	return bin
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func tcpPort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startXray(t *testing.T, bin string, cfg []byte, out io.Writer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Test(bin, path); err != nil {
		t.Fatalf("%v\n%s", err, cfg)
	}
	p, err := Start(bin, path, out)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
}

// socksNodeServer starts a local SOCKS5 xray acting as a relay node, with access logging.
func socksNodeServer(t *testing.T, bin string) (int, *syncBuf) {
	port := tcpPort(t)
	cfg := fmt.Sprintf(`{"log":{"loglevel":"info"},
"inbounds":[{"tag":"socks-in","listen":"127.0.0.1","port":%d,"protocol":"socks","settings":{"auth":"noauth"}}],
"outbounds":[{"tag":"direct","protocol":"freedom"}]}`, port)
	logs := &syncBuf{}
	startXray(t, bin, []byte(cfg), logs)
	return port, logs
}

func TestIntegrationValidateConfigs(t *testing.T) {
	bin := xrayBin(t)
	_, rpub, _ := RealityKeyPair()
	rpriv, _, _ := RealityKeyPair()
	nodes := []*config.Node{
		{Name: "vless-reality", Protocol: "vless", Address: "a.example.com", Port: 443, UUID: NewUUID(), Flow: "xtls-rprx-vision", Network: "tcp", Security: "reality", SNI: "www.apple.com", Fingerprint: "chrome", PublicKey: rpub, ShortID: "abcd"},
		{Name: "vless-ws-tls", Protocol: "vless", Address: "b.example.com", Port: 443, UUID: NewUUID(), Network: "ws", Path: "/ws", Host: "b.example.com", Security: "tls", SNI: "b.example.com", ALPN: "h2,http/1.1"},
		{Name: "vless-xhttp", Protocol: "vless", Address: "c.example.com", Port: 443, UUID: NewUUID(), Network: "xhttp", Path: "/x", Security: "tls"},
		{Name: "vmess-grpc", Protocol: "vmess", Address: "d.example.com", Port: 443, UUID: NewUUID(), Method: "auto", Network: "grpc", Path: "svc", Security: "tls"},
		{Name: "trojan-hu", Protocol: "trojan", Address: "e.example.com", Port: 443, Password: "pw", Network: "httpupgrade", Path: "/h", Security: "tls"},
		{Name: "ss2022", Protocol: "shadowsocks", Address: "f.example.com", Port: 8388, Method: "2022-blake3-aes-128-gcm", Password: "AAAAAAAAAAAAAAAAAAAAAA=="},
		{Name: "ss", Protocol: "shadowsocks", Address: "g.example.com", Port: 8388, Method: "aes-256-gcm", Password: "pw"},
		{Name: "socks", Protocol: "socks", Address: "h.example.com", Port: 1080, Username: "u", Password: "p"},
		{Name: "http", Protocol: "http", Address: "i.example.com", Port: 8080},
	}
	cases := map[string]func() ([]byte, error){
		"server-reality": func() ([]byte, error) {
			return BuildServerConfig(ServerParams{Port: 8443, WGPort: 51820, UUID: NewUUID(), Security: "reality", PrivateKey: rpriv, Dest: "www.microsoft.com:443", SNI: "www.microsoft.com", ShortID: RandomHex(8)})
		},
		"server-none": func() ([]byte, error) {
			return BuildServerConfig(ServerParams{Port: 8443, WGPort: 51820, UUID: NewUUID(), Security: "none"})
		},
		"client-direct": func() ([]byte, error) {
			return BuildClientConfig(ClientParams{LocalPort: 51821, WGPort: 51820, ServerHost: "srv.example.com",
				Server: config.XrayParams{Port: 8443, UUID: NewUUID(), Security: "reality", PublicKey: rpub, SNI: "www.microsoft.com", ShortID: "ab"}})
		},
		"client-chain-all-types": func() ([]byte, error) {
			return BuildClientConfig(ClientParams{LocalPort: 51821, WGPort: 51820, ServerHost: "srv.example.com",
				Server: config.XrayParams{Port: 8443, UUID: NewUUID(), Security: "reality", PublicKey: rpub, SNI: "www.microsoft.com", ShortID: "ab"},
				Chain:  nodes})
		},
		"fetch-proxy": func() ([]byte, error) { return BuildProxyConfig(10808, nodes, "warning") },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			b, err := build()
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "c.json")
			_ = os.WriteFile(path, b, 0o600)
			if err := Test(bin, path); err != nil {
				t.Fatalf("%v\n%s", err, b)
			}
		})
	}
}

// udpEcho 模拟服务端的 WireGuard 端口。
func udpEcho(t *testing.T) int {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteTo(append([]byte("echo:"), buf[:n]...), addr)
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func udpRoundTrip(t *testing.T, port int) {
	t.Helper()
	c, err := net.Dial("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	buf := make([]byte, 2048)
	deadline := time.Now().Add(20 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		msg := fmt.Sprintf("wg-packet-%d", i)
		_, _ = c.Write([]byte(msg))
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		n, err := c.Read(buf)
		if err == nil && strings.HasPrefix(string(buf[:n]), "echo:wg-packet-") {
			return
		}
	}
	t.Fatal("UDP 未能通过 xray 隧道往返")
}

func runTunnel(t *testing.T, security string, viaChain bool) {
	bin := xrayBin(t)
	level := os.Getenv("XRAY_LOGLEVEL")
	wgPort := udpEcho(t)
	srvPort := tcpPort(t)
	uuid := NewUUID()
	rpriv, rpub, _ := RealityKeyPair()
	sid := RandomHex(8)
	srvCfg, err := BuildServerConfig(ServerParams{Port: srvPort, WGPort: wgPort, UUID: uuid, Security: security,
		PrivateKey: rpriv, Dest: "www.microsoft.com:443", SNI: "www.microsoft.com", ShortID: sid, LogLevel: level})
	if err != nil {
		t.Fatal(err)
	}
	srvLog := &syncBuf{}
	startXray(t, bin, srvCfg, srvLog)

	var chain []*config.Node
	var nodeLog *syncBuf
	if viaChain {
		var nodePort int
		nodePort, nodeLog = socksNodeServer(t, bin)
		chain = []*config.Node{{Name: "airport", Protocol: "socks", Address: "127.0.0.1", Port: nodePort}}
	}
	localPort := tcpPort(t) // 同号 UDP 端口大概率空闲
	cliCfg, err := BuildClientConfig(ClientParams{LocalPort: localPort, WGPort: wgPort, ServerHost: "127.0.0.1",
		Server: config.XrayParams{Port: srvPort, UUID: uuid, Security: security, PublicKey: rpub, SNI: "www.microsoft.com", ShortID: sid, Fingerprint: "chrome"},
		Chain:  chain, LogLevel: level})
	if err != nil {
		t.Fatal(err)
	}
	cliLog := &syncBuf{}
	startXray(t, bin, cliCfg, cliLog)
	defer func() {
		if t.Failed() {
			t.Logf("server config:\n%s\nclient config:\n%s", srvCfg, cliCfg)
			t.Logf("server log:\n%s\nclient log:\n%s", srvLog.String(), cliLog.String())
		}
	}()

	udpRoundTrip(t, localPort)
	if viaChain {
		want := "127.0.0.1:" + strconv.Itoa(srvPort)
		if !strings.Contains(nodeLog.String(), want) {
			t.Fatalf("流量未经过代理链节点（节点日志中没有 %s）:\n%s", want, nodeLog.String())
		}
	}
}

func TestIntegrationTunnelDirect(t *testing.T) { runTunnel(t, "none", false) }

func TestIntegrationTunnelViaChain(t *testing.T) { runTunnel(t, "none", true) }

func TestIntegrationTunnelReality(t *testing.T) {
	if os.Getenv("XRAY_REALITY") == "" {
		t.Skip("设置 XRAY_REALITY=1 以测试 REALITY（需要访问外网）")
	}
	runTunnel(t, "reality", os.Getenv("XRAY_REALITY_CHAIN") != "")
}

// TestIntegrationFetchProxy checks the local SOCKS5 -> relay chain used to fetch configs through the chain.
func TestIntegrationFetchProxy(t *testing.T) {
	bin := xrayBin(t)
	nodePort, nodeLog := socksNodeServer(t, bin)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	socksPort := tcpPort(t)
	cfg, err := BuildProxyConfig(socksPort, []*config.Node{{Name: "airport", Protocol: "socks", Address: "127.0.0.1", Port: nodePort}}, "warning")
	if err != nil {
		t.Fatal(err)
	}
	startXray(t, bin, cfg, io.Discard)
	d, _ := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)), nil, proxy.Direct)
	c, err := d.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = c.Write([]byte("hello"))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo via proxy failed: %q %v", buf, err)
	}
	if !strings.Contains(nodeLog.String(), ln.Addr().String()) {
		t.Fatalf("请求未经过代理链节点:\n%s", nodeLog.String())
	}
}
