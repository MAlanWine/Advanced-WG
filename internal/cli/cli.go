// Package cli is the non-interactive command line of Advanced-WG.
//
// Every command is a client of the background service (through the local
// control API, package ipc). When the service is not running, configuration
// commands edit state.json directly under its file lock (an offline
// core.Engine) and runtime commands fail with exit code 6. See doc.go for the
// JSON output shapes and help.go for the command reference.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/upgrade"
)

// TUIOptions are passed to the TUI.
type TUIOptions struct {
	DataDir  string
	Endpoint string
	// LangFixed: the language was chosen by --lang or ADVANCED_WG_LANG (and
	// is already active), so the saved setting must not replace it.
	LangFixed bool
}

// RunTUI starts the TUI; set by package main (keeps cli independent of tui).
var RunTUI func(o TUIOptions) error

// Env is the process environment (replaceable in tests).
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	// Context optionally bounds the command; cancelling it stops `logs -f`
	// (which otherwise runs until SIGINT/SIGTERM). nil = background.
	Context context.Context
}

// Main runs the command line with the real environment and returns the exit code.
func Main(args []string) int {
	return Run(args, Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv})
}

// errHelpShown is returned after help was printed on request (exit 0).
var errHelpShown = errors.New("help shown")

// app is the state of one command line run.
type app struct {
	env Env
	ctx context.Context

	dataDir string // --data
	socket  string // --socket
	lang    string // --lang

	langFixed bool   // language chosen by --lang or ADVANCED_WG_LANG
	path      string // command path for usage hints, e.g. "server create"

	ctrl    ctl.Controller
	cleanup []func()
}

// Run runs one command line and returns the exit code.
func Run(args []string, env Env) int {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if env.Getenv == nil {
		env.Getenv = os.Getenv
	}
	if env.Context == nil {
		env.Context = context.Background()
	}
	a := &app{env: env, ctx: env.Context}
	defer a.close()
	err := a.run(args)
	if err == nil || errors.Is(err, errHelpShown) {
		return ctl.ExitOK
	}
	a.printErr(err)
	return ctl.ExitCode(err)
}

func (a *app) close() {
	for i := len(a.cleanup) - 1; i >= 0; i-- {
		a.cleanup[i]()
	}
	a.cleanup = nil
}

func (a *app) out() io.Writer { return a.env.Stdout }

func (a *app) printf(format string, v ...any) { fmt.Fprintf(a.env.Stdout, format, v...) }

func (a *app) println(v ...any) { fmt.Fprintln(a.env.Stdout, v...) }

func (a *app) warnf(format string, v ...any) {
	fmt.Fprintf(a.env.Stderr, i18n.T("warning: ", "警告: ")+format+"\n", v...)
}

func (a *app) notef(format string, v ...any) {
	fmt.Fprintf(a.env.Stderr, i18n.T("note: ", "提示: ")+format+"\n", v...)
}

// printJSON writes v as indented JSON on stdout.
func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.env.Stdout)
	enc.SetEscapeHTML(false) // keep <, > and & readable (join URL template)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (a *app) printErr(err error) {
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		msg = i18n.T("timed out", "超时") + ": " + msg
	}
	fmt.Fprintln(a.env.Stderr, i18n.T("error: ", "错误: ")+msg)
	if ctl.CodeOf(err) == ctl.CodeUsage {
		p := "advanced-wg"
		if a.path != "" {
			p += " " + a.path
		}
		fmt.Fprintf(a.env.Stderr, i18n.T("Run '%s --help' for usage.\n", "运行 '%s --help' 查看用法。\n"), p)
	}
}

// usageErr is a usage error (exit code 2).
func usageErr(format string, v ...any) error {
	return ctl.New(ctl.CodeUsage, fmt.Sprintf(format, v...))
}

// ---------------------------------------------------------------- environment

// dataDirPath is --data, else ADVANCED_WG_HOME, else the system directory.
func (a *app) dataDirPath() string {
	if a.dataDir != "" {
		return a.dataDir
	}
	if d := a.env.Getenv("ADVANCED_WG_HOME"); d != "" {
		return d
	}
	return config.SystemDir()
}

// dataDirExplicit reports whether the user chose the data directory.
func (a *app) dataDirExplicit() bool {
	return a.dataDir != "" || a.env.Getenv("ADVANCED_WG_HOME") != ""
}

// endpoint is --socket, else ADVANCED_WG_SOCKET, else the OS default.
func (a *app) endpoint() string {
	if a.socket != "" {
		return a.socket
	}
	if e := a.env.Getenv("ADVANCED_WG_SOCKET"); e != "" {
		return e
	}
	return ipc.EndpointFor(runtime.GOOS)
}

// initLang applies --lang > ADVANCED_WG_LANG > the saved setting > English.
// The service's setting is applied later, once connected.
func (a *app) initLang() {
	i18n.SetLang(i18n.EN)
	switch {
	case a.lang != "":
		i18n.SetLang(a.lang)
		a.langFixed = true
	case a.env.Getenv("ADVANCED_WG_LANG") != "":
		i18n.SetLang(a.env.Getenv("ADVANCED_WG_LANG"))
		a.langFixed = true
	default:
		if l := savedLang(a.dataDirPath()); l != "" {
			i18n.SetLang(l)
		}
	}
}

