package tui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/xray"
)

// Edit forms must not change what they do not edit: opening an edit form and
// saving it without touching anything leaves the stored entity identical, in
// embedded mode and through the service (IPC). These tests cover every form,
// every protocol / transport / security / mode variant, data from share links,
// zero and empty values, and clearing optional fields.

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// instJSON is an instance without its generation (it counts saves).
func instJSON(t *testing.T, in *config.Instance) string {
	t.Helper()
	c := config.Clone(in)
	c.Generation = 0
	return mustJSON(t, c)
}

func newHarness(t *testing.T, service bool) (*harness, *core.Engine) {
	a, eng, _ := newTestApp(t, service)
	h := &harness{t: t, a: a}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	return h, eng
}

// submit saves the form on top of the stack and fails on a form error.
func (h *harness) submit(what string) {
	h.t.Helper()
	f := h.form()
	h.keys("ctrl+s")
	if f.err != "" {
		h.t.Fatalf("%s: save failed: %s", what, f.err)
	}
	if h.a.top() == screen(f) {
		h.t.Fatalf("%s: the form is still open after saving", what)
	}
}

func storedNode(t *testing.T, st *config.Store, id string) *config.Node {
	t.Helper()
	for _, n := range st.Nodes() {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("node %s not stored", id)
	return nil
}

// editNode opens the edit form of a stored node (as the nodes page does).
func (h *harness) editNode(id string) *form {
	h.t.Helper()
	h.a.refresh()
	for _, n := range h.a.snap.nodes {
		if n.ID == id {
			h.a.Push(nodeForm(n))
			h.render()
			return h.form()
		}
	}
	h.t.Fatalf("node %s not in the snapshot", id)
	return nil
}

// fullNode sets every field of a node to a non-default value.
func fullNode(proto, network, security string) *config.Node {
	n := &config.Node{
		ID: config.NewID(), Name: fmt.Sprintf("%s-%s-%s", proto, network, security), Protocol: proto,
		Address: "relay.example.com", Port: 8443,
		UUID: "11111111-2222-4333-8444-555555555555", Password: " pass word ", Username: "user",
		Method: "aes-128-gcm", AlterID: 7, Flow: "xtls-rprx-vision",
		Network: network, Security: security,
		SNI: "sni.example.com", ALPN: "h2,http/1.1", Fingerprint: "firefox",
		PublicKey: "pbk-value", ShortID: "ab12", SpiderX: "/spx",
		Path: "/p", Host: "h.example.com", PinCertSHA256: strings.Repeat("ab", 32), HeaderType: "http",
	}
	return n
}

func roundTripNodes() []*config.Node {
	var out []*config.Node
	for _, proto := range []string{"vless", "vmess", "trojan"} {
		for _, nw := range []string{"tcp", "ws", "grpc", "httpupgrade", "xhttp"} {
			for _, sec := range []string{"none", "tls", "reality"} {
				out = append(out, fullNode(proto, nw, sec))
			}
		}
	}
	// SOCKS / HTTP / Shadowsocks: the form has no transport fields, but xray
	// applies a node's transport and security layer to every protocol
	for _, proto := range []string{"shadowsocks", "socks", "http"} {
		for _, sec := range []string{"none", "tls"} {
			out = append(out, fullNode(proto, "ws", sec))
		}
	}
	// empty and unusual stored values: shown with a default or appended to a
	// select, and stored back unchanged
	odd := fullNode("vmess", "", "")
	odd.Method, odd.AlterID, odd.Fingerprint, odd.HeaderType = "", 0, "", "none"
	out = append(out, odd)
	raw := fullNode("vless", "raw", "reality")
	raw.Flow, raw.Fingerprint, raw.ALPN = "xtls-rprx-vision-udp443", "qq", ""
	out = append(out, raw)
	ss := fullNode("shadowsocks", "", "")
	ss.Method = "2022-blake3-aes-256-gcm"
	out = append(out, ss)
	bare := &config.Node{ID: config.NewID(), Name: "bare", Protocol: "socks", Address: "127.0.0.1", Port: 1080}
	out = append(out, bare)
	return out
}

// TestNodeFormRoundTrip: a fully populated node of every variant survives a
// no-op save unchanged (hidden fields included).
func TestNodeFormRoundTrip(t *testing.T) {
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		nodes := roundTripNodes()
		if err := st.Update(func(d *config.Data) error { d.Nodes = append(d.Nodes, nodes...); return nil }); err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			before := mustJSON(t, storedNode(t, st, n.ID))
			h.editNode(n.ID)
			h.submit(n.Name)
			if after := mustJSON(t, storedNode(t, st, n.ID)); after != before {
				t.Errorf("service=%v %s: changed by a no-op save\nbefore %s\nafter  %s", service, n.Name, before, after)
			}
		}
	}
}

