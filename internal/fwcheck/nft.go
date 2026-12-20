package fwcheck

import (
	"regexp"
	"strings"
)

// nftTable is one table of "nft list ruleset".
type nftTable struct {
	family, name string
	compat       bool // managed by iptables-nft (covered by the iptables check)
	dormant      bool // "flags dormant": the table is not active
	chains       []*nftChain
}

type nftChain struct {
	name, typ, hook, policy string
	rules                   []string
}

var (
	reNftManaged = regexp.MustCompile(`table (\S+) (\S+) is managed by iptables-nft`)
	reNftType    = regexp.MustCompile(`\btype\s+(\S+)\s+hook\s+(\S+)`)
	reNftPolicy  = regexp.MustCompile(`\bpolicy\s+(\w+)`)
)

// parseNftRuleset parses the text output of "nft list ruleset" into tables
// and chains. Sets, maps, flowtables and other table-level objects are
// skipped.
func parseNftRuleset(out string) []*nftTable {
	var tables []*nftTable
	var t *nftTable
	var c *nftChain
	managed := map[string]bool{}
	skip := 0
	pending := ""
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if pending != "" {
			line = pending + " " + line
			pending = ""
		}
		if line == "" {
			continue
		}
		if line[0] == '#' {
			if m := reNftManaged.FindStringSubmatch(line); m != nil {
				managed[m[1]+" "+m[2]] = true
			}
			if t != nil && strings.Contains(line, "iptables-nft") {
				t.compat = true
			}
			continue
		}
		open, closed := braceCount(line)
		switch {
		case skip > 0:
			skip += open - closed
		case t == nil:
			f := strings.Fields(line)
			if len(f) < 3 || f[0] != "table" || f[len(f)-1] != "{" {
				continue
			}
			parts := f[1 : len(f)-1]
			fam, name := "ip", parts[0]
			if len(parts) >= 2 {
				fam, name = parts[0], parts[1]
			}
			t = &nftTable{family: fam, name: name, compat: managed[fam+" "+name]}
			tables = append(tables, t)
		case c == nil:
			if line == "}" {
				t = nil
				continue
			}
			f := strings.Fields(line)
			if f[0] == "chain" && len(f) >= 3 && f[len(f)-1] == "{" {
				c = &nftChain{name: strings.Trim(f[1], `"`)}
				t.chains = append(t.chains, c)
				continue
			}
			if f[0] == "flags" && strings.Contains(line, "dormant") {
				t.dormant = true
			}
			if open > closed {
				skip = open - closed
			}
		default:
			if line == "}" {
				c = nil
				continue
			}
			if open > closed { // rule spread over several lines
				pending = line
				continue
			}
			if m := reNftType.FindStringSubmatch(line); m != nil && strings.HasPrefix(line, "type ") {
				c.typ, c.hook = m[1], m[2]
				if p := reNftPolicy.FindStringSubmatch(line); p != nil {
					c.policy = p[1]
				}
				continue
			}
			if strings.HasPrefix(line, "policy ") {
				if p := reNftPolicy.FindStringSubmatch(line); p != nil {
					c.policy = p[1]
				}
				continue
			}
			if strings.HasPrefix(line, "comment ") || strings.HasPrefix(line, "devices ") {
				continue
			}
			c.rules = append(c.rules, line)
		}
	}
	return tables
}

// braceCount counts { and } outside quoted strings.
func braceCount(s string) (open, closed int) {
	inq := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inq = !inq
		case '{':
			if !inq {
				open++
			}
		case '}':
			if !inq {
				closed++
			}
		}
	}
	return
}

// iptablesTables are the table names iptables-nft creates.
var iptablesTables = map[string]bool{"filter": true, "mangle": true, "raw": true, "security": true, "nat": true}

// isCompatChain reports whether a chain belongs to iptables-nft (the
// iptables check already covers it).
func (t *nftTable) isCompatChain(c *nftChain) bool {
	if t.compat {
		return true
	}
	return (t.family == "ip" || t.family == "ip6") && iptablesTables[t.name] &&
		c.name == strings.ToUpper(c.name)
}

