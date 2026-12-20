package fwcheck

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/i18n"
)

type fakeResult struct {
	out string
	err error
}

// fakeRunner serves files and command outputs from maps. A tool counts as
// installed when a command for it is configured.
type fakeRunner struct {
	files map[string]fakeResult
	cmds  map[string]fakeResult // "iptables-save", "ufw status verbose", ...
	calls []string
	t     *testing.T
}

func (f *fakeRunner) ReadFile(p string) ([]byte, error) {
	r, ok := f.files[p]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	return []byte(r.out), r.err
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	for k := range f.cmds {
		if k == name || strings.HasPrefix(k, name+" ") {
			return "/usr/sbin/" + name, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	key := strings.TrimSpace(path.Base(name) + " " + strings.Join(args, " "))
	f.calls = append(f.calls, key)
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > CommandTimeout {
		f.t.Errorf("%s: missing or too long deadline", key)
	}
	r, ok := f.cmds[key]
	if !ok {
		f.t.Errorf("unexpected command %q", key)
		return nil, errors.New("unexpected")
	}
	if r.err == context.DeadlineExceeded {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []byte(r.out), r.err
}

func fwdFiles(v4, v6 string) map[string]fakeResult {
	return map[string]fakeResult{
		"/proc/sys/net/ipv4/ip_forward":          {out: v4 + "\n"},
		"/proc/sys/net/ipv6/conf/all/forwarding": {out: v6 + "\n"},
	}
}

func runCheck(t *testing.T, f *fakeRunner, v4, v6 bool) Report {
	t.Helper()
	f.t = t
	rep := check(context.Background(), f, "awg0", v4, v6)
	allowed := map[string]bool{
		"iptables-save": true, "ip6tables-save": true,
		"iptables-legacy-save": true, "ip6tables-legacy-save": true,
		"ufw status verbose": true, "nft list ruleset": true,
	}
	for _, c := range f.calls {
		if !allowed[c] {
			t.Errorf("ran a command that is not a read-only listing: %q", c)
		}
	}
	return rep
}

func incidentRunner() *fakeRunner {
	return &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds: map[string]fakeResult{
			"iptables-save":      {out: ufwIncidentSave},
			"ufw status verbose": {out: ufwIncidentStatus},
			"nft list ruleset":   {out: nftCompatRuleset},
		},
	}
}

// The exact texts documented in doc.go.
const (
	incidentEN = "Traffic between clients on awg0 is dropped by the firewall (IPv4): ufw's default routed policy is deny and no ufw route rule allows in on awg0 out on awg0 (iptables chain FORWARD policy DROP, 76 packets dropped so far). Ping between clients can still work (ufw, for example, allows forwarded ICMP echo-request by default) while TCP connections such as SSH between clients time out. Fix: sudo ufw route allow in on awg0 out on awg0 (ufw keeps the rule across reboots.)"
	incidentZH = "awg0 上客户端之间的流量被防火墙丢弃 (IPv4): ufw 默认的转发 (routed) 策略为 deny, 且没有放行 in on awg0 out on awg0 的 ufw route 规则 (iptables FORWARD 链策略为 DROP, 已丢弃 76 个包). 客户端之间 ping 可能仍然正常 (例如 ufw 默认放行转发的 ICMP echo-request), 但客户端之间的 SSH 等 TCP 连接会超时. 修复: sudo ufw route allow in on awg0 out on awg0 (ufw 会永久保存该规则, 重启后仍然有效.)"
)

func TestCheckIncident(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		i18n.SetLang(lang)
		rep := runCheck(t, incidentRunner(), true, false)
		if len(rep.Findings) != 1 {
			t.Fatalf("%s: findings = %+v", lang, rep.Findings)
		}
		f := rep.Findings[0]
		if f.Kind != KindForwardDropped || f.Source != "ufw" || f.Family != "ipv4" {
			t.Errorf("finding = %+v", f)
		}
		if len(f.Fix) != 1 || f.Fix[0] != "sudo ufw route allow in on awg0 out on awg0" {
			t.Errorf("fix = %q", f.Fix)
		}
		want := incidentEN
		if lang == i18n.ZH {
			want = incidentZH
		}
		if got := f.Text(); got != want {
			t.Errorf("%s text:\n got %s\nwant %s", lang, got, want)
		}
	}
	rep := runCheck(t, incidentRunner(), true, false)
	wantChecked := []string{"net.ipv4.ip_forward", "ufw status verbose", "iptables-save", "nft list ruleset"}
	if strings.Join(rep.Checked, "|") != strings.Join(wantChecked, "|") {
		t.Errorf("checked = %q", rep.Checked)
	}
	if len(rep.Skipped) != 0 {
		t.Errorf("skipped = %q", rep.Skipped)
	}
}

func TestCheckIncidentWithForwardingOff(t *testing.T) {
	f := incidentRunner()
	f.files = fwdFiles("0", "1")
	rep := runCheck(t, f, true, false)
	if len(rep.Findings) != 2 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	fo := rep.Findings[0]
	if fo.Kind != KindForwardingOff || fo.Source != "sysctl" {
		t.Errorf("first finding = %+v", fo)
	}
	wantFix := []string{
		"sudo sysctl -w net.ipv4.ip_forward=1",
		"echo net.ipv4.ip_forward=1 | sudo tee -a /etc/sysctl.d/99-advanced-wg.conf",
	}
	if strings.Join(fo.Fix, "|") != strings.Join(wantFix, "|") {
		t.Errorf("fix = %q", fo.Fix)
	}
	if rep.Findings[1].Kind != KindForwardDropped {
		t.Errorf("second finding = %+v", rep.Findings[1])
	}
}

func TestCheckFixedUFW(t *testing.T) {
	f := incidentRunner()
	f.cmds["iptables-save"] = fakeResult{out: ufwFixedSave}
	f.cmds["ip6tables-save"] = fakeResult{out: strings.Replace(ufw6IncidentSave,
		"-A ufw6-before-input -i lo", "-A ufw6-user-forward -i awg0 -o awg0 -j ACCEPT\n-A ufw6-before-input -i lo", 1)}
	f.cmds["ufw status verbose"] = fakeResult{out: ufwFixedStatus}
	if rep := runCheck(t, f, true, true); len(rep.Findings) != 0 {
		t.Errorf("findings = %+v", rep.Findings)
	}
}

func TestCheckIPv6(t *testing.T) {
	f := incidentRunner()
	f.files = fwdFiles("1", "0")
	f.cmds["ip6tables-save"] = fakeResult{out: ufw6IncidentSave}
	f.cmds["ufw status verbose"] = fakeResult{out: ufwFixedStatus} // IPv4 route rule exists, v6 ip6tables lacks it
	rep := runCheck(t, f, false, true)
	if len(rep.Findings) != 2 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	fo, fd := rep.Findings[0], rep.Findings[1]
	if fo.Kind != KindForwardingOff || fo.Family != "ipv6" || fo.Fix[0] != "sudo sysctl -w net.ipv6.conf.all.forwarding=1" ||
		!strings.Contains(fo.Note, "accept_ra=2") {
		t.Errorf("forwarding finding = %+v", fo)
	}
	// ufw claims a v6 route rule, so the fix is a plain ip6tables rule
	if fd.Kind != KindForwardDropped || fd.Family != "ipv6" || fd.Source != "ip6tables" ||
		fd.Fix[0] != "sudo ip6tables -I FORWARD -i awg0 -o awg0 -j ACCEPT" {
		t.Errorf("drop finding = %+v", fd)
	}
	if !strings.Contains(fd.Message, "ip6tables chain FORWARD policy DROP, 12 packets") {
		t.Errorf("message = %s", fd.Message)
	}
}

func TestCheckIPv6UFW(t *testing.T) {
	f := incidentRunner()
	f.cmds["ip6tables-save"] = fakeResult{out: ufw6IncidentSave}
	rep := runCheck(t, f, true, true)
	if len(rep.Findings) != 2 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	for i, fam := range []string{"ipv4", "ipv6"} {
		if f := rep.Findings[i]; f.Family != fam || f.Source != "ufw" || f.Fix[0] != "sudo ufw route allow in on awg0 out on awg0" {
			t.Errorf("finding %d = %+v", i, f)
		}
	}
}

func TestCheckDocker(t *testing.T) {
	f := &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds:  map[string]fakeResult{"iptables-save": {out: dockerSave}},
	}
	rep := runCheck(t, f, true, false)
	if len(rep.Findings) != 1 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	d := rep.Findings[0]
	if d.Source != "docker" || d.Fix[0] != "sudo iptables -I DOCKER-USER -i awg0 -o awg0 -j ACCEPT" {
		t.Errorf("finding = %+v", d)
	}
	for _, s := range []string{"Docker is installed (chain DOCKER-USER exists)", "212 packets", "Ping between clients"} {
		if !strings.Contains(d.Message, s) {
			t.Errorf("message lacks %q: %s", s, d.Message)
		}
	}
	if !strings.Contains(d.Note, "netfilter-persistent save") {
		t.Errorf("note = %s", d.Note)
	}
	wantSkipped := []string{"ufw: not installed", "nft: not installed"}
	if strings.Join(rep.Skipped, "|") != strings.Join(wantSkipped, "|") {
		t.Errorf("skipped = %q", rep.Skipped)
	}

	f.cmds["iptables-save"] = fakeResult{out: dockerFixedSave}
	if rep := runCheck(t, f, true, false); len(rep.Findings) != 0 {
		t.Errorf("fixed docker: findings = %+v", rep.Findings)
	}
}

