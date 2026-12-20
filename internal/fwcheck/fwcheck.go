package fwcheck

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"advancedwg/internal/i18n"
)

// Kind classifies a Finding.
type Kind string

const (
	// KindForwardingOff: the kernel does not forward packets at all.
	KindForwardingOff Kind = "forwarding_off"
	// KindForwardDropped: the firewall drops forwarded iface -> iface traffic.
	KindForwardDropped Kind = "forward_dropped"
	// KindUnknown: the firewall may drop the traffic, but the rules are too
	// complex to be sure.
	KindUnknown Kind = "unknown"
)

// Finding is one problem that blocks client-to-client traffic.
type Finding struct {
	Kind Kind
	// Family is "ipv4", "ipv6" or "ipv4+ipv6".
	Family string
	// Source is what the finding is about: "sysctl", "ufw", "iptables",
	// "ip6tables", "docker" or "nftables".
	Source string
	// Message explains the problem (in the language active during Check).
	Message string
	// Fix lists the exact commands that fix the problem, in order.
	Fix []string
	// Note is an optional hint about the fix (persistence, side effects).
	Note string
}

// Text renders the finding as one paragraph for CLI or log output.
func (f Finding) Text() string {
	var b strings.Builder
	b.WriteString(f.Message)
	if len(f.Fix) > 0 {
		b.WriteString(" ")
		b.WriteString(i18n.T("Fix:", "修复:"))
		b.WriteString(" ")
		b.WriteString(strings.Join(f.Fix, " ; "))
	}
	if f.Note != "" {
		b.WriteString(" (")
		b.WriteString(f.Note)
		b.WriteString(")")
	}
	return b.String()
}

// Report is the result of Check.
type Report struct {
	// Findings lists the problems found; empty means none was found.
	Findings []Finding
	// Checked lists what was inspected (sysctl keys and commands).
	Checked []string
	// Skipped lists what could not be inspected, with the reason (tool not
	// installed, needs root, failed, timed out).
	Skipped []string
}

// CommandTimeout bounds each command run by Check.
const CommandTimeout = 3 * time.Second

var cmdTimeout = CommandTimeout // lowered by tests

// Check inspects the local system for problems that block traffic between
// WireGuard clients on iface (client -> server -> client). ipv4 / ipv6 say
// which address families the interface's subnet uses. It only reads: it
// never changes a firewall rule or a sysctl.
//
// r may be nil to use OSRunner. On systems other than Linux, Check returns
// an empty Report.
func Check(ctx context.Context, r Runner, iface string, ipv4, ipv6 bool) Report {
	if runtime.GOOS != "linux" {
		return Report{}
	}
	if r == nil {
		r = OSRunner{}
	}
	return check(ctx, r, iface, ipv4, ipv6)
}

// CheckWith is Check without the operating system test: it runs the checks
// on any OS through r (which must not be nil). Callers use it with a fake
// Runner in tests, or when they already know they are on Linux.
func CheckWith(ctx context.Context, r Runner, iface string, ipv4, ipv6 bool) Report {
	return check(ctx, r, iface, ipv4, ipv6)
}

type family struct {
	v6                                   bool
	name, label                          string // "ipv4", "IPv4"
	sysctl, proc                         string
	save, legacySave, iptables, ipSource string
}

var (
	famV4 = family{
		name: "ipv4", label: "IPv4",
		sysctl: "net.ipv4.ip_forward", proc: "/proc/sys/net/ipv4/ip_forward",
		save: "iptables-save", legacySave: "iptables-legacy-save", iptables: "iptables", ipSource: "iptables",
	}
	famV6 = family{
		v6: true, name: "ipv6", label: "IPv6",
		sysctl: "net.ipv6.conf.all.forwarding", proc: "/proc/sys/net/ipv6/conf/all/forwarding",
		save: "ip6tables-save", legacySave: "ip6tables-legacy-save", iptables: "ip6tables", ipSource: "ip6tables",
	}
)

type checker struct {
	ctx   context.Context
	r     Runner
	iface string
	rep   Report
	ufw   *ufwStatus // nil when ufw is not installed or could not be read
}

