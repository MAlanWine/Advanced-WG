// Advanced-WG: a TUI service manager for WireGuard site-to-site networking,
// with an optional Xray (VLESS over TCP) transport for networks where UDP is
// throttled or unreliable.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
	"advancedwg/internal/tui"
	"advancedwg/internal/wg"
)

func usage(def string) string {
	return fmt.Sprintf(i18n.T(`Advanced-WG %s - WireGuard site-to-site networking manager with an Xray transport

Usage:
  advanced-wg [flags]                     open the TUI
  advanced-wg [flags] daemon [name...]    run headless: start the given instances (default: all
                                          auto-start instances), stop on Ctrl+C / SIGTERM.
                                          Suitable for a system service.
  advanced-wg [flags] list                list instances
  advanced-wg version                     print the version

Flags:
  --data DIR     data directory (default %s; env ADVANCED_WG_HOME)
  --lang en|zh   UI language (default: saved setting, env ADVANCED_WG_LANG, else English)

Managing WireGuard interfaces requires Administrator (Windows) or root (Linux/macOS).
`, `Advanced-WG %s - WireGuard 异地组网管理程序（支持 Xray 传输）

用法:
  advanced-wg [参数]                      打开 TUI
  advanced-wg [参数] daemon [实例名...]   无界面运行：启动指定实例（默认启动所有「自动启动」实例），
                                          收到 Ctrl+C / SIGTERM 时停止，适合注册为系统服务
  advanced-wg [参数] list                 列出实例
  advanced-wg version                     显示版本

参数:
  --data 目录    数据目录（默认 %s；环境变量 ADVANCED_WG_HOME）
  --lang en|zh   界面语言（默认：已保存的设置、环境变量 ADVANCED_WG_LANG，否则英文）

管理 WireGuard 接口需要管理员 (Windows) 或 root (Linux/macOS) 权限。
`), core.Version, def)
}

func main() {
	def, _ := config.DefaultDir()
	dataDir := flag.String("data", def, "data directory")
	lang := flag.String("lang", "", "UI language: en | zh")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage(def)) }
	if env := os.Getenv("ADVANCED_WG_LANG"); env != "" {
		i18n.SetLang(env)
	}
	flag.Parse()
	if *lang != "" {
		i18n.SetLang(*lang)
	}

	args := flag.Args()
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd == "version" {
		fmt.Println("advanced-wg", core.Version)
		return
	}
	if cmd == "help" {
		flag.Usage()
		return
	}

	store, err := config.Open(*dataDir)
	if err != nil {
		fatal(i18n.T("cannot open data directory: %v", "打开数据目录失败: %v"), err)
	}
	// Precedence: --lang > saved setting > ADVANCED_WG_LANG > English.
	if *lang == "" {
		if saved := store.Settings().Language; saved != "" {
			i18n.SetLang(saved)
		}
	}
	eng := core.New(store)

	switch cmd {
	case "", "tui":
		if err := tui.Run(eng); err != nil {
			fatal("%v", err)
		}
	case "daemon":
		if err := runDaemon(eng, args[1:]); err != nil {
			fatal("%v", err)
		}
	case "list":
		for _, in := range store.Instances() {
			kind := i18n.T("server", "服务端")
			if in.Kind == config.KindClient {
				kind = i18n.T("client", "客户端")
			}
			auto := ""
			if in.AutoStart {
				auto = i18n.T(" [auto-start]", " [自动启动]")
			}
			fmt.Printf("%-14s %-8s %-7s %s%s\n", in.ID, in.Interface, kind, in.Name, auto)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func runDaemon(eng *core.Engine, names []string) error {
	if !wg.IsAdmin() {
		fmt.Fprintln(os.Stderr, i18n.T("warning: not running as Administrator/root; WireGuard operations may fail",
			"警告：未以管理员/root 权限运行，WireGuard 接口操作可能失败"))
	}
	eng.SetMirror(os.Stdout)
	var targets []*config.Instance
	for _, in := range eng.Store.Instances() {
		if len(names) == 0 {
			if in.AutoStart {
				targets = append(targets, in)
			}
			continue
		}
		for _, n := range names {
			if strings.EqualFold(n, in.Name) || n == in.ID {
				targets = append(targets, in)
				break
			}
		}
	}
	if len(targets) == 0 {
		return errors.New(i18n.T("no instances to start: enable \"Auto-start\" on an instance in the TUI, or pass instance names",
			"没有需要启动的实例：请在 TUI 中为实例开启「自动启动」，或在命令行指定实例名称"))
	}
	started := 0
	for _, in := range targets {
		if err := eng.Start(in.ID); err != nil {
			fmt.Fprintf(os.Stderr, i18n.T("failed to start %s: %v\n", "启动 %s 失败: %v\n"), in.Name, err)
			continue
		}
		started++
	}
	if started == 0 {
		return errors.New(i18n.T("all instances failed to start", "所有实例均启动失败"))
	}
	fmt.Printf(i18n.T("%d instance(s) started, press Ctrl+C to stop\n", "已启动 %d 个实例，按 Ctrl+C 停止\n"), started)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	fmt.Println(i18n.T("stopping ...", "正在停止 ..."))
	eng.StopAll()
	return nil
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, i18n.T("error: ", "错误: ")+format+"\n", a...)
	os.Exit(1)
}
