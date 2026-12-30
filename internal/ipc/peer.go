package ipc

import (
	"context"
	"fmt"
	"net"
	"net/http"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// Peer is the identity of the process at the other end of a control connection.
type Peer struct {
	PID int // 0 if unknown
	UID int // Unix user ID (-1 on Windows)
	// Privileged: root (Linux/macOS), or an elevated member of
	// Administrators or LocalSystem (Windows).
	Privileged bool
	Desc       string // for messages, e.g. "uid 1000" or "user S-1-5-21-..."
}

type connKey struct{}

// connContext remembers the connection of every request, so a handler can
// ask who is calling (the HTTP server's ConnContext hook).
func connContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// PeerOf returns the identity of the caller of r (an error if it cannot be
// determined, e.g. a connection that is not a Unix socket / named pipe).
func PeerOf(r *http.Request) (Peer, error) {
	c, ok := r.Context().Value(connKey{}).(net.Conn)
	if !ok || c == nil {
		return Peer{}, fmt.Errorf("no connection")
	}
	return peerOf(c)
}

// RequirePrivileged is the default check of routes that make the service
// run a program as root/SYSTEM (upgrade), or choose which one it runs (the
// tool paths in settings and apply): the caller must be root or an
// elevated Administrator / SYSTEM, whatever the endpoint ACL allows (install
// --group lets non-root users connect). If the identity cannot be
// determined the request is refused.
func RequirePrivileged(r *http.Request) error {
	p, err := PeerOf(r)
	if err != nil {
		return &ctl.Error{Code: ctl.CodePermission, Err: err, Msg: i18n.T(
			"cannot determine who is calling (", "无法确定调用者身份（") + err.Error() + i18n.T(
			"); this needs root / an elevated Administrator", "）；此操作需要 root / 已提升权限的管理员")}
	}
	if !p.Privileged {
		return ctl.Errorf(ctl.CodePermission, i18n.T(
			"this needs root / an elevated Administrator (caller: %s): run it with sudo, or from an elevated terminal",
			"此操作需要 root / 已提升权限的管理员（调用者：%s）：请使用 sudo，或在以管理员身份运行的终端中执行"), p.Desc)
	}
	return nil
}
