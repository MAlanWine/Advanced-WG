package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
	"advancedwg/internal/wg"
)

// testEndpoint is a fresh control endpoint for a test service.
func testEndpoint(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return `\\.\pipe\advanced-wg-test-` + randHex()
	}
	// keep the path short: Unix socket paths are limited to ~104 bytes
	dir, err := os.MkdirTemp("", "awg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}

// startService runs an in-process service (fake WireGuard) on a fresh
// endpoint. Every caller counts as privileged, so the tests behave the same
// with and without administrator rights.
func startService(t *testing.T, sddl string) (string, *core.Engine) {
	t.Helper()
	return startServiceAs(t, sddl, func(*http.Request) error { return nil })
}

// startServiceAs is startService with a caller check (nil = the real one).
func startServiceAs(t *testing.T, sddl string, check func(*http.Request) error) (string, *core.Engine) {
	t.Helper()
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := core.NewFakeWG()
	eng, err := core.New(st, core.Options{Mode: ctl.ModeService, WG: fake.Factory(), Debounce: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ep := testEndpoint(t)
	l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: sddl})
	if err != nil {
		eng.Close()
		t.Fatal(err)
	}
	srv := ipc.NewServer(eng)
	srv.SetPrivilegedCheck(check)
	go srv.Serve(l)
	t.Cleanup(func() {
		srv.Close()
		eng.Close()
	})
	return ep, eng
}

func decode[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, s)
	}
	return v
}

