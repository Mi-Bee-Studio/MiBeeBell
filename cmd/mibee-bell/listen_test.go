package main

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// The web listener must be AF_INET when the configured host is a literal IPv4
// wildcard: net.Listen("tcp", "0.0.0.0:9080") yields a dual-stack [::] socket
// on Linux, which fnOS store review flagged as public IPv6 exposure.
func TestListenTCPIPv4Wildcard(t *testing.T) {
	ln, err := listenTCP("0.0.0.0:0")
	require.NoError(t, err)
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "expected a TCP listener, got %s", ln.Addr())
	require.NotNil(t, addr.IP.To4(), "expected an IPv4 socket, got %s", ln.Addr())
	require.True(t, addr.IP.Equal(net.IPv4zero), "expected an IPv4 wildcard, got %s", ln.Addr())
}

func TestListenTCPIPv6StaysDualStack(t *testing.T) {
	ln, err := listenTCP("[::]:0")
	if err != nil {
		t.Skipf("host has no IPv6: %v", err)
	}
	defer ln.Close()
	_, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "expected a TCP listener, got %s", ln.Addr())
}