func TestCheckDockerWithUFW(t *testing.T) {
	save := strings.Replace(ufwIncidentSave, ":ufw-after-forward - [0:0]\n",
		":DOCKER-USER - [0:0]\n:ufw-after-forward - [0:0]\n", 1)
	save = strings.Replace(save, "-A FORWARD -j ufw-before-logging-forward\n",
		"-A FORWARD -j DOCKER-USER\n-A FORWARD -j ufw-before-logging-forward\n", 1)
	f := incidentRunner()
	f.cmds["iptables-save"] = fakeResult{out: save}
	rep := runCheck(t, f, true, false)
	if len(rep.Findings) != 1 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	d := rep.Findings[0]
	if d.Source != "ufw" || !strings.Contains(d.Message, "Docker is installed") {
		t.Errorf("finding = %+v", d)
	}
}

func TestCheckPlainIptables(t *testing.T) {
	tests := []struct {
		name string
		save string
		kind Kind // "" = no finding
	}{
		{"accept -i -o", plainAcceptSave, ""},
		{"wildcard", plainWildcardSave, ""},
		{"policy accept", policyAcceptSave, ""},
		{"empty (legacy without tables)", "", ""},
		{"policy drop", plainDropSave, KindForwardDropped},
		{"final reject", finalRejectSave, KindForwardDropped},
		{"conditional accept", conditionalSave, KindUnknown},
		{"nfqueue", nfqueueSave, KindUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeRunner{
				files: fwdFiles("1", "1"),
				cmds:  map[string]fakeResult{"iptables-save": {out: tt.save}},
			}
			rep := runCheck(t, f, true, false)
			if tt.kind == "" {
				if len(rep.Findings) != 0 {
					t.Errorf("findings = %+v", rep.Findings)
				}
				return
			}
			if len(rep.Findings) != 1 || rep.Findings[0].Kind != tt.kind {
				t.Fatalf("findings = %+v", rep.Findings)
			}
			fd := rep.Findings[0]
			if fd.Source != "iptables" || fd.Fix[0] != "sudo iptables -I FORWARD -i awg0 -o awg0 -j ACCEPT" {
				t.Errorf("finding = %+v", fd)
			}
			if !strings.Contains(fd.Note, "not persistent") {
				t.Errorf("note = %s", fd.Note)
			}
			t.Log(fd.Text())
		})
	}
}

