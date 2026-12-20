package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
	"advancedwg/internal/xray"
)

// serveCtl exposes c over a real IPC endpoint and returns the client side,
// so a test goes through the same JSON encoding as the TUI and CLI do against
// a running service.
func serveCtl(t *testing.T, c ctl.Controller) ctl.Controller {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	ep := `\\.\pipe\advanced-wg-test-` + hex.EncodeToString(b)
	if runtime.GOOS != "windows" {
		dir, err := os.MkdirTemp("", "awgc")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		ep = filepath.Join(dir, "c.sock")
	}
	l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: ipc.CurrentUserSDDL()})
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(c)
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := ipc.Connect(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	return cl
}

// storedChain reads the client's chain from a fresh store on the same
// directory, so it checks what was persisted, not what is in memory.
func storedChain(t *testing.T, dir, id string) []string {
	t.Helper()
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	in, ok := st.Instance(id)
	if !ok {
		t.Fatalf("instance %s not found on disk", id)
	}
	return in.Client.Chain
}

// Clearing a relay chain must work however the "empty" list is spelled: an
// empty slice (CLI --chain ""), or a nil slice behind a non-nil pointer
// (the TUI multi-select with nothing picked), in-process and over IPC.
func TestClearChain(t *testing.T) {
	var nilSlice []string
	cases := []struct {
		name  string
		chain *[]string
	}{
		{"empty slice", &[]string{}},
		{"nil slice", &nilSlice},
		{"blank names", &[]string{"", " "}},
	}
	for _, viaIPC := range []bool{false, true} {
		for _, tc := range cases {
			name := tc.name + "/embedded"
			if viaIPC {
				name = tc.name + "/ipc"
			}
			t.Run(name, func(t *testing.T) {
				env := newFakeEnv(t)
				env.addNodes("n1", "n2")
				in := env.addClient(config.ModeXray, nil)
				var c ctl.Controller = env.e
				if viaIPC {
					c = serveCtl(t, env.e)
				}
				ctx := context.Background()
				if _, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1", "n2"}}); err != nil {
					t.Fatal(err)
				}
				if got := storedChain(t, env.st.Dir(), in.ID); len(got) != 2 {
					t.Fatalf("chain not set: %v", got)
				}
				v, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: tc.chain})
				if err != nil {
					t.Fatal(err)
				}
				if n := len(v.Instance.Client.Chain); n != 0 {
					t.Fatalf("returned view still has a chain of %d", n)
				}
				if got := storedChain(t, env.st.Dir(), in.ID); len(got) != 0 {
					t.Fatalf("chain still stored after clearing: %v", got)
				}
			})
		}
	}
}

// Not giving a chain at all (nil pointer) leaves it alone.
func TestChainUntouchedWhenOmitted(t *testing.T) {
	env := newFakeEnv(t)
	env.addNodes("n1")
	in := env.addClient(config.ModeXray, nil)
	c := serveCtl(t, env.e)
	ctx := context.Background()
	if _, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Name: strp("renamed")}); err != nil {
		t.Fatal(err)
	}
	if got := storedChain(t, env.st.Dir(), in.ID); len(got) != 1 {
		t.Fatalf("an update without a chain changed it: %v", got)
	}
}

// The wire format keeps "empty chain" distinct from "no chain given".
func TestClientOptionsChainJSON(t *testing.T) {
	var nilSlice []string
	for _, tc := range []struct {
		chain *[]string
		want  string // "" = must be omitted
	}{
		{nil, ""},
		{&[]string{}, `"chain":[]`},
		{&nilSlice, `"chain":[]`},
		{&[]string{"a"}, `"chain":["a"]`},
	} {
		b, err := json.Marshal(ctl.ClientOptions{Chain: tc.chain})
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if tc.want == "" {
			if strings.Contains(s, "chain") {
				t.Fatalf("absent chain was encoded: %s", s)
			}
			continue
		}
		if !strings.Contains(s, tc.want) {
			t.Fatalf("%v encoded as %s, want %s", tc.chain, s, tc.want)
		}
		var back ctl.ClientOptions
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if back.Chain == nil || len(*back.Chain) != len(*tc.chain) {
			t.Fatalf("round trip of %s lost the chain: %v", s, back.Chain)
		}
	}
}

// Deleting a node removes it from every chain that uses it, on disk too,
// and a client left with an empty chain persists as empty.
func TestDeleteNodeRemovesFromChain(t *testing.T) {
	for _, viaIPC := range []bool{false, true} {
		env := newFakeEnv(t)
		ids := env.addNodes("n1", "n2")
		a := env.addClient(config.ModeXray, []string{ids[0], ids[1]})
		var c ctl.Controller = env.e
		if viaIPC {
			c = serveCtl(t, env.e)
		}
		ctx := context.Background()
		if err := c.DeleteNode(ctx, "n1"); err != nil {
			t.Fatal(err)
		}
		if got := storedChain(t, env.st.Dir(), a.ID); len(got) != 1 || got[0] != ids[1] {
			t.Fatalf("ipc=%v: chain after deleting n1: %v", viaIPC, got)
		}
		if err := c.DeleteNode(ctx, "n2"); err != nil {
			t.Fatal(err)
		}
		if got := storedChain(t, env.st.Dir(), a.ID); len(got) != 0 {
			t.Fatalf("ipc=%v: chain after deleting n2: %v", viaIPC, got)
		}
		if ns := env.st.Nodes(); len(ns) != 0 {
			t.Fatalf("ipc=%v: nodes left: %d", viaIPC, len(ns))
		}
	}
}

// A running client whose chain is cleared (as the TUI sends it, over IPC) is
// hot-updated to dial the server directly: no chain outbounds remain and the
// server outbound has no dialer proxy.
func TestClearChainHotUpdatesRunningXray(t *testing.T) {
	env := newFakeEnv(t)
	env.addNodes("n1", "n2")
	in := env.addClient(config.ModeXray, nil)
	c := serveCtl(t, env.e)
	ctx := context.Background()
	if _, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &[]string{"n1", "n2"}}); err != nil {
		t.Fatal(err)
	}
	env.start(in.ID)
	env.waitSynced(in.ID)

	var cleared []string // what the TUI form produces with nothing picked
	if _, err := c.UpdateClient(ctx, in.ID, ctl.ClientOptions{Chain: &cleared}); err != nil {
		t.Fatal(err)
	}
	st := env.waitSynced(in.ID)
	if st.ApplyMethod != ctl.ApplyHot {
		t.Fatalf("clearing the chain was applied by %q, want a hot update\n%s", st.ApplyMethod, env.logs(in.ID))
	}
	act, err := env.fx.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var server *xray.Item
	for i, it := range act.Outbounds {
		if strings.HasPrefix(xray.Logical(it.Tag), "chain-") {
			t.Fatalf("chain outbound %s still in the running xray", it.Tag)
		}
		if xray.Logical(it.Tag) == "to-server" {
			server = &act.Outbounds[i]
		}
	}
	if server == nil {
		t.Fatalf("no server outbound in the running xray: %+v", act.Outbounds)
	}
	if len(server.Deps) != 0 {
		t.Fatalf("the server outbound still dials through %v", server.Deps)
	}
	b, err := os.ReadFile(env.e.xrayConfPath(in.ID, ""))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "dialerProxy") {
		t.Fatalf("the xray config file still has a dialer proxy:\n%s", b)
	}
}
