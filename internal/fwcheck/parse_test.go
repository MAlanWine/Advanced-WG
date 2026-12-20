package fwcheck

import (
	"strings"
	"testing"
)

func TestParseIptables(t *testing.T) {
	tests := []struct {
		name       string
		save       string
		v6         bool
		want       verdict
		dropRule   string // expected dropBy.rule ("" = policy)
		dropChain  string
		packets    int64
		docker     string
		dockerUser bool
	}{
		{name: "ufw incident: policy DROP, icmp accepted, no route rule", save: ufwIncidentSave,
			want: vDrop, dropChain: "FORWARD", packets: 76},
		{name: "ufw with route allow rule", save: ufwFixedSave, want: vAccept},
		{name: "ufw reject (routed)", save: ufwRejectSave, want: vDrop,
			dropRule: "-A ufw-reject-forward -j REJECT --reject-with icmp-port-unreachable"},
		{name: "ufw6 incident", save: ufw6IncidentSave, v6: true, want: vDrop, dropChain: "FORWARD", packets: 12},
		{name: "docker host", save: dockerSave, want: vDrop, dropChain: "FORWARD", packets: 212,
			docker: "DOCKER-USER", dockerUser: true},
		{name: "docker host fixed in DOCKER-USER", save: dockerFixedSave, want: vAccept,
			docker: "DOCKER-USER", dockerUser: true},
		{name: "docker 28 layout", save: docker28Save, want: vDrop, dropChain: "FORWARD", packets: 5,
			docker: "DOCKER-USER", dockerUser: true},
		{name: "plain -i awg0 -o awg0 ACCEPT", save: plainAcceptSave, want: vAccept},
		{name: "wildcard awg+", save: plainWildcardSave, want: vAccept},
		{name: "-o awg0 without -i", save: plainOutOnlySave, want: vAccept},
		{name: "policy ACCEPT", save: policyAcceptSave, want: vAccept},
		{name: "policy DROP, other rules do not match", save: plainDropSave, want: vDrop, dropChain: "FORWARD", packets: 31},
		{name: "final REJECT rule", save: finalRejectSave, want: vDrop,
			dropRule: "-A FORWARD -j REJECT --reject-with icmp-host-prohibited"},
		{name: "conditional accept only", save: conditionalSave, want: vUnknown},
		{name: "conditional drop then accept", save: conditionalDropSave, want: vAccept},
		{name: "NFQUEUE", save: nfqueueSave, want: vUnknown},
		{name: "jump loop", save: loopSave, want: vUnknown},
		{name: "iptables -S format", save: iptablesSFormat, want: vDrop, dropChain: "FORWARD", packets: -1,
			docker: "DOCKER-USER", dockerUser: true},
		{name: "legacy drop", save: legacyDropSave, want: vDrop, dropChain: "FORWARD", packets: 9},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := parseIptables(tt.save, "awg0", tt.v6)
			if d.rs == nil {
				t.Fatal("no filter table parsed")
			}
			o := evaluate(d.rs, "FORWARD")
			if got := decide(o); got != tt.want {
				t.Fatalf("verdict = %d, want %d (outcome %+v)", got, tt.want, o)
			}
			if tt.want == vDrop {
				if o.dropBy.rule != tt.dropRule {
					t.Errorf("drop rule = %q, want %q", o.dropBy.rule, tt.dropRule)
				}
				if tt.dropRule == "" && (o.dropBy.chain != tt.dropChain || o.dropBy.packets != tt.packets) {
					t.Errorf("drop policy = %+v, want chain %s packets %d", o.dropBy, tt.dropChain, tt.packets)
				}
			}
			if d.dockerChain != tt.docker || d.dockerUser != tt.dockerUser {
				t.Errorf("docker = %q/%v, want %q/%v", d.dockerChain, d.dockerUser, tt.docker, tt.dockerUser)
			}
		})
	}
}

func TestParseIptablesEmptyAndWarning(t *testing.T) {
	if d := parseIptables("", "awg0", false); d.rs != nil {
		t.Error("empty output should have no filter table")
	}
	// legacy iptables-save with only a nat table: nothing filtered
	nat := "*nat\n:PREROUTING ACCEPT [0:0]\n:POSTROUTING ACCEPT [0:0]\n-A POSTROUTING -o eth0 -j MASQUERADE\nCOMMIT\n"
	if d := parseIptables(nat, "awg0", false); d.rs != nil {
		t.Error("nat-only output should have no filter table")
	}
	d := parseIptables(nftBackendWithLegacyWarning, "awg0", false)
	if !d.legacyWarn {
		t.Error("legacy warning not detected")
	}
	if got := decide(evaluate(d.rs, "FORWARD")); got != vAccept {
		t.Errorf("verdict = %d, want accept", got)
	}
}

