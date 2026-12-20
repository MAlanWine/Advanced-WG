package cli

import (
	"strings"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ipc"
)

// insecureCommands: allowInsecure (removed by Xray) is refused with a clear
// message, pins are accepted, import warnings are shown, a legacy node is
// flagged, and no share link silently drops a setting.
func insecureCommands(t *testing.T, r *runner, legacy func()) {
	t.Helper()
	pin := strings.Repeat("AB:", 31) + "AB"
	res := r.want(2, "node", "add", "t1", "--protocol", "trojan", "--address", "t.example.com", "--port", "443", "--password", "p",
		"--security", "tls", "--allow-insecure")
	if !strings.Contains(res.err, "allowInsecure") || !strings.Contains(res.err, "--pin-cert-sha256") || !strings.Contains(res.err, "openssl") {
		t.Fatalf("--allow-insecure: %s", res.err)
	}
	r.want(0, "node", "add", "t1", "--protocol", "trojan", "--address", "t.example.com", "--port", "443", "--password", "p",
		"--security", "tls", "--pin-cert-sha256", pin)
	n := decode[nodeOut](t, r.want(0, "node", "show", "t1", "--json").out)
	if n.PinCertSHA256 != strings.Repeat("ab", 32) || n.AllowInsecure {
		t.Fatalf("pin stored as %+v", n)
	}
	if l := r.want(0, "node", "link", "t1").out; !strings.Contains(l, "pcs="+strings.Repeat("ab", 32)) {
		t.Fatalf("link: %s", l)
	}
	r.want(2, "node", "set", "t1", "--pin-cert-sha256", "nothex")

	// import: the flag is dropped with a per-node warning
	res = r.want(0, "node", "import", "--link", "trojan://p@i.example.com:443?security=tls&allowInsecure=1#imp")
	if !strings.Contains(res.err, `"imp"`) || !strings.Contains(res.err, "verification on") {
		t.Fatalf("import warning: %s", res.err)
	}
	io := decode[importOut](t, r.want(0, "node", "import", "--json", "--link", "trojan://p@i.example.com:443?security=tls&allowInsecure=1#imp2").out)
	if len(io.Warnings) != 1 || len(io.Added) != 1 || io.Added[0].AllowInsecure {
		t.Fatalf("import --json: %+v", io)
	}

	// a link that cannot carry the node's settings is refused
	r.want(0, "node", "add", "s1", "--protocol", "socks", "--address", "127.0.0.1", "--port", "1080", "--security", "tls")
	res = r.want(2, "node", "link", "s1")
	if res.out != "" || !strings.Contains(res.err, "advanced-wg export") {
		t.Fatalf("socks+tls link: %q %q", res.out, res.err)
	}

	// a node saved by an older version
	legacy()
	res = r.want(0, "node", "show", "old")
	if !strings.Contains(res.err, "allowInsecure") || !strings.Contains(res.err, "--allow-insecure=false") {
		t.Fatalf("node show of a legacy node: %s", res.err)
	}
	if res = r.want(0, "node", "list"); !strings.Contains(res.err, `"old"`) {
		t.Fatalf("node list of a legacy node: %s", res.err)
	}
	r.want(2, "node", "set", "old", "--name", "old2") // still refused until fixed
	r.want(0, "node", "set", "old", "--allow-insecure=false", "--pin-cert-sha256", pin)
	if n := decode[nodeOut](t, r.want(0, "node", "show", "old", "--json").out); n.AllowInsecure || n.PinCertSHA256 == "" {
		t.Fatalf("fixed legacy node: %+v", n)
	}
}

func legacyNode(d *config.Data) {
	d.Nodes = append(d.Nodes, &config.Node{ID: config.NewID(), Name: "old", Protocol: "trojan", Address: "o.example.com", Port: 443,
		Password: "p", Network: "tcp", Security: "tls", AllowInsecure: true})
}

func TestInsecureOffline(t *testing.T) {
	dir := t.TempDir()
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", dir}}
	insecureCommands(t, r, func() {
		st, err := config.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Update(func(d *config.Data) error { legacyNode(d); return nil }); err != nil {
			t.Fatal(err)
		}
	})
}

func TestInsecureThroughService(t *testing.T) {
	ep, eng := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	insecureCommands(t, r, func() {
		if err := eng.Store.Update(func(d *config.Data) error { legacyNode(d); return nil }); err != nil {
			t.Fatal(err)
		}
	})
}
