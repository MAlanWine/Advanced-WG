//go:build windows

package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows/svc"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
)

// runPlatform runs under the service control manager when started by it
// (logging to <data>/service.log), otherwise as a console program that
// stops on Ctrl+C.
func runPlatform(o Options) error {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isSvc {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return run(ctx, o, core.Options{}, os.Stdout, nil)
	}
	dir := o.DataDir
	if dir == "" {
		dir = config.DefaultDir()
	}
	var logw io.Writer = io.Discard
	if err := os.MkdirAll(dir, 0o700); err == nil {
		if lf, err := openRotating(filepath.Join(dir, "service.log"), logFileMax); err == nil {
			defer lf.Close()
			logw = lf
		}
	}
	h := &winHandler{o: o, logw: logw}
	if err := svc.Run(Name, h); err != nil {
		return err
	}
	return h.err
}

// winHandler connects run to the service control manager.
type winHandler struct {
	o    Options
	logw io.Writer
	err  error
}

// Execute implements svc.Handler.
func (h *winHandler) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	// auto-start instances may take a while: ask the SCM for up to 2 minutes
	st <- svc.Status{State: svc.StartPending, WaitHint: 120000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- run(ctx, h.o, core.Options{}, h.logw, func() { close(ready) }) }()
	readyCh := (<-chan struct{})(ready)
	for {
		select {
		case <-readyCh:
			readyCh = nil
			st <- svc.Status{State: svc.Running, Accepts: accepts}
		case err := <-done:
			// stopped on its own: report a failure so the recovery actions restart it
			h.err = err
			if err != nil {
				fmt.Fprintf(h.logw, "%s%v\n", i18n.T("service failed: ", "服务出错："), err)
			}
			return true, 1
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				st <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
				h.err = <-done
				return false, 0
			}
		}
	}
}
