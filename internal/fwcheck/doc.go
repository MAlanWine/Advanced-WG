// Package fwcheck is a read-only, best-effort detector for Linux problems
// that block traffic between WireGuard clients that is routed through the
// server (client A -> server -> client B on the same interface, e.g. awg0).
//
// The typical symptom it explains: clients can ping each other, but SSH (any
// TCP) from one client to another times out, while the server itself can SSH
// to every client. Usual cause: ufw's "deny (routed)" default makes the
// iptables FORWARD policy DROP, and ufw's before.rules accept forwarded ICMP
// echo-request, so only ping gets through. Checking net.ipv4.ip_forward
// alone does not reveal this.
//
// # API
//
//	rep := fwcheck.Check(ctx, nil, "awg0", true, false) // nil Runner = OSRunner
//	for _, f := range rep.Findings {
//		log.Println(f.Text())
//	}
//
// Check returns a Report with Findings (problems), Checked (sysctl keys and
// commands that were inspected) and Skipped (what could not be inspected,
// with the reason). It never returns an error: missing tools, permission
// errors (not root), failures and timeouts only add an entry to Skipped. On
// systems other than Linux it returns an empty Report.
//
// Each Finding has a Kind (forwarding_off, forward_dropped, unknown), a
// Family ("ipv4", "ipv6" or "ipv4+ipv6"), a Source ("sysctl", "ufw",
// "iptables", "ip6tables", "docker", "nftables"), a Message, the exact Fix
// commands and an optional Note. Message, Note, Skipped and the "Fix:" label
// use i18n.T, so they follow the active language; all text is ASCII apart
// from the Chinese characters of the Chinese strings.
//
// All file reads and commands go through the Runner interface, so the
// checker is unit-tested on every OS with recorded outputs.
//
// # What is checked
//
//  1. IP forwarding: /proc/sys/net/ipv4/ip_forward and, for IPv6 subnets,
//     /proc/sys/net/ipv6/conf/all/forwarding must not be 0. Fix: sysctl -w
//     plus a line in /etc/sysctl.d/99-advanced-wg.conf.
//  2. ufw: "ufw status verbose" (run in the C locale) gives the default
//     routed policy and the route rules ("Anywhere on awg0  ALLOW FWD
//     Anywhere on awg0"). It decides the fix ("sudo ufw route allow in on
//     IFACE out on IFACE") and is trusted on its own only when iptables-save
//     cannot be run.
//  3. iptables: "iptables-save" / "ip6tables-save" (no -t, so no kernel
//     module gets loaded; works for the legacy and the nft backend; when
//     iptables-nft-save reports legacy tables too, "iptables-legacy-save" is
//     read as well). The filter table is walked from FORWARD with a
//     hypothetical first packet (conntrack NEW) of a TCP connection in on
//     IFACE and out on IFACE, following jumps and gotos into user chains
//     (ufw-*, DOCKER-*, any other) with loop and depth protection. -i/-o
//     (with ! and "+" wildcards), -p, --ctstate/--state, -s/-d 0/0 and
//     comments are understood; any other match (ports, addresses, limits,
//     sets, marks ...) makes the rule a "maybe". Docker hosts (DOCKER-USER or
//     DOCKER chain) are named in the message and get a DOCKER-USER fix when
//     ufw is not in charge.
//  4. nftables: "nft list ruleset"; every "type filter hook forward" chain of
//     an ip/ip6/inet table is walked the same way (iifname/oifname with sets
//     and "*" wildcards, ct state, meta l4proto/nfproto, ip protocol, icmp/udp
//     implying another protocol, jump/goto/return). Tables created by
//     iptables-nft (covered by step 3) and dormant tables are skipped.
//
// # Avoiding false alarms
//
// forward_dropped is reported only when every path the walker can see ends
// in a drop or reject. A rule that only maybe matches and drops is ignored
// (address or port specific blocks are a deliberate choice); a rule that
// maybe matches and accepts turns a certain drop into "could not
// determine": for iptables that is reported as Kind unknown naming the
// conditional rules (or a target it cannot evaluate, such as NFQUEUE), for
// nftables nothing is reported. Deliberately not detected: rules that drop
// only some ports/addresses, raw/mangle/nat table effects, rp_filter,
// conntrack zones, ipset/nft set contents, policy routing, firewalld zone
// semantics, cloud provider security groups, AllowedIPs mistakes on the
// clients, and firewalls on the clients themselves.
//
// # Incident output
//
// For the incident (ufw active, "Default: deny (incoming), allow (outgoing),
// deny (routed)", no route rule, ":FORWARD DROP [76:4560]" in
// iptables-save) Check(ctx, r, "awg0", true, false) returns one Finding
// {Kind: forward_dropped, Family: ipv4, Source: ufw,
// Fix: ["sudo ufw route allow in on awg0 out on awg0"]} whose Text() is, in
// English:
//
//	Traffic between clients on awg0 is dropped by the firewall (IPv4): ufw's default routed policy is deny and no ufw route rule allows in on awg0 out on awg0 (iptables chain FORWARD policy DROP, 76 packets dropped so far). Ping between clients can still work (ufw, for example, allows forwarded ICMP echo-request by default) while TCP connections such as SSH between clients time out. Fix: sudo ufw route allow in on awg0 out on awg0 (ufw keeps the rule across reboots.)
//
// and in Chinese:
//
//	awg0 上客户端之间的流量被防火墙丢弃 (IPv4): ufw 默认的转发 (routed) 策略为 deny, 且没有放行 in on awg0 out on awg0 的 ufw route 规则 (iptables FORWARD 链策略为 DROP, 已丢弃 76 个包). 客户端之间 ping 可能仍然正常 (例如 ufw 默认放行转发的 ICMP echo-request), 但客户端之间的 SSH 等 TCP 连接会超时. 修复: sudo ufw route allow in on awg0 out on awg0 (ufw 会永久保存该规则, 重启后仍然有效.)
//
// with Checked = [net.ipv4.ip_forward, ufw status verbose, iptables-save,
// nft list ruleset]. If ip_forward is also 0, a forwarding_off Finding comes
// first, with Fix ["sudo sysctl -w net.ipv4.ip_forward=1",
// "echo net.ipv4.ip_forward=1 | sudo tee -a /etc/sysctl.d/99-advanced-wg.conf"].
package fwcheck
