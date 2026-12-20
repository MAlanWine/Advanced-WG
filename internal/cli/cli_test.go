package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// syncBuffer is a goroutine-safe bytes.Buffer.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type result struct {
	code     int
	out, err string
}

type runner struct {
	t     *testing.T
	base  []string // prepended to every command line (e.g. --socket, --data)
	env   map[string]string
	stdin string
	ctx   context.Context
}

func (r *runner) run(args ...string) result {
	r.t.Helper()
	var out, errb syncBuffer
	env := Env{
		Stdin:   strings.NewReader(r.stdin),
		Stdout:  &out,
		Stderr:  &errb,
		Getenv:  func(k string) string { return r.env[k] },
		Context: r.ctx,
	}
	code := Run(append(append([]string{}, r.base...), args...), env)
	res := result{code: code, out: out.String(), err: errb.String()}
	r.t.Logf("$ advanced-wg %s\n-> exit %d\n%s%s", strings.Join(args, " "), code, res.out, res.err)
	return res
}

// want runs a command and checks its exit code.
func (r *runner) want(code int, args ...string) result {
	r.t.Helper()
	res := r.run(args...)
	if res.code != code {
		r.t.Fatalf("advanced-wg %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), res.code, code, res.out, res.err)
	}
	return res
}

func randHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// nowhere is an endpoint where no service listens.
func nowhere(t *testing.T) string {
	if runtime.GOOS == "windows" {
		return `\\.\pipe\advanced-wg-test-none-` + randHex()
	}
	return filepath.Join(t.TempDir(), "none.sock")
}

func TestExitCodeMapping(t *testing.T) {
	cases := map[ctl.Code]int{
		ctl.CodeGeneral: 1, ctl.CodeUsage: 2, ctl.CodeNotFound: 3, ctl.CodeAuth: 4,
		ctl.CodeNetwork: 5, ctl.CodeNotRunning: 6, ctl.CodePermission: 7, ctl.CodeConflict: 8,
	}
	for code, want := range cases {
		if got := ctl.ExitCode(ctl.New(code, "x")); got != want {
			t.Errorf("%s: exit %d, want %d", code, got, want)
		}
	}
	if ctl.ExitCode(nil) != 0 || ctl.ExitCode(errors.New("plain")) != 1 {
		t.Error("nil -> 0 and unclassified -> 1 expected")
	}
	// the help lists every exit code
	r := &runner{t: t, base: []string{"--data", t.TempDir()}} // never read the system data directory (its saved language)
	res := r.want(0, "--help")
	for _, s := range []string{"Exit codes", "6  service not running", "7  permission denied", "8  conflict"} {
		if !strings.Contains(res.out, s) {
			t.Errorf("help lacks %q", s)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	for _, args := range [][]string{
		{"bogus"},
		{"server"},
		{"server", "bogus"},
		{"server", "create"},
		{"server", "create", "--name", "s1", "--xray", "--no-xray"},
		{"server", "create", "--name", "s1", "--mtu", "abc"},
		{"server", "create", "--name", "s1", "--undefined-flag"},
		{"server", "create", "--name", "s1", "--xray-security", "tls"},
		{"server", "set", "s1"},
		{"server", "join-url", "s1"},
		{"server", "token", "s1", "--regenerate"},
		{"server", "remove-peer", "s1", "c1"},
		{"client", "create", "--name", "c1"},
		{"client", "create", "--name", "c1", "--join", "advwg://t@h:1", "--server", "x"},
		{"client", "create", "--name", "c1", "--join", "awg://t@h:1"},
		{"client", "create", "--name", "c1", "--server", "h"},
		{"client", "create", "--name", "c1", "--server", "h", "--token-file", filepath.Join(t.TempDir(), "missing")},
		{"client", "create", "--name", "c1", "--server", "h", "--token", "x", "--mode", "udp"},
		{"node", "import"},
		{"node", "import", "--link", "a", "--file", "b"},
		{"node", "add", "--name", "n"},
		{"node", "delete", "n1"},
		{"instance", "delete", "s1"},
		{"instance", "start"},
		{"instance", "start", "a", "b"},
		{"logs"},
		{"logs", "s1", "--lines", "-1"},
		{"settings", "set"},
		{"settings", "set", "--xray-log-level", "loud"},
		{"apply"},
		{"uninstall", "--purge"},
		{"install", "--os", "linux"},
		{"--lang", "fr", "version"},
		{"version", "extra"},
	} {
		res := r.run(args...)
		if res.code != ctl.ExitUsage {
			t.Errorf("%v: exit %d, want 2 (stderr %q)", args, res.code, res.err)
		}
		if !strings.Contains(res.err, "error: ") {
			t.Errorf("%v: stderr %q lacks the error prefix", args, res.err)
		}
	}
	// flags after positional arguments, both -x and --x forms
	r.want(2, "server", "set", "s1", "-xray", "--no-xray")
}

func TestHelpAndVersion(t *testing.T) {
	r := &runner{t: t, base: []string{"--data", t.TempDir()}} // never read the system data directory (its saved language)
	for _, args := range [][]string{{"help"}, {"-h"}, {"server", "--help"}, {"server", "create", "--help"},
		{"client", "-h"}, {"node", "help"}, {"instance", "--help"}, {"logs", "--help"}, {"help", "apply"},
		{"service", "--help"}, {"install", "-h"}} {
		res := r.want(0, args...)
		if !strings.Contains(res.out, "Exit codes") {
			t.Errorf("%v: help without exit codes", args)
		}
	}
	res := r.want(0, "version")
	if !strings.HasPrefix(res.out, "advanced-wg ") {
		t.Errorf("version: %q", res.out)
	}
	r.want(0, "--version")
	// Chinese
	res = r.want(0, "--lang", "zh", "help")
	if !strings.Contains(res.out, "退出码") {
		t.Error("Chinese help expected")
	}
	res = r.want(2, "--lang", "zh", "bogus")
	if !strings.Contains(res.err, "错误: ") {
		t.Errorf("Chinese error prefix expected: %q", res.err)
	}
	r.env = map[string]string{"ADVANCED_WG_LANG": "zh"}
	res = r.want(0, "help")
	if !strings.Contains(res.out, "退出码") {
		t.Error("ADVANCED_WG_LANG=zh should select Chinese")
	}
	i18n.SetLang(i18n.EN)
}

func TestDaemonAlias(t *testing.T) {
	r := &runner{t: t, base: []string{"--data", t.TempDir()}} // never read the system data directory (its saved language)
	res := r.want(2, "daemon", "--no-such-flag")
	if !strings.Contains(res.err, "deprecated") {
		t.Errorf("daemon should warn: %q", res.err)
	}
}

func TestOffline(t *testing.T) {
	data := t.TempDir()
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", data}}
	res := r.want(0, "server", "create", "--name", "s1", "--no-xray", "--json")
	if !strings.Contains(res.out, `"created": true`) {
		t.Errorf("create output: %s", res.out)
	}
	if !config.HasState(data) {
		t.Fatal("state.json was not written")
	}
	b, _ := os.ReadFile(filepath.Join(data, "state.json"))
	if !strings.Contains(string(b), `"s1"`) {
		t.Fatal("s1 not in state.json")
	}
	r.want(0, "server", "show", "s1")
	r.want(0, "server", "set", "s1", "--mtu", "1400")
	r.want(0, "instance", "list")
	r.want(0, "instance", "enable", "s1")
	r.want(8, "server", "create", "s1", "--no-xray")
	r.want(0, "server", "create", "s1", "--no-xray", "--if-not-exists")

	res = r.want(6, "instance", "start", "s1")
	if !strings.Contains(res.err, "service start") {
		t.Errorf("not-running hint expected: %q", res.err)
	}
	r.want(6, "instance", "status", "s1")
	r.want(6, "logs", "s1")
	r.want(6, "server", "peers", "s1")
	r.want(3, "server", "show", "nope")
	r.want(2, "apply", "-f", filepath.Join(t.TempDir(), "missing.yaml"))

	// --xray-security none warns but succeeds
	res = r.want(0, "server", "create", "--name", "s2", "--xray", "--xray-security", "none", "--api-port", "7601", "--wg-port", "51821", "--xray-port", "8443")
	if !strings.Contains(res.err, "warning: ") {
		t.Errorf("plain VLESS warning expected: %q", res.err)
	}

	// a query against a data directory that does not exist must not create it
	missing := filepath.Join(t.TempDir(), "missing")
	r2 := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", missing}}
	r2.want(0, "instance", "list", "--json")
	r2.want(3, "server", "show", "s1")
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Error("a read-only command created the data directory")
	}
}

// freePort returns a free TCP port on 127.0.0.1.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
