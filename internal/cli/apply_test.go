package cli

import (
	"os"
	"path/filepath"
	"testing"

	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
)

const testNetwork = `settings:
  xray_log_level: warning
nodes:
  - name: relay-a
    protocol: socks
    address: 127.0.0.1
    port: 1080
servers:
  - name: s1
    api_port: 17610
    wg_port: 51920
    subnet: 10.77.0.0/24
    xray:
      enabled: false
clients:
  - name: c1
    server: 127.0.0.1
    api_port: 17610
    token_env: TEST_TOKEN
    mode: xray
    local_port: 51931
    chain: [relay-a]
`

type applyResultT struct {
	DryRun  bool         `json:"dry_run"`
	Changes []ctl.Change `json:"changes"`
}

type showOut struct {
	Server struct {
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
		Token       string `json:"token"`
	} `json:"server"`
}

// TestApplyExportThroughService drives apply/export end to end through the
// command line and the control API, then migrates the exported network
// (with secrets) into an empty offline data directory.
func TestApplyExportThroughService(t *testing.T) {
	ep, _ := startService(t, ipc.CurrentUserSDDL())
	dir := t.TempDir()
	file := filepath.Join(dir, "network.yaml")
	if err := os.WriteFile(file, []byte(testNetwork), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &runner{t: t, base: []string{"--socket", ep}, env: map[string]string{"TEST_TOKEN": "tok-123"}}

	// dry run changes nothing
	dry := decode[applyResultT](t, r.want(0, "apply", "-f", file, "--dry-run", "--json").out)
	if !dry.DryRun || len(dry.Changes) != 3 { // node, server, client (settings already match)
		t.Fatalf("dry run: %+v", dry)
	}
	r.want(3, "server", "show", "s1")

	// the real apply makes the same three changes
	first := decode[applyResultT](t, r.want(0, "apply", "-f", file, "--json").out)
	if len(first.Changes) != 3 {
		t.Fatalf("first apply: %+v", first.Changes)
	}
	// repeat: no changes (also through stdin)
	if again := decode[applyResultT](t, r.want(0, "apply", "-f", file, "--json").out); len(again.Changes) != 0 {
		t.Fatalf("second apply changed: %+v", again.Changes)
	}
	r.stdin = testNetwork
	if again := decode[applyResultT](t, r.want(0, "apply", "-f", "-", "--json").out); len(again.Changes) != 0 {
		t.Fatalf("stdin apply changed: %+v", again.Changes)
	}
	r.stdin = ""

	// export -> apply: round trip without changes
	exp := filepath.Join(dir, "export.yaml")
	r.want(0, "export", "-o", exp)
	if rt := decode[applyResultT](t, r.want(0, "apply", "-f", exp, "--prune", "--json").out); len(rt.Changes) != 0 {
		t.Fatalf("export round trip changed: %+v", rt.Changes)
	}

	// export with secrets -> apply into an empty offline data dir: same identity
	sec := filepath.Join(dir, "secrets.yaml")
	r.want(0, "export", "--include-secrets", "-o", sec)
	orig := decode[showOut](t, r.want(0, "server", "show", "s1", "--json").out)
	off := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	off.want(0, "apply", "-f", sec)
	moved := decode[showOut](t, off.want(0, "server", "show", "s1", "--json").out)
	if moved.Server != orig.Server || orig.Server.PublicKey == "" {
		t.Fatalf("migrated server identity differs:\n%+v\n%+v", orig.Server, moved.Server)
	}
	if again := decode[applyResultT](t, off.want(0, "apply", "-f", sec, "--json").out); len(again.Changes) != 0 {
		t.Fatalf("re-apply after migration changed: %+v", again.Changes)
	}
}
