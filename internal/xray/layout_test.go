package xray

import (
	"strings"
	"testing"

	"advancedwg/internal/config"
)

func clientLayout(t *testing.T, chain []*config.Node) *Layout {
	t.Helper()
	b, err := BuildClientConfig(ClientParams{
		LocalPort: 51821, WGPort: 51820, ServerHost: "srv.example.com", APIPort: 18000,
		Server: config.XrayParams{Port: 8443, UUID: "11111111-2222-4333-8444-555555555555", Security: "reality", PublicKey: "pk", SNI: "www.microsoft.com", ShortID: "ab"},
		Chain:  chain,
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := ParseLayout(b)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func testChain() []*config.Node {
	return []*config.Node{
		{Name: "first", Protocol: "shadowsocks", Address: "1.1.1.1", Port: 1, Method: "aes-128-gcm", Password: "p"},
		{Name: "second", Protocol: "trojan", Address: "2.2.2.2", Port: 2, Password: "p", Security: "tls"},
	}
}

func actualOf(l *Layout) *Actual {
	a := &Actual{Inbounds: l.Inbounds}
	for _, it := range l.Outbounds {
		a.Outbounds = append(a.Outbounds, Item{Tag: it.Tag, Deps: it.Deps})
	}
	for _, it := range l.Rules {
		a.Rules = append(a.Rules, it.Tag)
	}
	return a
}

func tagOf(l *Layout, logical string) string {
	for _, it := range l.Outbounds {
		if Logical(it.Tag) == logical {
			return it.Tag
		}
	}
	return ""
}

// Building the same desired state twice gives identical tags, and reconciling
// a running xray that already matches needs no ado/rmo at all.
func TestReconcileNoopWhenUnchanged(t *testing.T) {
	a := clientLayout(t, testChain())
	b := clientLayout(t, testChain())
	ao, ar := a.TagSet()
	bo, br := b.TagSet()
	if strings.Join(ao, ",") != strings.Join(bo, ",") || strings.Join(ar, ",") != strings.Join(br, ",") || a.Static != b.Static {
		t.Fatal("tags are not deterministic")
	}
	for _, tag := range ao {
		if !Managed(tag) {
			t.Fatalf("tag %q is not of the form logical#hash", tag)
		}
	}
	if ops := Reconcile(b, actualOf(a)); !ops.Empty() {
		t.Fatalf("expected no ops, got %+v", ops)
	}
}

// Changing the first hop changes the tag of every outbound that dials through
// it (chain-1 -> chain-2 -> to-server) and of the rule; reconciling adds the
// new ones dependencies-first, then swaps the rule, then removes the old ones
// dependents-first.
func TestReconcileFirstHopChangePropagates(t *testing.T) {
	old := clientLayout(t, testChain())
	ch := testChain()
	ch[0].Password = "changed"
	nw := clientLayout(t, ch)
	for _, l := range []string{"chain-1", "chain-2", "to-server"} {
		if tagOf(old, l) == tagOf(nw, l) {
			t.Fatalf("%s tag did not change", l)
		}
	}
	if tagOf(old, "block") != tagOf(nw, "block") {
		t.Fatal("unrelated outbound tag changed")
	}
	if old.Static != nw.Static {
		t.Fatal("static part must not change when only a hop changes")
	}
	ops := Reconcile(nw, actualOf(old))
	var added []string
	for _, it := range ops.AddOutbounds {
		added = append(added, Logical(it.Tag))
	}
	if strings.Join(added, ",") != "chain-1,chain-2,to-server" {
		t.Fatalf("add order %v", added)
	}
	var removed []string
	for _, tg := range ops.RemoveOutbounds {
		removed = append(removed, Logical(tg))
	}
	if strings.Join(removed, ",") != "to-server,chain-2,chain-1" {
		t.Fatalf("remove order %v", removed)
	}
	if len(ops.AddRules) != 1 || len(ops.RemoveRules) != 1 {
		t.Fatalf("rules: %+v", ops)
	}
}

// An outbound removed behind our back (e.g. with `xray api rmo`) is added again.
func TestReconcileRestoresMissingOutbound(t *testing.T) {
	l := clientLayout(t, testChain())
	a := actualOf(l)
	missing := tagOf(l, "chain-2")
	var keep []Item
	for _, it := range a.Outbounds {
		if it.Tag != missing {
			keep = append(keep, it)
		}
	}
	a.Outbounds = append(keep, Item{Tag: "api"}) // unmanaged tags are left alone
	ops := Reconcile(l, a)
	if len(ops.AddOutbounds) != 1 || ops.AddOutbounds[0].Tag != missing || len(ops.RemoveOutbounds) != 0 {
		t.Fatalf("ops %+v", ops)
	}
}

func TestStaticChangesWithInbound(t *testing.T) {
	a := clientLayout(t, nil)
	b, _ := BuildClientConfig(ClientParams{
		LocalPort: 51999, WGPort: 51820, ServerHost: "srv.example.com", APIPort: 18000,
		Server: config.XrayParams{Port: 8443, UUID: "11111111-2222-4333-8444-555555555555", Security: "reality", PublicKey: "pk", SNI: "www.microsoft.com", ShortID: "ab"},
	})
	lb, _ := ParseLayout(b)
	if a.Static == lb.Static {
		t.Fatal("changing the local port must change the static part")
	}
}
