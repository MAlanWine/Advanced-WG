package core

import (
	"context"
	"strings"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
)

const testPin = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func tlsNode(name string) *config.Node {
	return &config.Node{Name: name, Protocol: "trojan", Address: "t.example.com", Port: 443, Password: "p", Network: "tcp", Security: "tls"}
}

// TestAllowInsecureRefusedEverywhere: no path stores allowInsecure any more
// (Xray removed it); the pin is the replacement, and links asking for it are
// imported with verification on and a warning.
func TestAllowInsecureRefusedEverywhere(t *testing.T) {
	ctx := context.Background()
	e, _ := newApplyEngine(t)

	n := tlsNode("t1")
	n.AllowInsecure = true
	if _, err := e.SaveNode(ctx, n); ctl.CodeOf(err) != ctl.CodeUsage || !strings.Contains(err.Error(), "--pin-cert-sha256") {
		t.Fatalf("SaveNode with allowInsecure: %v", err)
	}
	n = tlsNode("t1")
	n.PinCertSHA256 = strings.ToUpper(testPin[:2]) + ":" + testPin[2:] // normalized when saved
	saved, err := e.SaveNode(ctx, n)
	if err != nil || saved.PinCertSHA256 != testPin {
		t.Fatalf("SaveNode with a pin: %v %+v", err, saved)
	}
	n.PinCertSHA256 = "xyz"
	if _, err := e.SaveNode(ctx, n); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Fatalf("invalid pin: %v", err)
	}

	// share links: imported without the flag, with a per-node warning
	res, err := e.ImportNodes(ctx, "trojan://p@a.example.com:443?security=tls&allowInsecure=1#ins\ntrojan://p@b.example.com:443#ok")
	if err != nil || len(res.Added) != 2 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `"ins"`) {
		t.Fatalf("import: %v %+v", err, res)
	}
	for _, nd := range e.Store.Nodes() {
		if nd.AllowInsecure {
			t.Fatalf("node %s stored with allowInsecure", nd.Name)
		}
	}

	// network.yaml: allow_insecure: true is refused, a link with it warns
	_, err = e.Apply(ctx, &ctl.Network{Nodes: []ctl.NetNode{{Name: "y1", Protocol: ctl.Ptr("trojan"), Address: ctl.Ptr("y.example.com"),
		Port: ctl.Ptr(443), Password: ctl.Ptr("p"), Security: ctl.Ptr("tls"), AllowInsecure: ctl.Ptr(true)}}}, ctl.ApplyOptions{})
	if ctl.CodeOf(err) != ctl.CodeUsage || !strings.Contains(err.Error(), "allowInsecure") {
		t.Fatalf("apply allow_insecure: true: %v", err)
	}
	ar, err := e.Apply(ctx, &ctl.Network{Nodes: []ctl.NetNode{{Name: "y2",
		Link: ctl.Ptr("trojan://p@y.example.com:443?security=tls&allowInsecure=true&pcs=" + testPin)}}}, ctl.ApplyOptions{})
	if err != nil || len(ar.Warnings) != 1 || !strings.Contains(ar.Warnings[0], `"y2"`) {
		t.Fatalf("apply link with allowInsecure: %v %+v", err, ar)
	}
	if y2, _ := e.Node(ctx, "y2"); y2.AllowInsecure || y2.PinCertSHA256 != testPin {
		t.Fatalf("y2: %+v", y2)
	}
}

// TestLegacyAllowInsecureNode: a node saved by an older version keeps
// loading, is never exported with the flag, is reported, can be fixed, and a
// client whose chain uses it fails to start with the explanation.
func TestLegacyAllowInsecureNode(t *testing.T) {
	env := newFakeEnv(t)
	ctx := context.Background()
	legacy := tlsNode("legacy")
	legacy.ID, legacy.AllowInsecure = config.NewID(), true
	if err := env.st.Update(func(d *config.Data) error { d.Nodes = append(d.Nodes, legacy); return nil }); err != nil {
		t.Fatal(err)
	}
	if got := LegacyInsecureNotice(env.st.Snapshot()); !strings.Contains(got, "legacy") {
		t.Fatalf("notice: %q", got)
	}
	in := env.addClient(config.ModeXray, []string{legacy.ID})
	err := env.e.Start(ctx, in.ID)
	if err == nil || !strings.Contains(err.Error(), "allowInsecure") || !strings.Contains(err.Error(), "--pin-cert-sha256") {
		t.Fatalf("start with a legacy node in the chain: %v", err)
	}
	n, err := env.e.Export(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, nd := range n.Nodes {
		if nd.AllowInsecure != nil {
			t.Fatalf("export wrote allow_insecure for %s", nd.Name)
		}
	}
	// fixed the way the message says: allow_insecure false and a pin
	res, err := env.e.Apply(ctx, &ctl.Network{Nodes: []ctl.NetNode{{Name: "legacy", AllowInsecure: ctl.Ptr(false),
		PinCertSHA256: ctl.Ptr(testPin)}}}, ctl.ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expectChanges(t, res.Changes, "update node legacy [pin_cert_sha256,allow_insecure]")
	if LegacyInsecureNotice(env.st.Snapshot()) != "" {
		t.Fatal("still reported after the fix")
	}
	env.start(in.ID)
}
