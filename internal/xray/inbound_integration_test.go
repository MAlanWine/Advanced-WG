package xray

// End-to-end tests of the server inbound library with a real xray binary
// (XRAY_BIN, otherwise skipped):
//
//	XRAY_BIN=/path/to/xray go test ./internal/xray -run IntegrationInbound -v
//
// Every test runs a server xray built from a library spec and a client xray
// built from the parameters the server hands out, and pushes UDP (standing
// in for WireGuard) through the client's dokodemo-door. Everything runs on
// 127.0.0.1; TLS uses a self-signed certificate that the client pins
// (pinnedPeerCertSha256), REALITY uses a local TLS 1.3 server as target.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
)

// selfSignedCert writes a self-signed certificate for names and returns the
// certificate and key file paths.
func selfSignedCert(t *testing.T, names ...string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

// realityTarget runs a local TLS 1.3 (h2) web server used as REALITY target.
func realityTarget(t *testing.T, name string) string {
	t.Helper()
	certFile, keyFile := selfSignedCert(t, name)
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2", "http/1.1"}},
	}
	go func() { _ = srv.ServeTLS(l, "", "") }()
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String()
}

// inboundTunnel runs server + client xray for spec and checks that UDP
// travels through. serverHost is the server address the client knows
// (a connect address in spec overrides it). With viaChain the client
// reaches the server through a local SOCKS relay node.
func inboundTunnel(t *testing.T, spec config.InboundSpec, serverHost string, viaChain bool) (srvCfg, cliCfg []byte) {
	t.Helper()
	bin := xrayBin(t)
	level := os.Getenv("XRAY_LOGLEVEL")
	if err := NormalizeInbound(&spec); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	wgPort := udpEcho(t)
	srvPort := tcpPort(t)
	var err error
	srvCfg, err = BuildServerConfig(ServerParams{Port: srvPort, WGPort: wgPort, LogLevel: level, Inbound: &spec})
	if err != nil {
		t.Fatal(err)
	}
	srvLog := &syncBuf{}
	startXray(t, bin, srvCfg, srvLog)

	params := InboundClientParams(srvPort, &spec)
	if spec.PinCert {
		if params.PinnedCertSHA256, err = CertSHA256(spec.CertFile); err != nil {
			t.Fatal(err)
		}
	}
	// the parameters travel as JSON from the server to the client
	b, _ := json.Marshal(params)
	var got config.XrayParams
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	var chain []*config.Node
	var nodeLog *syncBuf
	if viaChain {
		var nodePort int
		nodePort, nodeLog = socksNodeServer(t, bin)
		chain = []*config.Node{{Name: "relay", Protocol: "socks", Address: "127.0.0.1", Port: nodePort}}
	}
	localPort := tcpPort(t)
	cliCfg, err = BuildClientConfig(ClientParams{LocalPort: localPort, WGPort: wgPort, ServerHost: serverHost,
		Server: got, Chain: chain, LogLevel: level})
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
	start := time.Now()
	udpRoundTrip(t, localPort)
	t.Logf("%s: first UDP round trip after %v", InboundSummary(&spec), time.Since(start).Round(time.Millisecond))
	if viaChain {
		want := "127.0.0.1:" + strconv.Itoa(srvPort)
		if !strings.Contains(nodeLog.String(), want) {
			t.Fatalf("traffic did not pass the relay node (no %s in its log):\n%s", want, nodeLog.String())
		}
	}
	return srvCfg, cliCfg
}

func TestIntegrationInboundRealityXHTTP(t *testing.T) {
	xrayBin(t)
	dest := realityTarget(t, "reality.test")
	inboundTunnel(t, config.InboundSpec{Protocol: "vless", Security: "reality", Network: "xhttp",
		RealityDest: dest, RealityServerNames: "reality.test"}, "127.0.0.1", false)
}

func TestIntegrationInboundVLESSTLSWS(t *testing.T) {
	xrayBin(t)
	cert, key := selfSignedCert(t, "vless.test")
	inboundTunnel(t, config.InboundSpec{Protocol: "vless", Security: "tls", Network: "ws",
		CertFile: cert, KeyFile: key, SNI: "vless.test", PinCert: true}, "127.0.0.1", false)
}

