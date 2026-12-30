package core

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// The error of a fetch that failed inside the relay chain says so, names the
// hops, and tells how to test the nodes or clear the chain, in both languages.
func TestChainFetchErrorText(t *testing.T) {
	port, err := freePort() // nothing listens here: the probe fails
	if err != nil {
		t.Fatal(err)
	}
	nodes := []*config.Node{
		{Name: "hop one", Protocol: "socks", Address: "127.0.0.1", Port: port},
		{Name: "n2", Protocol: "vless", Address: "2001:db8::1", Port: 443},
	}
	base := errors.New(`cannot reach server: Post "https://vpn.example.com:7600/v1/register": EOF`)
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		i18n.SetLang(lang)
		err := chainFetchError("my client", nodes, "vpn.example.com:7600", base)
		i18n.SetLang(i18n.EN)
		if ctl.CodeOf(err) != ctl.CodeNetwork || ctl.ExitCode(err) != ctl.ExitNetwork {
			t.Fatalf("%s: code %s", lang, ctl.CodeOf(err))
		}
		msg := err.Error()
		for _, want := range []string{
			"hop one [socks 127.0.0.1:", "n2 [vless [2001:db8::1]:443]", "vpn.example.com:7600", "EOF",
			`advanced-wg node test "hop one"`, `advanced-wg client set "my client" --chain ""`, `advanced-wg logs "my client"`,
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: message lacks %q:\n%s", lang, want, msg)
			}
		}
		wantWords := map[string][]string{
			i18n.EN: {"through the relay chain", "not only at the server", "does not accept TCP connections"},
			i18n.ZH: {"经由代理链", "不一定是服务端的问题", "无法建立 TCP 连接"},
		}[lang]
		for _, w := range wantWords {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: message lacks %q:\n%s", lang, w, msg)
			}
		}
		if strings.Contains(msg, "..") || strings.Contains(msg, "。。") {
			t.Errorf("%s: doubled sentence end:\n%s", lang, msg)
		}
		if !errors.Is(err, base) {
			t.Errorf("%s: the cause is not wrapped", lang)
		}
	}

	// a first hop that accepts TCP points further along the chain
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	nodes[0].Port = l.Addr().(*net.TCPAddr).Port
	msg := chainFetchError("c1", nodes, "vpn.example.com:7600", base).Error()
	if !strings.Contains(msg, "accepts TCP connections") || !strings.Contains(msg, "credentials, a later hop, or the server") {
		t.Errorf("reachable first hop not explained:\n%s", msg)
	}
}

// With real xray: a fetch through a relay chain whose first hop is down fails
// with the chain error (also over IPC), and the temporary xray's own log
// lines are in the instance log.
func TestFetchThroughDeadChainRealXray(t *testing.T) {
	bin := os.Getenv("XRAY_BIN")
	if bin == "" {
		t.Skip("XRAY_BIN not set")
	}
	svcLog := &lockedBuf{}
	env := newRTEnv(t, bin, func(o *Options) { o.Mirror = svcLog })
	dead, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	var nid string
	if err := env.st.Update(func(d *config.Data) error {
		n := &config.Node{ID: config.NewID(), Name: "dead-hop", Protocol: "socks", Address: "127.0.0.1", Port: dead}
		d.Nodes = append(d.Nodes, n)
		nid = n.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	in := env.addClient(config.ModeXray, []string{nid})
	for _, viaIPC := range []bool{false, true} {
		var c ctl.Controller = env.e
		if viaIPC {
			c = serveCtl(t, env.e)
		}
		_, err := c.FetchClientConfig(context.Background(), in.ID, ctl.FetchOptions{})
		if err == nil {
			t.Fatal("fetch through a dead relay chain succeeded")
		}
		if ctl.CodeOf(err) != ctl.CodeNetwork {
			t.Fatalf("ipc=%v: code %s: %v", viaIPC, ctl.CodeOf(err), err)
		}
		msg := err.Error()
		for _, want := range []string{"relay chain", "dead-hop [socks 127.0.0.1:", "node test dead-hop", `client set c1 --chain ""`,
			"does not accept TCP connections", "advanced-wg logs c1"} {
			if !strings.Contains(msg, want) {
				t.Errorf("ipc=%v: error lacks %q:\n%s", viaIPC, want, msg)
			}
		}
	}
	logs := env.logs(in.ID)
	for _, want := range []string{"fetching config through the relay chain: this host -> dead-hop", "[relay-chain xray] ",
		"temporary xray for the relay chain started", "temporary xray for the relay chain stopped"} {
		if !strings.Contains(logs, want) {
			t.Errorf("instance log lacks %q:\n%s", want, logs)
		}
	}
	t.Logf("instance log:\n%s", logs)
	// the service log (mirror) gets the same lines, tagged with the instance
	sl := svcLog.String()
	for _, want := range []string{"[c1] [relay-chain xray] ", "[c1] cannot fetch the config through the relay chain", "failed to process outbound traffic"} {
		if !strings.Contains(sl, want) {
			t.Errorf("service log lacks %q:\n%s", want, sl)
		}
	}
}
