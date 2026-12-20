package tui

import (
	"net"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/xray"
)

// A failed fetch is shown in full on the client page (the status bar only has
// one line), and a later successful fetch clears it.
func TestClientPageShowsFetchError(t *testing.T) {
	for _, service := range []bool{false, true} {
		a, eng, _ := newTestApp(t, service)
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 100, Height: 40})
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		l.Close() // nothing listens there now

		in, err := core.NewClientInstance()
		if err != nil {
			t.Fatal(err)
		}
		in.Name, in.Interface = "c1", "awg1"
		in.Client.ServerHost, in.Client.APIPort, in.Client.Token, in.Client.Mode = "127.0.0.1", port, "tok", config.ModeDirect
		if err := eng.Store.Update(func(d *config.Data) error { d.Instances = append(d.Instances, in); return nil }); err != nil {
			t.Fatal(err)
		}
		a.refresh()
		a.Push(&clientScreen{id: in.ID})
		h.keys("f")
		h.exec()
		view := ansi.Strip(h.render())
		if a.fetchErrs[in.ID] == "" || !strings.Contains(view, T("Last fetch failed", "上次获取配置失败")) ||
			!strings.Contains(view, "cannot reach server") {
			t.Fatalf("service=%v: the fetch error is not on the client page:\n%s", service, view)
		}
		delete(a.fetchErrs, in.ID)
		if strings.Contains(ansi.Strip(h.render()), T("Last fetch failed", "上次获取配置失败")) {
			t.Fatal("cleared error still shown")
		}
	}
}

// Unticking every node of a client's relay chain in the edit form and saving
// clears the chain, in embedded mode and through the service (IPC).
func TestClientFormClearChain(t *testing.T) {
	for _, service := range []bool{false, true} {
		a, eng, _ := newTestApp(t, service)
		st := eng.Store
		h := &harness{t: t, a: a}
		h.send(tea.WindowSizeMsg{Width: 120, Height: 40})

		in, err := core.NewClientInstance()
		if err != nil {
			t.Fatal(err)
		}
		in.Name, in.Interface = "c1", "awg1"
		cc := in.Client
		cc.ServerHost, cc.Token, cc.Mode, cc.LocalPort = "127.0.0.1", "tok", config.ModeXray, 51821
		cc.Received = &config.ReceivedConfig{Address: "10.66.0.2/24", ServerIP: "10.66.0.1", Subnet: "10.66.0.0/24",
			WGPort: 51820, MTU: 1280, Keepalive: 25,
			Xray: &config.XrayParams{Port: 8443, Protocol: "vless", UUID: xray.NewUUID(), Security: "none"}}
		err = st.Update(func(d *config.Data) error {
			for i, name := range []string{"n1", "n2"} {
				n := &config.Node{ID: config.NewID(), Name: name, Protocol: "socks", Address: "127.0.0.1", Port: 21080 + i}
				d.Nodes = append(d.Nodes, n)
				cc.Chain = append(cc.Chain, n.ID)
			}
			d.Instances = append(d.Instances, in)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		a.refresh()
		cur, _ := st.Instance(in.ID)

		a.Push(clientForm(a, cur))
		f := h.form()
		if got := f.list("chain"); len(got) != 2 {
			t.Fatalf("service=%v: the form does not show the chain: %v", service, got)
		}
		focusField(t, f, "chain")
		h.keys("space", "down", "space") // untick n1 and n2
		if got := f.list("chain"); got == nil || len(got) != 0 {
			t.Fatalf("service=%v: after unticking, list = %#v, want an empty non-nil list", service, got)
		}
		h.keys("ctrl+s")
		if f.err != "" {
			t.Fatalf("service=%v: save failed: %s", service, f.err)
		}
		after, _ := st.Instance(in.ID)
		if len(after.Client.Chain) != 0 {
			t.Fatalf("service=%v: chain still %v after unticking every node and saving", service, after.Client.Chain)
		}
		// reopening the form shows an empty chain
		a.refresh()
		if got := clientForm(a, after).list("chain"); len(got) != 0 {
			t.Fatalf("service=%v: reopened form still shows %v", service, got)
		}
	}
}