// TestNodeFormImportedLinks: nodes imported from share links survive a no-op
// save unchanged, including what the link sets for fields the form only shows
// for other variants.
func TestNodeFormImportedLinks(t *testing.T) {
	vm := func(m map[string]string) string {
		js, _ := json.Marshal(m)
		return "vmess://" + base64.StdEncoding.EncodeToString(js)
	}
	links := []string{
		"vless://11111111-2222-4333-8444-555555555555@r.example.com:443?type=tcp&security=reality&pbk=PBK&sid=ab&spx=%2Fx&sni=www.microsoft.com&fp=chrome&alpn=h2&flow=xtls-rprx-vision#reality",
		"vless://11111111-2222-4333-8444-555555555555@w.example.com:443?type=ws&security=tls&path=%2Fws&host=cdn.example.com&sni=cdn.example.com&alpn=h2%2Chttp%2F1.1&allowInsecure=1#ws-tls",
		"vless://11111111-2222-4333-8444-555555555555@t.example.com:80?type=tcp&security=none&host=h.example.com&path=%2Fobfs&sni=x.example.com#tcp-host-path",
		"vless://11111111-2222-4333-8444-555555555555@g.example.com:443?type=grpc&security=tls&serviceName=svc&host=ignored.example.com#grpc",
		"trojan://pw@t.example.com:443?type=ws&path=%2Ft&host=t.example.com&flow=xtls-rprx-vision&pbk=x#trojan",
		"trojan://pw@t2.example.com:443#trojan-default",
		vm(map[string]string{"v": "2", "ps": "vm-tcp-http", "add": "v.example.com", "port": "80", "id": "11111111-2222-4333-8444-555555555555",
			"aid": "", "scy": "", "net": "tcp", "type": "http", "host": "h.example.com", "path": "/obfs", "tls": ""}),
		vm(map[string]string{"v": "2", "ps": "vm-ws", "add": "v.example.com", "port": "443", "id": "11111111-2222-4333-8444-555555555555",
			"aid": "64", "scy": "zero", "net": "ws", "host": "cdn.example.com", "path": "/v", "tls": "tls", "sni": "cdn.example.com", "alpn": "h2", "fp": "safari"}),
		vm(map[string]string{"v": "2", "ps": "vm-none-sni", "add": "v.example.com", "port": "8080", "id": "11111111-2222-4333-8444-555555555555",
			"aid": "0", "scy": "auto", "net": "grpc", "path": "svc", "tls": "", "sni": "ignored.example.com"}),
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("2022-blake3-aes-128-gcm:a2V5a2V5a2V5a2V5a2V5aw==")) + "@1.2.3.4:8388#ss",
		"ss://chacha20-ietf-poly1305:p%20w@5.6.7.8:8388#ss-plain",
		"socks://user:pass@127.0.0.1:1080#socks",
		"http://user:pass@127.0.0.1:8080#http",
		"https://user:pass@proxy.example.com:443#https",
	}
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		for _, l := range links {
			res, err := h.a.ctl.ImportNodes(context.Background(), l)
			if err != nil || len(res.Added) != 1 {
				t.Fatalf("import %s: %v %+v", l, err, res)
			}
			id := res.Added[0].ID
			before := mustJSON(t, storedNode(t, st, id))
			h.editNode(id)
			h.submit(l)
			if after := mustJSON(t, storedNode(t, st, id)); after != before {
				t.Errorf("service=%v %s: changed by a no-op save\nbefore %s\nafter  %s", service, l, before, after)
			}
		}
	}
}

