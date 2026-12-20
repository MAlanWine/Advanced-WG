package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
	"advancedwg/internal/wg"
)

// inboundCommands exercises the inbound command group and server --inbound
// against r (offline or through the service).
func inboundCommands(t *testing.T, r *runner) {
	t.Helper()
	// library CRUD
	res := r.want(0, "inbound", "add", "vm-ws", "--protocol", "vmess", "--network", "ws", "--port", "9443", "--json")
	saved := decode[inboundSaveOut](t, res.out)
	if saved.Inbound.ID == "" || saved.Inbound.Protocol != "vmess" || saved.Inbound.Network != "ws" || !saved.Inbound.HasCredentials ||
		!strings.HasPrefix(saved.Inbound.Path, "/") || saved.Inbound.Port != 9443 {
		t.Fatalf("inbound add: %s", res.out)
	}
	r.want(0, "inbound", "create", "--name", "ss", "--protocol", "shadowsocks", "--method", "2022-blake3-aes-256-gcm")
	r.want(8, "inbound", "add", "VM-WS", "--protocol", "vmess")
	r.want(2, "inbound", "add", "x", "--protocol", "vless", "--network", "kcp")
	r.want(2, "inbound", "add", "x", "--protocol", "vless", "--security", "tls", "--cert-file", "c", "--key-file", "k", "--alpn", "h3")
	r.want(2, "inbound", "add", "auto", "--protocol", "vmess")
	r.want(2, "inbound", "add", "--name", "x")
	res = r.want(0, "inbound", "add", "tls", "--protocol", "trojan", "--security", "tls",
		"--cert-file", filepath.Join(t.TempDir(), "missing.pem"), "--key-file", filepath.Join(t.TempDir(), "missing.key"))
	if !strings.Contains(res.err, "warning: ") || !strings.Contains(res.err, "missing.pem") {
		t.Errorf("unreadable certificate should warn: %q", res.err)
	}
	res = r.want(0, "inbound", "list", "--json")
	list := decode[[]inboundOut](t, res.out)
	if len(list) != 3 {
		t.Fatalf("inbound list: %s", res.out)
	}
	res = r.want(0, "inbound", "show", "ss", "--json")
	ss := decode[inboundOut](t, res.out)
	if ss.Method != "2022-blake3-aes-256-gcm" || !ss.HasCredentials || strings.Contains(res.out, `"password"`) {
		t.Fatalf("inbound show: %s", res.out)
	}
	r.want(0, "inbound", "list")
	r.want(0, "inbound", "show", saved.Inbound.ID)
	r.want(3, "inbound", "show", "nope")
	r.want(2, "inbound", "set", "ss")
	r.want(2, "inbound", "delete", "tls")
	r.want(0, "inbound", "rm", "tls", "--yes")
	r.want(3, "inbound", "info", "tls")

	// server copies an entry
	res = r.want(0, "server", "create", "s1", "--api-port", strconv.Itoa(freePort(t)), "--wg-port", strconv.Itoa(freePort(t)),
		"--inbound", "vm-ws", "--json")
	mo := decode[mutationOut](t, res.out)
	x := mo.Instance.Server.Xray
	if !x.Enabled || x.Port != 9443 || x.Inbound == nil || x.Inbound.Protocol != "vmess" || x.Inbound.CopiedFrom != "vm-ws" ||
		x.RealityPublicKey != "" || x.Security != "none" {
		t.Fatalf("server create --inbound: %s", res.out)
	}
	if strings.Contains(res.out, `"uuid"`) || strings.Contains(res.out, "private_key") {
		t.Fatal("server output leaks inbound secrets")
	}
	res = r.want(0, "server", "show", "s1")
	if !strings.Contains(res.out, "vmess + ws + none") || !strings.Contains(res.out, "copied from: vm-ws") {
		t.Errorf("server show lacks the inbound summary: %s", res.out)
	}
	// later edits of the entry do not change the server; set lists who keeps a copy
	res = r.want(0, "inbound", "set", "vm-ws", "--path", "/changed", "--json")
	if so := decode[inboundSaveOut](t, res.out); len(so.CopiedBy) != 1 || so.CopiedBy[0] != "s1" || so.Inbound.Path != "/changed" {
		t.Fatalf("inbound set: %s", res.out)
	}
	res = r.want(0, "server", "show", "s1", "--json")
	if so := decode[instanceOut](t, res.out); so.Server.Xray.Inbound.Path == "/changed" {
		t.Fatal("the server's copy followed the library entry")
	}
	r.want(3, "server", "set", "s1", "--inbound", "nope")
	r.want(2, "server", "set", "s1", "--inbound", "")
	r.want(0, "server", "set", "s1", "--inbound", "ss")
	res = r.want(0, "server", "set", "s1", "--inbound", "auto", "--json")
	if ms := decode[mutationOut](t, res.out); ms.Instance.Server.Xray.Inbound != nil || ms.Instance.Server.Xray.Security != "reality" {
		t.Fatalf("--inbound auto: %s", res.out)
	}
	// deleting the entry keeps the server's copy
	r.want(0, "server", "set", "s1", "--inbound", "vm-ws")
	r.want(0, "inbound", "delete", "vm-ws", "--yes")
	res = r.want(0, "server", "show", "s1", "--json")
	if so := decode[instanceOut](t, res.out); so.Server.Xray.Inbound == nil || so.Server.Xray.Inbound.CopiedFrom != "vm-ws" {
		t.Fatalf("copy lost with the entry: %s", res.out)
	}
	// help
	res = r.want(0, "inbound", "--help")
	if !strings.Contains(res.out, "Exit codes") || !strings.Contains(res.out, "--connect-address") {
		t.Errorf("inbound help: %s", res.out)
	}
	res = r.want(0, "help", "server")
	if !strings.Contains(res.out, "--inbound") {
		t.Error("server help lacks --inbound")
	}
}