func TestCheckUnknownMessage(t *testing.T) {
	f := &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds:  map[string]fakeResult{"iptables-save": {out: conditionalSave}},
	}
	rep := runCheck(t, f, true, false)
	want := `Could not determine whether the firewall forwards traffic between clients on awg0 (IPv4): it is dropped (iptables chain FORWARD policy DROP) unless it matches one of these rules: "-A FORWARD -s 10.66.66.0/24 -d 10.66.66.0/24 -p tcp -m tcp --dport 22 -j ACCEPT".`
	if len(rep.Findings) != 1 || !strings.HasPrefix(rep.Findings[0].Message, want) {
		t.Errorf("findings = %+v", rep.Findings)
	}
}

func TestCheckLegacyTables(t *testing.T) {
	f := &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds: map[string]fakeResult{
			"iptables-save":        {out: nftBackendWithLegacyWarning},
			"iptables-legacy-save": {out: legacyDropSave},
		},
	}
	rep := runCheck(t, f, true, false)
	if len(rep.Findings) != 1 || rep.Findings[0].Kind != KindForwardDropped {
		t.Errorf("findings = %+v", rep.Findings)
	}
}

func TestCheckUFWOnly(t *testing.T) {
	// iptables-save missing: trust ufw's own status
	f := &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds:  map[string]fakeResult{"ufw status verbose": {out: ufwIncidentStatus}},
	}
	rep := runCheck(t, f, true, true)
	if len(rep.Findings) != 2 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if f := rep.Findings[0]; f.Source != "ufw" || f.Family != "ipv4" || !strings.Contains(f.Message, "Ping between clients") {
		t.Errorf("finding = %+v", f)
	}

	f.cmds["ufw status verbose"] = fakeResult{out: ufwFixedStatus}
	if rep := runCheck(t, f, true, true); len(rep.Findings) != 0 {
		t.Errorf("findings = %+v", rep.Findings)
	}
	f.cmds["ufw status verbose"] = fakeResult{out: ufwInactiveStatus}
	rep = runCheck(t, f, true, true)
	if len(rep.Findings) != 0 {
		t.Errorf("findings = %+v", rep.Findings)
	}
	if !contains(rep.Checked, "ufw status verbose (inactive)") {
		t.Errorf("checked = %q", rep.Checked)
	}
}