// appliesTo reports whether the table sees packets of the given family.
func (t *nftTable) appliesTo(v6 bool) bool {
	switch t.family {
	case "inet":
		return true
	case "ip":
		return !v6
	case "ip6":
		return v6
	}
	return false
}

// nftForwardChains returns the filter chains on the forward hook that the
// nftables check should evaluate for the family.
func nftForwardChains(t *nftTable, v6 bool) []*nftChain {
	if t.dormant || !t.appliesTo(v6) {
		return nil
	}
	var out []*nftChain
	for _, c := range t.chains {
		if c.typ == "filter" && c.hook == "forward" && !t.isCompatChain(c) {
			out = append(out, c)
		}
	}
	return out
}

// nftRuleset converts one table to the generic model for a family.
func nftRuleset(t *nftTable, iface string, v6 bool) *ruleset {
	rs := newRuleset()
	for _, c := range t.chains {
		g := rs.get(c.name)
		if c.hook != "" {
			g.base = true
			g.polText = c.policy
			if g.polText == "" {
				g.polText = "accept"
			}
			g.policy = actAccept
			if c.policy == "drop" {
				g.policy = actDrop
			}
		}
		for _, line := range c.rules {
			g.rules = append(g.rules, parseNftRule(line, iface, v6))
		}
	}
	rs.resolve()
	return rs
}

type nftTok struct {
	s string
	q bool // quoted string
}

// nftTokens splits a rule: whitespace separated, "quoted strings" kept as
// one token, and the punctuation { } , as tokens of their own.
func nftTokens(s string) []nftTok {
	var out []nftTok
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				out = append(out, nftTok{s[i+1:], true})
				return out
			}
			out = append(out, nftTok{s[i+1 : i+1+j], true})
			i += j + 2
		case c == '{' || c == '}' || c == ',':
			out = append(out, nftTok{string(c), false})
			i++
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" \t\"{},", rune(s[j])) {
				j++
			}
			out = append(out, nftTok{s[i:j], false})
			i = j
		}
	}
	return out
}

var nftVerdicts = map[string]bool{
	"accept": true, "drop": true, "reject": true, "return": true,
	"continue": true, "jump": true, "goto": true, "queue": true,
}

// parseNftRule evaluates one nft rule line against the packet.
func parseNftRule(line, iface string, v6 bool) rule {
	toks := nftTokens(line)
	r := rule{text: line, act: actNext}
	vi, depth := -1, 0
	for i, t := range toks {
		if t.q {
			continue
		}
		switch t.s {
		case "{":
			depth++
		case "}":
			depth--
		case "vmap", "map":
			// the verdict depends on a lookup the checker does not evaluate
			return rule{text: line, match: maybe, act: actUnknown}
		default:
			if depth == 0 && nftVerdicts[t.s] && vi < 0 {
				vi = i
			}
		}
	}
	match := toks
	if vi >= 0 {
		match = toks[:vi]
		switch toks[vi].s {
		case "accept":
			r.act = actAccept
		case "drop", "reject":
			r.act = actDrop
		case "return":
			r.act = actReturn
		case "continue":
			r.act = actNext
		case "jump", "goto":
			r.act = actJump
			if toks[vi].s == "goto" {
				r.act = actGoto
			}
			if vi+1 < len(toks) {
				r.target = toks[vi+1].s
			}
		default:
			r.act = actUnknown
		}
	}
	r.match = nftMatch(match, iface, v6)
	return r
}

// nftValues reads an optional != / == operator and a value, a comma list or
// an anonymous set starting at toks[i]. It returns the number of tokens used.
func nftValues(toks []nftTok, i int) (neg bool, vals []nftTok, n int) {
	j := i
	if j < len(toks) && !toks[j].q && (toks[j].s == "!=" || toks[j].s == "==") {
		neg = toks[j].s == "!="
		j++
	}
	if j < len(toks) && !toks[j].q && toks[j].s == "{" {
		j++
		for j < len(toks) && !(toks[j].s == "}" && !toks[j].q) {
			if toks[j].q || toks[j].s != "," {
				vals = append(vals, toks[j])
			}
			j++
		}
		j++ // "}"
	} else if j < len(toks) {
		vals = append(vals, toks[j])
		j++
		for j+1 < len(toks) && !toks[j].q && toks[j].s == "," {
			vals = append(vals, toks[j+1])
			j += 2
		}
	}
	return neg, vals, j - i
}

