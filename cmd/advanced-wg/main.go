// Advanced-WG：带 TUI 的 WireGuard + Xray 组网服务管理程序。
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/tui"
	"advancedwg/internal/wg"
)

const usage = `Advanced-WG %s — WireGuard 组网 + Xray 代理的服务管理程序

用法:
  advanced-wg [--data 目录]                  启动 TUI 管理界面
  advanced-wg [--data 目录] daemon [实例...]  无界面运行：启动指定实例（默认启动所有“自动启动”实例），
                                             收到 Ctrl+C / SIGTERM 时停止，适合注册为系统服务
  advanced-wg [--data 目录] list             列出所有实例
  advanced-wg version                        显示版本

数据目录默认为 %s，也可通过环境变量 ADVANCED_WG_HOME 指定。
管理 WireGuard 接口需要管理员 (Windows) 或 root (Linux/macOS) 权限。
`

func main() {
	def, _ := config.DefaultDir()
	dataDir := flag.String("data", def, "数据目录")
	flag.Usage = func() { fmt.Fprintf(os.Stderr, usage, core.Version, def) }
	flag.Parse()

	args := flag.Args()
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd == "version" {
		fmt.Println("advanced-wg", core.Version)
		return
	}
	if cmd == "help" || cmd == "-h" {
		flag.Usage()
		return
	}

	store, err := config.Open(*dataDir)
	if err != nil {
		fatal("打开数据目录失败: %v", err)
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
			kind := "服务端"
			if in.Kind == config.KindClient {
				kind = "客户端"
			}
			auto := ""
			if in.AutoStart {
				auto = " [自动启动]"
			}
			fmt.Printf("%-14s %-8s %-6s %s%s\n", in.ID, in.Interface, kind, in.Name, auto)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func runDaemon(eng *core.Engine, names []string) error {
	if !wg.IsAdmin() {
		fmt.Fprintln(os.Stderr, "警告：未以管理员/root 权限运行，WireGuard 接口操作可能失败")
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
		return fmt.Errorf("没有需要启动的实例：请在 TUI 中为实例开启“自动启动”，或在命令行指定实例名称")
	}
	started := 0
	for _, in := range targets {
		if err := eng.Start(in.ID); err != nil {
			fmt.Fprintf(os.Stderr, "启动 %s 失败: %v\n", in.Name, err)
			continue
		}
		started++
	}
	if started == 0 {
		return fmt.Errorf("所有实例均启动失败")
	}
	fmt.Printf("已启动 %d 个实例，按 Ctrl+C 停止\n", started)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	fmt.Println("正在停止 …")
	eng.StopAll()
	return nil
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", a...)
	os.Exit(1)
}
