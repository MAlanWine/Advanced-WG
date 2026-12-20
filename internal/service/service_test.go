package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/ipc"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func randHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// testEndpoint returns a private control endpoint for one test.
func testEndpoint(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return `\\.\pipe\advanced-wg-test-` + randHex()
	}
	// short path: Unix socket paths are limited to about 104 bytes
	d, err := os.MkdirTemp("", "awg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "c.sock")
}

func testOptions(t *testing.T, dir string) Options {
	return Options{DataDir: dir, Endpoint: testEndpoint(t), SDDL: ipc.CurrentUserSDDL(), Lang: "en"}
}

func TestRunServeAndShutdown(t *testing.T) {
	dir := t.TempDir()
	o := testOptions(t, dir)
	fake := core.NewFakeWG()
	logs := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, o, core.Options{WG: fake.Factory()}, logs, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("service exited early: %v\n%s", err, logs)
	case <-time.After(30 * time.Second):
		t.Fatalf("service not ready\n%s", logs)
	}

	cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer ccancel()
	c, err := ipc.Connect(cctx, o.Endpoint)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	info, err := c.Info(cctx)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if info.Mode != ctl.ModeService {
		t.Errorf("mode = %q, want service", info.Mode)
	}
	if filepath.Clean(info.DataDir) != filepath.Clean(dir) {
		t.Errorf("data dir = %q, want %q", info.DataDir, dir)
	}
	c.Close()

	// a second service on the same data directory must refuse to start
	o2 := testOptions(t, dir)
	err = run(context.Background(), o2, core.Options{WG: core.NewFakeWG().Factory()}, &syncBuffer{}, nil)
	if ctl.CodeOf(err) != ctl.CodeConflict {
		t.Fatalf("second service: err = %v (code %s), want conflict", err, ctl.CodeOf(err))
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("service did not stop")
	}
	for _, want := range []string{"[service]", "ready", "stopped"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logs)
		}
	}

	// the endpoint is gone
	dctx, dcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dcancel()
	if _, err := ipc.Connect(dctx, o.Endpoint); ctl.CodeOf(err) != ctl.CodeNotRunning {
		t.Errorf("connect after stop: err = %v (code %s), want not_running", err, ctl.CodeOf(err))
	}

	// the runtime lock was released
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := core.New(st, core.Options{Mode: ctl.ModeService, WG: core.NewFakeWG().Factory()})
	if err != nil {
		t.Fatalf("runtime lock not released: %v", err)
	}
	eng.Close()
}

func TestRotatingFileTruncates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 150), 0o600); err != nil {
		t.Fatal(err)
	}
	// an oversized file is truncated on open
	r, err := openRotating(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "hello\n" {
		t.Fatalf("after open: %q", b)
	}
	// appends while small
	line := bytes.Repeat([]byte("y"), 40)
	r.Write(line)
	r.Write(line)
	b, _ = os.ReadFile(path)
	if len(b) != 86 {
		t.Fatalf("len = %d, want 86", len(b))
	}
	// truncates before exceeding the limit
	r.Write(line)
	b, _ = os.ReadFile(path)
	if !bytes.Equal(b, line) {
		t.Fatalf("after rotation: %q", b)
	}
	r.Close()
	// reopening appends
	r, err = openRotating(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	r.Write([]byte("z"))
	r.Close()
	b, _ = os.ReadFile(path)
	if len(b) != 41 {
		t.Fatalf("after reopen len = %d, want 41", len(b))
	}
}

// TestStartupNoticeLegacyInsecureNodes: nodes saved by an older version with
// allowInsecure (removed by Xray) are listed once when the service starts.
func TestStartupNoticeLegacyInsecureNodes(t *testing.T) {
	dir := t.TempDir()
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(d *config.Data) error {
		d.Nodes = append(d.Nodes,
			&config.Node{ID: "a1", Name: "old-tls", Protocol: "trojan", Address: "t.example.com", Port: 443, Password: "p",
				Network: "tcp", Security: "tls", AllowInsecure: true},
			&config.Node{ID: "a2", Name: "fine", Protocol: "socks", Address: "127.0.0.1", Port: 1080})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	o := testOptions(t, dir)
	logs := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, o, core.Options{WG: core.NewFakeWG().Factory()}, logs, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("service exited early: %v\n%s", err, logs)
	case <-time.After(30 * time.Second):
		t.Fatalf("service not ready\n%s", logs)
	}
	cancel()
	<-done
	s := logs.String()
	if strings.Count(s, "allowInsecure") != 1 || !strings.Contains(s, "old-tls") || strings.Contains(s, "fine,") {
		t.Fatalf("startup notice missing or wrong:\n%s", s)
	}
}
