// Package discovery implements the LAN ecosystem discovery contract the
// MiBee Scout app defines (scout docs/02 §8): a well-known HTTP identity
// endpoint for subnet-scan classification and an mDNS service registration
// so a single scan identifies every service type.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ServiceType is the DNS-SD service type this Bell announces on the LAN
// (ecosystem registry, scout docs/02 §8.2). The TXT record is shaped
// exactly like the NVR's _mibee-nvr._tcp (ver/id/name/tls/api) so the App
// reuses its existing parser with zero new code paths.
const ServiceType = "_mibee-bell._tcp"

// mDNS wire constants (RFC 6762/6763): the multicast group and port every
// resolver shares.
const (
	mdnsGroupV4  = "224.0.0.251"
	mdnsPort     = 5353
	mdnsTTLPtr   = 4500 // service type discovery record, RFC 6762 §10 stable
	mdnsTTLRec   = 120  // SRV/TXT/A, RFC 6762 §10 volatile default
	mdnsReadBuf  = 1500 // mDNS packets must fit one link MTU
	mdnsDeadline = time.Second
)

// announceBursts is the number of unsolicited announcements at startup
// (RFC 6762 §8.1 recommends at least two, spaced ≥1s), so already-running
// resolvers (avahi, the Scout app's NSD) pick the service up without
// re-browsing.
const announceBursts = 3

// TXTRecords builds the announcement TXT list. Exported so the shape stays
// test-pinned to the contract (scout docs/02 §3 / §8.2 + §8.6). meshID is the
// mesh cluster identity — empty (standalone) keeps the TXT at the original
// five keys; mesh members append a sixth "mesh=" entry.
func TXTRecords(deviceID, instanceName string, apiPort int, tlsEnabled bool, meshID string) []string {
	tlsFlag := "0"
	if tlsEnabled {
		tlsFlag = "1"
	}
	// name is URL-encoded so the TXT string survives arbitrary UTF-8
	// instance names (same convention as the NVR registrar).
	txt := []string{
		"ver=1",
		"id=" + deviceID,
		"name=" + url.QueryEscape(instanceName),
		"tls=" + tlsFlag,
		"api=" + strconv.Itoa(apiPort),
	}
	if meshID != "" {
		txt = append(txt, "mesh="+meshID)
	}
	return txt
}

// MDNSRegistrar announces Bell via mDNS/DNS-SD (ServiceType, local domain).
// Discovery is best-effort: Start failures are logged by the caller and must
// not fail startup (multicast may be unavailable or 5353 occupied by a
// resident avahi — the App still has well-known + manual entry as fallbacks).
//
// Conformance notes (RFC 6762): answers to ordinary multicast (QM) queries go
// back to the multicast group; only legacy one-shot queries (source port
// ≠ 5353) get a unicast reply with the query's transaction ID echoed. The
// previous implementation delegated this to hashicorp/mdns, whose server
// replies unicast to EVERY query — real resolvers silently drop such
// responses (avahi-daemon verified on the test rig, MiBeeSteward#729), so
// avahi-class clients could not discover a Bell at all (Bell#53). This is
// now a hand-rolled responder over the stdlib DNS codec.
//
// Socket discipline: SO_REUSEADDR + IP_ADD_MEMBERSHIP on every multicast
// interface, deliberately NO SO_REUSEPORT — reuseport would split datagrams
// with avahi/systemd-resolved and lose the co-existence that lets a resident
// resolver keep working.
type MDNSRegistrar struct {
	instance     string
	serviceFQDN  string // "_mibee-bell._tcp.local."
	instanceFQDN string // "<name>._mibee-bell._tcp.local."
	hostFQDN     string // "<hostname>.local."
	txt          []string
	port         uint16 // already clamped from the caller's int

	mu   sync.Mutex
	conn *net.UDPConn
	stop chan struct{}
	wg   sync.WaitGroup
}

