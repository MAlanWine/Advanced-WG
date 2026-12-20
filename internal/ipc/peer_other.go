//go:build !linux && !darwin && !windows

package ipc

import (
	"errors"
	"net"
)

func peerOf(net.Conn) (Peer, error) {
	return Peer{}, errors.New("caller identity is not supported on this OS")
}