func TestCheckNft(t *testing.T) {
	f := &fakeRunner{
		files: fwdFiles("1", "1"),
		cmds:  map[string]fakeResult{"nft list ruleset": {out: nftDropRuleset}},
	}
	rep := runCheck(t, f, true, true)
	if len(rep.Findings) != 1 {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	n := rep.Findings[0]
	if n.Source != "nftables" || n.Family != "ipv4+ipv6" ||
		n.Fix[0] != "sudo nft insert rule inet filter forward iifname awg0 oifname awg0 accept" {
		t.Errorf("finding = %+v", n)
	}
	for _, s := range []string{"(IPv4+IPv6)", "nftables chain inet filter forward policy drop", "Ping between clients"} {
		if !strings.Contains(n.Message, s) {
			t.Errorf("message lacks %q: %s", s, n.Message)
		}
	}
	if !strings.Contains(n.Note, `iifname "awg0" oifname "awg0" accept`) {
		t.Errorf("note = %s", n.Note)
	}
	for _, rs := range []string{nftAcceptRuleset, nftFirewalldRuleset, nftCompatRuleset, nftDormantRuleset} {
		f.cmds["nft list ruleset"] = fakeResult{out: rs}
		if rep := runCheck(t, f, true, true); len(rep.Findings) != 0 {
			t.Errorf("findings = %+v", rep.Findings)
		}
	}
}

func TestCheckMissingTools(t *testing.T) {
	f := &fakeRunner{files: fwdFiles("1", "1"), cmds: map[string]fakeResult{}}
	rep := runCheck(t, f, true, true)
	if len(rep.Findings) != 0 {
		t.Errorf("findings = %+v", rep.Findings)
	}
	want := []string{"ufw: not installed", "iptables-save: not installed", "ip6tables-save: not installed", "nft: not installed"}
	if strings.Join(rep.Skipped, "|") != strings.Join(want, "|") {
		t.Errorf("skipped = %q", rep.Skipped)
	}
	wantChecked := []string{"net.ipv4.ip_forward", "net.ipv6.conf.all.forwarding"}
	if strings.Join(rep.Checked, "|") != strings.Join(wantChecked, "|") {
		t.Errorf("checked = %q", rep.Checked)
	}
}

func TestCheckNotRoot(t *testing.T) {
	f := &fakeRunner{
		files: fwdFiles("0", "1"),
		cmds: map[string]fakeResult{
			"iptables-save":      {err: errors.New("exit status 1: iptables-save v1.8.7 (nf_tables): Could not fetch rule set generation id: Permission denied (you must be root)")},
			"ufw status verbose": {err: errors.New("exit status 1: ERROR: You need to be root to run this script")},
			"nft list ruleset":   {err: errors.New("exit status 1: netlink: Error: cache initialization failed: Operation not permitted")},
		},
	}
	rep := runCheck(t, f, true, false)
	if len(rep.Findings) != 1 || rep.Findings[0].Kind != KindForwardingOff {
		t.Errorf("findings = %+v", rep.Findings)
	}
	want := []string{
		"ufw status verbose: needs root (permission denied)",
		"iptables-save: needs root (permission denied)",
		"nft list ruleset: needs root (permission denied)",
	}
	if strings.Join(rep.Skipped, "|") != strings.Join(want, "|") {
		t.Errorf("skipped = %q", rep.Skipped)
	}
}

func TestCheckFailuresAndTimeout(t *testing.T) {
	old := cmdTimeout
	cmdTimeout = 50 * time.Millisecond
	defer func() { cmdTimeout = old }()
	f := &fakeRunner{
		files: map[string]fakeResult{
			"/proc/sys/net/ipv4/ip_forward": {err: &fs.PathError{Op: "open", Path: "/proc/sys/net/ipv4/ip_forward", Err: fs.ErrPermission}},
		},
		cmds: map[string]fakeResult{
			"iptables-save":      {err: context.DeadlineExceeded},
			"ufw status verbose": {out: "something else entirely\n"},
			"nft list ruleset":   {err: fmt.Errorf("exit status 1: Error: syntax error\nmore")},
		},
	}
	rep := runCheck(t, f, true, true)
	if len(rep.Findings) != 0 {
		t.Errorf("findings = %+v", rep.Findings)
	}
	want := []string{
		"net.ipv4.ip_forward: permission denied",
		"net.ipv6.conf.all.forwarding: not available (open /proc/sys/net/ipv6/conf/all/forwarding: file does not exist)",
		"ufw status verbose: unrecognised output",
		"iptables-save: timed out",
		"ip6tables-save: not installed",
		"nft list ruleset: failed: exit status 1: Error: syntax error",
	}
	if strings.Join(rep.Skipped, "|") != strings.Join(want, "|") {
		t.Errorf("skipped:\n%s", strings.Join(rep.Skipped, "\n"))
	}
}

func TestCheckInvalidIface(t *testing.T) {
	for _, iface := range []string{"", "awg0; reboot", "a-very-long-interface-name", "awg 0"} {
		f2 := &fakeRunner{files: fwdFiles("0", "0"), cmds: map[string]fakeResult{}, t: t}
		rep := check(context.Background(), f2, iface, true, true)
		if len(rep.Findings) != 0 || len(rep.Skipped) != 1 || len(f2.calls) != 0 {
			t.Errorf("%q: %+v", iface, rep)
		}
	}
}

func TestCheckNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("only meaningful on other systems")
	}
	f := incidentRunner()
	f.t = t
	rep := Check(context.Background(), f, "awg0", true, true)
	if len(rep.Findings)+len(rep.Checked)+len(rep.Skipped) != 0 || len(f.calls) != 0 {
		t.Errorf("non-Linux report = %+v", rep)
	}
}

