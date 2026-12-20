package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
)

// A node saved by an older version with allowInsecure (removed by Xray) is
// flagged on the nodes page and in its form; saving the form drops the flag
// and keeps the pin typed instead. Links that cannot carry a node's settings
// are refused in the share-link viewer; import warnings are shown.
func TestTUIAllowInsecureAndLinks(t *testing.T) {
	pin := strings.Repeat("cd", 32)
	for _, service := range []bool{false, true} {
		a, eng, _ := newTestApp(t, service)
		st := eng.Store
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 160, Height: 50})
		old := &config.Node{ID: config.NewID(), Name: "old", Protocol: "trojan", Address: "o.example.com", Port: 443, Password: "p",
			Network: "tcp", Security: "tls", AllowInsecure: true}
		socks := &config.Node{ID: config.NewID(), Name: "stls", Protocol: "socks", Address: "127.0.0.1", Port: 1080, Network: "tcp", Security: "tls"}
		if err := st.Update(func(d *config.Data) error { d.Nodes = append(d.Nodes, old, socks); return nil }); err != nil {
			t.Fatal(err)
		}
		a.refresh()
		h.keys("x")
		if v := h.render(); !strings.Contains(v, "allowInsecure") {
			t.Fatalf("service=%v: nodes page does not flag the legacy node:\n%s", service, v)
		}
		// share link of the SOCKS + TLS node (second row) is refused
		h.keys("down", "v")
		if v := h.render(); !strings.Contains(v, "advanced-wg export") {
			t.Fatalf("service=%v: share link viewer:\n%s", service, v)
		}
		h.keys("esc", "up")

		f := h.editNode(old.ID)
		if !strings.Contains(f.note, "allowInsecure") {
			t.Fatalf("service=%v: form note: %q", service, f.note)
		}
		f.get("pin").input.SetValue(pin)
		h.submit("legacy node")
		if n := storedNode(t, st, old.ID); n.AllowInsecure || n.PinCertSHA256 != pin {
			t.Fatalf("service=%v: after save: %+v", service, n)
		}

		// import with allowInsecure: the warnings are shown in full
		h.keys("a")
		s, ok := a.top().(*importScreen)
		if !ok {
			t.Fatalf("a opened %T", a.top())
		}
		s.ta.SetValue("trojan://p@i.example.com:443?security=tls&allowInsecure=1#imp")
		h.keys("ctrl+s")
		if v := h.render(); !strings.Contains(v, "verification on") {
			t.Fatalf("service=%v: import warning not shown:\n%s", service, v)
		}
		for _, n := range st.Nodes() {
			if n.AllowInsecure {
				t.Fatalf("service=%v: %s stored with allowInsecure", service, n.Name)
			}
		}
	}
}
