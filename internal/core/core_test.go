package core

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

func TestAllocateIP(t *testing.T) {
	p := netip.MustParsePrefix("10.66.0.0/30") // .1 服务端，.2 唯一可分配，.3 广播
	a, err := allocateIP(p, map[string]bool{})
	if err != nil || a.String() != "10.66.0.2" {
		t.Fatalf("got %v %v", a, err)
	}
	if _, err := allocateIP(p, map[string]bool{"10.66.0.2": true}); err == nil {
		t.Fatal("expected exhaustion")
	}
}

// TestRegisterFlow 端到端：真实 HTTPS 服务 + 客户端注册，校验鉴权、指纹固定、IP 分配与幂等性。
func TestRegisterFlow(t *testing.T) {
	dir := t.TempDir()
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	eng := NewOffline(st)
	srv, err := NewServerInstance()
	if err != nil {
		t.Fatal(err)
	}
	srv.Name, srv.Interface = "s", "awg0"
	if err := st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, srv); return nil }); err != nil {
		t.Fatal(err)
	}
	port, _ := freePort()
	s, err := api.Start(port, srv.Server.TLSCert, srv.Server.TLSKey, &registrar{e: eng, id: srv.ID}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	_, pub, _ := wg.GenerateKeyPair()
	ctx := context.Background()
	req := api.RegisterRequest{Token: srv.Server.Token, Name: "c1", PublicKey: pub}

	// 错误令牌
	bad := req
	bad.Token = "wrong"
	if _, _, err := api.Register(ctx, "127.0.0.1", port, "", bad, nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401, got %v", err)
	}
	// 指纹不匹配
	if _, _, err := api.Register(ctx, "127.0.0.1", port, strings.Repeat("ab", 32), req, nil); err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("expected pin mismatch, got %v", err)
	}
	// TOFU 成功
	rc, fp, err := api.Register(ctx, "127.0.0.1", port, "", req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fp != srv.Server.Fingerprint {
		t.Fatalf("fingerprint %s != %s", fp, srv.Server.Fingerprint)
	}
	if rc.Address != "10.66.0.2/24" || rc.ServerIP != "10.66.0.1" || rc.Xray == nil || rc.Xray.PublicKey != srv.Server.RealityPublicKey {
		t.Fatalf("unexpected config %+v", rc)
	}
	// 固定指纹后再次注册：幂等，地址不变
	rc2, _, err := api.Register(ctx, "127.0.0.1", port, fp, req, nil)
	if err != nil || rc2.Address != rc.Address || rc2.PresharedKey != rc.PresharedKey {
		t.Fatalf("re-register: %+v %v", rc2, err)
	}
	// 第二个客户端拿到下一个地址
	_, pub2, _ := wg.GenerateKeyPair()
	req.PublicKey = pub2
	rc3, _, err := api.Register(ctx, "127.0.0.1", port, fp, req, nil)
	if err != nil || rc3.Address != "10.66.0.3/24" {
		t.Fatalf("second client: %+v %v", rc3, err)
	}
	// the desired WireGuard config has both peers, and each registration
	// bumped the generation
	d := st.Snapshot()
	nd, err := buildDesired(d, d.Instance(srv.ID))
	if err != nil {
		t.Fatal(err)
	}
	b := nd.conf.Render(false)
	if strings.Count(b, "[Peer]") != 2 || !strings.Contains(b, "AllowedIPs = 10.66.0.3/32") {
		t.Fatalf("server conf:\n%s", b)
	}
	if g := d.Instance(srv.ID).Generation; g != 2 { // two new peers (re-registering changes nothing)
		t.Fatalf("generation %d, want 2", g)
	}
	// remove a peer (by public key)
	if _, err := eng.RemovePeer(ctx, srv.ID, pub); err != nil {
		t.Fatal(err)
	}
	in, _ := st.Instance(srv.ID)
	if len(in.Server.Peers) != 1 {
		t.Fatalf("peers after remove: %d", len(in.Server.Peers))
	}
	// 重置令牌后旧令牌失效
	if _, err := eng.RegenerateToken(ctx, srv.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := api.Register(ctx, "127.0.0.1", port, fp, req, nil); err == nil {
		t.Fatal("old token should be rejected")
	}
}

// TestFetchClientConfig 通过引擎的客户端流程获取配置并持久化指纹。
func TestFetchClientConfig(t *testing.T) {
	dir := t.TempDir()
	st, _ := config.Open(dir)
	eng := NewOffline(st)
	srv, _ := NewServerInstance()
	srv.Name, srv.Interface = "s", "awg0"
	cli, _ := NewClientInstance()
	cli.Name, cli.Interface = "c", "awg1"
	port, _ := freePort()
	cli.Client.ServerHost, cli.Client.APIPort, cli.Client.Token = "127.0.0.1", port, srv.Server.Token
	_ = st.Update(func(d *config.Data) error { d.Instances = append(d.Instances, srv, cli); return nil })
	s, err := api.Start(port, srv.Server.TLSCert, srv.Server.TLSKey, &registrar{e: eng, id: srv.ID}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := eng.FetchClientConfig(context.Background(), cli.ID, ctl.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pinned || res.Address != "10.66.0.2/24" {
		t.Fatalf("fetch result %+v", res)
	}
	in, _ := st.Instance(cli.ID)
	if in.Client.Received == nil || in.Client.Fingerprint != srv.Server.Fingerprint {
		t.Fatalf("client not updated: %+v", in.Client)
	}
}
