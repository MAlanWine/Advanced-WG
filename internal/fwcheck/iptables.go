package fwcheck

import (
	"strconv"
	"strings"
)

// iptDump is the parsed filter table of one iptables-save (or iptables -S)
// output.
type iptDump struct {
	rs          *ruleset // nil when the output has no filter table
	dockerChain string   // "DOCKER-USER" or "DOCKER" when Docker's chains exist
	dockerUser  bool     // the DOCKER-USER chain exists
	legacyWarn  bool     // iptables-nft-save says legacy tables also exist
}

// nonTerminating lists iptables targets after which the packet continues
// with the next rule.
var nonTerminating = map[string]bool{
	"LOG": true, "NFLOG": true, "ULOG": true, "MARK": true, "CONNMARK": true,
	"TCPMSS": true, "CLASSIFY": true, "DSCP": true, "TOS": true, "TTL": true,
	"HL": true, "TRACE": true, "AUDIT": true, "CHECKSUM": true, "SET": true,
	"CT": true, "NOTRACK": true, "IDLETIMER": true, "LED": true,
	"SECMARK": true, "CONNSECMARK": true, "TEE": true, "RATEEST": true,
	"HMARK": true,
}

// parseIptables parses the output of iptables-save / ip6tables-save (or of
// iptables -S, which has the same rule syntax without table headers) and
// evaluates every filter-table rule against the hypothetical packet that
// enters and leaves on iface.
func parseIptables(out, iface string, v6 bool) iptDump {
	var d iptDump
	table := "filter" // iptables -S output has no "*table" headers
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line[0] == '#' {
			if strings.Contains(line, "legacy tables present") {
				d.legacyWarn = true
			}
			continue
		}
		if line[0] == '*' {
			table = line[1:]
			continue
		}
		if line == "COMMIT" {
			table = ""
			continue
		}
		if table != "filter" {
			continue
		}
		if line[0] == '[' { // iptables-save -c counters
			if i := strings.IndexByte(line, ']'); i > 0 {
				line = strings.TrimSpace(line[i+1:])
			}
		}
		if d.rs == nil {
			d.rs = newRuleset()
		}
		switch {
		case line[0] == ':': // ":FORWARD DROP [76:4560]"
			f := strings.Fields(line[1:])
			if len(f) < 2 {
				continue
			}
			c := d.rs.get(f[0])
			if f[1] != "-" {
				setPolicy(c, f[1])
				if len(f) >= 3 {
					c.packets = parseCounter(f[2])
				}
			}
		case strings.HasPrefix(line, "-P "): // "-P FORWARD DROP"
			f := strings.Fields(line)
			if len(f) >= 3 {
				setPolicy(d.rs.get(f[1]), f[2])
			}
		case strings.HasPrefix(line, "-N "):
			if f := strings.Fields(line); len(f) >= 2 {
				d.rs.get(f[1])
			}
		case strings.HasPrefix(line, "-A "):
			toks := tokenize(line)
			if len(toks) < 2 {
				continue
			}
			c := d.rs.get(toks[1])
			c.rules = append(c.rules, parseIptRule(line, toks[2:], iface, v6))
		}
	}
	if d.rs == nil {
		return d
	}
	if d.rs.chains["DOCKER-USER"] != nil {
		d.dockerChain, d.dockerUser = "DOCKER-USER", true
	} else if d.rs.chains["DOCKER"] != nil {
		d.dockerChain = "DOCKER"
	}
	d.rs.resolve()
	return d
}

func setPolicy(c *chain, p string) {
	c.base = true
	c.polText = p
	if p == "DROP" || p == "REJECT" {
		c.policy = actDrop
	} else {
		c.policy = actAccept
	}
}

// parseCounter parses "[76:4560]" into 76.
func parseCounter(s string) int64 {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	p, _, _ := strings.Cut(s, ":")
	n, err := strconv.ParseInt(p, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// parseIptRule evaluates the match part of one rule (tokens after
// "-A CHAIN") and classifies its target.
func parseIptRule(text string, toks []string, iface string, v6 bool) rule {
	r := rule{text: text, match: yes, act: actNext}
	neg := false
	target, isGoto := "", false
	next := func(i *int) string {
		if *i+1 < len(toks) {
			*i++
			return toks[*i]
		}
		return ""
	}
loop:
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t == "!" {
			neg = true
			continue
		}
		m := yes
		switch t {
		case "-i", "--in-interface", "-o", "--out-interface":
			v := next(&i)
			if strings.HasPrefix(v, "!") { // pre-1.4.3 syntax "-i !eth0"
				v, neg = strings.TrimPrefix(v, "!"), !neg
			}
			m = no
			if ifaceGlob(v, iface, '+') {
				m = yes
			}
		case "-p", "--protocol":
			m = iptProto(next(&i))
		case "-s", "--source", "--src", "-d", "--destination", "--dst":
			switch next(&i) {
			case "0.0.0.0/0", "::/0", "0/0":
			default:
				m = maybe
			}
		case "-m", "--match", "--comment":
			next(&i)
			neg = false
			continue
		case "--ctstate", "--state":
			m = no
			for _, s := range strings.Split(next(&i), ",") {
				if strings.EqualFold(s, "NEW") {
					m = yes
				}
			}
		case "-j", "--jump":
			target = next(&i)
			break loop
		case "-g", "--goto":
			target, isGoto = next(&i), true
			break loop
		default:
			// Unknown match option (ports, addresses, limits, marks ...):
			// skip its values and treat the rule as a maybe-match.
			m = maybe
			for i+1 < len(toks) && toks[i+1] != "!" && !strings.HasPrefix(toks[i+1], "-") {
				i++
			}
		}
		if neg {
			m, neg = not3(m), false
		}
		r.match = and3(r.match, m)
	}
	switch {
	case target == "" || nonTerminating[target]:
		r.act = actNext
	case target == "ACCEPT":
		r.act = actAccept
	case target == "DROP" || target == "REJECT":
		r.act = actDrop
	case target == "RETURN":
		r.act = actReturn
	default:
		// a user chain (checked in resolve) or an unknown target
		r.act, r.target = actJump, target
		if isGoto {
			r.act = actGoto
		}
	}
	return r
}

// iptProto matches -p against a TCP packet.
func iptProto(p string) tri {
	switch strings.ToLower(p) {
	case "tcp", "6", "all", "0":
		return yes
	}
	return no
}

// tokenize splits a rule line like a shell would for iptables-save output:
// whitespace separated, with "double quoted" strings (backslash escapes).
func tokenize(s string) []string {
	var out []string
	var cur strings.Builder
	in, quote, esc := false, byte(0), false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case esc:
			cur.WriteByte(c)
			esc = false
		case quote != 0:
			if c == '\\' && quote == '"' {
				esc = true
			} else if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == ' ' || c == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}