// TestNodeFormClearAndSwitch: optional fields can be cleared, and fields that
// no longer apply after a protocol / transport / security change are dropped.
func TestNodeFormClearAndSwitch(t *testing.T) {
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		tlsWS := fullNode("vless", "ws", "tls")
		rea := fullNode("vless", "tcp", "reality")
		sock := fullNode("socks", "tcp", "none")
		vmn := fullNode("vmess", "ws", "tls")
		if err := st.Update(func(d *config.Data) error { d.Nodes = append(d.Nodes, tlsWS, rea, sock, vmn); return nil }); err != nil {
			t.Fatal(err)
		}

		// clear every optional field of a VLESS + ws + TLS node
		f := h.editNode(tlsWS.ID)
		for _, k := range []string{"sni", "alpn", "path", "host"} {
			f.get(k).input.SetValue("")
		}
		selectValue(t, f, "fp", "")
		selectValue(t, f, "flow", "")
		f.get("pin").input.SetValue("")
		h.submit("clear vless")
		n := storedNode(t, st, tlsWS.ID)
		if n.SNI != "" || n.ALPN != "" || n.Path != "" || n.Host != "" || n.Fingerprint != "" || n.Flow != "" || n.PinCertSHA256 != "" {
			t.Fatalf("service=%v: optional fields not cleared: %+v", service, n)
		}

		// REALITY: shortId and spiderX can be cleared
		f = h.editNode(rea.ID)
		f.get("sid").input.SetValue("")
		f.get("spx").input.SetValue("")
		h.submit("clear reality")
		if n := storedNode(t, st, rea.ID); n.ShortID != "" || n.SpiderX != "" || n.PublicKey != rea.PublicKey {
			t.Fatalf("service=%v: reality fields: %+v", service, n)
		}

		// SOCKS: the credentials can be cleared
		f = h.editNode(sock.ID)
		f.get("username").input.SetValue("")
		f.get("password").input.SetValue("")
		h.submit("clear socks")
		if n := storedNode(t, st, sock.ID); n.Username != "" || n.Password != "" {
			t.Fatalf("service=%v: socks credentials not cleared: %+v", service, n)
		}

		// VMess alterId back to 0, both typed as 0 and left empty
		for _, v := range []string{"0", ""} {
			f = h.editNode(vmn.ID)
			f.get("alter_id").input.SetValue("5")
			h.submit("alterId 5")
			f = h.editNode(vmn.ID)
			f.get("alter_id").input.SetValue(v)
			h.submit("alterId " + v)
			if n := storedNode(t, st, vmn.ID); n.AlterID != 0 {
				t.Fatalf("service=%v: alterId %q stored as %d", service, v, n.AlterID)
			}
		}

		// switching variants drops what no longer applies
		f = h.editNode(tlsWS.ID) // vless+ws+tls -> tcp + reality
		selectValue(t, f, "network", "tcp")
		selectValue(t, f, "header_type", "") // the stored (unused) http header shows up with tcp
		selectValue(t, f, "security", "reality")
		f.get("pbk").input.SetValue("PBK")
		f.get("alpn").input.SetValue("h2") // hidden with REALITY, but the security layer changed
		f.get("host").input.SetValue("x.example.com")
		h.submit("to reality")
		n = storedNode(t, st, tlsWS.ID)
		if n.Network != "tcp" || n.Security != "reality" || n.Path != "" || n.Host != "" || n.ALPN != "" || n.PinCertSHA256 != "" || n.PublicKey != "PBK" {
			t.Fatalf("service=%v: after switching to tcp+reality: %+v", service, n)
		}
		// tcp HTTP header: it can be turned off and on again, with its Host and path
		f = h.editNode(rea.ID)
		if !f.shown("header_type") || !f.shown("path") || !f.shown("host") {
			t.Fatalf("service=%v: header type, path and host must be shown for tcp + http header", service)
		}
		selectValue(t, f, "header_type", "")
		h.submit("header off")
		if n := storedNode(t, st, rea.ID); n.HeaderType != "" || n.Path != rea.Path || n.Host != rea.Host {
			t.Fatalf("service=%v: header off: %+v", service, n)
		}
		f = h.editNode(rea.ID)
		if f.shown("path") || f.shown("host") {
			t.Fatalf("service=%v: path and host shown for tcp without a header", service)
		}
		selectValue(t, f, "header_type", "http")
		f.get("host").input.SetValue("a.example.com,b.example.com")
		f.get("path").input.SetValue("/x")
		h.submit("header on")
		if n := storedNode(t, st, rea.ID); n.HeaderType != "http" || n.Path != "/x" || n.Host != "a.example.com,b.example.com" {
			t.Fatalf("service=%v: header on: %+v", service, n)
		}

		f = h.editNode(vmn.ID) // vmess -> trojan: UUID, alterId, security dropped
		selectValue(t, f, "protocol", "trojan")
		f.get("password").input.SetValue("pw")
		h.submit("to trojan")
		n = storedNode(t, st, vmn.ID)
		if n.Protocol != "trojan" || n.UUID != "" || n.AlterID != 0 || n.Method != "" || n.Flow != "" || n.Username != "" || n.Password != "pw" ||
			n.Network != "ws" || n.Security != "tls" || n.Path != vmn.Path || n.SNI != vmn.SNI {
			t.Fatalf("service=%v: after switching to trojan: %+v", service, n)
		}
		f = h.editNode(vmn.ID) // trojan -> socks: transport and security reset
		selectValue(t, f, "protocol", "socks")
		h.submit("to socks")
		n = storedNode(t, st, vmn.ID)
		if n.Network != "tcp" || n.Security != "none" || n.Path != "" || n.Host != "" || n.SNI != "" || n.Fingerprint != "" || n.ALPN != "" {
			t.Fatalf("service=%v: after switching to socks: %+v", service, n)
		}
	}
}

