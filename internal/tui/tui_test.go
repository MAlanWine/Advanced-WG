package tui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/svcinstall"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

type harness struct {
	t    *testing.T
	a    *App
	last tea.Cmd // command returned by the last message
}

// checkRunes fails if a rendered frame contains a character whose display width
// depends on the terminal: East Asian Ambiguous characters (e.g. arrows,
// bullets, box drawing, ellipsis) and emoji. Those are what show up as
// misaligned or garbled text on some consoles.
func (h *harness) checkRunes(view string) {
	h.t.Helper()
	for _, r := range ansi.Strip(view) {
		if r < 128 {
			continue
		}
		if runewidth.IsAmbiguousWidth(r) || unicode.Is(unicode.So, r) {
			line := ""
			for _, l := range strings.Split(ansi.Strip(view), "\n") {
				if strings.ContainsRune(l, r) {
					line = l
					break
				}
			}
			h.t.Fatalf("frame contains width-ambiguous/emoji rune %q (U+%04X) in line:\n%s", r, r, line)
		}
	}
}

func (h *harness) render() string {
	h.t.Helper()
	v := h.a.View()
	if strings.TrimSpace(v) == "" {
		h.t.Fatal("empty view")
	}
	h.checkRunes(v)
	return v
}

func (h *harness) send(msgs ...tea.Msg) {
	h.t.Helper()
	for _, m := range msgs {
		_, h.last = h.a.Update(m)
		h.render()
	}
}

func (h *harness) keys(ks ...string) {
	h.t.Helper()
	for _, k := range ks {
		h.send(key(k))
	}
}

// exec runs the last returned command (a background operation) and feeds its
// result back, like the Bubble Tea runtime would.
func (h *harness) exec() {
	h.t.Helper()
	if h.last == nil {
		h.t.Fatal("no command to run")
	}
	msg := h.last()
	h.last = nil
	if _, ok := msg.(opDoneMsg); !ok {
		h.t.Fatalf("command returned %T, want opDoneMsg", msg)
	}
	h.send(msg)
}

func (h *harness) form() *form {
	h.t.Helper()
	f, ok := h.a.top().(*form)
	if !ok {
		h.t.Fatalf("top screen is %T, want *form", h.a.top())
	}
	return f
}

func (h *harness) settle() { h.send(opDoneMsg{}) } // simulate a background op finishing

// fakeSystem replaces the service manager and the IPC connection.
type fakeSys struct {
	state     svcinstall.State
	connectFn func() (ctl.Controller, error)
	calls     []string
}

func (f *fakeSys) system() system {
	return system{
		connect: func(ctx context.Context, endpoint string) (ctl.Controller, error) {
			f.calls = append(f.calls, "connect")
			if f.connectFn != nil {
				return f.connectFn()
			}
			return nil, ctl.New(ctl.CodeNotRunning, "the Advanced-WG service is not running")
		},
		status: func() (*svcinstall.State, error) {
			st := f.state
			return &st, nil
		},
		control: func(action string) error {
			f.calls = append(f.calls, "control "+action)
			return ctl.New(ctl.CodePermission, "access denied")
		},
		install: func(o svcinstall.Options, out io.Writer) error {
			f.calls = append(f.calls, "install")
			io.WriteString(out, "would install\n")
			return ctl.New(ctl.CodePermission, "access denied")
		},
		openEmbedded: func(dir string) (*core.Engine, error) {
			return nil, errors.New("not in tests")
		},
		waitTimeout: 100 * time.Millisecond,
	}
}

