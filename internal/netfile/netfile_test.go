package netfile

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"advancedwg/internal/ctl"
)

func noEnv(string) string { return "" }

// exampleDir returns a directory with the token file the example refers to.
func exampleDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "office.token"), []byte("  EXAMPLE-office-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestParseExample(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "network.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := Parse(b, exampleDir(t), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Servers) != 1 || len(n.Clients) != 2 || len(n.Nodes) != 2 || n.Settings == nil {
		t.Fatalf("unexpected shape: %+v", n)
	}
	s := n.Servers[0]
	if s.Xray == nil || *s.Xray.Security != "reality" || *s.WGPort != 51820 {
		t.Fatalf("server: %+v", s)
	}
	if n.Clients[0].Join == nil || n.Clients[0].Token != nil {
		t.Fatal("join must be kept as is (Apply expands it)")
	}
	office := n.Clients[1]
	if office.Token == nil || *office.Token != "EXAMPLE-office-token" || office.TokenFile != nil {
		t.Fatalf("token_file not resolved: %+v", office)
	}
	if office.Chain == nil || !reflect.DeepEqual(*office.Chain, []string{"hop-link", "hop-socks"}) {
		t.Fatalf("chain: %v", office.Chain)
	}
	if n.Nodes[0].Link == nil || *n.Nodes[1].Protocol != "socks" {
		t.Fatalf("nodes: %+v", n.Nodes)
	}
}

func TestParseUnknownField(t *testing.T) {
	src := "servers:\n  - name: s1\n    wg_prot: 51820\n"
	_, err := Parse([]byte(src), ".", noEnv)
	if err == nil {
		t.Fatal("expected an error")
	}
	if ctl.CodeOf(err) != ctl.CodeUsage || !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "wg_prot") {
		t.Fatalf("got %v (%s)", err, ctl.CodeOf(err))
	}
	if _, err := Parse([]byte("servers: [\n"), ".", noEnv); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("syntax error: %v", err)
	}
	if _, err := Parse([]byte("settings: {}\n---\nsettings: {}\n"), ".", noEnv); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("two documents: %v", err)
	}
}

func TestParseEmpty(t *testing.T) {
	n, err := Parse(nil, ".", noEnv)
	if err != nil || n == nil || len(n.Servers)+len(n.Clients)+len(n.Nodes) != 0 {
		t.Fatalf("%+v %v", n, err)
	}
}

func TestTokenFileRelative(t *testing.T) {
	dir := exampleDir(t)
	src := "clients:\n  - name: c\n    server: 203.0.113.1\n    token_file: secrets/office.token\n"
	n, err := Parse([]byte(src), dir, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if c := n.Clients[0]; *c.Token != "EXAMPLE-office-token" || c.TokenFile != nil || c.TokenEnv != nil {
		t.Fatalf("%+v", c)
	}
	// Load resolves relative to the file's directory.
	p := filepath.Join(dir, "net.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Load(p); err != nil || *n.Clients[0].Token != "EXAMPLE-office-token" {
		t.Fatalf("Load: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing.yaml")); ctl.CodeOf(err) != ctl.CodeNotFound {
		t.Fatalf("missing file: %v", err)
	}
	// Missing token file.
	if _, err := Parse([]byte(strings.Replace(src, "office.token", "nope.token", 1)), dir, noEnv); err == nil {
		t.Fatal("expected an error for a missing token file")
	}
}

func TestTokenEnv(t *testing.T) {
	src := "clients:\n  - name: c\n    server: 203.0.113.1\n    token_env: MY_TOKEN\n"
	env := func(k string) string {
		if k == "MY_TOKEN" {
			return " tok-from-env \n"
		}
		return ""
	}
	n, err := Parse([]byte(src), ".", env)
	if err != nil {
		t.Fatal(err)
	}
	if c := n.Clients[0]; *c.Token != "tok-from-env" || c.TokenEnv != nil {
		t.Fatalf("%+v", c)
	}
	if _, err := Parse([]byte(src), ".", noEnv); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("unset variable: %v", err)
	}
}