// NewMDNSRegistrar builds a registrar for the given identity. apiPort is the
// HTTP listener port (SRV target port and TXT api field); tlsEnabled is
// surfaced as a TXT flag so clients can pick the scheme; meshID (empty for
// standalone instances) appends the mesh cluster TXT key (docs/02 §8.6).
func NewMDNSRegistrar(deviceID, instanceName string, apiPort int, tlsEnabled bool, meshID string) *MDNSRegistrar {
	name := dnsInstanceLabel(instanceName)
	return &MDNSRegistrar{
		instance:     instanceName,
		serviceFQDN:  dnsName(ServiceType + ".local"),
		instanceFQDN: dnsName(name + "." + ServiceType + ".local"),
		hostFQDN:     dnsName(hostLabel()),
		txt:          TXTRecords(deviceID, instanceName, apiPort, tlsEnabled, meshID),
		port:         clampPort(apiPort),
	}
}

// clampPort narrows the caller's int to a wire port. APIPort already rejects
// out-of-range values, but NewMDNSRegistrar is exported: a direct caller
// passing nonsense must not wrap around to an unrelated SRV port.
func clampPort(p int) uint16 {
	if p < 1 || p > 65535 {
		return 0
	}
	return uint16(p)
}

// dnsInstanceLabel makes the service instance label wire-packable: the
// packer splits names at dots (dnsmessage has no escape form), which would
// turn a dotted instance name into two labels — RFC 6763 §4.1.1 defines the
// instance name as ONE label. Dots become dashes; the display name still
// travels exact via the TXT name= key.
func dnsInstanceLabel(name string) string {
	return strings.ReplaceAll(strings.TrimSpace(name), ".", "-")
}

// hostLabel folds the OS hostname into a DNS-safe single label ([a-z0-9-];
// NAS hostnames commonly carry spaces) so the SRV target never breaks, with
// a service constant as the fallback when nothing usable remains. Explicit
// A-record addresses travel separately (localIPv4s), so this never depends on
// the system resolver — the fail mode the old library had on NAS images whose
// /etc/hosts does not map their own hostname (Bell#48/#53).
func hostLabel() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "mibee-bell"
	}
	return hostLabelFrom(h)
}

func hostLabelFrom(h string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(h) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "mibee-bell"
	}
	return s
}

// localIPv4s returns the single IPv4 address LAN clients should use: the
// default-route source address. One A record, deliberately — DNS-SD clients
// disagree on multi-address semantics (some take the first record, some the
// last, resolver libraries overwrite), and a NAS carries system bridges
// (docker / vendor links) that no LAN client can reach. Fallback when route
// selection fails: non-loopback IPv4s. Empty result means no A record ships.
func localIPv4s() []net.IP {
	if preferred := defaultRouteIPv4(); preferred != nil {
		return []net.IP{preferred}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipn, ok := addr.(*net.IPNet); ok {
				if ip := ipn.IP.To4(); ip != nil {
					ips = append(ips, ip)
				}
			}
		}
	}
	return ips
}

// defaultRouteIPv4 returns the source address the default route would pick
// (a UDP dial performs only route selection — nothing is sent). This is the
// one address every same-subnet client can definitely reach.
func defaultRouteIPv4() net.IP {
	dialer := &net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(context.Background(), "udp", "192.0.2.1:80")
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP.To4() == nil || addr.IP.IsLoopback() {
		return nil
	}
	return addr.IP
}

// Start joins the mDNS group on every multicast-capable interface, spawns the
// query loop and the startup announcement burst. A bind failure (a resident
// resolver stack refusing the share despite SO_REUSEADDR) is returned; main
// logs it once and continues without mDNS — discovery must not block boot.
func (m *MDNSRegistrar) Start() error {
	return m.startOn("0.0.0.0:" + strconv.Itoa(mdnsPort))
}

// startOn is the bind seam (tests pin loopback ephemeral ports; production
// binds the fixed 0.0.0.0:5353).
func (m *MDNSRegistrar) startOn(addr string) error {
	lc := net.ListenConfig{Control: mdnsJoinControl(mdnsGroupV4)}
	conn, err := lc.ListenPacket(context.Background(), "udp4", addr)
	if err != nil {
		return fmt.Errorf("listen mDNS %s: %w", addr, err)
	}
	m.mu.Lock()
	m.conn = conn.(*net.UDPConn)
	m.stop = make(chan struct{})
	m.mu.Unlock()
	m.wg.Add(2)
	go m.readLoop()
	go m.announceLoop()
	slog.Info("discovery: mdns service registered", "type", ServiceType, "instance", m.instance, "port", m.port)
	return nil
}