// check is Check without the OS gate (used by the tests on every OS).
func check(ctx context.Context, r Runner, iface string, ipv4, ipv6 bool) Report {
	c := &checker{ctx: ctx, r: r, iface: iface}
	if !validIface(iface) {
		c.skip(i18n.T("firewall check: invalid interface name %q", "防火墙检查: 网卡名 %q 无效"), ascii(iface, 40))
		return c.rep
	}
	var fams []family
	if ipv4 {
		fams = append(fams, famV4)
	}
	if ipv6 {
		fams = append(fams, famV6)
	}
	if len(fams) == 0 {
		return c.rep
	}
	for _, f := range fams {
		c.checkForwarding(f)
	}
	c.readUFW()
	for _, f := range fams {
		c.checkIptables(f)
	}
	c.checkNft(fams)
	return c.rep
}

func validIface(s string) bool {
	if s == "" || len(s) > 15 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '@') {
			return false
		}
	}
	return true
}

func (c *checker) skip(format string, a ...any) {
	c.rep.Skipped = append(c.rep.Skipped, fmt.Sprintf(format, a...))
}

func (c *checker) add(f Finding) { c.rep.Findings = append(c.rep.Findings, f) }

// run runs a read-only command. On failure it records why in Skipped and
// returns ok=false.
func (c *checker) run(name string, args ...string) (string, bool) {
	cmdline := strings.TrimSpace(name + " " + strings.Join(args, " "))
	p, err := c.r.LookPath(name)
	if err != nil {
		c.skip(i18n.T("%s: not installed", "%s: 未安装"), name)
		return "", false
	}
	ctx, cancel := context.WithTimeout(c.ctx, cmdTimeout)
	defer cancel()
	out, err := c.r.Run(ctx, p, args...)
	if err != nil {
		switch {
		case isPermission(err):
			c.skip(i18n.T("%s: needs root (permission denied)", "%s: 需要 root 权限 (权限不足)"), cmdline)
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			c.skip(i18n.T("%s: timed out", "%s: 超时"), cmdline)
		default:
			c.skip(i18n.T("%s: failed: %s", "%s: 执行失败: %s"), cmdline, firstLine(err.Error()))
		}
		return "", false
	}
	c.rep.Checked = append(c.rep.Checked, cmdline)
	return string(out), true
}

// ---- IP forwarding ----------------------------------------------------------

func (c *checker) checkForwarding(f family) {
	b, err := c.r.ReadFile(f.proc)
	if err != nil {
		if isPermission(err) {
			c.skip(i18n.T("%s: permission denied", "%s: 权限不足"), f.sysctl)
		} else {
			c.skip(i18n.T("%s: not available (%s)", "%s: 不可用 (%s)"), f.sysctl, firstLine(err.Error()))
		}
		return
	}
	c.rep.Checked = append(c.rep.Checked, f.sysctl)
	if strings.TrimSpace(string(b)) != "0" {
		return
	}
	note := i18n.T(
		"The first command takes effect immediately; the second keeps forwarding enabled after a reboot.",
		"第一条命令立即生效; 第二条命令使转发在重启后仍然开启.")
	if f.v6 {
		note += " " + i18n.T(
			"With IPv6 forwarding on, the server no longer accepts router advertisements; if it gets its own IPv6 address by SLAAC, also set net.ipv6.conf.<wan-interface>.accept_ra=2.",
			"开启 IPv6 转发后服务器不再接受路由通告 (RA); 如果服务器自身的 IPv6 地址来自 SLAAC, 还需设置 net.ipv6.conf.<外网网卡>.accept_ra=2.")
	}
	c.add(Finding{
		Kind:   KindForwardingOff,
		Family: f.name,
		Source: "sysctl",
		Message: fmt.Sprintf(i18n.T(
			"IP forwarding is disabled (%s = 0), so the server does not route packets between clients on %s: clients cannot reach each other through the server, although the server itself can still reach every client.",
			"IP 转发未开启 (%s = 0), 服务器不会在 %s 上的客户端之间转发数据包: 客户端之间无法通过服务器互通, 但服务器本身仍可访问每个客户端."),
			f.sysctl, c.iface),
		Fix: []string{
			"sudo sysctl -w " + f.sysctl + "=1",
			"echo " + f.sysctl + "=1 | sudo tee -a /etc/sysctl.d/99-advanced-wg.conf",
		},
		Note: note,
	})
}

