// Package discovery implements the LAN ecosystem discovery contract the
// MiBee Scout app defines (LAN discovery contract): a well-known HTTP identity
// endpoint for subnet-scan classification and an mDNS service registration
// so a single scan identifies every service type. The device identity is
// generated on first boot and persisted — it is the client-side binding anchor,
// stable across restarts, upgrades and IP changes (same semantics as the
// NVR's first-boot device_id).
package discovery

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/google/uuid"
)

// ServiceName is this service's type in the ecosystem registry
// (LAN discovery contract): well-known "service" value.
const ServiceName = "bell"

// DeviceIDKey is the meta table key holding the stable device identity.
const DeviceIDKey = "device_id"

// Identity is the /.well-known/mibee-service payload (§8.1): unauthenticated,
// minimal disclosure — no addresses, credentials or capability detail.
// Mesh keys (§8.6) are optional: standalone instances omit them (omitempty),
// keeping the standalone payload at exactly the original four keys.
type Identity struct {
	Service  string `json:"service"`             // always "bell"
	Name     string `json:"name"`                // instance name (hostname or configured)
	Ver      string `json:"ver"`                 // build version
	ID       string `json:"id"`                  // stable device identity
	Mesh     string `json:"mesh,omitempty"`      // mesh cluster id (mesh members only)
	MeshName string `json:"mesh_name,omitempty"` // mesh display name (optional)
}

// MeshClusterID resolves the mesh group identity (LAN discovery contract).
// ONLY an explicit mesh.cluster_id config is authoritative: deriving an id
// from the member set is unreliable across nodes (self is a node name while
// peers are host:port — the two sides of the mesh see different member
// spellings, and 2026-11-10 joint-testing proved derived ids diverge), and
// two nodes of the SAME mesh advertising different ids is worse than
// advertising none — the App folds by equality, so it would show two
// standalone instances either way, but a diverging id also breaks future
// group-aware features. With no explicit id we return "" (no mesh keys in
// the announcement: instances present as standalone, which is correct if
// unhelpful). Operators adding mesh.peers should also set mesh.cluster_id
// (one extra line in the same config block).
func MeshClusterID(explicit string) string {
	return strings.TrimSpace(explicit)
}

// MeshDiscoveryKeys returns the (mesh, meshName) announcement pair for the
// given mesh config. Empty mesh = standalone instance: both keys blank so
// the well-known payload stays at four keys and TXT at five.
func MeshDiscoveryKeys(enabled bool, clusterID, clusterName string) (string, string) {
	if !enabled {
		return "", ""
	}
	id := strings.TrimSpace(clusterID)
	name := strings.TrimSpace(clusterName)
	return id, name
}

// EnsureDeviceID returns the persisted device identity, generating and
// storing a UUIDv4 on first boot. The store (not the yaml) is the home:
// Bell supports zero-config starts where no config file exists to persist
// into, while the DB is always there.
func EnsureDeviceID(ctx context.Context, db *store.DB, logger *slog.Logger) (string, error) {
	if v, ok, err := db.GetMeta(ctx, DeviceIDKey); err != nil {
		return "", err
	} else if ok && v != "" {
		return v, nil
	}
	id := uuid.NewString()
	if err := db.SetMeta(ctx, DeviceIDKey, id); err != nil {
		return "", fmt.Errorf("persist device identity: %w", err)
	}
	logger.Info("discovery: device identity generated", "id", id)
	return id, nil
}

// APIPort extracts the numeric port from a listen address for the mDNS SRV
// record and TXT api field (":9080" and "0.0.0.0:9080" both → 9080).
func APIPort(listen string) (int, error) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return 0, fmt.Errorf("parse listen %q: %w", listen, err)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 {
		return 0, fmt.Errorf("listen %q: bad port %q", listen, port)
	}
	return n, nil
}

// TLSEnabled reports whether clients should talk https to this instance.
// Bell itself never terminates TLS; the flag mirrors an https base_url (a
// reverse proxy in front), so the App picks the right scheme.
func TLSEnabled(baseURL string) bool {
	return strings.HasPrefix(baseURL, "https://")
}
