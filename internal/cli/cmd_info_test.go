package cli

import (
	"strings"
	"testing"

	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
)

func TestInfo(t *testing.T) {
	// through the service: reports the service's own view
	ep, _ := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep}}
	in := decode[ctl.Info](t, r.want(0, "info", "--json").out)
	if in.Mode != ctl.ModeService || in.Version == "" || in.WGTool == "" {
		t.Fatalf("service info: %+v", in)
	}
	// service not running: this process's view, with the real data dir
	dir := t.TempDir()
	off := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", dir}}
	in = decode[ctl.Info](t, off.want(0, "info", "--json").out)
	if in.Mode != ctl.ModeOffline || in.DataDir != dir {
		t.Fatalf("offline info: %+v", in)
	}
	if out := off.want(0, "info").out; !strings.Contains(out, "xray") || !strings.Contains(out, dir) {
		t.Fatalf("text output:\n%s", out)
	}
	off.want(2, "info", "extra")
}
