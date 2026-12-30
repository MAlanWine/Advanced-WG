package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
)

// `client fetch` applies significant changes only with a confirmation.
func TestClientFetchReview(t *testing.T) {
	ep, eng := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	r.want(0, "server", "create", "--name", "s1", "--no-xray", "--api-port", itoa(freePort(t)), "--wg-port", itoa(freePort(t)))
	r.want(0, "instance", "start", "s1")
	join := strings.TrimSpace(r.want(0, "server", "join-url", "s1", "--host", "127.0.0.1").out)
	r.want(0, "client", "create", "--name", "c1", "--iface", "awg7", "--join", join, "--fetch")
	r.want(0, "client", "fetch", "c1") // nothing changed: no question

	port := func() int {
		for _, in := range eng.Store.Instances() {
			if in.Client != nil {
				return in.Client.Received.WGPort
			}
		}
		return 0
	}
	change := func() int {
		p := freePort(t)
		r.want(0, "server", "set", "s1", "--wg-port", itoa(p))
		return p
	}
	old, p := port(), change()

	// a script: refused, with the reason
	res := r.want(8, "client", "fetch", "c1", "--json")
	mo := decode[mutationOut](t, res.out)
	if mo.Fetch == nil || !mo.Fetch.Pending || len(mo.Fetch.Changes) != 1 || mo.Fetch.Changes[0].Field != "wg_port" ||
		mo.Fetch.Changes[0].New != itoa(p) {
		t.Fatalf("pending JSON: %s", res.out)
	}
	res = r.want(8, "client", "fetch", "c1")
	if !strings.Contains(res.err, "+ "+itoa(p)) || !strings.Contains(res.err, "--yes") {
		t.Fatalf("text: %s", res.err)
	}

	// a terminal: v shows the diff, n and end of input keep the old config
	defer func(f func(*app) bool) { interactive = f }(interactive)
	interactive = func(*app) bool { return true }
	for _, in := range []string{"v\nn\n", "\n", ""} {
		r.stdin = in
		res = r.want(8, "client", "fetch", "c1")
		if strings.Contains(res.out, "+ "+itoa(p)) != strings.HasPrefix(in, "v") {
			t.Fatalf("stdin %q: %s", in, res.out)
		}
	}
	if port() != old {
		t.Fatal("applied without a confirmation")
	}
	r.stdin = "v\ny\n"
	r.want(0, "client", "fetch", "c1")
	if port() != p {
		t.Fatalf("port %d, want %d", port(), p)
	}
	r.stdin = ""
	p = change()
	r.want(0, "client", "fetch", "c1", "--yes", "--json")
	if port() != p {
		t.Fatalf("--yes: port %d, want %d", port(), p)
	}
}

// Someone who may connect but is not privileged (install --group) cannot
// choose the programs the service runs.
func TestToolPathsNeedPrivileges(t *testing.T) {
	deny := func(*http.Request) error { return ctl.New(ctl.CodePermission, "needs root") }
	ep, eng := startServiceAs(t, ipc.CurrentUserSDDL(), deny)
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	dir := t.TempDir()
	tool, file := filepath.Join(dir, "tool"), filepath.Join(dir, "n.yaml")
	os.WriteFile(tool, []byte("x"), 0o700)
	os.WriteFile(file, []byte("settings:\n  xray_path: tool\n"), 0o600)
	for _, f := range []string{"--xray-path", "--wg-path", "--wg-quick-path"} {
		r.want(7, "settings", "set", f, tool)
	}
	r.want(7, "apply", "-f", file)
	r.want(7, "apply", "-f", file, "--dry-run")
	r.want(0, "settings", "set", "--xray-log-level", "info")
	if s := eng.Store.Settings(); s.XrayPath != "" || s.XrayLogLevel != "info" {
		t.Fatalf("%+v", s)
	}
	// root set it: applying a file that repeats it is fine
	if err := eng.Store.Update(func(d *config.Data) error { d.Settings.XrayPath = tool; return nil }); err != nil {
		t.Fatal(err)
	}
	r.want(0, "apply", "-f", file)
}

// `instance enable|disable --json` includes the details, as documented.
func TestAutoStartJSON(t *testing.T) {
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", t.TempDir()}}
	r.want(0, "server", "create", "--name", "s1", "--no-xray")
	mo := decode[mutationOut](t, r.want(0, "instance", "enable", "s1", "--json").out)
	if mo.Instance == nil || mo.Instance.Server == nil || !mo.Instance.AutoStart {
		t.Fatalf("%+v", mo.Instance)
	}
}

// The TUI is told when --lang or ADVANCED_WG_LANG chose the language.
func TestTUILangFixed(t *testing.T) {
	defer func(f func(TUIOptions) error) { RunTUI = f }(RunTUI)
	var got TUIOptions
	RunTUI = func(o TUIOptions) error { got = o; return nil }
	r := &runner{t: t, base: []string{"--data", t.TempDir()}}
	if r.want(0); got.LangFixed {
		t.Error("fixed without --lang")
	}
	if r.want(0, "--lang", "zh"); !got.LangFixed {
		t.Error("--lang")
	}
	r.env = map[string]string{"ADVANCED_WG_LANG": "zh"}
	if r.want(0); !got.LangFixed {
		t.Error("ADVANCED_WG_LANG")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