// ---- ufw ---------------------------------------------------------------------

func (c *checker) readUFW() {
	out, ok := c.run("ufw", "status", "verbose")
	if !ok {
		return
	}
	s, ok := parseUFWStatus(out)
	if !ok {
		c.rep.Checked = c.rep.Checked[:len(c.rep.Checked)-1]
		c.skip(i18n.T("%s: unrecognised output", "%s: 无法识别的输出"), "ufw status verbose")
		return
	}
	c.ufw = &s
	if !s.active {
		i := len(c.rep.Checked) - 1
		c.rep.Checked[i] += i18n.T(" (inactive)", " (未启用)")
	}
}

// ---- iptables ----------------------------------------------------------------

func (c *checker) checkIptables(f family) {
	out, ok := c.run(f.save)
	if !ok {
		c.ufwOnly(f)
		return
	}
	dumps := []iptDump{parseIptables(out, c.iface, f.v6)}
	if dumps[0].legacyWarn {
		if out2, ok := c.run(f.legacySave); ok {
			dumps = append(dumps, parseIptables(out2, c.iface, f.v6))
		}
	}
	// The packet must pass every table set: one certain drop is enough.
	var res outcome
	v := vAccept
	docker, dockerUser := "", false
	for _, d := range dumps {
		if d.dockerChain != "" {
			docker = d.dockerChain
			dockerUser = dockerUser || d.dockerUser
		}
		if d.rs == nil || d.rs.chains["FORWARD"] == nil {
			continue // no filter table: nothing is filtered
		}
		o := evaluate(d.rs, "FORWARD")
		switch dv := decide(o); {
		case dv == vDrop && v != vDrop:
			v, res = vDrop, o
		case dv == vUnknown && v == vAccept:
			v, res = vUnknown, o
		}
	}
	if v == vAccept {
		return
	}

	fix, note, source := c.iptablesFix(f, docker != "", dockerUser, res.dropBy)
	var b strings.Builder
	if v == vDrop {
		b.WriteString(c.droppedHeader(f.label))
		if source == "ufw" && c.ufw.routeDenies() {
			b.WriteString(c.ufwCause())
			b.WriteString(" (" + causeText(f.iptables, res.dropBy) + ").")
		} else {
			fmt.Fprintf(&b, i18n.T("the forwarding firewall rules drop it (%s).", "转发防火墙规则丢弃了这些流量 (%s)."),
				causeText(f.iptables, res.dropBy))
		}
		if docker != "" {
			fmt.Fprintf(&b, i18n.T(
				" Docker is installed (chain %s exists); Docker sets the iptables FORWARD policy to DROP.",
				" 检测到 Docker (存在 %s 链); Docker 会把 iptables FORWARD 策略设为 DROP."), docker)
		}
		b.WriteString(pingNote())
		c.add(Finding{Kind: KindForwardDropped, Family: f.name, Source: source, Message: b.String(), Fix: fix, Note: note})
		return
	}

	fmt.Fprintf(&b, i18n.T(
		"Could not determine whether the firewall forwards traffic between clients on %s (%s): ",
		"无法确定防火墙是否转发 %s 上客户端之间的流量 (%s): "), c.iface, f.label)
	switch {
	case res.drop && len(res.acceptBy) > 0:
		fmt.Fprintf(&b, i18n.T(
			"it is dropped (%s) unless it matches one of these rules: %s.",
			"这些流量会被丢弃 (%s), 除非匹配以下规则之一: %s."),
			causeText(f.iptables, res.dropBy), quoteRules(res.acceptBy))
	case res.unknownBy == "":
		fmt.Fprintf(&b, i18n.T(
			"it may be dropped (%s).",
			"这些流量可能被丢弃 (%s)."),
			causeText(f.iptables, res.dropBy))
	default:
		fmt.Fprintf(&b, i18n.T(
			"the %s rule %s cannot be evaluated.",
			"无法分析 %s 规则 %s."),
			f.iptables, quoteRules([]string{res.unknownBy}))
	}
	b.WriteString(i18n.T(
		" If clients can ping each other but TCP connections such as SSH between them time out, allow the traffic with the suggested fix.",
		" 如果客户端之间能 ping 通, 但 SSH 等 TCP 连接超时, 请按建议的修复命令放行."))
	c.add(Finding{Kind: KindUnknown, Family: f.name, Source: source, Message: b.String(), Fix: fix, Note: note})
}