func newEngine(t *testing.T) *core.Engine {
	t.Helper()
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng, err := core.New(st, core.Options{Mode: ctl.ModeEmbedded, WG: core.NewFakeWG().Factory()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Close)
	return eng
}

func testEndpoint(t *testing.T) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	if runtime.GOOS == "windows" {
		return `\\.\pipe\advanced-wg-test-` + hex.EncodeToString(b)
	}
	dir, err := os.MkdirTemp("", "awgt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}

// serveIPC exposes c on a temporary control endpoint and returns a client.
func serveIPC(t *testing.T, c ctl.Controller) (*ipc.Client, string) {
	t.Helper()
	ep := testEndpoint(t)
	l, err := ipc.Listen(ep, ipc.ListenOptions{SDDL: ipc.CurrentUserSDDL()})
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(c)
	srv.SetPrivilegedCheck(func(*http.Request) error { return nil }) // the same with and without administrator rights
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := ipc.Connect(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	return cl, ep
}

// newTestApp returns an App attached to an embedded engine, or (service=true)
// to the same engine through a real in-process IPC server.
func newTestApp(t *testing.T, service bool) (*App, *core.Engine, *fakeSys) {
	t.Helper()
	eng := newEngine(t)
	fs := &fakeSys{state: svcinstall.State{Installed: true, Running: service}}
	a := newApp(Options{DataDir: eng.Store.Dir()}, fs.system())
	if service {
		cl, ep := serveIPC(t, eng)
		a.endpoint = ep
		a.attach(cl, nil)
	} else {
		a.attach(eng, eng)
	}
	return a, eng, fs
}

func TestTUISmokeEnglish(t *testing.T) { runSmoke(t, i18n.EN, false) }
func TestTUISmokeChinese(t *testing.T) { runSmoke(t, i18n.ZH, false) }

func TestTUISmokeServiceMode(t *testing.T) {
	runSmoke(t, i18n.EN, true)
	runSmoke(t, i18n.ZH, true)
}

func runSmoke(t *testing.T, lang string, service bool) {
	i18n.SetLang(lang)
	defer i18n.SetLang(i18n.EN)
	a, eng, _ := newTestApp(t, service)
	st := eng.Store
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	wantMode := T("Embedded - quitting stops all instances", "嵌入 - 退出即停止所有实例")
	if service {
		wantMode = "[" + T("Service", "服务") + "]"
	}
	if !strings.Contains(ansi.Strip(h.render()), wantMode) {
		t.Fatalf("header does not show the mode %q", wantMode)
	}

	// new server: defaults are shown in the form
	h.keys("n")
	f := h.form()
	if f.str("api_port") != "7600" || f.str("wg_port") != "51820" || f.str("subnet") != "10.66.0.0/24" ||
		f.str("mtu") != "1420" || f.str("xray_port") != "8443" || f.choice("xray_sec") != "reality" || f.str("reality_sni") != "www.microsoft.com" {
		t.Fatal("new server form does not show the defaults")
	}
	f.get("name").input.SetValue("my-server")
	h.keys("tab", "tab", "tab", "tab", "tab", "tab", "space", "space") // toggle Xray twice
	h.keys("tab", "tab", "tab", "right")                               // (inbound, port) Xray security: none
	if !strings.Contains(ansi.Strip(h.render()), T("Warning: ", "注意：")) {
		t.Fatal("plain VLESS warning not shown")
	}
	h.keys("left")
	h.keys("ctrl+s")
	if _, ok := a.top().(*serverScreen); !ok {
		t.Fatalf("after creating server, top is %T (form err: %s)", a.top(), f.err)
	}
	var srv *config.Instance
	for _, in := range st.Instances() {
		if in.Name == "my-server" {
			srv = in
		}
	}
	if srv == nil || srv.Server.Token == "" || srv.Server.PublicKey == "" {
		t.Fatalf("server not created with keys: %+v", srv)
	}
	h.send(tickMsg{})
	h.keys("i")
	if !strings.Contains(a.View(), T("Access token", "接入令牌")) || !strings.Contains(ansi.Strip(a.View()), "advwg://") {
		t.Fatal("join info missing token / join URL")
	}
	h.keys("esc", "t", "y")
	if cur, _ := st.Instance(srv.ID); cur.Server.Token == srv.Server.Token {
		t.Fatal("token not regenerated")
	}
	h.keys("e")
	h.form().get("subnet").input.SetValue("bad")
	h.keys("ctrl+s")
	if h.form().err == "" {
		t.Fatal("expected subnet validation error")
	}
	h.form().get("subnet").input.SetValue("10.77.0.0/24")
	h.keys("ctrl+s")
	if cur, _ := st.Instance(srv.ID); cur.Server.Subnet != "10.77.0.0/24" {
		t.Fatalf("server edit not saved: %s", cur.Server.Subnet)
	}
	h.keys("esc")

	// node library: import links
	h.keys("x", "a")
	imp := a.top().(*importScreen)
	imp.ta.SetValue("trojan://pw@a.example.com:443#A\nss://YWVzLTI1Ni1nY206cGFzcw@1.2.3.4:8388#B")
	h.keys("ctrl+s")
	if n := len(st.Nodes()); n != 2 {
		t.Fatalf("imported %d nodes, flash=%q", n, a.flash)
	}
	h.keys("down", "v", "esc", "enter")
	h.form() // edit node form
	h.keys("down", "right", "right", "down", "down", "esc")
	h.keys("n")
	nf := h.form()
	nf.get("address").input.SetValue("r.example.com")
	nf.get("uuid").input.SetValue("11111111-2222-4333-8444-555555555555")
	for i := 0; i < 20; i++ { // walk every field to cover conditional visibility
		h.keys("down")
	}
	h.keys("ctrl+s")
	if n := len(st.Nodes()); n != 3 {
		t.Fatalf("manual node not saved: %d, err=%s", n, nf.err)
	}
	h.keys("u")
	h.form()
	h.keys("esc", "esc")

	// new client (Xray mode + relay chain)
	h.keys("c")
	cf := h.form()
	cf.get("host").input.SetValue("203.0.113.10")
	cf.get("token").input.SetValue("tok")
	cf.get("mode").sel = 1
	cf.setFocus(8) // relay chain
	h.keys("space", "down", "space")
	h.keys("ctrl+s")
	if _, ok := a.top().(*clientScreen); !ok {
		t.Fatalf("after creating client, top is %T (err %s)", a.top(), cf.err)
	}
	if a.busy == "" {
		t.Fatal("expected fetch to start")
	}
	h.settle()
	var cli *config.Instance
	for _, in := range st.Instances() {
		if in.Kind == config.KindClient {
			cli = in
		}
	}
	if cli == nil || cli.Client.Mode != config.ModeXray || len(cli.Client.Chain) != 2 {
		t.Fatalf("client not saved correctly: %+v", cli)
	}
	h.keys("m") // switch to direct
	if cur, _ := st.Instance(cli.ID); cur.Client.Mode != config.ModeDirect {
		t.Fatalf("mode switch not saved: %s", cur.Client.Mode)
	}
	h.keys("l")
	v, ok := a.top().(*viewer)
	if !ok || v.cancel == nil {
		t.Fatalf("log viewer not opened: %T", a.top())
	}
	h.send(tickMsg{})
	h.keys("esc", "esc")

	// deleting a node also removes it from relay chains
	h.keys("x", "d", "y")
	h.keys("esc")
	cli, _ = st.Instance(cli.ID)
	if len(cli.Client.Chain) != 1 {
		t.Fatalf("chain after node delete: %v", cli.Client.Chain)
	}

	// service screen, settings and home (items: 2 instances, relay nodes, server inbounds, service, settings)
	h.keys("down", "down", "down", "down", "enter")
	if _, ok := a.top().(*serviceScreen); !ok {
		t.Fatalf("expected the service screen, got %T", a.top())
	}
	h.send(tickMsg{})
	h.keys("esc", "down", "enter")
	h.form()
	h.keys("esc")
	if !strings.Contains(a.View(), "my-server") {
		t.Fatal("home should list server")
	}
	// quit confirm dialog renders cleanly
	a.Confirm(func() string { return T("Quit?", "退出？") }, func() tea.Cmd { return nil })
	h.send(tickMsg{})
	h.keys("n")

	// L toggles the language and persists it
	h.keys("L")
	want := i18n.ZH
	if lang == i18n.ZH {
		want = i18n.EN
	}
	if i18n.Lang() != want || st.Settings().Language != want {
		t.Fatalf("language toggle: got %s / saved %s, want %s", i18n.Lang(), st.Settings().Language, want)
	}
	h.keys("L")

	// delete instance
	h.keys("up", "up", "up", "up", "up", "d", "y")
	h.exec()
	if _, ok := st.Instance(srv.ID); ok {
		t.Fatalf("server not deleted (flash %q)", a.flash)
	}
}

// TestStartAndServiceScreens renders the start screen (service not running,
// permission denied) and the service screen in both languages.
func TestStartAndServiceScreens(t *testing.T) {
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		i18n.SetLang(lang)
		for _, installed := range []bool{false, true} {
			fs := &fakeSys{state: svcinstall.State{Installed: installed, Detail: "test detail"}}
			a := newApp(Options{DataDir: t.TempDir(), Endpoint: "test-endpoint"}, fs.system())
			a.boot()
			h := &harness{t: t, a: a}
			h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
			ss, ok := a.top().(*startScreen)
			if !ok || ss.perm {
				t.Fatalf("expected the start screen, got %T", a.top())
			}
			view := ansi.Strip(h.render())
			if !strings.Contains(view, T("instances stop when you quit", "退出即停止所有实例")) {
				t.Fatal("embedded option is not labelled")
			}
			if strings.Contains(view, T("Start the installed service", "启动已安装的服务")) != installed {
				t.Fatalf("start option shown=%v with installed=%v", !installed, installed)
			}
			h.keys("down", "down", "down", "up", "i")
			h.exec() // fake install fails with a permission error
			if !a.flashErr || !strings.Contains(a.flash, T("Administrator/root required", "需要管理员/root 权限")) {
				t.Fatalf("install permission error not shown: %q", a.flash)
			}
			if !strings.Contains(ansi.Strip(h.render()), "would install") {
				t.Fatal("installer output not shown")
			}
			if installed {
				h.keys("s")
				h.exec()
				if !a.flashErr {
					t.Fatal("start error not shown")
				}
			}
			h.keys("e") // embedded open fails in this fake
			if !a.flashErr {
				t.Fatal("embedded error not shown")
			}
			h.keys("q")
			if h.last == nil {
				t.Fatal("q on the start screen should quit")
			}
			if _, ok := h.last().(tea.QuitMsg); !ok {
				t.Fatal("q on the start screen should quit")
			}
		}

		// permission denied
		fs := &fakeSys{connectFn: func() (ctl.Controller, error) {
			return nil, ctl.New(ctl.CodePermission, "permission denied connecting to the Advanced-WG service")
		}}
		a := newApp(Options{DataDir: t.TempDir()}, fs.system())
		a.boot()
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
		if ss, ok := a.top().(*startScreen); !ok || !ss.perm {
			t.Fatalf("expected the permission screen, got %T", a.top())
		}
		if !strings.Contains(ansi.Strip(h.render()), "--group") {
			t.Fatal("permission screen should explain the group option")
		}
		h.keys("down", "up", "r")

		// service screen in both modes
		for _, service := range []bool{false, true} {
			a, _, _ := newTestApp(t, service)
			h := &harness{t: t, a: a}
			h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
			h.send(key("down"), key("down"), key("enter")) // no instances: relay nodes, server inbounds, service, settings
			if _, ok := a.top().(*serviceScreen); !ok {
				t.Fatalf("expected the service screen, got %T", a.top())
			}
			view := ansi.Strip(h.render())
			if !strings.Contains(view, a.endpoint) {
				t.Fatal("service screen does not show the endpoint")
			}
			h.keys("t") // stop: confirm in service mode, permission error otherwise
			if service {
				if a.confirm == nil {
					t.Fatal("stopping the service should ask first")
				}
				h.keys("y")
			}
			h.exec()
			if !a.flashErr || !strings.Contains(a.flash, T("Administrator/root required", "需要管理员/root 权限")) {
				t.Fatalf("stop permission error not shown: %q", a.flash)
			}
			h.keys("s")
			if service {
				if a.flashErr {
					t.Fatal("start while running should just say so")
				}
			} else {
				if a.confirm == nil {
					t.Fatal("leaving embedded mode should ask first")
				}
				h.keys("n")
			}
			h.keys("i")
			if a.confirm == nil {
				t.Fatal("install should ask first")
			}
			h.keys("n", "esc")
		}
	}
	i18n.SetLang(i18n.EN)
}

func freeTCPPort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestQuit: in service mode q quits at once without stopping anything; in
// embedded mode with a running instance it asks first.
func TestQuit(t *testing.T) {
	for _, service := range []bool{true, false} {
		a, eng, _ := newTestApp(t, service)
		ctx := context.Background()
		v, err := eng.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s"), XrayEnabled: ctl.Ptr(false),
			APIPort: ctl.Ptr(freeTCPPort(t)), WGPort: ctl.Ptr(freeTCPPort(t))})
		if err != nil {
			t.Fatal(err)
		}
		if err := eng.Start(ctx, v.Instance.ID); err != nil {
			t.Fatal(err)
		}
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 120, Height: 40}, tickMsg{})
		if !strings.Contains(ansi.Strip(h.render()), "*") {
			t.Fatal("running instance not shown")
		}
		h.a.Push(&serverScreen{id: v.Instance.ID})
		if !strings.Contains(ansi.Strip(h.render()), T("in sync", "已同步")) {
			t.Fatalf("sync state not shown:\n%s", ansi.Strip(h.render()))
		}
		a.Pop()
		for _, k := range []string{"q", "ctrl+c"} {
			h.keys(k)
			if service {
				if a.confirm != nil || h.last == nil {
					t.Fatalf("service mode %s: expected an immediate quit", k)
				}
				if _, ok := h.last().(tea.QuitMsg); !ok {
					t.Fatalf("service mode %s: expected tea.Quit", k)
				}
				if eng.RunningCount() != 1 {
					t.Fatal("service mode quit must not stop instances")
				}
				continue
			}
			if a.confirm == nil {
				t.Fatalf("embedded mode %s with a running instance should ask", k)
			}
			if !strings.Contains(ansi.Strip(h.render()), T("Quit anyway?", "确认退出？")) {
				t.Fatal("quit confirmation not shown")
			}
			h.keys("n")
		}
		if !service {
			h.keys("q", "y")
			if h.last == nil {
				t.Fatal("confirming should stop the instances")
			}
			if _, ok := h.last().(quitMsg); !ok {
				t.Fatal("expected quitMsg after stopping")
			}
			if eng.RunningCount() != 0 {
				t.Fatal("embedded quit should stop all instances")
			}
		}
	}
}

// TestServiceLost: when the service goes away the TUI returns to the start screen.
func TestServiceLost(t *testing.T) {
	a, _, _ := newTestApp(t, true)
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.ctl = ipc.NewClient(testEndpoint(t)) // nothing listens there
	h.send(tickMsg{})
	if _, ok := a.top().(*startScreen); !ok {
		t.Fatalf("expected the start screen after losing the service, got %T", a.top())
	}
}