// All texts must be ASCII; Chinese texts may add CJK ideographs only.
func TestMessagesASCII(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	scenarios := []*fakeRunner{
		incidentRunner(),
		{files: fwdFiles("0", "0"), cmds: map[string]fakeResult{
			"iptables-save": {out: dockerSave}, "ip6tables-save": {out: ufw6IncidentSave},
			"nft list ruleset": {out: nftDropRuleset},
		}},
		{files: fwdFiles("1", "1"), cmds: map[string]fakeResult{"iptables-save": {out: conditionalSave}}},
		{files: fwdFiles("1", "1"), cmds: map[string]fakeResult{"iptables-save": {out: nfqueueSave}}},
		{files: fwdFiles("1", "1"), cmds: map[string]fakeResult{"iptables-save": {out: finalRejectSave},
			"ufw status verbose": {err: errors.New("Permission denied")}}},
		{files: fwdFiles("1", "1"), cmds: map[string]fakeResult{"ufw status verbose": {out: ufwRejectStatus}}},
	}
	for _, lang := range []string{i18n.EN, i18n.ZH} {
		i18n.SetLang(lang)
		for i, f := range scenarios {
			f.calls = nil
			rep := runCheck(t, f, true, true)
			var texts []string
			for _, fd := range rep.Findings {
				texts = append(texts, fd.Text())
				texts = append(texts, fd.Fix...)
			}
			texts = append(texts, rep.Checked...)
			texts = append(texts, rep.Skipped...)
			if len(rep.Findings) == 0 {
				t.Errorf("scenario %d: no findings", i)
			}
			for _, s := range texts {
				for _, r := range s {
					if r >= 0x20 && r <= 0x7e {
						continue
					}
					if lang == i18n.ZH && r >= 0x4e00 && r <= 0x9fff {
						continue
					}
					t.Errorf("%s scenario %d: bad rune %q in %q", lang, i, r, s)
					break
				}
			}
		}
	}
}

func TestIncidentFake(t *testing.T) {
	defer i18n.SetLang(i18n.EN)
	i18n.SetLang(i18n.EN)
	f := IncidentFake()
	rep := CheckWith(context.Background(), f, "awg0", true, false)
	if len(rep.Findings) != 1 || rep.Findings[0].Text() != incidentEN {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if got := strings.Join(f.Calls(), "|"); got != "ufw status verbose|iptables-save|nft list ruleset" {
		t.Errorf("calls = %s", got)
	}
}