// Stop shuts the registrar down; safe to call when Start failed or twice.
func (m *MDNSRegistrar) Stop() error {
	m.mu.Lock()
	conn := m.conn
	stop := m.stop
	m.conn = nil
	m.stop = nil
	m.mu.Unlock()
	if conn == nil {
		return nil
	}
	if stop != nil {
		close(stop)
	}
	_ = conn.Close()
	m.wg.Wait()
	return nil
}

// announceLoop sends the startup announcement burst; spaced repeats survive
// a busy LAN at boot (RFC 6762 §8.1).
func (m *MDNSRegistrar) announceLoop() {
	defer m.wg.Done()
	for i := range announceBursts {
		if i > 0 {
			select {
			case <-m.stopChannel():
				return
			case <-time.After(time.Second):
			}
		}
		if buf, ok := m.packResponse(nil); ok {
			m.sendTo(buf, &net.UDPAddr{IP: net.ParseIP(mdnsGroupV4), Port: mdnsPort})
		}
	}
}

// stopChannel returns the stop channel under the lock (may be nil before
// Start / after Stop, in which case it never fires).
func (m *MDNSRegistrar) stopChannel() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop == nil {
		ch := make(chan struct{})
		return ch
	}
	return m.stop
}

// sendTo writes one datagram on the current connection (no-op after Stop).
func (m *MDNSRegistrar) sendTo(buf []byte, dst *net.UDPAddr) {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return
	}
	_, _ = conn.WriteToUDP(buf, dst)
}

func (m *MDNSRegistrar) readLoop() {
	defer m.wg.Done()
	buf := make([]byte, mdnsReadBuf)
	for {
		m.mu.Lock()
		conn := m.conn
		stop := m.stop
		m.mu.Unlock()
		if conn == nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(mdnsDeadline))
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-stop:
				return
			default:
			}
			if ne := (net.Error)(nil); errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			continue
		}
		var query dnsmessage.Message
		if err := query.Unpack(buf[:n]); err != nil {
			continue
		}
		// Never answer responses (including our own announcements echoed
		// back by the kernel) — only questions.
		if query.Response || len(query.Questions) == 0 {
			continue
		}
		resp := m.answer(&query)
		if resp == nil {
			continue
		}
		// Ordinary mDNS query (source port 5353): answer multicast. Anything
		// else is a legacy one-shot query: answer unicast to the source with
		// its transaction ID (RFC 6762 §6.7).
		dst := &net.UDPAddr{IP: net.ParseIP(mdnsGroupV4), Port: mdnsPort}
		if src.Port != mdnsPort {
			dst = src
			resp.ID = query.ID
		} else {
			resp.ID = 0
		}
		bufOut, err := resp.Pack()
		if err != nil {
			continue
		}
		m.sendTo(bufOut, dst)
	}
}

// answer builds the response for one query; it returns nil when the query
// holds no matching question, or when a multicast query already carries our
// records as known answers (RFC 6762 §7.1 — answering again would spark an
// answer storm between every instance seeing every other's cache).
func (m *MDNSRegistrar) answer(query *dnsmessage.Message) *dnsmessage.Message {
	if query.Response {
		return nil
	}
	matched := false
	for _, q := range query.Questions {
		if q.Class != dnsmessage.ClassINET && q.Class != dnsmessage.ClassANY {
			continue
		}
		name := nameString(q.Name)
		switch q.Type {
		case dnsmessage.TypePTR:
			if name == m.serviceFQDN || name == ServiceType+".local." {
				matched = true
			}
		case dnsmessage.TypeSRV, dnsmessage.TypeTXT:
			if name == m.instanceFQDN {
				matched = true
			}
		case dnsmessage.TypeA:
			if name == m.hostFQDN {
				matched = true
			}
		}
		if matched {
			break
		}
	}
	if !matched {
		return nil
	}
	// Known-answer suppression: a multicast query that already lists our
	// instance's records knows about us; stay silent.
	if m.queryHasOurRecords(query) {
		return nil
	}
	return m.response(query.Questions)
}

