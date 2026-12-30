package tui

import (
	"context"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// f on the client page: significant changes open the review page; v shows the
// diff, n keeps the current config, y applies the new one.
func TestReviewScreen(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		for _, service := range []bool{false, true} {
			i18n.SetLang(lang)
			a, eng, _ := newTestApp(t, service)
			h := &harness{t: t, a: a}
			h.send(tea.WindowSizeMsg{Width: 80, Height: 30})
			ctx := context.Background()
			sv, err := eng.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("s1"), Interface: ctl.Ptr("awg0"), XrayEnabled: ctl.Ptr(false),
				APIPort: ctl.Ptr(freeTCPPort(t)), WGPort: ctl.Ptr(freeTCPPort(t))})
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.Start(ctx, "s1"); err != nil {
				t.Fatal(err)
			}
			sc := sv.Instance.Server
			cv, err := eng.CreateClient(ctx, ctl.ClientOptions{Name: ctl.Ptr("c1"), Interface: ctl.Ptr("awg1"),
				ServerHost: ctl.Ptr("127.0.0.1"), APIPort: &sc.APIPort, Token: &sc.Token})
			if err != nil {
				t.Fatal(err)
			}
			id := cv.Instance.ID
			port := func() int { in, _ := eng.Store.Instance(id); return in.Client.Received.WGPort }
			a.refresh()
			a.Push(&clientScreen{id: id})
			h.keys("f")
			h.exec()
			if _, ok := a.top().(*clientScreen); !ok || port() != sc.WGPort {
				t.Fatalf("first fetch: top %T", a.top())
			}

			np := freeTCPPort(t)
			if _, err := eng.UpdateServer(ctx, "s1", ctl.ServerOptions{WGPort: &np}); err != nil {
				t.Fatal(err)
			}
			h.keys("f")
			h.exec()
			if _, ok := a.top().(*reviewScreen); !ok {
				t.Fatalf("top is %T, want the review page", a.top())
			}
			if v := ansi.Strip(h.render()); !strings.Contains(v, T("server's WireGuard port", "服务端 WireGuard 端口")) || !strings.Contains(v, "c1") {
				t.Fatalf("review page:\n%s", v)
			}
			h.keys("enter") // not a confirmation
			h.keys("v")
			if v := ansi.Strip(h.render()); !strings.Contains(v, "- "+itoa(sc.WGPort)) || !strings.Contains(v, "+ "+itoa(np)) {
				t.Fatalf("diff:\n%s", v)
			}
			h.keys("esc", "n")
			if _, ok := a.top().(*clientScreen); !ok || port() != sc.WGPort {
				t.Fatalf("after n: top %T, port %d", a.top(), port())
			}

			h.keys("f")
			h.exec()
			h.keys("y")
			h.exec()
			if _, ok := a.top().(*clientScreen); !ok || port() != np {
				t.Fatalf("after y: top %T, port %d want %d", a.top(), port(), np)
			}
		}
	}
}

// --lang wins over the saved language until another one is picked in the TUI.
func TestLangFixed(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	eng := newEngine(t)
	if err := eng.Store.Update(func(d *config.Data) error { d.Settings.Language = i18n.EN; return nil }); err != nil {
		t.Fatal(err)
	}
	start := func(fixed bool) *App {
		i18n.SetLang(i18n.ZH) // what the command line did for --lang zh
		a := newApp(Options{DataDir: eng.Store.Dir(), LangFixed: fixed}, (&fakeSys{}).system())
		a.adoptLanguageFromDisk()
		a.attach(eng, eng)
		a.adoptLanguage()
		return a
	}
	if start(false); i18n.Lang() != i18n.EN {
		t.Error("the saved language was not used")
	}
	a := start(true)
	if i18n.Lang() != i18n.ZH {
		t.Error("--lang was replaced by the saved language")
	}
	if err := a.SetLanguage(i18n.EN); err != nil {
		t.Fatal(err)
	}
	if a.adoptLanguage(); a.opts.LangFixed || i18n.Lang() != i18n.EN {
		t.Error("the choice made in the TUI did not stick")
	}
	a.eng = nil // (closed by the engine's own cleanup)
}

func itoa(n int) string { return strconv.Itoa(n) }
