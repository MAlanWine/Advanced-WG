package fwcheck

// This file holds the backend-neutral packet walk shared by the iptables and
// nftables parsers.
//
// The hypothetical packet is the first packet (conntrack state NEW) of a TCP
// connection from one VPN client to another: it enters on the WireGuard
// interface and leaves on the same interface. Addresses and ports are not
// known, so a rule that depends on them matches only "maybe".
//
// To avoid false alarms the walk is asymmetric:
//   - a rule that maybe matches and would drop is ignored (it only affects some
//     flows, which is a deliberate choice of the administrator);
//   - a rule that maybe matches and would accept is remembered as a possible
//     accept, which turns a later certain drop into "could not determine".

// tri is a three-valued match result.
type tri int8

const (
	no tri = iota
	maybe
	yes
)

func and3(a, b tri) tri {
	if b < a {
		return b
	}
	return a
}

func not3(t tri) tri {
	switch t {
	case yes:
		return no
	case no:
		return yes
	}
	return maybe
}

type action int8

const (
	actNext    action = iota // non-terminating (no target, LOG, counter ...)
	actAccept                // ACCEPT / accept
	actDrop                  // DROP, REJECT / drop, reject
	actReturn                // RETURN / return
	actJump                  // jump to a user chain
	actGoto                  // goto a user chain
	actUnknown               // a verdict the checker cannot evaluate
)

type rule struct {
	text   string // the rule as printed by the tool, for messages
	match  tri
	act    action
	target string // chain for actJump / actGoto
}

type chain struct {
	name    string
	base    bool   // built-in / base chain: falling off the end applies policy
	policy  action // actAccept or actDrop (base chains)
	polText string // "DROP" / "drop", as printed
	packets int64  // policy counter, -1 when unknown
	rules   []rule
}

type ruleset struct {
	chains map[string]*chain
	order  []string
}

func newRuleset() *ruleset { return &ruleset{chains: map[string]*chain{}} }

func (rs *ruleset) get(name string) *chain {
	c := rs.chains[name]
	if c == nil {
		c = &chain{name: name, packets: -1}
		rs.chains[name] = c
		rs.order = append(rs.order, name)
	}
	return c
}

// resolve turns jumps to chains that do not exist into unknown verdicts.
func (rs *ruleset) resolve() {
	for _, c := range rs.chains {
		for i := range c.rules {
			r := &c.rules[i]
			if (r.act == actJump || r.act == actGoto) && rs.chains[r.target] == nil {
				r.act = actUnknown
			}
		}
	}
}

// cause says what dropped the packet.
type cause struct {
	rule    string // rule text; empty when the chain policy decided
	chain   string
	policy  string
	packets int64
}

type outcome struct {
	accept, drop, ret, unknown bool
	dropBy                     cause
	unknownBy                  string
	// acceptBy lists rules through which the packet is or may be accepted
	// (or may escape the rest of the chain).
	acceptBy []string
}

func (o *outcome) merge(p outcome) {
	if p.accept {
		o.accept = true
	}
	for _, a := range p.acceptBy {
		if !contains(o.acceptBy, a) {
			o.acceptBy = append(o.acceptBy, a)
		}
	}
	if p.drop && !o.drop {
		o.drop, o.dropBy = true, p.dropBy
	}
	if p.ret {
		o.ret = true
	}
	if p.unknown && !o.unknown {
		o.unknown, o.unknownBy = true, p.unknownBy
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

const maxDepth = 32

type evaluator struct {
	rs   *ruleset
	memo map[string]outcome
	busy map[string]bool
}

func evaluate(rs *ruleset, start string) outcome {
	e := &evaluator{rs: rs, memo: map[string]outcome{}, busy: map[string]bool{}}
	return e.chain(start, 0)
}

func (e *evaluator) chain(name string, depth int) outcome {
	if o, ok := e.memo[name]; ok {
		return o
	}
	c := e.rs.chains[name]
	if c == nil || depth > maxDepth || e.busy[name] {
		return outcome{unknown: true, unknownBy: "chain " + name}
	}
	e.busy[name] = true
	defer delete(e.busy, name)

	var res outcome
	done := false
	for _, r := range c.rules {
		if r.match == no {
			continue
		}
		eff, cont := e.effect(r, depth)
		if r.match == maybe {
			eff.drop, eff.dropBy = false, cause{}
			eff.acceptBy = nil
			if eff.accept || eff.ret || eff.unknown {
				// the packet may escape a later drop through this rule
				eff.acceptBy = []string{r.text}
			}
			res.merge(eff)
			continue
		}
		res.merge(eff)
		if !cont {
			done = true
			break
		}
	}
	if !done {
		res.ret = true
	}
	if c.base && res.ret {
		res.ret = false
		if c.policy == actDrop {
			res.merge(outcome{drop: true, dropBy: cause{chain: c.name, policy: c.polText, packets: c.packets}})
		} else {
			res.merge(outcome{accept: true})
		}
	}
	e.memo[name] = res
	return res
}

// effect returns what happens when r matches, and whether the packet then
// continues with the next rule of the same chain.
func (e *evaluator) effect(r rule, depth int) (outcome, bool) {
	switch r.act {
	case actNext:
		return outcome{}, true
	case actAccept:
		return outcome{accept: true, acceptBy: []string{r.text}}, false
	case actDrop:
		return outcome{drop: true, dropBy: cause{rule: r.text}}, false
	case actReturn:
		return outcome{ret: true}, false
	case actJump, actGoto:
		sub := e.chain(r.target, depth+1)
		if r.act == actGoto {
			return sub, false
		}
		cont := sub.ret
		sub.ret = false
		return sub, cont
	}
	return outcome{unknown: true, unknownBy: r.text}, false
}

type verdict int8

const (
	vAccept verdict = iota
	vDrop
	vUnknown
)

// decide maps the possible outcomes to one verdict: drop only when every
// path the checker can see ends in a drop.
func decide(o outcome) verdict {
	switch {
	case o.drop && !o.accept && !o.unknown:
		return vDrop
	case o.drop, o.unknown && !o.accept:
		return vUnknown
	}
	return vAccept
}

// ifaceGlob matches an interface pattern; suffix is the wildcard character
// ('+' for iptables, '*' for nftables).
func ifaceGlob(pattern, iface string, suffix byte) bool {
	if n := len(pattern); n > 0 && pattern[n-1] == suffix {
		return len(iface) >= n-1 && iface[:n-1] == pattern[:n-1]
	}
	return pattern == iface
}