// iptablesFix picks the fix for traffic dropped in the iptables FORWARD path:
// a ufw route rule when ufw is active and the drop happens in ufw's part of
// the chain (or by the chain policy), else DOCKER-USER on Docker hosts, else
// a plain FORWARD rule.
func (c *checker) iptablesFix(f family, docker, dockerUser bool, by cause) (fix []string, note, source string) {
	ufwDrop := by.rule == "" || strings.HasPrefix(by.rule, "-A ufw")
	if c.ufw != nil && c.ufw.active && !c.ufw.routeAllows(c.iface, f.v6) && ufwDrop {
		return []string{ufwFix(c.iface)}, ufwNote(), "ufw"
	}
	persist := i18n.T(
		"This rule is not persistent: to keep it after a reboot, run sudo apt install iptables-persistent and then sudo netfilter-persistent save, or add the command to a boot script.",
		"该规则不会持久保存: 如需重启后仍然有效, 请执行 sudo apt install iptables-persistent, 然后执行 sudo netfilter-persistent save, 或把该命令写入开机脚本.")
	if docker && dockerUser {
		return []string{fmt.Sprintf("sudo %s -I DOCKER-USER -i %s -o %s -j ACCEPT", f.iptables, c.iface, c.iface)},
			i18n.T("Docker reserves the DOCKER-USER chain for the administrator's own rules. ",
				"Docker 将 DOCKER-USER 链留给管理员添加自己的规则. ") + persist,
			"docker"
	}
	src := f.ipSource
	if docker {
		src = "docker"
	}
	return []string{fmt.Sprintf("sudo %s -I FORWARD -i %s -o %s -j ACCEPT", f.iptables, c.iface, c.iface)}, persist, src
}

// ufwOnly is used when iptables-save could not be read: it trusts ufw's own
// status output.
func (c *checker) ufwOnly(f family) {
	s := c.ufw
	if s == nil || !s.routeDenies() || s.routeAllows(c.iface, f.v6) {
		return
	}
	if f.v6 && !s.hasV6 { // ufw may not manage IPv6 at all (IPV6=no)
		return
	}
	c.add(Finding{
		Kind:    KindForwardDropped,
		Family:  f.name,
		Source:  "ufw",
		Message: c.droppedHeader(f.label) + c.ufwCause() + "." + pingNote(),
		Fix:     []string{ufwFix(c.iface)},
		Note:    ufwNote(),
	})
}

func ufwFix(iface string) string {
	return fmt.Sprintf("sudo ufw route allow in on %s out on %s", iface, iface)
}

func ufwNote() string {
	return i18n.T("ufw keeps the rule across reboots.", "ufw 会永久保存该规则, 重启后仍然有效.")
}

func (c *checker) ufwCause() string {
	return fmt.Sprintf(i18n.T(
		"ufw's default routed policy is %s and no ufw route rule allows in on %s out on %s",
		"ufw 默认的转发 (routed) 策略为 %s, 且没有放行 in on %s out on %s 的 ufw route 规则"),
		c.ufw.routed, c.iface, c.iface)
}

func (c *checker) droppedHeader(label string) string {
	return fmt.Sprintf(i18n.T(
		"Traffic between clients on %s is dropped by the firewall (%s): ",
		"%s 上客户端之间的流量被防火墙丢弃 (%s): "), c.iface, label)
}

func pingNote() string {
	return i18n.T(
		" Ping between clients can still work (ufw, for example, allows forwarded ICMP echo-request by default) while TCP connections such as SSH between clients time out.",
		" 客户端之间 ping 可能仍然正常 (例如 ufw 默认放行转发的 ICMP echo-request), 但客户端之间的 SSH 等 TCP 连接会超时.")
}

