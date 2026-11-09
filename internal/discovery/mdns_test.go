package discovery

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The TXT shape is a cross-repo contract (scout app parses it with the same
// code path as the NVR's): five keys, this order, ver pinned to 1, name
// URL-escaped. Any drift here breaks LAN discovery silently — keep pinned.
func TestTXTRecordsShape(t *testing.T) {
	txt := TXTRecords("id-123", "书房铃", 9080, false, "")
	require.Equal(t, []string{
		"ver=1",
		"id=id-123",
		"name=" + url.QueryEscape("书房铃"),
		"tls=0",
		"api=9080",
	}, txt)

	txt = TXTRecords("id-456", "bell", 443, true, "")
	require.Equal(t, []string{
		"ver=1",
		"id=id-456",
		"name=bell",
		"tls=1",
		"api=443",
	}, txt)
}

func TestServiceType(t *testing.T) {
	assert.Equal(t, "_mibee-bell._tcp", ServiceType)
}

func TestMDNSRegistrarStopWithoutStart(t *testing.T) {
	r := NewMDNSRegistrar("id-3", "host", 9080, false, "")
	require.NoError(t, r.Stop(), "Stop before Start must be a no-op")
	require.NoError(t, r.Stop(), "Stop must be idempotent")
}

// The explicit A-record addresses are what makes the announcement work on
// NAS hosts whose name does not resolve: every entry must be a usable
// non-loopback IPv4.
func TestLocalIPv4sUsable(t *testing.T) {
	for _, ip := range localIPv4s() {
		assert.NotNil(t, ip.To4(), "only IPv4: %s", ip)
		assert.False(t, ip.IsLoopback(), "no loopback: %s", ip)
	}
}

// mesh key (scout docs/02 §8.2 + §8.6): appended as the 6th TXT entry only
// when the instance is part of a mesh — standalone TXT stays 5-entry, so
// old App parsers are unaffected.
func TestTXTRecordsMeshKey(t *testing.T) {
	txt := TXTRecords("id-1", "bell", 9080, false, "")
	require.Len(t, txt, 5, "无 mesh 标识 = 既有五键，不加第 6 键")

	txt = TXTRecords("id-1", "bell", 9080, false, "cluster-abc")
	require.Equal(t, []string{
		"ver=1",
		"id=id-1",
		"name=bell",
		"tls=0",
		"api=9080",
		"mesh=cluster-abc",
	}, txt)
}
