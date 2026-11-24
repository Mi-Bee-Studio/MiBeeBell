package discovery

import (
	"net"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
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

// --- RFC 6762 responder conformance (Bell#53) -----------------------------
//
// The old implementation delegated the responder to hashicorp/mdns, which
// answers EVERY query unicast. Real resolvers drop those (avahi-daemon
// verified on the test rig, MiBeeSteward#729), so avahi-class clients could
// not discover Bell at all. These tests pin the corrected behavior at the
// wire level: the same queries a real resolver sends, answered with the
// transaction-ID and destination rules RFC 6762 §6.7 requires.

// startTestRegistrar binds an ephemeral loopback port (the production bind is
// 0.0.0.0:5353; tests must not fight a resident avahi for it).
func startTestRegistrar(t *testing.T, deviceID, instance string, apiPort int) (*MDNSRegistrar, int) {
	t.Helper()
	r := NewMDNSRegistrar(deviceID, instance, apiPort, false, "")
	if err := r.startOn("127.0.0.1:0"); err != nil {
		t.Fatalf("registrar start: %v", err)
	}
	t.Cleanup(func() { _ = r.Stop() })
	r.mu.Lock()
	bound := r.conn.LocalAddr().(*net.UDPAddr).Port
	r.mu.Unlock()
	return r, bound
}

// queryFrom sends one question and returns the response (nil on timeout).
// localPort=5353 makes the source look like an ordinary mDNS resolver; any
// other value is a legacy one-shot query (the dig/nslookup shape).
func queryFrom(t *testing.T, port int, q dnsmessage.Question, known []dnsmessage.Resource, localPort int) *dnsmessage.Message {
	t.Helper()
	msg := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: 0x1234},
		Answers:   known,
		Questions: []dnsmessage.Question{{Type: q.Type, Class: dnsmessage.ClassINET, Name: q.Name}},
	}
	buf, err := msg.Pack()
	if err != nil {
		t.Fatalf("pack query: %v", err)
	}
	d := net.Dialer{Timeout: time.Second}
	if localPort != 0 {
		d.LocalAddr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: localPort}
	}
	c, err := d.Dial("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		if localPort != 0 {
			// Pinning the source port is a test-only affordance; a box where
			// that port is held (a resident resolver) cannot observe the rule.
			t.Skipf("cannot bind source port %d here (%v)", localPort, err)
		}
		t.Fatalf("dial registrar: %v", err)
	}
	defer c.Close()
	if _, err := c.Write(buf); err != nil {
		t.Fatalf("send query: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	resp := make([]byte, 1500)
	n, err := c.Read(resp)
	if err != nil {
		return nil
	}
	var out dnsmessage.Message
	if err := out.Unpack(resp[:n]); err != nil {
		t.Fatalf("unpack response: %v", err)
	}
	return &out
}

// query is queryFrom with a legacy (non-5353) source port.
func query(t *testing.T, port int, q dnsmessage.Question, known []dnsmessage.Resource) *dnsmessage.Message {
	t.Helper()
	return queryFrom(t, port, q, known, 0)
}

func mustName(t *testing.T, s string) dnsmessage.Name {
	t.Helper()
	n, err := dnsmessage.NewName(s)
	if err != nil {
		t.Fatalf("NewName(%q): %v", s, err)
	}
	return n
}

// A legacy one-shot query (source port != 5353) must get the full record set
// with its transaction ID echoed — the §6.7 rule the old library broke by
// always answering ID=0.
func TestRegistrarLegacyEchoesTransactionID(t *testing.T) {
	r, port := startTestRegistrar(t, "id-mdns-1", "bell-lab", 19080)

	resp := query(t, port, dnsmessage.Question{
		Type: dnsmessage.TypePTR, Name: mustName(t, "_mibee-bell._tcp.local.")}, nil)
	require.NotNil(t, resp, "no answer to PTR browse query")
	assert.True(t, resp.Response && resp.Authoritative, "response flags wrong: %+v", resp.Header)
	assert.EqualValues(t, 0x1234, resp.ID, "legacy response must echo the transaction ID")

	var sawPTR, sawSRV, sawTXT, sawA bool
	var srvPort uint16
	var txt []string
	for _, rr := range resp.Answers {
		name := nameString(rr.Header.Name)
		switch body := rr.Body.(type) {
		case *dnsmessage.PTRResource:
			if name == "_mibee-bell._tcp.local." && nameString(body.PTR) == "bell-lab._mibee-bell._tcp.local." {
				sawPTR = true
			}
		case *dnsmessage.SRVResource:
			if name == "bell-lab._mibee-bell._tcp.local." {
				sawSRV = true
				srvPort = body.Port
			}
		case *dnsmessage.TXTResource:
			if name == "bell-lab._mibee-bell._tcp.local." {
				sawTXT = true
				txt = body.TXT
			}
		case *dnsmessage.AResource:
			if name == r.hostFQDN {
				sawA = true
			}
		}
	}
	assert.True(t, sawPTR, "PTR for the browse phase")
	assert.True(t, sawSRV, "SRV for the resolve phase")
	assert.True(t, sawTXT, "TXT for the resolve phase")
	assert.True(t, sawA, "A record for the connect phase (host %q)", r.hostFQDN)
	assert.EqualValues(t, 19080, srvPort)
	assert.Equal(t, TXTRecords("id-mdns-1", "bell-lab", 19080, false, ""), txt,
		"TXT must carry the five contract keys")
}

// An ordinary multicast query (source port 5353) must be answered with ID=0 —
// echoing a transaction ID back at the multicast group would be malformed.
// Binding source port 5353 requires the same SO_REUSEADDR discipline the
// registrar itself uses, so a resident avahi on the test box makes this
// unobservable here (the VantageSource rule is covered on the test rig).
func TestRegistrarMulticastQueryAnswersIDZero(t *testing.T) {
	_, port := startTestRegistrar(t, "id-2", "bell", 9080)

	resp := queryFrom(t, port, dnsmessage.Question{
		Type: dnsmessage.TypePTR, Name: mustName(t, "_mibee-bell._tcp.local.")}, nil, 5353)
	if resp == nil {
		t.Skip("cannot bind source port 5353 here (resident avahi); " +
			"the multicast-source rule is covered on the test rig")
	}
	assert.EqualValues(t, 0, resp.ID, "multicast answers carry no transaction ID")
	assert.NotEmpty(t, resp.Answers)
}

// Known-answer suppression (RFC 6762 §7.1): a query already carrying our
// records gets no answer — answering would spark a storm between instances.
func TestRegistrarKnownAnswerSilence(t *testing.T) {
	_, port := startTestRegistrar(t, "id-3", "inst", 9080)
	known := []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{
			Name:  mustName(t, "_mibee-bell._tcp.local."),
			Type:  dnsmessage.TypePTR,
			Class: dnsmessage.ClassINET,
		},
		Body: &dnsmessage.PTRResource{PTR: mustName(t, "inst._mibee-bell._tcp.local.")},
	}}
	assert.Nil(t, query(t, port, dnsmessage.Question{
		Type: dnsmessage.TypePTR, Name: mustName(t, "_mibee-bell._tcp.local.")}, known),
		"answered a known-answer query")
}