// packResponse builds and packs the full answer set; ok=false when packing
// fails (unreachable in practice, loud on the wire otherwise).
func (m *MDNSRegistrar) packResponse(questions []dnsmessage.Question) ([]byte, bool) {
	resp := m.response(questions)
	if resp == nil {
		return nil, false
	}
	buf, err := resp.Pack()
	if err != nil {
		return nil, false
	}
	return buf, true
}

// response builds a full authoritative answer carrying every record a
// resolver needs to reach the API (PTR for browse, SRV+TXT for resolve, A
// for connect). The query's questions are echoed for legacy one-shot
// responses (RFC 6762 §6.7 asks the question be restated; harmless for
// multicast where questions are usually omitted).
func (m *MDNSRegistrar) response(questions []dnsmessage.Question) *dnsmessage.Message {
	ptr := dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{
			Name:  dnsN(m.serviceFQDN),
			Type:  dnsmessage.TypePTR,
			Class: dnsmessage.ClassINET,
			TTL:   mdnsTTLPtr,
		},
		Body: &dnsmessage.PTRResource{PTR: dnsN(m.instanceFQDN)},
	}
	srv := dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{
			Name:  dnsN(m.instanceFQDN),
			Type:  dnsmessage.TypeSRV,
			Class: dnsmessage.ClassINET,
			TTL:   mdnsTTLRec,
		},
		Body: &dnsmessage.SRVResource{
			Priority: 0,
			Weight:   0,
			Port:     m.port,
			Target:   dnsN(m.hostFQDN),
		},
	}
	txt := dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{
			Name:  dnsN(m.instanceFQDN),
			Type:  dnsmessage.TypeTXT,
			Class: dnsmessage.ClassINET,
			TTL:   mdnsTTLRec,
		},
		Body: &dnsmessage.TXTResource{TXT: m.txt},
	}
	answers := []dnsmessage.Resource{ptr, srv, txt}
	for _, ip := range localIPv4s() {
		a := ip.To4()
		if a == nil {
			continue
		}
		var ip4 [4]byte
		copy(ip4[:], a)
		answers = append(answers, dnsmessage.Resource{
			Header: dnsmessage.ResourceHeader{
				Name:  dnsN(m.hostFQDN),
				Type:  dnsmessage.TypeA,
				Class: dnsmessage.ClassINET,
				TTL:   mdnsTTLRec,
			},
			Body: &dnsmessage.AResource{A: ip4},
		})
	}
	return &dnsmessage.Message{
		Header: dnsmessage.Header{
			Response:      true,
			Authoritative: true,
			RCode:         dnsmessage.RCodeSuccess,
		},
		Questions: questions,
		Answers:   answers,
	}
}

// queryHasOurRecords reports whether the query's answer (known-answer) section
// already carries our instance PTR/SRV/TXT.
func (m *MDNSRegistrar) queryHasOurRecords(query *dnsmessage.Message) bool {
	for _, r := range query.Answers {
		switch r.Header.Type {
		case dnsmessage.TypePTR:
			if ptr, ok := r.Body.(*dnsmessage.PTRResource); ok && nameString(ptr.PTR) == m.instanceFQDN {
				return true
			}
		case dnsmessage.TypeSRV, dnsmessage.TypeTXT:
			if nameString(r.Header.Name) == m.instanceFQDN {
				return true
			}
		}
	}
	return false
}

// nameString renders a dnsmessage.Name into its canonical dotted string.
func nameString(n dnsmessage.Name) string {
	if int(n.Length) > len(n.Data) {
		return ""
	}
	return string(n.Data[:n.Length])
}

// dnsN builds a dnsmessage.Name from a dotted FQDN (must fit one label
// length budget of 255; our names are short and static).
func dnsN(s string) dnsmessage.Name {
	n, err := dnsmessage.NewName(s)
	if err != nil {
		// Our FQDNs are built from bounded inputs (service type constant +
		// sanitized instance name + a folded host label); this branch is
		// unreachable in practice, and an empty name fails loudly on the
		// wire instead of silently announcing garbage.
		return dnsmessage.Name{}
	}
	return n
}

// dnsName builds a dnsmessage-compatible FQDN ("foo.bar." with trailing dot).
func dnsName(s string) string {
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return strings.ToLower(s)
}