func TestParseIptRuleMatches(t *testing.T) {
	tests := []struct {
		rule string
		v6   bool
		want tri
		act  action
	}{
		{"-A FORWARD -i awg0 -o awg0 -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -i awg0 -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -i awg+ -o awg+ -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -i wg+ -j ACCEPT", false, no, actAccept},
		{"-A FORWARD -i eth0 -o awg0 -j ACCEPT", false, no, actAccept},
		{"-A FORWARD ! -i awg0 -j ACCEPT", false, no, actAccept},
		{"-A FORWARD -i awg0 ! -o eth0 -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -p icmp -m icmp --icmp-type 8 -j ACCEPT", false, no, actAccept},
		{"-A FORWARD -p ipv6-icmp -m icmp6 --icmpv6-type 128 -j ACCEPT", true, no, actAccept},
		{"-A FORWARD ! -p icmp -j DROP", false, yes, actDrop},
		{"-A FORWARD -p tcp -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -p tcp -m tcp --dport 22 -j ACCEPT", false, maybe, actAccept},
		{"-A FORWARD -s 10.66.66.0/24 -j ACCEPT", false, maybe, actAccept},
		{"-A FORWARD -s 0.0.0.0/0 -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT", false, no, actAccept},
		{"-A FORWARD -m conntrack --ctstate NEW -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -m conntrack ! --ctstate INVALID -j ACCEPT", false, yes, actAccept},
		{"-A FORWARD -m state --state INVALID -j DROP", false, no, actDrop},
		{`-A FORWARD -i awg0 -m comment --comment "allow \"vpn\" clients" -j ACCEPT`, false, yes, actAccept},
		{`-A FORWARD -m limit --limit 3/min -j LOG --log-prefix "[FW DROP] "`, false, maybe, actNext},
		{"-A FORWARD -j ufw-before-forward", false, yes, actJump},
		{"-A FORWARD -g ufw-before-forward", false, yes, actGoto},
		{"-A FORWARD -j RETURN", false, yes, actReturn},
		{"-A FORWARD -i awg0 -o awg0", false, yes, actNext},
	}
	for _, tt := range tests {
		toks := tokenize(tt.rule)
		r := parseIptRule(tt.rule, toks[2:], "awg0", tt.v6)
		if r.match != tt.want || r.act != tt.act {
			t.Errorf("%s: match=%d act=%d, want match=%d act=%d", tt.rule, r.match, r.act, tt.want, tt.act)
		}
	}
}

func TestTokenize(t *testing.T) {
	got := tokenize(`-A X -m comment --comment "a \"b\" c" -j LOG --log-prefix "[UFW BLOCK] "`)
	want := []string{"-A", "X", "-m", "comment", "--comment", `a "b" c`, "-j", "LOG", "--log-prefix", "[UFW BLOCK] "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("tokenize = %q", got)
	}
}

func TestParseUFWStatus(t *testing.T) {
	tests := []struct {
		name           string
		out            string
		active         bool
		routed         string
		allow4, allow6 bool
	}{
		{"incident", ufwIncidentStatus, true, "deny", false, false},
		{"route allow", ufwFixedStatus, true, "deny", true, true},
		{"reject routed", ufwRejectStatus, true, "reject", false, false},
		{"inactive", ufwInactiveStatus, false, "", false, false},
		{"route allow in only", strings.Replace(ufwIncidentStatus, "22/tcp (v6)",
			"Anywhere                   ALLOW FWD   Anywhere on awg0\n22/tcp (v6)", 1), true, "deny", true, false},
		{"route allow to other iface", strings.Replace(ufwIncidentStatus, "22/tcp (v6)",
			"Anywhere on eth0           ALLOW FWD   Anywhere on awg0\n22/tcp (v6)", 1), true, "deny", false, false},
		{"route allow with port is conditional", strings.Replace(ufwIncidentStatus, "22/tcp (v6)",
			"22/tcp on awg0             ALLOW FWD   Anywhere on awg0\n22/tcp (v6)", 1), true, "deny", false, false},
		{"route deny first wins", strings.Replace(ufwFixedStatus, "51820/udp                  ALLOW IN    Anywhere\n",
			"51820/udp                  ALLOW IN    Anywhere\nAnywhere on awg0           DENY FWD    Anywhere on awg0\n", 1),
			true, "deny", false, true},
		{"numbered with comment", `Status: active

     To                         Action      From
     --                         ------      ----
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] Anywhere on awg0           ALLOW FWD   Anywhere on awg0           # advanced-wg
`, true, "", true, false},
		{"routed allow", strings.Replace(ufwIncidentStatus, "deny (routed)", "allow (routed)", 1), true, "allow", false, false},
		{"routed disabled", strings.Replace(ufwIncidentStatus, "deny (routed)", "disabled (routed)", 1), true, "disabled", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ok := parseUFWStatus(tt.out)
			if !ok {
				t.Fatal("not recognised")
			}
			if s.active != tt.active || s.routed != tt.routed {
				t.Errorf("active=%v routed=%q, want %v %q", s.active, s.routed, tt.active, tt.routed)
			}
			if got := s.routeAllows("awg0", false); got != tt.allow4 {
				t.Errorf("routeAllows v4 = %v, want %v", got, tt.allow4)
			}
			if got := s.routeAllows("awg0", true); got != tt.allow6 {
				t.Errorf("routeAllows v6 = %v, want %v", got, tt.allow6)
			}
		})
	}
	if _, ok := parseUFWStatus("ERROR: You need to be root to run this script\n"); ok {
		t.Error("error output must not parse")
	}
}