// ---------------------------------------------------------------- server inbounds

func storedInbound(t *testing.T, st *config.Store, id string) *config.InboundProfile {
	t.Helper()
	for _, p := range st.Inbounds() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("inbound %s not stored", id)
	return nil
}

func (h *harness) editInbound(id string) *form {
	h.t.Helper()
	h.a.refresh()
	for _, p := range h.a.snap.inbounds {
		if p.ID == id {
			h.a.Push(inboundForm(p))
			h.render()
			return h.form()
		}
	}
	h.t.Fatalf("inbound %s not in the snapshot", id)
	return nil
}

// TestInboundFormRoundTrip: every protocol / security / transport of the
// server inbound library survives a no-op save unchanged, and its optional
// fields can be cleared.
func TestInboundFormRoundTrip(t *testing.T) {
	dir := t.TempDir()
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		var ids []string
		for _, proto := range xray.InboundProtocols {
			for _, sec := range xray.InboundSecurities(proto) {
				for _, nw := range xray.InboundTransports(proto, sec) {
					p := &config.InboundProfile{Name: proto + "-" + sec + "-" + nw, InboundSpec: config.InboundSpec{
						Protocol: proto, Port: 2083, Network: nw, Security: sec,
						Password: " p w ", Path: "/p", Host: "h.example.com",
						CertFile: filepath.Join(dir, "c.pem"), KeyFile: filepath.Join(dir, "k.pem"), ALPN: "http/1.1,h2", PinCert: true,
						RealityDest: "www.example.com:443", RealityServerNames: "a.example.com,b.example.com", RealityShortID: "abcd",
						ConnectAddress: "cdn.example.com", ConnectPort: 443, Fingerprint: "qq",
					}}
					switch sec {
					case "tls":
						p.SNI = "tls.example.com"
					case "reality":
						p.SNI = "b.example.com"
					}
					if proto == "shadowsocks" {
						p.Password = ""
					}
					res, err := eng.SaveInbound(context.Background(), p)
					if err != nil {
						t.Fatalf("%s: %v", p.Name, err)
					}
					ids = append(ids, res.Inbound.ID)
				}
			}
		}
		for _, id := range ids {
			before := mustJSON(t, storedInbound(t, st, id))
			h.editInbound(id)
			h.submit(id)
			if after := mustJSON(t, storedInbound(t, st, id)); after != before {
				t.Errorf("service=%v: inbound changed by a no-op save\nbefore %s\nafter  %s", service, before, after)
			}
		}

		// clearing the optional fields of a VLESS + TLS + ws entry
		var id string
		for _, p := range st.Inbounds() {
			if p.Name == "vless-tls-ws" {
				id = p.ID
			}
		}
		f := h.editInbound(id)
		for _, k := range []string{"port", "host", "sni", "connect_address", "connect_port"} {
			f.get(k).input.SetValue("")
		}
		selectValue(t, f, "alpn", "")
		selectValue(t, f, "fp", "")
		f.get("pin_cert").on = false
		h.submit("clear inbound")
		p := storedInbound(t, st, id)
		if p.Port != 0 || p.Host != "" || p.SNI != "" || p.ConnectAddress != "" || p.ConnectPort != 0 || p.ALPN != "" || p.Fingerprint != "" || p.PinCert {
			t.Fatalf("service=%v: optional inbound fields not cleared: %+v", service, p)
		}
	}
}