// savedLang reads settings.language from state.json without locking (best effort).
func savedLang(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return ""
	}
	var d struct {
		Settings struct {
			Language string `json:"language"`
		} `json:"settings"`
	}
	if json.Unmarshal(b, &d) != nil {
		return ""
	}
	return d.Settings.Language
}

// ---------------------------------------------------------------- dispatch

func (a *app) run(args []string) error {
	g := a.newFlags("")
	version := g.bool("version")
	g.fs.StringVar(&a.lang, "lang", "", "")
	if err := g.fs.Parse(args); err != nil {
		a.initLang()
		if errors.Is(err, errFlagHelp) {
			a.printf("%s", helpText(""))
			return errHelpShown
		}
		return ctl.New(ctl.CodeUsage, i18n.T("invalid arguments: ", "参数错误：")+err.Error())
	}
	if a.lang != "" && !validLang(a.lang) {
		a.initLang()
		return usageMsg(i18n.T("--lang must be en or zh", "--lang 只能是 en 或 zh"))
	}
	a.initLang()
	if *version {
		return a.cmdVersion(nil)
	}
	rest := g.fs.Args()
	if len(rest) == 0 {
		return a.cmdTUI(nil)
	}
	cmd, sub := rest[0], rest[1:]
	a.path = cmd
	switch cmd {
	case "tui":
		return a.cmdTUI(sub)
	case "help":
		return a.cmdHelp(sub)
	case "version":
		return a.cmdVersion(sub)
	case "info":
		return a.cmdInfo(sub)
	case "server":
		return a.cmdServer(sub)
	case "client":
		return a.cmdClient(sub)
	case "node", "nodes":
		a.path = "node"
		return a.cmdNode(sub)
	case "inbound", "inbounds":
		a.path = "inbound"
		return a.cmdInbound(sub)
	case "instance", "instances":
		a.path = "instance"
		return a.cmdInstance(sub)
	case "logs", "log":
		a.path = "logs"
		return a.cmdLogs(sub)
	case "settings":
		return a.cmdSettings(sub)
	case "apply":
		return a.cmdApply(sub)
	case "export":
		return a.cmdExport(sub)
	case "service":
		return a.cmdService(sub)
	case "daemon":
		fmt.Fprintln(a.env.Stderr, i18n.T(
			"warning: 'daemon' is deprecated and is now an alias of 'service'; install the system service with 'advanced-wg install'",
			"警告: 'daemon' 已弃用，现为 'service' 的别名；请使用 'advanced-wg install' 安装系统服务"))
		a.path = "service"
		return a.cmdServiceRun(sub)
	case "install":
		return a.cmdInstall(sub)
	case "uninstall":
		return a.cmdUninstall(sub)
	case "upgrade":
		return a.cmdUpgrade(sub)
	case upgrade.HelperCommand: // hidden: started by the service during an upgrade
		return a.cmdUpgradeHelper(sub)
	}
	a.path = ""
	return usageErr(i18n.T("unknown command %q", "未知命令「%s」"), cmd)
}

func validLang(l string) bool {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "en", "zh", "zh-cn", "cn", "en-us":
		return true
	}
	return false
}

// subcommand dispatches args[0] among subs.
func (a *app) subcommand(args []string, subs map[string]func([]string) error, aliases map[string]string) error {
	group := a.path
	if len(args) == 0 {
		return usageMsg(i18n.T("missing subcommand", "缺少子命令"))
	}
	s := args[0]
	if s == "-h" || s == "--help" || s == "-help" || s == "help" {
		a.printf("%s", helpText(group))
		return errHelpShown
	}
	if al, ok := aliases[s]; ok {
		s = al
	}
	fn, ok := subs[s]
	if !ok {
		return usageErr(i18n.T("unknown subcommand %q", "未知子命令「%s」"), args[0])
	}
	a.path = group + " " + s
	return fn(args[1:])
}

func (a *app) cmdTUI(args []string) error {
	f := a.newFlags("tui")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if RunTUI == nil {
		return ctl.New(ctl.CodeGeneral, i18n.T("the TUI is not available in this build", "此版本不包含 TUI"))
	}
	return RunTUI(TUIOptions{DataDir: a.dataDirPath(), Endpoint: a.endpoint(), LangFixed: a.langFixed})
}

func (a *app) cmdHelp(args []string) error {
	topic := strings.Join(args, " ")
	a.path = ""
	t := helpText(topic)
	if t == "" {
		return usageErr(i18n.T("no help for %q", "没有「%s」的帮助"), topic)
	}
	a.printf("%s", t)
	return nil
}

// versionOut is the JSON shape of `version --json`.
type versionOut struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	// Handoff is the upgrade handoff protocol this binary implements (see
	// package upgrade); a running service only upgrades to a binary with it.
	Handoff int `json:"handoff"`
}

func (a *app) cmdVersion(args []string) error {
	a.path = "version"
	f := a.newFlags("version")
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if *js {
		return a.printJSON(versionOut{Version: core.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Handoff: upgrade.HandoffProtocol})
	}
	a.printf("advanced-wg %s\n", core.Version)
	return nil
}

// usageMsg is a usage error with a fixed message (exit code 2).
func usageMsg(msg string) error { return ctl.New(ctl.CodeUsage, msg) }
