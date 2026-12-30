// Package svcinstall installs, removes and controls the Advanced-WG system
// service (systemd, launchd, Windows Service Control Manager).
package svcinstall

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
)

// Names used by the service managers.
const (
	ServiceName  = "advanced-wg"              // systemd unit / Windows service name
	DisplayName  = "Advanced-WG"              // Windows display name
	LaunchdLabel = "com.alanwine.advanced-wg" // launchd label (macOS)

	LinuxBinary  = "/usr/local/bin/advanced-wg"
	LinuxUnit    = "/etc/systemd/system/advanced-wg.service"
	DarwinBinary = "/usr/local/bin/advanced-wg"
	DarwinPlist  = "/Library/LaunchDaemons/" + LaunchdLabel + ".plist"
	DarwinLog    = "/var/log/advanced-wg.log"

	// DataDirSDDL is the security descriptor applied to the Windows data
	// directory: protected DACL, full control for LocalSystem and
	// Administrators only, inherited by files and subdirectories.
	DataDirSDDL = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

	// ServiceDescription is shown by the service managers.
	ServiceDescription = "Advanced-WG service: runs WireGuard + Xray instances and serves the local control API"
)

// Options of install.
type Options struct {
	DataDir    string // empty = config.SystemDirFor(goos)
	Lang       string // en | zh, stored as the saved language setting (empty = keep it)
	Group      string // Linux/macOS: group allowed to use the control socket
	ImportFrom string // copy state.json from this legacy data dir
	NoStart    bool
	DryRun     bool
	Binary     string // source binary to copy; empty = os.Executable()
}

// File is a file the plan writes.
type File struct {
	Path    string
	Mode    uint32
	Content string
}

// Plan is everything install would do on one platform.
type Plan struct {
	GOOS         string
	BinaryTarget string
	DataDir      string
	Lang         string // language saved in the settings (empty = unchanged)
	Endpoint     string
	Files        []File
	Commands     [][]string
	// Windows service parameters
	ServiceName string
	DisplayName string
	Args        []string
	Notes       []string

	// CommandLine is the full service command line, quoted for GOOS.
	CommandLine string
	// Prepare commands run before Commands; their failures are ignored
	// (they remove a previous installation).
	Prepare [][]string
	// DataDirMode is the mode of a newly created data directory (Linux/macOS).
	DataDirMode uint32
	// Windows only.
	Description string
	StartType   string          // automatic
	Account     string          // LocalSystem
	Restarts    []time.Duration // recovery: restart delays after the 1st, 2nd, 3rd failure
	ResetPeriod time.Duration   // recovery: failure count reset period
	PathEntry   string          // directory added to the system PATH
	DataDirSDDL string          // ACL of the data directory
}

// State is the service state.
type State struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Detail    string `json:"detail,omitempty"`
}

var groupRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func usage(en, zh string, a ...any) error {
	return ctl.Errorf(ctl.CodeUsage, i18n.T(en, zh), a...)
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isAbsFor(goos, p string) bool {
	if goos == "windows" {
		if strings.HasPrefix(p, `\\`) {
			return true
		}
		return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
	}
	return strings.HasPrefix(p, "/")
}

// programFiles is %ProgramFiles% on Windows hosts, else the usual default.
func programFiles(goos string) string {
	if goos == "windows" && runtime.GOOS == "windows" {
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			return pf
		}
	}
	return `C:\Program Files`
}