// nftMatch evaluates the match expressions of a rule. Anything it does not
// understand makes the result "maybe".
func nftMatch(toks []nftTok, iface string, v6 bool) tri {
	m := yes
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.q {
			return and3(m, maybe)
		}
		var r tri
		switch t.s {
		case "counter":
			if i+4 < len(toks) && toks[i+1].s == "packets" {
				i += 4
			}
			continue
		case "log":
			for i+2 < len(toks) && nftLogOpts[toks[i+1].s] {
				i += 2
				for toks[i-1].s == "flags" && i+2 < len(toks) && toks[i+1].s == "," {
					i += 2
				}
			}
			continue
		case "comment":
			i++
			continue
		case "iifname", "oifname", "iif", "oif":
			var n int
			r, n = nftIface(toks, i+1, iface)
			i += n
		case "meta":
			if i+1 >= len(toks) {
				return and3(m, maybe)
			}
			i++
			switch toks[i].s {
			case "iifname", "oifname", "iif", "oif":
				var n int
				r, n = nftIface(toks, i+1, iface)
				i += n
			case "l4proto":
				neg, vals, n := nftValues(toks, i+1)
				i += n
				r = nftProto(vals, neg)
			case "nfproto":
				neg, vals, n := nftValues(toks, i+1)
				i += n
				want := "ipv4"
				if v6 {
					want = "ipv6"
				}
				r = no
				for _, v := range vals {
					if v.s == want {
						r = yes
					}
				}
				if neg {
					r = not3(r)
				}
			default:
				return and3(m, maybe)
			}
		case "ct":
			if i+1 >= len(toks) || toks[i+1].s != "state" {
				return and3(m, maybe)
			}
			neg, vals, n := nftValues(toks, i+2)
			i += 1 + n
			r = no
			for _, v := range vals {
				if v.s == "new" {
					r = yes
				}
			}
			if neg {
				r = not3(r)
			}
		case "ip", "ip6":
			if (t.s == "ip") == v6 { // IPv4 expression on an IPv6 packet or vice versa
				return no
			}
			if i+1 < len(toks) && (toks[i+1].s == "protocol" || toks[i+1].s == "nexthdr") {
				neg, vals, n := nftValues(toks, i+2)
				i += 1 + n
				r = nftProto(vals, neg)
			} else {
				return and3(m, maybe)
			}
		case "icmp", "icmpv6", "udp", "udplite", "sctp", "dccp", "igmp":
			return no // implies a protocol other than TCP
		default:
			return and3(m, maybe)
		}
		m = and3(m, r)
		if m == no {
			return no
		}
	}
	return m
}

var nftLogOpts = map[string]bool{
	"prefix": true, "level": true, "group": true, "snaplen": true,
	"queue-threshold": true, "flags": true,
}

// nftIface matches iifname/oifname values (exact or "awg*" wildcard; a
// named set "@x" is a maybe).
func nftIface(toks []nftTok, i int, iface string) (tri, int) {
	neg, vals, n := nftValues(toks, i)
	r := no
	for _, v := range vals {
		if !v.q && strings.HasPrefix(v.s, "@") {
			r = maybe
			break
		}
		if ifaceGlob(v.s, iface, '*') {
			r = yes
		}
	}
	if neg {
		r = not3(r)
	}
	return r, n
}

func nftProto(vals []nftTok, neg bool) tri {
	r := no
	for _, v := range vals {
		if v.s == "tcp" || v.s == "6" {
			r = yes
		}
	}
	if neg {
		r = not3(r)
	}
	return r
}