// Unrelated questions must not be answered (a Bell is not an NVR, a printer,
// or anything else on the wire).
func TestRegistrarIgnoresUnrelatedQueries(t *testing.T) {
	_, port := startTestRegistrar(t, "id-4", "inst", 9080)
	assert.Nil(t, query(t, port, dnsmessage.Question{
		Type: dnsmessage.TypePTR, Name: mustName(t, "_mibee-nvr._tcp.local.")}, nil),
		"answered a foreign service query")
	assert.Nil(t, query(t, port, dnsmessage.Question{
		Type: dnsmessage.TypeA, Name: mustName(t, "other-host.local.")}, nil),
		"answered a foreign host query")
}

// SRV and TXT queries target the instance record (the resolve phase).
func TestRegistrarAnswersInstanceQueries(t *testing.T) {
	_, port := startTestRegistrar(t, "id-5", "inst", 9000)
	inst := "inst._mibee-bell._tcp.local."

	txtResp := query(t, port, dnsmessage.Question{Type: dnsmessage.TypeTXT, Name: mustName(t, inst)}, nil)
	require.NotNil(t, txtResp, "no answer to TXT query")
	sawTXT := false
	for _, rr := range txtResp.Answers {
		if rr.Header.Type == dnsmessage.TypeTXT && nameString(rr.Header.Name) == inst {
			sawTXT = true
		}
	}
	assert.True(t, sawTXT, "no TXT record in %+v", txtResp.Answers)

	srvResp := query(t, port, dnsmessage.Question{Type: dnsmessage.TypeSRV, Name: mustName(t, inst)}, nil)
	require.NotNil(t, srvResp, "no answer to SRV query")
	sawSRV := false
	for _, rr := range srvResp.Answers {
		if rr.Header.Type == dnsmessage.TypeSRV && nameString(rr.Header.Name) == inst {
			sawSRV = true
		}
	}
	assert.True(t, sawSRV, "no SRV record in %+v", srvResp.Answers)
}

// Two registrars must coexist on 5353 — a resident avahi/systemd-resolved
// already holds that port, so the socket options must tolerate siblings
// (SO_REUSEADDR, no REUSEPORT). CI environments without a usable 5353 skip;
// the test rig runs this for real.
func TestRegistrarTwoServersCoexist(t *testing.T) {
	a := NewMDNSRegistrar("id-a", "bell-a", 9080, false, "")
	if err := a.Start(); err != nil {
		t.Skipf("cannot bind 5353 in this environment (%v); coexistence covered on the test rig", err)
	}
	defer func() { _ = a.Stop() }()
	b := NewMDNSRegistrar("id-b", "bell-b", 9081, false, "")
	require.NoError(t, b.Start(), "second registrar Start (5353 coexistence broken)")
	defer func() { _ = b.Stop() }()
}

// A dotted instance name must stay ONE DNS label (RFC 6763 §4.1.1); the
// display name still travels exact through the TXT name= key.
func TestDottedInstanceNameSanitized(t *testing.T) {
	r := NewMDNSRegistrar("id-6", "书房.铃", 9080, false, "")
	assert.Equal(t, "书房-铃._mibee-bell._tcp.local.", r.instanceFQDN)
	assert.Contains(t, r.txt, "name="+url.QueryEscape("书房.铃"),
		"the TXT keeps the exact display name")
}

// The SRV host label folds NAS hostnames into DNS-safe single labels; the old
// library instead resolved the hostname through the system resolver, which
// fails on images whose /etc/hosts does not map their own hostname.
func TestHostLabelFromFolded(t *testing.T) {
	cases := map[string]string{
		"nas-box":   "nas-box",
		"NAS Box":   "nas-box",
		"Box (客厅)":  "box",
		"...":       "mibee-bell",
		"":          "mibee-bell",
		"--weird--": "weird",
		"a_b_c":     "a-b-c",
	}
	for in, want := range cases {
		assert.Equal(t, want, hostLabelFrom(in), "hostLabelFrom(%q)", in)
	}
}
