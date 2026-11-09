package discovery

import (
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"sync"

	mdns "github.com/hashicorp/mdns"
)

// ServiceType is the DNS-SD service type this Bell announces on the LAN
// (ecosystem registry, scout docs/02 §8.2). The TXT record is shaped
// exactly like the NVR's _mibee-nvr._tcp (ver/id/name/tls/api) so the App
// reuses its existing parser with zero new code paths.
const ServiceType = "_mibee-bell._tcp"

// TXTRecords builds the announcement TXT list. Exported so the shape stays
// test-pinned to the contract (scout docs/02 §3 / §8.2).
func TXTRecords(deviceID, instanceName string, apiPort int, tlsEnabled bool) []string {
	tlsFlag := "0"
	if tlsEnabled {
		tlsFlag = "1"
	}
	// name is URL-encoded so the TXT string survives arbitrary UTF-8
	// instance names (same convention as the NVR registrar).
	return []string{
		"ver=1",
		"id=" + deviceID,
		"name=" + url.QueryEscape(instanceName),
		"tls=" + tlsFlag,
		"api=" + strconv.Itoa(apiPort),
	}
}

// MDNSRegistrar announces Bell via mDNS/DNS-SD (ServiceType, local domain).
// Discovery is best-effort: Start failures are logged by the caller and must
// not fail startup (multicast may be unavailable or 5353 occupied by a
// resident avahi — the App still has well-known + manual entry as fallbacks).
type MDNSRegistrar struct {
	instance string
	txt      []string
	port     int

	mu     sync.Mutex
	server *mdns.Server
}

// NewMDNSRegistrar builds a registrar for the given identity. apiPort is the
// HTTP listener port (SRV target port and TXT api field); tlsEnabled is
// surfaced as a TXT flag so clients can pick the scheme.
func NewMDNSRegistrar(deviceID, instanceName string, apiPort int, tlsEnabled bool) *MDNSRegistrar {
	return &MDNSRegistrar{
		instance: instanceName,
		txt:      TXTRecords(deviceID, instanceName, apiPort, tlsEnabled),
		port:     apiPort,
	}
}

// Start registers the service.
func (m *MDNSRegistrar) Start() error {
	svc, err := mdns.NewMDNSService(m.instance, ServiceType, "", "", m.port, nil, m.txt)
	if err != nil {
		return fmt.Errorf("build %s service: %w", ServiceType, err)
	}
	server, err := mdns.NewServer(&mdns.Config{Zone: svc})
	if err != nil {
		return fmt.Errorf("listen mDNS 5353: %w", err)
	}
	m.mu.Lock()
	m.server = server
	m.mu.Unlock()
	slog.Info("discovery: mdns service registered", "type", ServiceType, "instance", m.instance, "port", m.port)
	return nil
}

// Stop shuts the registrar down.
func (m *MDNSRegistrar) Stop() error {
	m.mu.Lock()
	server := m.server
	m.server = nil
	m.mu.Unlock()
	if server != nil {
		return server.Shutdown()
	}
	return nil
}
