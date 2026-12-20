//go:build windows

package ipc

import (
	"fmt"
	"net"

	"golang.org/x/sys/windows"
)

// peerOf identifies the client of a named pipe: its process ID
// (GetNamedPipeClientProcessId) and that process's token: LocalSystem, or a
// token in which the Administrators group is enabled (an elevated
// administrator; a filtered token only has it as deny-only).
func peerOf(c net.Conn) (Peer, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return Peer{}, fmt.Errorf("not a named pipe connection (%T)", c)
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return Peer{}, fmt.Errorf("GetNamedPipeClientProcessId: %w", err)
	}
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return Peer{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(ph)
	var tok windows.Token
	if err := windows.OpenProcessToken(ph, windows.TOKEN_QUERY, &tok); err != nil {
		return Peer{}, fmt.Errorf("open token of process %d: %w", pid, err)
	}
	defer tok.Close()
	p := Peer{PID: int(pid), UID: -1}
	tu, err := tok.GetTokenUser()
	if err != nil {
		return Peer{}, err
	}
	p.Desc = fmt.Sprintf("user %s, pid %d", tu.User.Sid.String(), pid)
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return Peer{}, err
	}
	if tu.User.Sid.Equals(system) {
		p.Privileged = true
		return p, nil
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return Peer{}, err
	}
	groups, err := tok.GetTokenGroups()
	if err != nil {
		return Peer{}, err
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.Equals(admins) && g.Attributes&windows.SE_GROUP_ENABLED != 0 &&
			g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			p.Privileged = true
			break
		}
	}
	return p, nil
}
