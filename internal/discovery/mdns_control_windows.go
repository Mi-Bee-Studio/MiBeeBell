//go:build windows

package discovery

import (
	"net"
	"syscall"
)

// mdnsJoinControl is the Windows counterpart (see mdns_control_unix.go for
// the full rationale). Product deployments are Linux-only and Windows has no
// IP_ADD_MEMBERSHIP through the stdlib RawConn surface, so this variant sets
// SO_REUSEADDR only — best-effort announcement on dev boxes, with the group
// join (and thus query delivery) expected to be absent.
func mdnsJoinControl(group string) func(network, address string, c syscall.RawConn) error {
	_ = net.ParseIP(group)
	return func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			const soReuseAddr = 4 // SO_REUSEADDR on Windows
			_ = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, soReuseAddr, 1)
		})
	}
}
