//go:build !windows

package service

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"advancedwg/internal/core"
)

// runPlatform runs until SIGINT/SIGTERM. Logs go to stdout, which systemd
// sends to the journal and launchd to StandardOutPath.
func runPlatform(o Options) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, o, core.Options{}, os.Stdout, nil)
}
