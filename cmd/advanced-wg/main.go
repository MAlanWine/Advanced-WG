// Advanced-WG: WireGuard site-to-site networking manager with an optional
// Xray (VLESS over TCP) transport for networks where UDP is throttled or
// unreliable. One binary: TUI, command line and system service.
package main

import (
	"os"

	"advancedwg/internal/cli"
	"advancedwg/internal/tui"
)

func main() {
	cli.RunTUI = func(o cli.TUIOptions) error {
		return tui.Run(tui.Options{DataDir: o.DataDir, Endpoint: o.Endpoint, LangFixed: o.LangFixed})
	}
	os.Exit(cli.Main(os.Args[1:]))
}