// causeText describes what dropped the packet, e.g.
// "iptables chain FORWARD policy DROP, 76 packets dropped so far".
func causeText(tool string, c cause) string {
	if c.rule != "" {
		return fmt.Sprintf(i18n.T("%s rule %s", "%s 规则 %s"), tool, quoteRules([]string{c.rule}))
	}
	if c.packets > 0 {
		return fmt.Sprintf(i18n.T("%s chain %s policy %s, %d packets dropped so far", "%s %s 链策略为 %s, 已丢弃 %d 个包"),
			tool, ascii(c.chain, 60), ascii(c.policy, 20), c.packets)
	}
	return fmt.Sprintf(i18n.T("%s chain %s policy %s", "%s %s 链策略为 %s"), tool, ascii(c.chain, 60), ascii(c.policy, 20))
}

// quoteRules renders up to three rules as "rule1", "rule2", ...
func quoteRules(rules []string) string {
	var parts []string
	for i, r := range rules {
		if i == 3 {
			parts = append(parts, fmt.Sprintf(i18n.T("and %d more", "以及另外 %d 条"), len(rules)-3))
			break
		}
		parts = append(parts, `"`+strings.ReplaceAll(ascii(r, 120), `"`, `'`)+`"`)
	}
	return strings.Join(parts, ", ")
}

// ---- nftables ----------------------------------------------------------------

func (c *checker) checkNft(fams []family) {
	out, ok := c.run("nft", "list", "ruleset")
	if !ok {
		return
	}
	for _, t := range parseNftRuleset(out) {
		// chain name -> families that certainly drop, and the first cause
		type hit struct {
			fams  []string
			cause cause
		}
		hits := map[string]*hit{}
		var order []string
		for _, f := range fams {
			chains := nftForwardChains(t, f.v6)
			if len(chains) == 0 {
				continue
			}
			rs := nftRuleset(t, c.iface, f.v6)
			for _, ch := range chains {
				o := evaluate(rs, ch.name)
				if decide(o) != vDrop {
					continue // unknown: say nothing for nftables
				}
				h := hits[ch.name]
				if h == nil {
					h = &hit{cause: o.dropBy}
					hits[ch.name] = h
					order = append(order, ch.name)
				}
				h.fams = append(h.fams, f.name)
			}
		}
		for _, name := range order {
			h := hits[name]
			cs := h.cause
			if cs.rule == "" {
				cs.chain = t.family + " " + t.name + " " + name
			}
			label := strings.ReplaceAll(strings.ToUpper(strings.Join(h.fams, "+")), "IPV", "IPv")
			c.add(Finding{
				Kind:   KindForwardDropped,
				Family: strings.Join(h.fams, "+"),
				Source: "nftables",
				Message: c.droppedHeader(label) + fmt.Sprintf(i18n.T(
					"the forwarding firewall rules drop it (%s).",
					"转发防火墙规则丢弃了这些流量 (%s)."), causeText("nftables", cs)) + pingNote(),
				Fix: []string{fmt.Sprintf("sudo nft insert rule %s %s %s iifname %s oifname %s accept",
					t.family, t.name, name, c.iface, c.iface)},
				Note: fmt.Sprintf(i18n.T(
					"This rule is not persistent: also add the line iifname \"%s\" oifname \"%s\" accept at the top of chain %s in table %s %s in /etc/nftables.conf.",
					"该规则不会持久保存: 请同时在 /etc/nftables.conf 的 %[5]s %[4]s 表的 %[3]s 链开头加入一行 iifname \"%[1]s\" oifname \"%[2]s\" accept."),
					c.iface, c.iface, ascii(name, 40), ascii(t.family, 10), ascii(t.name, 40)),
			})
		}
	}
}

// ---- helpers -----------------------------------------------------------------

// ascii replaces non-printable and non-ASCII characters with '?' and
// shortens s to at most max bytes.
func ascii(s string, max int) string {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			r = '?'
		}
		b = append(b, byte(r))
	}
	if len(b) > max {
		b = append(b[:max-3], "..."...)
	}
	return string(b)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return ascii(s, 160)
}