func TestInboundOffline(t *testing.T) {
	data := t.TempDir()
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", data}}
	inboundCommands(t, r)

	// a server with clients prints the "fetch again" note when the
	// parameters its clients receive change
	st, err := config.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	_, pub, _ := wg.GenerateKeyPair()
	if err := st.Update(func(d *config.Data) error {
		for _, in := range d.Instances {
			if in.Name == "s1" {
				in.Server.Peers = append(in.Server.Peers, config.Peer{Name: "c", PublicKey: pub, IP: "10.66.0.2", CreatedAt: time.Now()})
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	res := r.want(0, "server", "set", "s1", "--inbound", "ss", "--json")
	if ms := decode[mutationOut](t, res.out); len(ms.Warnings) != 1 || !strings.Contains(ms.Warnings[0], "client fetch") ||
		!strings.Contains(res.err, "note: ") {
		t.Fatalf("refetch note: %s %s", res.out, res.err)
	}
	res = r.want(0, "server", "set", "s1", "--mtu", "1400")
	if strings.Contains(res.err, "client fetch") {
		t.Errorf("note without a parameter change: %s", res.err)
	}
	// a plaintext VLESS inbound warns when copied
	r.want(0, "inbound", "add", "plain", "--protocol", "vless", "--security", "none")
	res = r.want(0, "server", "set", "s1", "--inbound", "plain")
	if !strings.Contains(res.err, "warning: ") {
		t.Errorf("plaintext warning expected: %q", res.err)
	}
}

func TestInboundThroughService(t *testing.T) {
	ep, _ := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}}
	inboundCommands(t, r)

	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		t.Log("XRAY_BIN not set: the fetch part is skipped")
		return
	}
	// a client fetching from a server with a copied inbound gets its
	// parameters; after a switch the server says clients must fetch again
	r.want(0, "settings", "set", "--xray-path", bin)
	apiPort := freePort(t)
	r.want(0, "inbound", "add", "ss-tcp", "--protocol", "shadowsocks", "--port", strconv.Itoa(freePort(t)))
	r.want(0, "server", "create", "s2", "--api-port", strconv.Itoa(apiPort), "--wg-port", strconv.Itoa(freePort(t)),
		"--subnet", "10.67.0.0/24", "--inbound", "ss-tcp")
	r.want(0, "instance", "start", "s2")
	join := strings.TrimSpace(r.want(0, "server", "join-url", "s2", "--host", "127.0.0.1").out)
	res := r.want(0, "client", "create", "c1", "--join", join, "--mode", "xray", "--local-port", strconv.Itoa(freePort(t)), "--fetch", "--json")
	co := decode[mutationOut](t, res.out)
	if rx := co.Instance.Client.Received; rx == nil || rx.Xray == nil || rx.Xray.Protocol != "shadowsocks" || rx.Xray.Network != "tcp" {
		t.Fatalf("client fetch: %s", res.out)
	}
	res = r.want(0, "server", "set", "s2", "--inbound", "auto", "--json")
	ms := decode[mutationOut](t, res.out)
	if len(ms.Warnings) != 1 || !strings.Contains(ms.Warnings[0], "client fetch") || ms.Apply == nil || ms.Apply.ApplyMethod != ctl.ApplyRestart {
		t.Fatalf("server set --inbound auto: %s", res.out)
	}
	res = r.want(0, "client", "fetch", "c1", "--json")
	co = decode[mutationOut](t, res.out)
	if rx := co.Instance.Client.Received.Xray; rx.Protocol != "vless" || rx.Security != "reality" {
		t.Fatalf("refetch: %s", res.out)
	}
}
