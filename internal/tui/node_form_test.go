package tui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
)

// A VMess node imported from a share link with an empty alterId ("aid": "")
// can be given an alterId in the edit form; after saving, the store and a
// reopened edit form show the new value. Embedded and service (IPC) mode.
func TestNodeFormSavesAlterID(t *testing.T) {
	for _, service := range []bool{false, true} {
		a, eng, _ := newTestApp(t, service)
		st := eng.Store
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 120, Height: 40})

		js, _ := json.Marshal(map[string]string{"v": "2", "ps": "vm1", "add": "203.0.113.5", "port": "443",
			"id": "11111111-2222-4333-8444-555555555555", "aid": "", "scy": "auto", "net": "ws", "path": "/v", "tls": "tls", "sni": "example.com"})
		link := "vmess://" + base64.StdEncoding.EncodeToString(js)
		if _, err := a.ctl.ImportNodes(context.Background(), link); err != nil {
			t.Fatal(err)
		}
		a.refresh()
		nodes := st.Nodes()
		if len(nodes) != 1 || nodes[0].AlterID != 0 {
			t.Fatalf("service=%v: import: %+v", service, nodes)
		}

		h.keys("x") // relay nodes page
		if _, ok := a.top().(*nodesScreen); !ok {
			t.Fatalf("x opened %T", a.top())
		}
		h.keys("e")
		f := h.form()
		// an alterId of 0 (the link had "aid": "") is shown as 0, not as an empty field
		if got := f.str("alter_id"); got != "0" {
			t.Fatalf("service=%v: imported alterId 0 shown as %q, want 0", service, got)
		}
		focusField(t, f, "alter_id")
		f.get("alter_id").input.SetValue("")
		h.keys("6", "4")
		if got := f.str("alter_id"); got != "64" {
			t.Fatalf("service=%v: alter_id field = %q after typing", service, got)
		}
		h.keys("ctrl+s")
		if f.err != "" {
			t.Fatalf("service=%v: save failed: %s", service, f.err)
		}
		var saved *config.Node
		for _, n := range st.Nodes() {
			saved = n
		}
		if saved == nil || saved.AlterID != 64 {
			t.Fatalf("service=%v: stored node after save: %+v", service, saved)
		}
		// reopen the edit form right away (no tick in between)
		if _, ok := a.top().(*nodesScreen); !ok {
			t.Fatalf("after save top is %T", a.top())
		}
		h.keys("e")
		f = h.form()
		if got := f.str("alter_id"); got != "64" {
			t.Fatalf("service=%v: reopened edit form shows alter_id %q, want 64", service, got)
		}
		// back to 0: saved as 0 and shown as 0 again
		f.get("alter_id").input.SetValue("0")
		h.keys("ctrl+s")
		for _, n := range st.Nodes() {
			if n.AlterID != 0 {
				t.Fatalf("service=%v: alterId %d after saving 0", service, n.AlterID)
			}
		}
		h.keys("e")
		if got := h.form().str("alter_id"); got != "0" {
			t.Fatalf("service=%v: alterId 0 shown as %q after reopening, want 0", service, got)
		}
		h.keys("esc", "esc")
	}
}
