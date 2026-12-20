//go:build !windows

package ipc

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"
)

// Listen creates the control socket. Only root (or, with Group set, members
// of that group) can connect: the socket is 0600 root:root or 0660 root:group,
// inside a 0755 directory.
func Listen(endpoint string, o ListenOptions) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(endpoint), 0o755); err != nil {
		return nil, err
	}
	// remove a stale socket left by a crashed service
	if _, err := os.Stat(endpoint); err == nil {
		c, derr := net.DialTimeout("unix", endpoint, time.Second)
		if derr == nil {
			c.Close()
			return nil, fmt.Errorf("another service is already listening on %s", endpoint)
		}
		_ = os.Remove(endpoint)
	}
	gid := -1
	mode := os.FileMode(0o600)
	if o.Group != "" {
		g, err := user.LookupGroup(o.Group)
		if err != nil {
			return nil, fmt.Errorf("group %q: %w", o.Group, err)
		}
		gid, _ = strconv.Atoi(g.Gid)
		mode = 0o660
	}
	l, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(endpoint, mode); err != nil {
		l.Close()
		return nil, err
	}
	if gid >= 0 {
		if err := os.Chown(endpoint, -1, gid); err != nil {
			l.Close()
			return nil, err
		}
	}
	return l, nil
}

func dial(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}

// CurrentUserSDDL is meaningless on Unix (socket file permissions are used).
func CurrentUserSDDL() string { return "" }
