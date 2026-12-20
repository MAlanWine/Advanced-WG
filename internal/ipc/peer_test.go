package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

// stubCtl answers Info and Upgrade (the other methods are not called).
type stubCtl struct {
	ctl.Controller
	got chan ctl.UpgradeRequest
}

func (s *stubCtl) Info(context.Context) (*ctl.Info, error) { return &ctl.Info{Version: "stub"}, nil }

func (s *stubCtl) Upgrade(_ context.Context, r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	s.got <- r
	return &ctl.UpgradePlan{Accepted: !r.DryRun, DryRun: r.DryRun, NewVersion: "9.9.9", NewFile: r.Path}, nil
}

func serveStub(t *testing.T, check func(*http.Request) error) (*Client, *stubCtl) {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	ep := `\\.\pipe\advanced-wg-test-` + hex.EncodeToString(b)
	if runtime.GOOS != "windows" {
		dir, err := os.MkdirTemp("", "awgp")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		ep = filepath.Join(dir, "c.sock")
	}
	l, err := Listen(ep, ListenOptions{SDDL: CurrentUserSDDL()})
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubCtl{got: make(chan ctl.UpgradeRequest, 1)}
	srv := NewServer(stub)
	if check != nil {
		srv.SetPrivilegedCheck(check)
	}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, stub
}

// The upgrade route identifies the caller (SO_PEERCRED, LOCAL_PEERCRED,
// GetNamedPipeClientProcessId + token) and only lets root / elevated
// Administrators / SYSTEM through, whatever the endpoint ACL allows.
func TestUpgradeRouteRequiresPrivilegedPeer(t *testing.T) {
	var seen Peer
	var seenErr error
	c, stub := serveStub(t, func(r *http.Request) error {
		seen, seenErr = PeerOf(r)
		return RequirePrivileged(r)
	})
	_, err := c.Upgrade(context.Background(), ctl.UpgradeRequest{Path: "/x/advanced-wg", DryRun: true})
	if seenErr != nil {
		t.Fatalf("peer identity: %v", seenErr)
	}
	if seen.PID != os.Getpid() {
		t.Errorf("peer pid %d, want %d (%+v)", seen.PID, os.Getpid(), seen)
	}
	if runtime.GOOS != "windows" && seen.UID != os.Geteuid() {
		t.Errorf("peer uid %d, want %d", seen.UID, os.Geteuid())
	}
	admin := wg.IsAdmin() // root, or an elevated token
	if seen.Privileged != admin {
		t.Errorf("privileged = %v, but this process admin = %v (%+v)", seen.Privileged, admin, seen)
	}
	if admin {
		if err != nil {
			t.Fatalf("privileged caller refused: %v", err)
		}
		if r := <-stub.got; r.Path != "/x/advanced-wg" || !r.DryRun {
			t.Errorf("request %+v", r)
		}
	} else {
		if ctl.CodeOf(err) != ctl.CodePermission || ctl.ExitCode(err) != 7 {
			t.Fatalf("unprivileged caller: err = %v (code %s), want permission", err, ctl.CodeOf(err))
		}
		select {
		case r := <-stub.got:
			t.Fatalf("the controller was called: %+v", r)
		default:
		}
	}
	t.Logf("caller: %+v", seen)
}

func TestUpgradeRouteJSON(t *testing.T) {
	c, stub := serveStub(t, func(*http.Request) error { return nil })
	p, err := c.Upgrade(context.Background(), ctl.UpgradeRequest{Path: `C:\new\advanced-wg.exe`, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	r := <-stub.got
	if r.Path != `C:\new\advanced-wg.exe` || !r.Force || r.DryRun {
		t.Errorf("request %+v", r)
	}
	if !p.Accepted || p.NewVersion != "9.9.9" || p.NewFile != r.Path {
		t.Errorf("plan %+v", p)
	}
}

// A request whose connection is not a socket/pipe cannot be identified: refused.
func TestRequirePrivilegedWithoutConnection(t *testing.T) {
	r, _ := http.NewRequest("POST", "http://x/v1/upgrade", nil)
	if err := RequirePrivileged(r); ctl.CodeOf(err) != ctl.CodePermission {
		t.Fatalf("err = %v", err)
	}
}