func TestIPCIntegration(t *testing.T) {
	ep, _ := startService(t, ipc.CurrentUserSDDL())
	// --data points at an unrelated directory: everything must go through the service
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}

	if bin := os.Getenv("XRAY_BIN"); bin != "" {
		r.want(0, "settings", "set", "--xray-path", bin)
	}
	apiPort, wgPort := freePort(t), freePort(t)
	create := []string{"server", "create", "--name", "s1", "--api-port", strconv.Itoa(apiPort),
		"--wg-port", strconv.Itoa(wgPort), "--subnet", "10.66.0.0/24", "--json"}
	if os.Getenv("XRAY_BIN") != "" {
		create = append(create, "--xray", "--xray-port", strconv.Itoa(freePort(t)))
	} else {
		create = append(create, "--no-xray")
	}
	res := r.want(0, create...)
	mo := decode[mutationOut](t, res.out)
	if mo.Created == nil || !*mo.Created || mo.Instance == nil || mo.Instance.Server == nil {
		t.Fatalf("create output: %s", res.out)
	}
	if strings.Contains(res.out, "private_key") || strings.Contains(res.out, "tls_key") {
		t.Fatal("secrets in the output")
	}
	r.want(8, "server", "create", "--name", "s1", "--no-xray")
	res = r.want(0, "server", "create", "--name", "s1", "--no-xray", "--if-not-exists", "--json")
	if mo := decode[mutationOut](t, res.out); mo.Created == nil || *mo.Created {
		t.Fatalf("--if-not-exists: %s", res.out)
	}

	res = r.want(0, "server", "show", "s1", "--json")
	so := decode[instanceOut](t, res.out)
	if so.Server.Token == "" || len(so.Server.Fingerprint) != 64 || so.Server.APIPort != apiPort ||
		len(so.Server.FirewallPorts) < 2 || !strings.HasPrefix(so.Server.JoinURLTemplate, "advwg://") {
		t.Fatalf("server show: %s", res.out)
	}
	res = r.want(0, "server", "show", "s1")
	if !strings.Contains(res.out, strconv.Itoa(apiPort)+"/tcp") {
		t.Errorf("text show lacks the firewall ports: %s", res.out)
	}

	r.want(0, "instance", "start", "s1")
	res = r.want(0, "instance", "status", "s1", "--json")
	st := decode[instanceOut](t, res.out)
	if !st.Status.Running || !st.Status.InSync {
		t.Fatalf("status: %s", res.out)
	}

	res = r.want(0, "server", "join-url", "s1", "--host", "127.0.0.1")
	join := strings.TrimSpace(res.out)
	if j, err := ctl.ParseJoin(join); err != nil || j.Port != apiPort || j.Token != so.Server.Token {
		t.Fatalf("join URL %q: %v", join, err)
	}

	res = r.want(0, "client", "create", "--name", "c1", "--join", join, "--fetch", "--json")
	co := decode[mutationOut](t, res.out)
	if co.Fetch == nil || co.Fetch.Address != "10.66.0.2/24" {
		t.Fatalf("client create --fetch: %s", res.out)
	}
	res = r.want(0, "client", "show", "c1", "--json")
	cs := decode[instanceOut](t, res.out)
	if cs.Client == nil || cs.Client.Address != "10.66.0.2/24" || !cs.Client.HasToken {
		t.Fatalf("client show: %s", res.out)
	}
	if strings.Contains(res.out, so.Server.Token) || strings.Contains(res.out, "private_key") {
		t.Fatal("client show leaks secrets")
	}

	res = r.want(0, "server", "peers", "s1", "--json")
	po := decode[peersOut](t, res.out)
	if len(po.Peers) != 1 || po.Peers[0].IP != "10.66.0.2" {
		t.Fatalf("peers: %s", res.out)
	}

	// a change to the running server is applied before the command returns
	res = r.want(0, "server", "set", "s1", "--mtu", "1400", "--json")
	ms := decode[mutationOut](t, res.out)
	if ms.Apply == nil || !ms.Apply.Waited || !ms.Apply.InSync || ms.Apply.ApplyMethod == "" {
		t.Fatalf("server set apply: %s", res.out)
	}
	r.want(0, "server", "set", "s1", "--mtu", "1420", "--no-wait")
	for deadline := time.Now().Add(60 * time.Second); ; {
		res = r.want(0, "instance", "status", "s1", "--json")
		if st := decode[instanceOut](t, res.out); st.Status.InSync && st.Status.AppliedGeneration == st.Status.DesiredGeneration {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("s1 never applied the --no-wait change")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// nodes
	ss := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@192.0.2.1:8388#ss1"
	res = r.want(0, "node", "import", "--link", "trojan://secretpw@example.com:443?security=tls&sni=example.com#t1\n"+ss, "--json")
	imp := decode[importOut](t, res.out)
	if len(imp.Added) != 2 {
		t.Fatalf("import: %s", res.out)
	}
	res = r.want(0, "node", "list", "--json")
	nodes := decode[[]nodeOut](t, res.out)
	if len(nodes) != 2 || strings.Contains(res.out, "secretpw") {
		t.Fatalf("node list: %s", res.out)
	}
	res = r.want(0, "node", "link", "t1")
	if !strings.HasPrefix(res.out, "trojan://") {
		t.Errorf("node link: %s", res.out)
	}
	r.want(0, "node", "set", "t1", "--sni", "example.org")
	r.want(0, "node", "add", "--name", "n3", "--protocol", "socks", "--address", "192.0.2.2", "--port", "1080")
	r.want(2, "node", "delete", "t1")
	r.want(0, "node", "delete", "t1", "--yes")
	r.want(3, "node", "show", "t1")

	// logs
	res = r.want(0, "logs", "s1", "--lines", "5")
	if strings.TrimSpace(res.out) == "" {
		t.Fatal("no log lines")
	}
	followLogs(t, ep)

	// error paths
	r.want(3, "server", "show", "nope")
	r.want(3, "instance", "start", "nope")
	tokFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokFile, []byte("wrong-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.want(4, "client", "create", "--name", "c2", "--server", "127.0.0.1", "--api-port", strconv.Itoa(apiPort),
		"--token-file", tokFile, "--fetch")
	closed := freePort(t)
	r.env = map[string]string{"ADVANCED_WG_TOKEN": "some-token"}
	r.want(5, "client", "create", "--name", "c3", "--server", "127.0.0.1", "--api-port", strconv.Itoa(closed), "--fetch")
	r.env = nil
	r.stdin = "token-from-stdin\n"
	r.want(0, "client", "set", "c3", "--token-file", "-")
	r.stdin = ""

	res = r.want(0, "instance", "list", "--json")
	if len(decode[[]instanceOut](t, res.out)) != 4 {
		t.Fatalf("instance list: %s", res.out)
	}
	r.want(2, "instance", "delete", "s1")
	r.want(0, "instance", "delete", "s1", "--yes")
	r.want(3, "instance", "status", "s1")
	res = r.want(0, "service", "status", "--json")
	if !strings.Contains(res.out, `"access": "ok"`) {
		t.Errorf("service status: %s", res.out)
	}
}

// followLogs runs `logs -f` until it printed something, then cancels it.
func followLogs(t *testing.T, ep string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run([]string{"--socket", ep, "logs", "-f", "s1", "--lines", "3"},
			Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }, Context: ctx})
	}()
	deadline := time.After(10 * time.Second)
	for strings.TrimSpace(out.String()) == "" {
		select {
		case code := <-done:
			t.Fatalf("logs -f exited early with %d: %s", code, errb.String())
		case <-deadline:
			t.Fatal("logs -f printed nothing")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("logs -f: exit %d: %s", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("logs -f did not stop after cancel")
	}
}

func TestPermissionDenied(t *testing.T) {
	if wg.IsAdmin() {
		t.Skip("running elevated: access cannot be denied")
	}
	var ep string
	if runtime.GOOS == "windows" {
		// The pipe of the real service: SYSTEM and Administrators only. This
		// non-elevated process cannot open it. (It could not serve on it
		// either: go-winio opens every further pipe instance with read/write
		// access, which this DACL denies to us, so only the listener is made.)
		ep = testEndpoint(t)
		l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: ipc.DefaultSDDL})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
	} else {
		ep, _ = startService(t, "")
		if err := os.Chmod(ep, 0); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	r := &runner{t: t, base: []string{"--socket", ep, "--data", data}}
	for _, args := range [][]string{
		{"instance", "list"},
		{"server", "create", "--name", "s1", "--no-xray"},
		{"instance", "start", "s1"},
		{"logs", "s1"},
	} {
		res := r.run(args...)
		if res.code != ctl.ExitPermission {
			t.Errorf("%v: exit %d, want 7 (%s)", args, res.code, res.err)
		}
	}
	// never falls back to editing state.json behind the service's back
	if config.HasState(data) {
		t.Error("state.json written despite the permission error")
	}
}