func TestIntegrationInboundTrojanTLSTCP(t *testing.T) {
	xrayBin(t)
	cert, key := selfSignedCert(t, "trojan.test")
	inboundTunnel(t, config.InboundSpec{Protocol: "trojan", Security: "tls", Network: "tcp",
		CertFile: cert, KeyFile: key, SNI: "trojan.test", PinCert: true}, "127.0.0.1", false)
}

// TestIntegrationInboundCDNConnectAddress: the client knows the server as an
// unreachable address (TEST-NET-1) and must dial the connect address (the
// "CDN"), sending the CDN domain as SNI and Host.
func TestIntegrationInboundCDNConnectAddress(t *testing.T) {
	xrayBin(t)
	cert, key := selfSignedCert(t, "cdn.test")
	_, cli := inboundTunnel(t, config.InboundSpec{Protocol: "vless", Security: "tls", Network: "xhttp",
		CertFile: cert, KeyFile: key, Host: "cdn.test", ConnectAddress: "127.0.0.1", PinCert: true}, "192.0.2.1", false)
	if strings.Contains(string(cli), "192.0.2.1") || !strings.Contains(string(cli), `"serverName": "cdn.test"`) {
		t.Fatalf("client config does not dial the connect address with the CDN SNI:\n%s", cli)
	}
}

func TestIntegrationInboundShadowsocks2022(t *testing.T) {
	xrayBin(t)
	for _, method := range SS2022Methods {
		for _, viaChain := range []bool{false, true} {
			t.Run(method+map[bool]string{false: "", true: "-chain"}[viaChain], func(t *testing.T) {
				srv, cli := inboundTunnel(t, config.InboundSpec{Protocol: "shadowsocks", Method: method}, "127.0.0.1", viaChain)
				if !strings.Contains(string(srv), `"network": "tcp"`) || !strings.Contains(string(cli), `"xudpConcurrency"`) {
					t.Fatalf("UDP is not forced over TCP:\n%s\n%s", srv, cli)
				}
			})
		}
	}
}

func TestIntegrationInboundVMessWS(t *testing.T) {
	xrayBin(t)
	inboundTunnel(t, config.InboundSpec{Protocol: "vmess", Network: "ws"}, "127.0.0.1", false)
}

// TestIntegrationInboundConfigs checks every protocol x transport x security
// combination of the library with `xray run -test` (server and client side).
func TestIntegrationInboundConfigs(t *testing.T) {
	bin := xrayBin(t)
	cert, key := selfSignedCert(t, "check.test")
	n := 0
	for _, proto := range InboundProtocols {
		for _, sec := range InboundSecurities(proto) {
			for _, nw := range InboundTransports(proto, sec) {
				addr := "cdn.example.com"
				if sec == "none" && (proto == "vless" || proto == "trojan") {
					addr = "10.0.0.5" // xray refuses plain VLESS/Trojan to public addresses (like CheckPlaintext)
				}
				spec := config.InboundSpec{Protocol: proto, Security: sec, Network: nw, Port: 8443,
					CertFile: cert, KeyFile: key, ALPN: "h2,http/1.1", ConnectAddress: addr, PinCert: true}
				if err := NormalizeInbound(&spec); err != nil {
					t.Fatalf("%s/%s/%s: %v", proto, sec, nw, err)
				}
				srv, err := BuildServerConfig(ServerParams{Port: 8443, WGPort: 51820, Inbound: &spec, APIPort: 10085})
				if err != nil {
					t.Fatal(err)
				}
				params := InboundClientParams(8443, &spec)
				params.PinnedCertSHA256, _ = CertSHA256(cert)
				cli, err := BuildClientConfig(ClientParams{LocalPort: 51821, WGPort: 51820, ServerHost: "srv.example.com", Server: params,
					Chain: []*config.Node{{Name: "hop", Protocol: "socks", Address: "198.51.100.1", Port: 1080}}})
				if err != nil {
					t.Fatal(err)
				}
				for side, b := range map[string][]byte{"server": srv, "client": cli} {
					path := filepath.Join(t.TempDir(), "c.json")
					_ = os.WriteFile(path, b, 0o600)
					if err := Test(bin, path); err != nil {
						t.Errorf("%s %s: %v\n%s", InboundSummary(&spec), side, err, b)
					}
				}
				n++
			}
		}
	}
	t.Logf("%d combinations checked", n)
}