func TestNft(t *testing.T) {
	tests := []struct {
		name   string
		out    string
		v6     bool
		chains int // forward chains to evaluate
		drop   bool
		rule   string // expected drop rule ("" = policy)
	}{
		{"policy drop, no accept", nftDropRuleset, false, 1, true, ""},
		{"policy drop, no accept, v6", nftDropRuleset, true, 1, true, ""},
		{"iifname oifname accept", nftAcceptRuleset, false, 1, false, ""},
		{"anonymous sets", nftSetRuleset, false, 1, false, ""},
		{"wildcard with log", nftWildcardRuleset, false, 1, false, ""},
		{"jump to accepting chain", nftJumpRuleset, false, 1, false, ""},
		{"jump to chain without accept", nftJumpNoAcceptRuleset, false, 1, true, ""},
		{"final drop rule", nftFinalDropRuleset, false, 1, true, "counter packets 33 bytes 1980 drop"},
		{"ip table ignored for v6", nftFinalDropRuleset, true, 0, false, ""},
		{"dormant table", nftDormantRuleset, false, 0, false, ""},
		{"firewalld: unsure, silent", nftFirewalldRuleset, false, 1, false, ""},
		{"iptables-nft compat table skipped", nftCompatRuleset, false, 0, false, ""},
		{"iptables-nft compat table skipped (old nft)", nftCompatOldRuleset, false, 0, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, drop := 0, false
			var by cause
			for _, tb := range parseNftRuleset(tt.out) {
				chains := nftForwardChains(tb, tt.v6)
				n += len(chains)
				rs := nftRuleset(tb, "awg0", tt.v6)
				for _, c := range chains {
					o := evaluate(rs, c.name)
					if decide(o) == vDrop {
						drop, by = true, o.dropBy
					}
				}
			}
			if n != tt.chains {
				t.Errorf("forward chains = %d, want %d", n, tt.chains)
			}
			if drop != tt.drop {
				t.Fatalf("drop = %v, want %v", drop, tt.drop)
			}
			if drop && by.rule != tt.rule {
				t.Errorf("drop rule = %q, want %q", by.rule, tt.rule)
			}
		})
	}
}

func TestNftRuleMatches(t *testing.T) {
	tests := []struct {
		rule string
		v6   bool
		want tri
		act  action
	}{
		{`iifname "awg0" oifname "awg0" accept`, false, yes, actAccept},
		{`meta iifname "awg0" meta oifname "awg0" accept`, false, yes, actAccept},
		{`iifname != "awg0" accept`, false, no, actAccept},
		{`iifname "eth0" accept`, false, no, actAccept},
		{`iifname { "eth0", "awg0" } accept`, false, yes, actAccept},
		{`iifname @vpn_ifaces accept`, false, maybe, actAccept},
		{`ct state established,related accept`, false, no, actAccept},
		{`ct state { established, related } accept`, false, no, actAccept},
		{`ct state new accept`, false, yes, actAccept},
		{`ct state != invalid accept`, false, yes, actAccept},
		{`icmp type echo-request accept`, false, no, actAccept},
		{`meta l4proto { icmp, ipv6-icmp } accept`, true, no, actAccept},
		{`meta l4proto tcp accept`, false, yes, actAccept},
		{`ip protocol tcp accept`, true, no, actAccept},
		{`ip saddr 10.66.66.0/24 accept`, false, maybe, actAccept},
		{`ip6 saddr fd00::/64 accept`, false, no, actAccept},
		{`meta nfproto ipv4 accept`, false, yes, actAccept},
		{`meta nfproto ipv4 accept`, true, no, actAccept},
		{`tcp dport 22 accept`, false, maybe, actAccept},
		{`udp dport 53 accept`, false, no, actAccept},
		{`counter packets 1 bytes 60 reject with icmpx type admin-prohibited`, false, yes, actDrop},
		{`log prefix "drop: " drop`, false, yes, actDrop},
		{`iifname "awg0" jump vpn`, false, yes, actJump},
		{`iifname "awg0" goto vpn`, false, yes, actGoto},
		{`queue num 0`, false, yes, actUnknown},
		{`ct state vmap { established : accept, invalid : drop }`, false, maybe, actUnknown},
		{`counter packets 3 bytes 180`, false, yes, actNext},
	}
	for _, tt := range tests {
		r := parseNftRule(tt.rule, "awg0", tt.v6)
		if r.match != tt.want || r.act != tt.act {
			t.Errorf("%s (v6=%v): match=%d act=%d, want match=%d act=%d", tt.rule, tt.v6, r.match, r.act, tt.want, tt.act)
		}
	}
}

func TestIfaceGlob(t *testing.T) {
	for _, tt := range []struct {
		p    string
		want bool
	}{{"awg0", true}, {"awg+", true}, {"+", true}, {"awg", false}, {"awg0+", true}, {"awg01", false}, {"wg+", false}} {
		if got := ifaceGlob(tt.p, "awg0", '+'); got != tt.want {
			t.Errorf("ifaceGlob(%q) = %v", tt.p, got)
		}
	}
}
