package cli

import (
	"os"
	"path/filepath"
	"testing"

	"advancedwg/internal/ipc"
)

// chainOf returns the names of a client's relay chain from `client show --json`.
func chainOf(t *testing.T, r *runner, name string) []string {
	t.Helper()
	v := decode[instanceOut](t, r.want(0, "client", "show", name, "--json").out)
	if v.Client == nil {
		t.Fatalf("client show %s: no client section", name)
	}
	var names []string
	for _, h := range v.Client.Chain {
		names = append(names, h.Name)
	}
	return names
}

// clearChainCommands: --chain "" clears the chain, an update without --chain
// keeps it, deleting a node removes it from the chain, and `chain: []` in a
// network file clears it.
func clearChainCommands(t *testing.T, r *runner) {
	t.Helper()
	r.want(0, "node", "add", "n1", "--protocol", "socks", "--address", "127.0.0.1", "--port", "21080")
	r.want(0, "node", "add", "n2", "--protocol", "socks", "--address", "127.0.0.1", "--port", "21081")
	r.want(0, "client", "create", "c1", "--server", "127.0.0.1", "--token-file", "-", "--mode", "xray", "--chain", "n1,n2")
	if got := chainOf(t, r, "c1"); len(got) != 2 || got[0] != "n1" || got[1] != "n2" {
		t.Fatalf("chain after create: %v", got)
	}

	r.want(0, "client", "set", "c1", "--chain", "")
	if got := chainOf(t, r, "c1"); len(got) != 0 {
		t.Fatalf(`chain after --chain "": %v`, got)
	}

	r.want(0, "client", "set", "c1", "--chain", "n2,n1")
	r.want(0, "client", "set", "c1", "--local-port", "51830")
	if got := chainOf(t, r, "c1"); len(got) != 2 {
		t.Fatalf("an update without --chain changed the chain: %v", got)
	}

	r.want(0, "node", "delete", "n1", "--yes")
	if got := chainOf(t, r, "c1"); len(got) != 1 || got[0] != "n2" {
		t.Fatalf("chain after deleting n1: %v", got)
	}

	file := filepath.Join(t.TempDir(), "net.yaml")
	write := func(chain string) {
		t.Helper()
		y := "clients:\n  - name: c1\n    server: 127.0.0.1\n    token: tok\n    mode: xray\n    chain: " + chain + "\n"
		if err := os.WriteFile(file, []byte(y), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[n2]")
	r.want(0, "apply", "-f", file)
	write("[]")
	r.want(0, "apply", "-f", file)
	if got := chainOf(t, r, "c1"); len(got) != 0 {
		t.Fatalf("chain after applying chain: []: %v", got)
	}
}

func TestClearChainOffline(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}, stdin: "tok"}
	clearChainCommands(t, r)
}

func TestClearChainThroughService(t *testing.T) {
	ep, _ := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}, stdin: "tok"}
	clearChainCommands(t, r)
}
