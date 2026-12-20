//go:build windows

package ipc

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// CurrentUserSDDL grants access to the current user only (tests and
// non-elevated development runs).
func CurrentUserSDDL() string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return DefaultSDDL
	}
	return "D:P(A;;GA;;;" + tu.User.Sid.String() + ")(A;;GA;;;SY)"
}

// Listen creates the control named pipe. Its security descriptor allows only
// LocalSystem and Administrators by default (an elevated token is needed:
// a non-elevated administrator only has a deny-only Administrators SID).
func Listen(endpoint string, o ListenOptions) (net.Listener, error) {
	sddl := o.SDDL
	if sddl == "" {
		sddl = DefaultSDDL
	}
	return winio.ListenPipe(endpoint, &winio.PipeConfig{SecurityDescriptor: sddl, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
}

func dial(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, endpoint)
}
