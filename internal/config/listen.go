package config

import (
	"net"
	"os"
	"strings"
)

// ListenHost returns the bind host pinned by the fnOS package via
// BELL_LISTEN_HOST ("0.0.0.0" by default, "::" when the IPv6 wizard switch is
// on). Empty (outside the fnOS package) keeps the historical all-interfaces
// bind so existing installs, Docker, systemd and desktop runs are unchanged.
func ListenHost() string {
	return strings.TrimSpace(os.Getenv("BELL_LISTEN_HOST"))
}

// ApplyListenHost rewrites addr's host to ListenHost when set. The fnOS native
// package pins the bind host by env so a config that still contains ":9080"
// (e.g. an upgraded bell.yaml from an earlier package) cannot reopen the
// dual-stack wildcard.
func ApplyListenHost(addr string) string {
	host := ListenHost()
	if host == "" {
		return addr
	}
	if _, port, err := net.SplitHostPort(addr); err == nil {
		return net.JoinHostPort(host, port)
	}
	return net.JoinHostPort(host, strings.TrimPrefix(addr, ":"))
}

// ListenNetwork returns the Go network for addr: "tcp4" when addr carries an
// IPv4 literal host (including 0.0.0.0), otherwise "tcp".
//
// net.Listen("tcp", "0.0.0.0:9080") does NOT produce an IPv4-only socket on
// Linux: Go turns the wildcard into a dual-stack [::] listener, which is what
// the fnOS store review flagged as public IPv6 exposure. "tcp4" keeps it
// AF_INET. IPv6 and empty hosts stay on "tcp" so an explicit opt-in ("::")
// remains dual-stack rather than IPv6-only.
func ListenNetwork(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "tcp"
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.To4() != nil && !strings.Contains(host, ":") {
		return "tcp4"
	}
	return "tcp"
}
