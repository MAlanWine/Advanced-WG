// Package ipc is the local control API of the service: HTTP + JSON over a
// Unix domain socket (Linux/macOS) or a named pipe (Windows), with versioned
// paths (/v1/...). Server exposes any ctl.Controller; Client implements
// ctl.Controller on top of it.
package ipc

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"runtime"
	"syscall"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// EndpointFor is the default control endpoint on goos.
func EndpointFor(goos string) string {
	switch goos {
	case "windows":
		return `\\.\pipe\advanced-wg`
	case "darwin":
		return "/var/run/advanced-wg/control.sock"
	default:
		return "/run/advanced-wg/control.sock"
	}
}

// DefaultEndpoint is ADVANCED_WG_SOCKET if set, else the OS default.
func DefaultEndpoint() string {
	if e := os.Getenv("ADVANCED_WG_SOCKET"); e != "" {
		return e
	}
	return EndpointFor(runtime.GOOS)
}

// ListenOptions control who may connect.
type ListenOptions struct {
	// Group (Linux/macOS): members of this group may connect (socket mode
	// 0660, owner root:group). Empty = root only (0600).
	Group string
	// SDDL (Windows): security descriptor of the pipe. Empty = SYSTEM and
	// Administrators only.
	SDDL string
}

// DefaultSDDL grants full access to LocalSystem and the Administrators group only.
const DefaultSDDL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)"

// classifyDial turns a connection error into "service not running" or
// "permission denied".
func classifyDial(endpoint string, err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return &ctl.Error{Code: ctl.CodePermission, Err: err, Msg: i18n.T(
			"permission denied connecting to the Advanced-WG service at "+endpoint+": run as root/Administrator (Linux/macOS: or install with --group and join that group)",
			"连接 Advanced-WG 服务（"+endpoint+"）被拒绝：请以 root/管理员身份运行（Linux/macOS 也可在安装时使用 --group 并加入该组）")}
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return &ctl.Error{Code: ctl.CodeNotRunning, Err: err, Msg: i18n.T(
			"the Advanced-WG service is not running (no control endpoint at "+endpoint+")",
			"Advanced-WG 服务未运行（"+endpoint+" 不存在）")}
	}
	return &ctl.Error{Code: ctl.CodeNotRunning, Err: err, Msg: i18n.T("cannot connect to the Advanced-WG service: ", "无法连接 Advanced-WG 服务：") + err.Error()}
}

// Dial connects to the endpoint.
func Dial(ctx context.Context, endpoint string) (net.Conn, error) {
	c, err := dial(ctx, endpoint)
	if err != nil {
		return nil, classifyDial(endpoint, err)
	}
	return c, nil
}
