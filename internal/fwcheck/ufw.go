package fwcheck

import (
	"regexp"
	"strings"
)

// ufwStatus is the parsed output of "ufw status verbose" (run in the C
// locale).
type ufwStatus struct {
	active bool
	routed string // "deny", "reject", "allow", "disabled" or "" (unknown)
	rules  []ufwRule
	hasV6  bool // at least one "(v6)" rule is listed
}

type ufwRule struct {
	to, action, dir, from string
	v6                    bool
}

var (
	reUFWStatus = regexp.MustCompile(`(?m)^Status:\s*(\w+)`)
	reUFWRouted = regexp.MustCompile(`(?m)^Default:.*?\b(\w+) \(routed\)`)
	reUFWRule   = regexp.MustCompile(`^(.*?)\s+(ALLOW|DENY|REJECT|LIMIT)(?: (IN|OUT|FWD))?(?:\s+(.*?))?\s*$`)
	reUFWNum    = regexp.MustCompile(`^\[\s*\d+\]\s*`)
)

// parseUFWStatus parses "ufw status verbose" (or "ufw status"). ok is false
// when the output is not recognised.
//
// Example (route rule present):
//
//	Status: active
//	Logging: on (low)
//	Default: deny (incoming), allow (outgoing), deny (routed)
//	New profiles: skip
//
//	To                         Action      From
//	--                         ------      ----
//	22/tcp                     ALLOW IN    Anywhere
//	Anywhere on awg0           ALLOW FWD   Anywhere on awg0
//	Anywhere (v6) on awg0      ALLOW FWD   Anywhere (v6) on awg0
func parseUFWStatus(out string) (s ufwStatus, ok bool) {
	m := reUFWStatus.FindStringSubmatch(out)
	if m == nil {
		return s, false
	}
	s.active = strings.EqualFold(m[1], "active")
	if m := reUFWRouted.FindStringSubmatch(out); m != nil {
		s.routed = strings.ToLower(m[1])
	}
	inRules := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		t := strings.TrimSpace(line)
		if !inRules {
			inRules = strings.HasPrefix(t, "--")
			continue
		}
		if t == "" {
			continue
		}
		if i := strings.Index(t, " # "); i >= 0 { // rule comment
			t = strings.TrimSpace(t[:i])
		}
		t = reUFWNum.ReplaceAllString(t, "")
		rm := reUFWRule.FindStringSubmatch(t)
		if rm == nil {
			continue
		}
		r := ufwRule{to: rm[1], action: rm[2], dir: rm[3], from: rm[4]}
		r.v6 = strings.Contains(r.to, "(v6)") || strings.Contains(r.from, "(v6)")
		if r.v6 {
			s.hasV6 = true
		}
		s.rules = append(s.rules, r)
	}
	return s, true
}

// routeAllows reports whether the first unconditional route rule that
// covers iface -> iface allows the traffic. Route rules limited to
// addresses or ports are ignored.
func (s ufwStatus) routeAllows(iface string, v6 bool) bool {
	for _, r := range s.rules {
		if r.dir != "FWD" || r.v6 != v6 {
			continue
		}
		out, ok1 := ufwEndpoint(r.to)
		in, ok2 := ufwEndpoint(r.from)
		if !ok1 || !ok2 {
			continue
		}
		if (out != "" && !ifaceGlob(out, iface, '+')) || (in != "" && !ifaceGlob(in, iface, '+')) {
			continue
		}
		return r.action == "ALLOW"
	}
	return false
}

// routeDenies reports whether ufw's default routed policy drops traffic.
func (s ufwStatus) routeDenies() bool {
	return s.active && (s.routed == "deny" || s.routed == "reject")
}

// ufwEndpoint parses "Anywhere", "Anywhere on awg0", "Anywhere (v6) on awg0".
// ok is false for anything with an address or port.
func ufwEndpoint(s string) (iface string, ok bool) {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "(v6)", "")), " ")
	addr, ifc, _ := strings.Cut(s, " on ")
	if addr != "Anywhere" {
		return "", false
	}
	return strings.TrimSpace(ifc), true
}