// WindowsInstallDir is the directory of the installed binary on Windows.
func WindowsInstallDir() string { return programFiles("windows") + `\` + DisplayName }

// serviceArgs are the arguments of the service command line.
func serviceArgs(goos string, o Options, dataDir string) []string {
	// (no --lang: it would override the saved language at every start)
	args := []string{"--data", dataDir, "service"}
	if o.Group != "" && goos != "windows" {
		args = append(args, "--group", o.Group)
	}
	return args
}

// BuildPlan computes the install plan for goos (pure: no changes, usable for any goos).
func BuildPlan(goos string, o Options) (*Plan, error) {
	switch goos {
	case "linux", "darwin", "windows":
	default:
		return nil, usage("installing the service is not supported on %s (supported: linux, darwin, windows)",
			"不支持在 %s 上安装服务（支持：linux、darwin、windows）", goos)
	}
	if o.Lang != "" && o.Lang != i18n.EN && o.Lang != i18n.ZH {
		return nil, usage("invalid --lang %q (en or zh)", "--lang 取值无效：%q（应为 en 或 zh）", o.Lang)
	}
	if o.Group != "" {
		if goos == "windows" {
			return nil, usage("--group is only supported on Linux and macOS (on Windows, only Administrators can use the service)",
				"--group 仅支持 Linux 和 macOS（Windows 上只有管理员可以使用服务）")
		}
		if !groupRe.MatchString(o.Group) {
			return nil, usage("invalid group name %q", "组名无效：%q", o.Group)
		}
	}
	dataDir := o.DataDir
	if dataDir == "" {
		dataDir = config.SystemDirFor(goos)
	}
	if hasControl(dataDir) || !isAbsFor(goos, dataDir) {
		return nil, usage("the data directory must be an absolute path: %q", "数据目录必须是绝对路径：%q", dataDir)
	}
	p := &Plan{
		GOOS:        goos,
		DataDir:     dataDir,
		Lang:        o.Lang,
		Endpoint:    ipc.EndpointFor(goos),
		ServiceName: ServiceName,
		Args:        serviceArgs(goos, o, dataDir),
	}
	switch goos {
	case "linux":
		buildLinux(p, o)
	case "darwin":
		buildDarwin(p, o)
	case "windows":
		buildWindows(p, o)
	}
	return p, nil
}

func buildLinux(p *Plan, o Options) {
	p.BinaryTarget = LinuxBinary
	p.DataDirMode = 0o700
	argv := append([]string{p.BinaryTarget}, p.Args...)
	p.CommandLine = shJoin(argv)
	exec := make([]string, len(argv))
	for i, a := range argv {
		exec[i] = systemdQuote(a)
	}
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + ServiceDescription + "\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("ExecStart=" + strings.Join(exec, " ") + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("KillMode=control-group\n")
	b.WriteString("TimeoutStopSec=30\n")
	b.WriteString("# directory of the control socket\n")
	b.WriteString("RuntimeDirectory=advanced-wg\n")
	b.WriteString("RuntimeDirectoryMode=0755\n")
	b.WriteString("LimitNOFILE=65535\n")
	b.WriteString("# Hardening that keeps WireGuard working: wg-quick changes routes,\n")
	b.WriteString("# firewall rules, sysctls and /etc/resolv.conf, so no ProtectSystem,\n")
	b.WriteString("# ProtectKernelTunables or device restrictions.\n")
	b.WriteString("NoNewPrivileges=yes\n")
	b.WriteString("PrivateTmp=yes\n")
	if !underHome(p.DataDir) {
		b.WriteString("ProtectHome=read-only\n")
	}
	b.WriteString("ProtectControlGroups=yes\n")
	b.WriteString("ProtectHostname=yes\n")
	b.WriteString("LockPersonality=yes\n")
	b.WriteString("RestrictRealtime=yes\n")
	b.WriteString("RestrictSUIDSGID=yes\n")
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	p.Files = []File{{Path: LinuxUnit, Mode: 0o644, Content: b.String()}}
	p.Commands = [][]string{
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", ServiceName},
	}
	if !o.NoStart {
		// restart (not start) so that a reinstall picks up the new binary
		p.Commands = append(p.Commands, []string{"systemctl", "restart", ServiceName})
	}
	p.Notes = append(p.Notes,
		i18n.T("Logs: journalctl -u advanced-wg", "日志：journalctl -u advanced-wg"))
	p.Notes = append(p.Notes, commonUnixNotes(p, o)...)
}

func buildDarwin(p *Plan, o Options) {
	p.BinaryTarget = DarwinBinary
	p.DataDirMode = 0o700
	argv := append([]string{p.BinaryTarget}, p.Args...)
	p.CommandLine = shJoin(argv)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	kv := func(k, v string) {
		b.WriteString("\t<key>" + k + "</key>\n\t<string>" + xmlEscape(v) + "</string>\n")
	}
	kv("Label", LaunchdLabel)
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range argv {
		b.WriteString("\t\t<string>" + xmlEscape(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<true/>\n")
	b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	// wg-quick, wireguard-go and bash 4 usually come from Homebrew
	b.WriteString("\t\t<key>PATH</key>\n\t\t<string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>\n")
	b.WriteString("\t</dict>\n")
	kv("StandardOutPath", DarwinLog)
	kv("StandardErrorPath", DarwinLog)
	b.WriteString("</dict>\n</plist>\n")
	p.Files = []File{{Path: DarwinPlist, Mode: 0o644, Content: b.String()}}
	p.Prepare = [][]string{{"launchctl", "bootout", "system/" + LaunchdLabel}}
	if !o.NoStart {
		p.Commands = [][]string{
			{"launchctl", "bootstrap", "system", DarwinPlist},
			{"launchctl", "kickstart", "system/" + LaunchdLabel},
		}
	}
	p.Notes = append(p.Notes, i18n.T("Logs: "+DarwinLog, "日志："+DarwinLog))
	if o.NoStart {
		p.Notes = append(p.Notes, i18n.T(
			"--no-start: launchd loads the service at the next boot; start it now with: advanced-wg service start",
			"--no-start：launchd 会在下次开机时加载服务；立即启动：advanced-wg service start"))
	}
	p.Notes = append(p.Notes, commonUnixNotes(p, o)...)
}

func commonUnixNotes(p *Plan, o Options) []string {
	notes := []string{fmt.Sprintf(i18n.T("The data directory is created with mode %04o (owner root).", "数据目录以权限 %04o 创建（属主 root）。"), p.DataDirMode)}
	if o.Group != "" {
		notes = append(notes, fmt.Sprintf(i18n.T(
			"Members of group %q can use the TUI and command line without sudo (control socket mode 0660, root:%s).",
			"%q 组的成员无需 sudo 即可使用 TUI 和命令行（控制 socket 权限 0660，属主 root:%s）。"), o.Group, o.Group))
	} else {
		notes = append(notes, i18n.T(
			"Only root can use the control socket (reinstall with --group NAME to allow a group).",
			"只有 root 可以使用控制 socket（可用 --group 组名 重新安装以允许某个组）。"))
	}
	return notes
}

func buildWindows(p *Plan, o Options) {
	dir := WindowsInstallDir()
	p.BinaryTarget = dir + `\advanced-wg.exe`
	p.DisplayName = DisplayName
	p.Description = ServiceDescription
	p.StartType = "automatic"
	p.Account = "LocalSystem"
	p.Restarts = []time.Duration{5 * time.Second, 10 * time.Second, 30 * time.Second}
	p.ResetPeriod = 24 * time.Hour
	p.PathEntry = dir
	p.DataDirSDDL = DataDirSDDL
	p.CommandLine = winJoin(append([]string{p.BinaryTarget}, p.Args...))
	p.Prepare = [][]string{{"sc.exe", "stop", ServiceName}}
	p.Commands = [][]string{
		{"sc.exe", "create", ServiceName, "binPath=", p.CommandLine, "start=", "auto", "obj=", "LocalSystem", "DisplayName=", DisplayName},
		{"sc.exe", "description", ServiceName, ServiceDescription},
		{"sc.exe", "failure", ServiceName, "reset=", "86400", "actions=", "restart/5000/restart/10000/restart/30000"},
		{"sc.exe", "failureflag", ServiceName, "1"},
	}
	if !o.NoStart {
		p.Commands = append(p.Commands, []string{"sc.exe", "start", ServiceName})
	}
	p.Notes = append(p.Notes,
		i18n.T("The commands above are sc.exe equivalents; install calls the service control manager API directly (an existing service is stopped and updated in place).",
			"以上为等价的 sc.exe 命令；install 直接调用服务控制管理器 API（已存在的服务会先停止再原地更新）。"),
		fmt.Sprintf(i18n.T("Adds %s to the system PATH (HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment) and broadcasts WM_SETTINGCHANGE.",
			"将 %s 加入系统 PATH（HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment）并广播 WM_SETTINGCHANGE。"), dir),
		fmt.Sprintf(i18n.T("Data directory ACL (SDDL): %s = full control for SYSTEM and Administrators only, inherited.",
			"数据目录 ACL（SDDL）：%s，即仅 SYSTEM 和 Administrators 拥有完全控制权限，可继承。"), DataDirSDDL),
		i18n.T("Logs: <data dir>\\service.log (truncated at 5 MB)", "日志：<数据目录>\\service.log（超过 5 MB 时清空）"),
		i18n.T("Only elevated Administrators and SYSTEM can use the control pipe.", "只有已提升权限的管理员和 SYSTEM 可以使用控制管道。"),
	)
}

// underHome reports whether a Linux path is affected by ProtectHome=.
func underHome(p string) bool {
	for _, h := range []string{"/home", "/root", "/run/user"} {
		if p == h || strings.HasPrefix(p, h+"/") {
			return true
		}
	}
	return false
}

var shSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shQuote quotes s for a POSIX shell.
func shQuote(s string) string {
	if shSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shQuote(a)
	}
	return strings.Join(q, " ")
}

// systemdQuote quotes one ExecStart= argument (systemd.service(5) "Command lines").
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.ReplaceAll(s, "$", "$$")
	if s != "" && !strings.ContainsAny(s, " \t\"'\\;") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// systemdSplit splits an ExecStart= value quoted by systemdQuote.
func systemdSplit(s string) []string {
	var out []string
	var cur strings.Builder
	inQ, have := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQ && c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case c == '"':
			inQ, have = !inQ, true
		case !inQ && (c == ' ' || c == '\t'):
			if have || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		case c == '%' && i+1 < len(s) && s[i+1] == '%', c == '$' && i+1 < len(s) && s[i+1] == '$':
			i++
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}
	if have || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// winEscapeArg quotes one argument like syscall.EscapeArg on Windows (the
// service control manager stores the command line built this way).
func winEscapeArg(s string) string {
	if s == "" {
		return `""`
	}
	needsBackslash, hasSpace := false, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\\':
			needsBackslash = true
		case ' ', '\t':
			hasSpace = true
		}
	}
	if !needsBackslash && !hasSpace {
		return s
	}
	if !needsBackslash {
		return `"` + s + `"`
	}
	var b strings.Builder
	if hasSpace {
		b.WriteByte('"')
	}
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		default:
			slashes = 0
		case '\\':
			slashes++
		case '"':
			for ; slashes > 0; slashes-- {
				b.WriteByte('\\')
			}
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	if hasSpace {
		for ; slashes > 0; slashes-- {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
	}
	return b.String()
}

func winJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = winEscapeArg(a)
	}
	return strings.Join(q, " ")
}

func samePathEntry(a, b string) bool {
	norm := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), `\/`) }
	return strings.EqualFold(norm(a), norm(b))
}

// pathListAdd appends dir to a Windows PATH value unless it is already there.
func pathListAdd(list, dir string) (string, bool) {
	for _, e := range strings.Split(list, ";") {
		if samePathEntry(e, dir) {
			return list, false
		}
	}
	if list != "" && !strings.HasSuffix(list, ";") {
		list += ";"
	}
	return list + dir, true
}

// pathListRemove removes dir from a Windows PATH value.
func pathListRemove(list, dir string) (string, bool) {
	parts := strings.Split(list, ";")
	keep := parts[:0]
	changed := false
	for _, e := range parts {
		if samePathEntry(e, dir) {
			changed = true
			continue
		}
		keep = append(keep, e)
	}
	return strings.Join(keep, ";"), changed
}

var plistStringRe = regexp.MustCompile(`<string>([^<]*)</string>`)

func xmlUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&").Replace(s)
}

// DataDirFromUnit returns the --data of a systemd unit written by install ("" if none).
func DataDirFromUnit(unit string) string {
	for _, l := range strings.Split(unit, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
			if d := dataDirFromArgs(systemdSplit(v)); d != "" {
				return d
			}
		}
	}
	return ""
}

// DataDirFromPlist returns the --data of a launchd plist written by install ("" if none).
func DataDirFromPlist(plist string) string {
	i := strings.Index(plist, "<key>ProgramArguments</key>")
	if i < 0 {
		return ""
	}
	s := plist[i:]
	if j := strings.Index(s, "</array>"); j >= 0 {
		s = s[:j]
	}
	var argv []string
	for _, m := range plistStringRe.FindAllStringSubmatch(s, -1) {
		argv = append(argv, xmlUnescape(m[1]))
	}
	return dataDirFromArgs(argv)
}

// DataDirFromCommandLine returns the --data of a Windows service command line ("" if none).
func DataDirFromCommandLine(cmdline string) string {
	return dataDirFromArgs(winSplit(cmdline))
}

// winSplit splits a command line like CommandLineToArgvW (inverse of winEscapeArg).
func winSplit(s string) []string {
	var out []string
	var cur strings.Builder
	inQ, have := false, false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			n := 0
			for i < len(s) && s[i] == '\\' {
				n++
				i++
			}
			if i < len(s) && s[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteByte('"')
					i++
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
			}
			continue
		case c == '"':
			inQ, have = !inQ, true
		case !inQ && (c == ' ' || c == '\t'):
			if have || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteByte(c)
		}
		i++
	}
	if have || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// dataDirFromArgs returns the value of --data in a service command line.
func dataDirFromArgs(argv []string) string {
	for i, a := range argv {
		if a == "--data" && i+1 < len(argv) {
			return argv[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--data="); ok {
			return v
		}
	}
	return ""
}

func fmtDuration(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	default:
		return d.String()
	}
}

// Render prints a plan (used by --dry-run).
func (p *Plan) Render() string {
	var b strings.Builder
	line := func(label, v string) { fmt.Fprintf(&b, "%-22s %s\n", label+":", v) }
	fmt.Fprintf(&b, "== %s (%s) ==\n", i18n.T("Install plan", "安装计划"), p.GOOS)
	line(i18n.T("Binary", "程序"), p.BinaryTarget+"  "+i18n.T("(copy of this executable)", "（复制当前可执行文件）"))
	if p.DataDirMode != 0 {
		line(i18n.T("Data directory", "数据目录"), fmt.Sprintf("%s  (%s %04o)", p.DataDir, i18n.T("mode", "权限"), p.DataDirMode))
	} else {
		line(i18n.T("Data directory", "数据目录"), p.DataDir)
	}
	if p.DataDirSDDL != "" {
		line(i18n.T("Data directory ACL", "数据目录 ACL"), p.DataDirSDDL)
	}
	if p.Lang != "" {
		line(i18n.T("Language setting", "语言设置"), p.Lang)
	}
	line(i18n.T("Control endpoint", "控制端点"), p.Endpoint)
	line(i18n.T("Service name", "服务名称"), p.ServiceName)
	line(i18n.T("Command line", "命令行"), p.CommandLine)
	if p.GOOS == "windows" {
		b.WriteString("\n-- " + i18n.T("Windows service parameters", "Windows 服务参数") + " --\n")
		line(i18n.T("Display name", "显示名称"), p.DisplayName)
		line(i18n.T("Description", "描述"), p.Description)
		line(i18n.T("Start type", "启动类型"), p.StartType)
		line(i18n.T("Account", "运行账户"), p.Account)
		line(i18n.T("Executable", "可执行文件"), p.BinaryTarget)
		line(i18n.T("Arguments", "参数"), winJoin(p.Args))
		var rs []string
		for _, d := range p.Restarts {
			rs = append(rs, i18n.T("restart after ", "重启，延迟 ")+fmtDuration(d))
		}
		line(i18n.T("Recovery", "失败恢复"), strings.Join(rs, ", "))
		line(i18n.T("Reset failures after", "失败计数重置"), fmtDuration(p.ResetPeriod))
		line(i18n.T("Add to system PATH", "加入系统 PATH"), p.PathEntry)
	}
	for _, f := range p.Files {
		fmt.Fprintf(&b, "\n-- %s: %s (%s %04o) --\n", i18n.T("File", "文件"), f.Path, i18n.T("mode", "权限"), f.Mode)
		b.WriteString(f.Content)
		if !strings.HasSuffix(f.Content, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("-- " + i18n.T("end of file", "文件结束") + " --\n")
	}
	join := shJoin
	if p.GOOS == "windows" {
		join = winJoin
	}
	if len(p.Prepare) > 0 {
		b.WriteString("\n" + i18n.T("Prepare (errors ignored, removes a previous installation):", "准备（忽略错误，用于移除旧的安装）：") + "\n")
		for _, c := range p.Prepare {
			b.WriteString("  $ " + join(c) + "\n")
		}
	}
	if len(p.Commands) > 0 {
		b.WriteString("\n" + i18n.T("Commands:", "命令：") + "\n")
		for _, c := range p.Commands {
			b.WriteString("  $ " + join(c) + "\n")
		}
	}
	if len(p.Notes) > 0 {
		b.WriteString("\n" + i18n.T("Notes:", "说明：") + "\n")
		for _, n := range p.Notes {
			b.WriteString("  - " + n + "\n")
		}
	}
	return b.String()
}

// errNotAdmin is returned when install/uninstall/control lacks privileges.
func errNotAdmin(goos string) error {
	if goos == "windows" {
		return ctl.New(ctl.CodePermission, i18n.T(
			"this needs Administrator rights: run it from an elevated terminal (Run as administrator)",
			"此操作需要管理员权限：请在以管理员身份运行的终端中执行"))
	}
	return ctl.New(ctl.CodePermission, i18n.T(
		"this needs root: run it with sudo",
		"此操作需要 root 权限：请使用 sudo 执行"))
}

// isAdmin is replaceable in tests.
var isAdmin = currentIsAdmin

// Install installs the service on this machine (needs root/Administrator).
func Install(o Options, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if o.DataDir != "" {
		abs, err := filepath.Abs(o.DataDir)
		if err != nil {
			return ctl.Wrap(ctl.CodeUsage, err)
		}
		o.DataDir = abs
	}
	p, err := BuildPlan(runtime.GOOS, o)
	if err != nil {
		return err
	}
	if o.DryRun {
		_, err := io.WriteString(out, p.Render())
		return err
	}
	if !isAdmin() {
		return errNotAdmin(runtime.GOOS)
	}
	src := o.Binary
	if src == "" {
		if src, err = os.Executable(); err != nil {
			return err
		}
	}
	if src, err = filepath.Abs(src); err != nil {
		return err
	}
	if st, err := os.Stat(src); err != nil || st.IsDir() {
		return ctl.Errorf(ctl.CodeNotFound, i18n.T("binary to install not found: %s", "找不到要安装的程序：%s"), src)
	}
	if o.ImportFrom != "" {
		if !config.HasState(o.ImportFrom) {
			return ctl.Errorf(ctl.CodeNotFound, i18n.T("--import-from: %s has no state.json", "--import-from：%s 中没有 state.json"), o.ImportFrom)
		}
		if config.HasState(p.DataDir) {
			return ctl.Errorf(ctl.CodeConflict, i18n.T(
				"--import-from: %s already has a state.json; not overwriting it (move it away first)",
				"--import-from：%s 已有 state.json，不会覆盖（请先移走）"), p.DataDir)
		}
	} else if legacy := config.LegacyDir(); legacy != "" && !samePath(legacy, p.DataDir) && config.HasState(legacy) && !config.HasState(p.DataDir) {
		fmt.Fprintf(out, i18n.T(
			"Hint: found data of an earlier version in %s. The service uses %s; to take it over, reinstall with: advanced-wg install --import-from %s\n",
			"提示：在 %s 发现旧版本的数据。服务使用 %s；如需迁移，请重新安装：advanced-wg install --import-from %s\n"),
			legacy, p.DataDir, shQuote(legacy))
	}
	return installPlatform(p, o, src, out)
}

// saveLang stores the language given to install as the saved setting, which
// the service follows. It runs before the service is started.
func saveLang(dir, lang string) error {
	if lang == "" {
		return nil
	}
	st, err := config.Open(dir)
	if err != nil {
		return err
	}
	return st.Update(func(d *config.Data) error {
		d.Settings.Language = lang
		return nil
	})
}

// importState copies <from>/state.json into dir (which must not have one).
func importState(from, dir string, out io.Writer) error {
	if from == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(from, "state.json"))
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, "state.json")
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ctl.Errorf(ctl.CodeConflict, i18n.T("%s already exists; not overwriting it", "%s 已存在，不会覆盖"), dst)
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(dst)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, i18n.T("Imported %s -> %s\n", "已导入 %s -> %s\n"), filepath.Join(from, "state.json"), dst)
	return nil
}

// writeFileAtomic writes b to path through a temporary file and a rename.
func writeFileAtomic(path string, b []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	if err := replaceFile(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// copyBinary copies src to dst atomically (no-op if they are the same file).
func copyBinary(src, dst string, out io.Writer) error {
	if samePath(src, dst) {
		fmt.Fprintf(out, i18n.T("Binary already in place: %s\n", "程序已在目标位置：%s\n"), dst)
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(dst, b, 0o755); err != nil {
		return fmt.Errorf("%s%s: %w", i18n.T("cannot install the binary to ", "无法安装程序到 "), dst, err)
	}
	fmt.Fprintf(out, i18n.T("Installed binary %s\n", "已安装程序 %s\n"), dst)
	return nil
}

func samePath(a, b string) bool {
	if ca, err := filepath.EvalSymlinks(a); err == nil {
		a = ca
	}
	if cb, err := filepath.EvalSymlinks(b); err == nil {
		b = cb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// checkAction validates a Control action.
func checkAction(action string) error {
	switch action {
	case "start", "stop", "restart":
		return nil
	}
	return usage("unknown service action %q (start, stop or restart)", "未知的服务操作：%q（应为 start、stop 或 restart）", action)
}

func errNotInstalled() error {
	return ctl.New(ctl.CodeNotFound, i18n.T(
		"the Advanced-WG service is not installed (install it with: advanced-wg install)",
		"Advanced-WG 服务未安装（安装：advanced-wg install）"))
}

// Uninstall removes the service; purge also deletes the data directory.
func Uninstall(purge bool, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if _, err := BuildPlan(runtime.GOOS, Options{}); err != nil {
		return err
	}
	if !isAdmin() {
		return errNotAdmin(runtime.GOOS)
	}
	return uninstallPlatform(purge, out)
}

// Control runs start | stop | restart on the installed service.
func Control(action string) error {
	if err := checkAction(action); err != nil {
		return err
	}
	return controlPlatform(action)
}

// Status reports whether the service is installed and running.
func Status() (*State, error) { return statusPlatform() }

// purgeDataDir removes the data directory (uninstall --purge).
func purgeDataDir(dir string, out io.Writer) error {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
		return fmt.Errorf("refusing to delete %q", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	fmt.Fprintf(out, i18n.T("Deleted data directory %s\n", "已删除数据目录 %s\n"), dir)
	return nil
}

// ExecFromUnit returns the program of a systemd unit's ExecStart= ("" if none).
func ExecFromUnit(unit string) string {
	for _, l := range strings.Split(unit, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
			if argv := systemdSplit(v); len(argv) > 0 {
				return argv[0]
			}
		}
	}
	return ""
}

// ExecFromPlist returns ProgramArguments[0] of a launchd plist ("" if none).
func ExecFromPlist(plist string) string {
	i := strings.Index(plist, "<key>ProgramArguments</key>")
	if i < 0 {
		return ""
	}
	s := plist[i:]
	if j := strings.Index(s, "</array>"); j >= 0 {
		s = s[:j]
	}
	if m := plistStringRe.FindStringSubmatch(s); m != nil {
		return xmlUnescape(m[1])
	}
	return ""
}

// ExecFromCommandLine returns the program of a Windows service command line.
func ExecFromCommandLine(cmdline string) string {
	if argv := winSplit(cmdline); len(argv) > 0 {
		return argv[0]
	}
	return ""
}
