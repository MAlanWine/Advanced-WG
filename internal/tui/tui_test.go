package tui

import (
	"strings"
	"testing"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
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
	t *testing.T
	a *App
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

func (h *harness) send(msgs ...tea.Msg) {
	h.t.Helper()
	for _, m := range msgs {
		h.a.Update(m)
		v := h.a.View()
		if strings.TrimSpace(v) == "" {
			h.t.Fatal("empty view")
		}
		h.checkRunes(v)
	}
}

func (h *harness) keys(ks ...string) {
	h.t.Helper()
	for _, k := range ks {
		h.send(key(k))
	}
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

func TestTUISmokeEnglish(t *testing.T) { runSmoke(t, i18n.EN) }
func TestTUISmokeChinese(t *testing.T) { runSmoke(t, i18n.ZH) }

func runSmoke(t *testing.T, lang string) {
	i18n.SetLang(lang)
	defer i18n.SetLang(i18n.EN)
	st, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &App{eng: core.New(st), stack: []screen{&homeScreen{}}}
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})

	// new server
	h.keys("n")
	f := h.form()
	f.get("name").input.SetValue("my-server")
	h.keys("tab", "tab", "tab", "tab", "tab", "tab", "space", "space") // toggle Xray twice
	h.keys("ctrl+s")
	if _, ok := a.top().(*serverScreen); !ok {
		t.Fatalf("after creating server, top is %T (form err: %s)", a.top(), f.err)
	}
	h.send(tickMsg{})
	h.keys("i")
	if !strings.Contains(a.View(), T("Access token", "接入令牌")) {
		t.Fatal("join info missing token")
	}
	h.keys("esc", "t", "y", "e")
	h.form().get("subnet").input.SetValue("bad")
	h.keys("ctrl+s")
	if h.form().err == "" {
		t.Fatal("expected subnet validation error")
	}
	h.keys("esc", "esc")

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
	h.keys("l", "esc", "esc")

	// deleting a node also removes it from relay chains
	h.keys("x", "d", "y")
	h.keys("esc")
	cli, _ = st.Instance(cli.ID)
	if len(cli.Client.Chain) != 1 {
		t.Fatalf("chain after node delete: %v", cli.Client.Chain)
	}

	// settings and home
	h.keys("down", "down", "down", "enter")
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
	h.keys("up", "up", "up", "d", "y")
	h.settle()
}
