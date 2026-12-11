//go:build !linux

package main

import (
	"errors"
	"net"
)

// socketPeerUID cannot say who is on the other end here (a dev pod is Linux), so the needs-you request is refused.
func socketPeerUID(net.Conn) (uint32, error) {
	return 0, errors.New("the caller's user cannot be read on this system")
}
