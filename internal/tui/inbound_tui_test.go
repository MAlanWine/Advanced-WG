package tui

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/xray"
)

// selectValue points a select field at value.
func selectValue(t *testing.T, f *form, key, value string) {
	t.Helper()
	fl := f.get(key)
	i := slices.IndexFunc(fl.opts, func(o option) bool { return o.Value == value })
	if i < 0 {
		t.Fatalf("select %s has no option %q", key, value)
	}
	fl.sel = i
}

func focusField(t *testing.T, f *form, key string) {
	t.Helper()
	for i, fl := range f.fields {
		if fl.key == key {
			f.setFocus(i)
			return
		}
	}
	t.Fatalf("no field %s", key)
}

func TestInboundLibraryPage(t *testing.T) {
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		for _, service := range []bool{false, true} {
			runInboundPage(t, lang, service)
		}
	}
}

func runInboundPage(t *testing.T, lang string, service bool) {
	i18n.SetLang(lang)
	defer i18n.SetLang(i18n.EN)
	a, eng, _ := newTestApp(t, service)
	st := eng.Store
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})

	// home lists both libraries, with the new names
	home := ansi.Strip(h.render())
	for _, want := range []string{T("Relay nodes", "中转节点"), T("Server inbounds", "服务端入站")} {
		if !strings.Contains(home, want) {
			t.Fatalf("home does not show %q", want)
		}
	}
	if strings.Contains(home, T("saved Xray server profiles", "保存的 Xray 服务器连接信息")) {
		t.Fatal("home still says nodes keep server profiles")
	}

	h.keys("i")
	if _, ok := a.top().(*inboundsScreen); !ok {
		t.Fatalf("i should open the server inbound page, got %T", a.top())
	}
	if !strings.Contains(ansi.Strip(h.render()), T("The library is empty", "入站库为空")) {
		t.Fatal("empty library not explained")
	}

	// every protocol / security / transport combination renders
	h.keys("n")
	f := h.form()
	focusField(t, f, "protocol")
	for range xray.InboundProtocols {
		h.keys("right")
		for i := 0; i < 30; i++ {
			h.keys("down")
		}
		focusField(t, f, "protocol")
	}

	// plaintext VLESS shows a warning
	selectValue(t, f, "protocol", "vless")
	selectValue(t, f, "sec_vless", "none")
	focusField(t, f, "sec_vless")
	if !strings.Contains(ansi.Strip(h.render()), T("Warning: ", "注意：")) {
		t.Fatal("plaintext warning not shown")
	}

	// TLS without certificate files is refused
	selectValue(t, f, "sec_vless", "tls")
	f.get("name").input.SetValue("cdn-ws")
	h.keys("ctrl+s")
	if f.err == "" || len(st.Inbounds()) != 0 {
		t.Fatalf("TLS without cert files should fail (err %q)", f.err)
	}

	// VLESS + TLS + ws behind a CDN (the files do not exist: saved with warnings)
	dir := t.TempDir()
	selectValue(t, f, "net_tcp_ws_httpupgrade_xhttp_grpc", "ws")
	f.get("cert_file").input.SetValue(filepath.Join(dir, "cert.pem"))
	f.get("key_file").input.SetValue(filepath.Join(dir, "key.pem"))
	f.get("host").input.SetValue("cdn.example.com")
	f.get("connect_address").input.SetValue("cdn.example.com")
	f.get("connect_port").input.SetValue("443")
	f.get("port").input.SetValue("2083")
	h.keys("ctrl+s")
	ps := st.Inbounds()
	if len(ps) != 1 {
		t.Fatalf("profile not saved: err %q", f.err)
	}
	p := ps[0]
	if p.Name != "cdn-ws" || p.Protocol != "vless" || p.Security != "tls" || p.Network != "ws" || p.Port != 2083 ||
		p.UUID == "" || !strings.HasPrefix(p.Path, "/") || p.ConnectAddress != "cdn.example.com" || p.ConnectPort != 443 || p.Host != "cdn.example.com" {
		t.Fatalf("saved profile: %+v", p)
	}
	ls, ok := a.top().(*inboundsScreen)
	if !ok {
		t.Fatalf("after saving, top is %T", a.top())
	}
	if ls.notice == "" || !strings.Contains(a.flash, "cert.pem") {
		t.Fatalf("missing-certificate warning not shown: flash %q notice %q", a.flash, ls.notice)
	}
	view := ansi.Strip(h.render())
	for _, want := range []string{"cdn-ws", "ws/tls", "cdn.example.com:443", "2083"} {
		if !strings.Contains(view, want) {
			t.Fatalf("list does not show %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, p.UUID) {
		t.Fatal("the list shows a secret")
	}
	h.keys("v")
	details := ansi.Strip(h.render())
	if !strings.Contains(details, "cdn.example.com") || strings.Contains(details, p.UUID) {
		t.Fatalf("details missing data or show the full UUID:\n%s", details)
	}
	h.keys("esc")

	// duplicate names are refused
	h.keys("n")
	f = h.form()
	f.get("name").input.SetValue("CDN-WS")
	h.keys("ctrl+s")
	if f.err == "" {
		t.Fatal("duplicate name accepted")
	}

	// Shadowsocks 2022: the key is generated, and regenerated when the method changes
	f.get("name").input.SetValue("ss")
	selectValue(t, f, "protocol", "shadowsocks")
	h.keys("ctrl+s")
	ss := findInboundByName(st, "ss")
	if ss == nil || ss.Method != xray.SS2022Methods[0] || ss.Network != "tcp" || ss.Security != "none" {
		t.Fatalf("shadowsocks profile: %+v (err %q)", ss, f.err)
	}
	if k, _ := base64.StdEncoding.DecodeString(ss.Password); len(k) != 16 {
		t.Fatalf("aes-128 key length %d", len(k))
	}
	h.keys("down", "e")
	f = h.form()
	if f.str("ss_key") != ss.Password {
		t.Fatal("edit form does not show the key")
	}
	selectValue(t, f, "method", "2022-blake3-aes-256-gcm")
	h.keys("ctrl+s")
	ss = findInboundByName(st, "ss")
	if k, _ := base64.StdEncoding.DecodeString(ss.Password); len(k) != 32 || ss.Method != "2022-blake3-aes-256-gcm" {
		t.Fatalf("method change: %+v (err %q)", ss, f.err)
	}

	// VMess + xhttp, Trojan + REALITY is not offered (Trojan has tls/none only)
	h.keys("n")
	f = h.form()
	f.get("name").input.SetValue("vm")
	selectValue(t, f, "protocol", "trojan")
	if slices.ContainsFunc(f.get("sec_trojan").opts, func(o option) bool { return o.Value == "reality" }) {
		t.Fatal("trojan offers REALITY")
	}
	selectValue(t, f, "protocol", "vmess")
	selectValue(t, f, "net_tcp_ws_xhttp", "xhttp")
	h.keys("ctrl+s")
	if vm := findInboundByName(st, "vm"); vm == nil || vm.Protocol != "vmess" || vm.Network != "xhttp" || vm.Security != "none" {
		t.Fatalf("vmess profile: %+v (err %q)", vm, f.err)
	}

	// delete asks first
	h.keys("up", "up", "d")
	if a.confirm == nil {
		t.Fatal("delete should ask first")
	}
	h.keys("y")
	if len(st.Inbounds()) != 2 {
		t.Fatalf("delete: %d profiles left", len(st.Inbounds()))
	}
	h.keys("esc")
	if _, ok := a.top().(*homeScreen); !ok {
		t.Fatalf("esc should return home, got %T", a.top())
	}
}

func findInboundByName(st *config.Store, name string) *config.InboundProfile {
	for _, p := range st.Inbounds() {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// TestServerFormInbound: the server form's "Xray inbound" select copies a
// library entry, keeps a copy, returns to auto REALITY, and tells the user
// that clients must fetch again.
func TestServerFormInbound(t *testing.T) {
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		for _, service := range []bool{false, true} {
			runServerFormInbound(t, lang, service)
		}
	}
}

func runServerFormInbound(t *testing.T, lang string, service bool) {
	i18n.SetLang(lang)
	defer i18n.SetLang(i18n.EN)
	a, eng, _ := newTestApp(t, service)
	st := eng.Store
	ctx := context.Background()
	res, err := eng.SaveInbound(ctx, &config.InboundProfile{Name: "trojan-tls", InboundSpec: config.InboundSpec{
		Protocol: "trojan", Security: "tls", Network: "ws", CertFile: "/etc/x/cert.pem", KeyFile: "/etc/x/key.pem",
		ConnectAddress: "cdn.example.com", ConnectPort: 443, Port: 2083}})
	if err != nil {
		t.Fatal(err)
	}
	prof := res.Inbound
	v, err := eng.CreateServer(ctx, ctl.ServerOptions{Name: ctl.Ptr("srv")})
	if err != nil {
		t.Fatal(err)
	}
	id := v.Instance.ID
	if err := st.Update(func(d *config.Data) error {
		for _, in := range d.Instances {
			if in.ID == id {
				in.Server.Peers = append(in.Server.Peers, config.Peer{Name: "c1", PublicKey: "pk", IP: "10.66.0.2"})
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40}, tickMsg{})
	h.a.Push(&serverScreen{id: id})
	h.render()

	// auto REALITY server: the select offers auto + the library
	h.keys("e")
	f := h.form()
	if f.choice("inbound") != inboundAuto || len(f.get("inbound").opts) != 2 {
		t.Fatalf("inbound options: %+v", f.get("inbound").opts)
	}
	focusField(t, f, "inbound")
	h.keys("right") // the library entry
	if f.choice("inbound") != prof.ID {
		t.Fatalf("picked %q", f.choice("inbound"))
	}
	if f.visibleAt(slices.IndexFunc(f.fields, func(fl *field) bool { return fl.key == "xray_sec" })) {
		t.Fatal("auto REALITY fields shown for a library pick")
	}
	h.keys("ctrl+s")
	cur, _ := st.Instance(id)
	sc := cur.Server
	if sc.XrayInbound == nil || sc.XrayInboundFrom != "trojan-tls" || sc.XrayInbound.Protocol != "trojan" || sc.XrayPort != 2083 {
		t.Fatalf("copy not saved: %+v (err %q)", sc, f.err)
	}
	ss, ok := a.top().(*serverScreen)
	if !ok {
		t.Fatalf("after saving, top is %T", a.top())
	}
	if ss.notice != core.RefetchNotice("srv") || a.flash != core.RefetchNotice("srv") {
		t.Fatalf("refetch notice not shown: %q / %q", a.flash, ss.notice)
	}
	view := ansi.Strip(h.render())
	for _, want := range []string{"trojan + ws + tls", "trojan-tls", "cdn.example.com:443"} {
		if !strings.Contains(view, want) {
			t.Fatalf("server page does not show %q:\n%s", want, view)
		}
	}
	h.keys("i")
	if !strings.Contains(ansi.Strip(h.render()), "cdn.example.com:443") {
		t.Fatal("join info does not mention the connect address")
	}
	h.keys("esc")

	// a later library edit does not change the copy
	edited := config.Clone(prof)
	edited.Path = "/changed"
	if _, err := eng.SaveInbound(ctx, edited); err != nil {
		t.Fatal(err)
	}
	h.send(tickMsg{})

	// editing again keeps the copy by default; nothing client-visible changes
	h.keys("e")
	f = h.form()
	if f.choice("inbound") != inboundKeep || len(f.get("inbound").opts) != 3 {
		t.Fatalf("existing copy not offered as keep: %+v", f.get("inbound").opts)
	}
	if !strings.Contains(f.get("inbound").opts[0].Label, "trojan-tls") {
		t.Fatalf("keep option does not say where it was copied from: %q", f.get("inbound").opts[0].Label)
	}
	h.keys("ctrl+s")
	cur, _ = st.Instance(id)
	if cur.Server.XrayInbound == nil || cur.Server.XrayInbound.Path == "/changed" {
		t.Fatalf("copy changed: %+v", cur.Server.XrayInbound)
	}
	if strings.Contains(a.flash, "fetch") || strings.Contains(a.flash, "获取") {
		t.Fatalf("unexpected refetch notice: %q", a.flash)
	}

	// back to auto REALITY
	h.keys("e")
	f = h.form()
	selectValue(t, f, "inbound", inboundAuto)
	focusField(t, f, "inbound")
	if !f.visibleAt(slices.IndexFunc(f.fields, func(fl *field) bool { return fl.key == "xray_sec" })) {
		t.Fatal("auto REALITY fields hidden for auto")
	}
	h.keys("ctrl+s")
	cur, _ = st.Instance(id)
	if cur.Server.XrayInbound != nil || cur.Server.XrayInboundFrom != "" || cur.Server.XraySecurity != "reality" {
		t.Fatalf("not back to auto: %+v", cur.Server)
	}
	if !strings.Contains(ansi.Strip(h.render()), T("automatic VLESS + REALITY", "自动 VLESS + REALITY")) {
		t.Fatal("server page does not show auto REALITY")
	}

	// Xray off: the select is not offered
	h.keys("e")
	f = h.form()
	f.get("xray").on = false
	if f.visibleAt(slices.IndexFunc(f.fields, func(fl *field) bool { return fl.key == "inbound" })) {
		t.Fatal("inbound select shown with Xray disabled")
	}
	h.keys("esc", "esc")

	// a new server can copy a profile right away
	h.keys("n")
	f = h.form()
	f.get("name").input.SetValue("srv2")
	f.get("api_port").input.SetValue("7601")
	f.get("wg_port").input.SetValue("51821")
	f.get("iface").input.SetValue("awg9")
	f.get("xray_port").input.SetValue("9443") // changed: overrides the profile's port (2083 is taken by srv)
	selectValue(t, f, "inbound", prof.ID)
	h.keys("ctrl+s")
	if _, ok := a.top().(*serverScreen); !ok {
		t.Fatalf("new server not created: %q", f.err)
	}
	for _, in := range st.Instances() {
		if in.Name == "srv2" && (in.Server.XrayInbound == nil || in.Server.XrayInbound.Path != "/changed" ||
			in.Server.XrayInboundFrom != "trojan-tls" || in.Server.XrayPort != 9443) {
			t.Fatalf("new server copy: %+v", in.Server.XrayInbound)
		}
	}
}

func TestReceivedXrayDesc(t *testing.T) {
	old := receivedXrayDesc(&config.XrayParams{Port: 8443, UUID: "u", Security: "reality", SNI: "www.microsoft.com"})
	if old != "8443/tcp  VLESS + REALITY  SNI=www.microsoft.com" {
		t.Fatalf("params of an old server: %q", old)
	}
	d := receivedXrayDesc(&config.XrayParams{Port: 2083, Protocol: "trojan", Network: "ws", Security: "tls", SNI: "cdn.example.com",
		ConnectAddress: "cdn.example.com", ConnectPort: 443})
	for _, want := range []string{"trojan + ws + tls", "SNI=cdn.example.com", "cdn.example.com:443"} {
		if !strings.Contains(d, want) {
			t.Fatalf("%q does not contain %q", d, want)
		}
	}
	if d := receivedXrayDesc(&config.XrayParams{Port: 1, Protocol: "shadowsocks", Network: "tcp", Security: "none"}); !strings.Contains(d, "shadowsocks + tcp + none") {
		t.Fatalf("shadowsocks: %q", d)
	}
}