func TestTokenBothSet(t *testing.T) {
	for _, src := range []string{
		"clients:\n  - name: c\n    token_file: a\n    token_env: B\n",
		"clients:\n  - name: c\n    token: x\n    token_env: B\n",
	} {
		_, err := Parse([]byte(src), ".", func(string) string { return "v" })
		if ctl.CodeOf(err) != ctl.CodeUsage || !strings.Contains(err.Error(), "only one") {
			t.Fatalf("%q: got %v", src, err)
		}
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "network.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := Parse(b, exampleDir(t), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	pem := "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
	n.Servers[0].TLSCert = &pem
	out, err := Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "# ") || strings.Contains(string(out), "\t") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if !strings.Contains(string(out), "\n  - name: edge-server\n    interface: awg0\n") {
		t.Fatalf("expected 2-space indent:\n%s", out)
	}
	back, err := Parse(out, ".", noEnv)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !reflect.DeepEqual(n, back) {
		t.Fatalf("round trip differs:\n%s", out)
	}
	again, _ := Marshal(back)
	if string(again) != string(out) {
		t.Fatal("Marshal is not deterministic")
	}
}

func TestParseInbounds(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "network.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := Parse(b, exampleDir(t), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Inbounds) != 3 || n.Inbounds[1].Name != "cdn-ws" || *n.Inbounds[1].Network != "ws" ||
		*n.Inbounds[1].ConnectAddress != "cdn.example.com" || *n.Inbounds[2].Protocol != "shadowsocks" {
		t.Fatalf("inbounds: %+v", n.Inbounds)
	}
	// inline fields of library entries and server copies are flat in YAML
	src := `inbounds:
  - name: a
    protocol: vmess
    network: ws
servers:
  - name: s
    xray:
      inbound_copy:
        from: a
        protocol: vmess
        path: /p
`
	n, err = Parse([]byte(src), ".", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	c := n.Servers[0].Xray.InboundCopy
	if *n.Inbounds[0].Protocol != "vmess" || c == nil || *c.From != "a" || *c.Path != "/p" {
		t.Fatalf("parsed: %+v %+v", n.Inbounds, c)
	}
	out, err := Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "\n  - name: a\n    protocol: vmess\n    network: ws\n") ||
		!strings.Contains(string(out), "      inbound_copy:\n        from: a\n        protocol: vmess\n") {
		t.Fatalf("marshal:\n%s", out)
	}
	if _, err := Parse([]byte("inbounds:\n  - name: a\n    protocl: vmess\n"), ".", noEnv); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("unknown inbound field: %v", err)
	}
}

// TestRelativePathsFromFile: relative file paths in the file (settings paths,
// certificate and key files of server inbounds) are relative to the file,
// like token_file, not to whatever directory the file is applied from.
func TestRelativePathsFromFile(t *testing.T) {
	dir := t.TempDir()
	src := `settings:
  xray_path: bin/xray
  wg_quick_path: ""
  wg_path: /usr/bin/wg
inbounds:
  - name: tls
    protocol: trojan
    cert_file: certs/c.pem
    key_file: certs/k.pem
servers:
  - name: s
    xray:
      inbound_copy:
        cert_file: ./c2.pem
        key_file: /etc/k2.pem
`
	n, err := Parse([]byte(src), dir, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	want := func(got *string, w string) {
		t.Helper()
		if got == nil || *got != w {
			t.Errorf("got %v, want %q", got, w)
		}
	}
	want(n.Settings.XrayPath, filepath.Join(dir, "bin", "xray"))
	want(n.Settings.WGQuickPath, "")
	want(n.Settings.WGPath, "/usr/bin/wg")
	want(n.Inbounds[0].CertFile, filepath.Join(dir, "certs", "c.pem"))
	want(n.Inbounds[0].KeyFile, filepath.Join(dir, "certs", "k.pem"))
	want(n.Servers[0].Xray.InboundCopy.CertFile, filepath.Join(dir, "c2.pem"))
	want(n.Servers[0].Xray.InboundCopy.KeyFile, "/etc/k2.pem")
}
