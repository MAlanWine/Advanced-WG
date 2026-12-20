package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/fwcheck"
	"advancedwg/internal/i18n"
	"advancedwg/internal/svcinstall"
)

// runCmd runs a command like the Bubble Tea runtime would (batches
// included) and feeds the resulting messages back. Commands that do not
// return within a moment (the App's one-second tick) are dropped.
func (h *harness) runCmd(cmd tea.Cmd) {
	h.t.Helper()
	if cmd == nil {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(250 * time.Millisecond):
		return
	}
	switch m := msg.(type) {
	case tea.BatchMsg:
		for _, c := range m {
			h.runCmd(c)
		}
	case nil, tickMsg:
	default:
		h.send(m)
	}
}

func TestServerPageForwardCheck(t *testing.T) {
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		for _, service := range []bool{false, true} {
			t.Run(lang+map[bool]string{false: "-embedded", true: "-service"}[service], func(t *testing.T) {
				defer i18n.SetLang(i18n.EN)
				i18n.SetLang(lang)
				st, err := config.Open(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				fake := fwcheck.IncidentFake()
				eng, err := core.New(st, core.Options{Mode: ctl.ModeEmbedded, WG: core.NewFakeWG().Factory(), Firewall: fake})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(eng.Close)
				fs := &fakeSys{state: svcinstall.State{Installed: true, Running: service}}
				a := newApp(Options{DataDir: st.Dir()}, fs.system())
				if service {
					cl, ep := serveIPC(t, eng)
					a.endpoint = ep
					a.attach(cl, nil)
				} else {
					a.attach(eng, eng)
				}
				ctx := context.Background()
				v, err := eng.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s1"), Interface: ctl.Ptr("awg0"),
					XrayEnabled: ctl.Ptr(false), APIPort: ctl.Ptr(freeTCPPort(t)), WGPort: ctl.Ptr(freeTCPPort(t))})
				if err != nil {
					t.Fatal(err)
				}
				id := v.Instance.ID
				h := &harness{t: t, a: a}
				h.send(tea.WindowSizeMsg{Width: 120, Height: 50}, tickMsg{})

				// stopped: no forwarding row; f explains why
				h.runCmd(h.a.Push(&serverScreen{id: id}))
				label := T("Forwarding", "转发检查")
				if strings.Contains(ansi.Strip(h.render()), label) {
					t.Fatalf("stopped server shows the check:\n%s", ansi.Strip(h.render()))
				}
				h.keys("f")
				if h.last != nil {
					t.Fatal("f on a stopped server ran a check")
				}

				if err := eng.Start(ctx, id); err != nil {
					t.Fatal(err)
				}
				h.send(tickMsg{})
				h.runCmd(h.last)
				view := ansi.Strip(h.render())
				want := T("Traffic between clients on awg0 is dropped", "awg0 上客户端之间的流量被防火墙丢弃")
				if !strings.Contains(view, label) || !strings.Contains(view, T("1 problem(s), see below", "1 个问题, 见下文")) ||
					!strings.Contains(view, want) || !strings.Contains(view, "sudo ufw route allow in on awg0") {
					t.Fatalf("server page:\n%s", view)
				}

				// cached on later ticks: no new commands
				n := len(fake.Calls())
				for i := 0; i < 3; i++ {
					h.send(tickMsg{})
					h.runCmd(h.last)
				}
				if len(fake.Calls()) != n {
					t.Errorf("ticks re-ran the check: %v", fake.Calls()[n:])
				}

				// f runs it again (once the cached result is a few seconds old)
				h.keys("f")
				if h.last == nil {
					t.Fatal("f returned no command")
				}
				h.runCmd(h.last)
				if !strings.Contains(ansi.Strip(h.render()), want) {
					t.Fatal("finding gone after f")
				}

				// stopped again: the row disappears
				if err := eng.Stop(ctx, id); err != nil {
					t.Fatal(err)
				}
				h.send(tickMsg{})
				if strings.Contains(ansi.Strip(h.render()), want) {
					t.Fatalf("stopped server still shows the finding:\n%s", ansi.Strip(h.render()))
				}
			})
		}
	}
}
