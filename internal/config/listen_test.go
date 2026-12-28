package config

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListenNetwork(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want string
	}{
		{":9080", "tcp"},            // historical all-interfaces bind
		{"0.0.0.0:9080", "tcp4"},    // fnOS IPv4-only default
		{"127.0.0.1:9080", "tcp4"},  // explicit IPv4 loopback
		{"192.0.2.10:9080", "tcp4"}, // explicit IPv4 literal
		{"[::]:9080", "tcp"},        // explicit IPv6 opt-in (dual-stack)
		{"[::1]:9080", "tcp"},       // IPv6 loopback
		{"localhost:9080", "tcp"},   // hostname: let resolver decide
		{"not-a-host-port", "tcp"},  // malformed: default
	} {
		require.Equal(t, tc.want, ListenNetwork(tc.addr), "addr=%s", tc.addr)
	}
}

// A literal IPv4 wildcard must produce an AF_INET socket: net.Listen("tcp",
// "0.0.0.0:0") upgrades to dual-stack [::] on Linux, which fnOS store review
// flagged as public IPv6 exposure.
func TestListenIPv4WildcardSocketFamily(t *testing.T) {
	addr := "0.0.0.0:0"
	ln, err := net.Listen(ListenNetwork(addr), addr)
	require.NoError(t, err)
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "expected TCP listener, got %s", ln.Addr())
	require.NotNil(t, tcpAddr.IP.To4(), "expected IPv4 socket, got %s", ln.Addr())
	require.True(t, tcpAddr.IP.Equal(net.IPv4zero), "expected IPv4 wildcard, got %s", ln.Addr())
}

func TestListenIPv6StaysDualStack(t *testing.T) {
	ln, err := net.Listen(ListenNetwork("[::]:0"), "[::]:0")
	if err != nil {
		t.Skipf("host has no IPv6: %v", err)
	}
	defer ln.Close()
	_, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "expected TCP listener, got %s", ln.Addr())
}

func TestListenHostEnv(t *testing.T) {
	t.Setenv("BELL_LISTEN_HOST", "")
	require.Empty(t, ListenHost())
	require.Equal(t, ":9080", ApplyListenHost(":9080"))

	// fnOS default: config on disk may still be ":9080" after an upgrade.
	t.Setenv("BELL_LISTEN_HOST", "0.0.0.0")
	require.Equal(t, "0.0.0.0:9080", ApplyListenHost(":9080"))
	require.Equal(t, "0.0.0.0:9080", ApplyListenHost("0.0.0.0:9080"))
	require.Equal(t, "0.0.0.0:9080", listenAddrFromFile(t, ":9080"))
	require.Equal(t, "tcp4", ListenNetwork(listenAddrFromFile(t, ":9080")))

	// Wizard IPv6 opt-in.
	t.Setenv("BELL_LISTEN_HOST", "::")
	require.Equal(t, "[::]:9080", ApplyListenHost(":9080"))
	require.Equal(t, "tcp", ListenNetwork(ApplyListenHost(":9080")))
}

func listenAddrFromFile(t *testing.T, listen string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bell.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  listen: \""+listen+"\"\n"), 0o600))
	c, err := Load(path)
	require.NoError(t, err)
	return c.Server.Listen
}