// ---------------------------------------------------------------- server form

// TestServerFormRoundTrip: auto REALITY, auto none, Xray off and a copied
// library inbound survive a no-op save unchanged; toggles can be switched off.
func TestServerFormRoundTrip(t *testing.T) {
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		ctx := context.Background()
		res, err := eng.SaveInbound(ctx, &config.InboundProfile{Name: "trojan-ws", InboundSpec: config.InboundSpec{
			Protocol: "trojan", Security: "tls", Network: "ws", CertFile: "/x/c.pem", KeyFile: "/x/k.pem", ConnectAddress: "cdn.example.com", ConnectPort: 443}})
		if err != nil {
			t.Fatal(err)
		}
		mk := func(name string, port int, o ctl.ServerOptions) string {
			o.Name, o.APIPort, o.WGPort = ctl.Ptr(name), ctl.Ptr(port), ctl.Ptr(port+100)
			o.AutoStart = ctl.Ptr(true)
			v, err := eng.CreateServer(ctx, o)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			id := v.Instance.ID
			if err := st.Update(func(d *config.Data) error {
				in := d.Instance(id)
				in.Server.Peers = append(in.Server.Peers, config.Peer{Name: "c1", PublicKey: "pk-" + name, IP: "10.66.0.2"})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			return id
		}
		ids := []string{
			mk("auto", 7601, ctl.ServerOptions{MTU: ctl.Ptr(1380), XrayPort: ctl.Ptr(9443), RealityDest: ctl.Ptr("www.example.com:443"), RealitySNI: ctl.Ptr("www.example.com")}),
			mk("plain", 7602, ctl.ServerOptions{XrayPort: ctl.Ptr(9444), XraySecurity: ctl.Ptr("none"), Subnet: ctl.Ptr("10.77.0.0/24")}),
			mk("off", 7603, ctl.ServerOptions{XrayEnabled: ctl.Ptr(false), XrayPort: ctl.Ptr(9445)}),
			mk("copy", 7604, ctl.ServerOptions{XrayPort: ctl.Ptr(9446), Inbound: ctl.Ptr(res.Inbound.ID)}),
		}
		for _, id := range ids {
			before, _ := st.Instance(id)
			h.a.refresh()
			cur, _ := h.a.instance(id)
			h.a.Push(serverForm(h.a, cur))
			h.render()
			h.submit(cur.Name)
			after, _ := st.Instance(id)
			if b, a := instJSON(t, before), instJSON(t, after); a != b {
				t.Errorf("service=%v %s: changed by a no-op save\nbefore %s\nafter  %s", service, cur.Name, b, a)
			}
		}
		// switching toggles off is saved
		h.a.refresh()
		cur, _ := h.a.instance(ids[0])
		h.a.Push(serverForm(h.a, cur))
		f := h.form()
		f.get("autostart").on = false
		f.get("xray").on = false
		h.submit("toggles off")
		after, _ := st.Instance(ids[0])
		if after.AutoStart || after.Server.XrayEnabled || after.Server.XrayPort != 9443 || after.Server.RealitySNI != "www.example.com" {
			t.Fatalf("service=%v: toggles: %+v", service, after.Server)
		}
	}
}

// ---------------------------------------------------------------- client form

// TestClientFormRoundTrip: direct (with a relay chain kept from an earlier Xray
// setup), Xray with a chain and Xray without one survive a no-op save
// unchanged; the fingerprint and auto-start can be cleared.
func TestClientFormRoundTrip(t *testing.T) {
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		var nodeIDs []string
		mk := func(name string, mode config.Mode, chain bool, port int) string {
			in, err := core.NewClientInstance()
			if err != nil {
				t.Fatal(err)
			}
			in.Name, in.Interface, in.AutoStart = name, "awg"+name, true
			cc := in.Client
			cc.ServerHost, cc.APIPort, cc.Token, cc.Mode, cc.LocalPort = "2001:db8::1", 7700, "tok-"+name, mode, port
			cc.Fingerprint = "ab" + fmt.Sprintf("%062x", port)
			cc.Received = &config.ReceivedConfig{Address: "10.66.0.2/24", ServerIP: "10.66.0.1", Subnet: "10.66.0.0/24",
				ServerPublicKey: "spk", PresharedKey: "psk", WGPort: 51820, MTU: 1280, Keepalive: 25,
				Xray: &config.XrayParams{Port: 8443, Protocol: "vless", UUID: xray.NewUUID(), Security: "reality", PublicKey: "pbk", SNI: "www.microsoft.com", ShortID: "ab"}}
			if chain {
				cc.Chain = append([]string{}, nodeIDs...)
			}
			if err := st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, in); return nil }); err != nil {
				t.Fatal(err)
			}
			return in.ID
		}
		if err := st.Update(func(d *config.Data) error {
			for i := 0; i < 2; i++ {
				n := &config.Node{ID: config.NewID(), Name: fmt.Sprintf("n%d", i), Protocol: "socks", Address: "127.0.0.1", Port: 21080 + i}
				d.Nodes = append(d.Nodes, n)
				nodeIDs = append(nodeIDs, n.ID)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		ids := []string{
			mk("1", config.ModeDirect, true, 51831),
			mk("2", config.ModeXray, true, 51832),
			mk("3", config.ModeXray, false, 51833),
		}
		for _, id := range ids {
			before, _ := st.Instance(id)
			h.a.refresh()
			cur, _ := h.a.instance(id)
			h.a.Push(clientForm(h.a, cur))
			h.render()
			h.submit(cur.Name)
			after, _ := st.Instance(id)
			if b, a := instJSON(t, before), instJSON(t, after); a != b {
				t.Errorf("service=%v %s: changed by a no-op save\nbefore %s\nafter  %s", service, cur.Name, b, a)
			}
		}
		h.a.refresh()
		cur, _ := h.a.instance(ids[1])
		h.a.Push(clientForm(h.a, cur))
		f := h.form()
		f.get("fp").input.SetValue("")
		f.get("autostart").on = false
		h.submit("clear client")
		after, _ := st.Instance(ids[1])
		if after.Client.Fingerprint != "" || after.AutoStart || len(after.Client.Chain) != 2 {
			t.Fatalf("service=%v: client after clearing: %+v", service, after.Client)
		}
	}
}

// ---------------------------------------------------------------- settings

// TestSettingsFormRoundTrip: a no-op save keeps every setting as stored (an
// empty log level or language stays empty) and does not fail on a configured
// path that no longer exists; a changed setting is saved, and a path can be cleared.
func TestSettingsFormRoundTrip(t *testing.T) {
	for _, service := range []bool{false, true} {
		h, eng := newHarness(t, service)
		st := eng.Store
		dir := t.TempDir()
		wgPath := filepath.Join(dir, "wg")
		if err := os.WriteFile(wgPath, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		gone := filepath.Join(dir, "removed", "xray")
		if err := st.Update(func(d *config.Data) error {
			d.Settings = config.Settings{XrayPath: gone, WGPath: wgPath, XrayLogLevel: "", Language: ""}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := mustJSON(t, st.Settings())
		h.a.refresh()
		h.a.Push(settingsForm(h.a))
		h.render()
		h.submit("settings")
		if after := mustJSON(t, st.Settings()); after != before {
			t.Fatalf("service=%v: settings changed by a no-op save\nbefore %s\nafter  %s", service, before, after)
		}

		h.a.Push(settingsForm(h.a))
		selectValue(t, h.form(), "loglevel", "debug")
		h.submit("log level")
		if s := st.Settings(); s.XrayLogLevel != "debug" || s.XrayPath != gone || s.WGPath != wgPath {
			t.Fatalf("service=%v: after changing the log level: %+v", service, s)
		}

		h.a.Push(settingsForm(h.a))
		h.form().get("xray").input.SetValue("")
		h.form().get("wg").input.SetValue("")
		h.submit("clear paths")
		if s := st.Settings(); s.XrayPath != "" || s.WGPath != "" || s.XrayLogLevel != "debug" {
			t.Fatalf("service=%v: after clearing the paths: %+v", service, s)
		}
	}
}
