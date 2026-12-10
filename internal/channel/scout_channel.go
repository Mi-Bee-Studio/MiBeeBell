package channel

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// scoutDevice is one device registration on this channel. Credential is the
// push credential (vendor token or stream credential); at rest the whole
// `devices` config value is encrypted by secret.SensitiveKeys, so it reaches
// this struct in plaintext only after the store layer decrypts it.
type scoutDevice struct {
	ID         string
	Credential string
}

// scoutPayload is the push body. Fields mirror the webhook channel's shape
// so a client that already consumes /api/stream gets the same semantics;
// deep_link is additive and omitted when empty.
func scoutPayload(m bellapi.RenderedMessage) map[string]any {
	p := map[string]any{
		"title":        m.Title,
		"body":         m.Body,
		"severity":     m.Severity,
		"event_id":     m.EventID,
		"dedup_key":    m.DedupKey,
		"resolved":     m.Resolved,
		"snapshot_url": m.SnapshotURL,
	}
	if m.DeepLink != "" {
		p["deep_link"] = m.DeepLink
	}
	return p
}

// scoutChannel is a reserved ecosystem channel kept for backward compatibility
// with existing configs. The device registration config and per-device fan-out
// contract are defined; the actual transport plugs into `deliver` if an
// integration ever needs it. Until a transport is installed, Send is a no-op
// success — the v0.1 "land in notification table" behavior, so upgrading never
// changes delivery. It is deliberately not offered in the Web UI picker.
type scoutChannel struct {
	name    string
	devices []scoutDevice
	// deliver is the transport seam. Nil = no transport installed yet.
	deliver func(scoutDevice, bellapi.RenderedMessage) error
}

func init() {
	Register("scout", func(cfg map[string]string) (bellapi.Channel, error) {
		name := cfg["name"]
		if name == "" {
			name = "scout"
		}
		devices, err := parseScoutDevices(cfg["devices"])
		if err != nil {
			return nil, err
		}
		return &scoutChannel{name: name, devices: devices}, nil
	})
}

// parseScoutDevices parses "<id>:<credential>[;<id>:<credential>...]".
// Empty config is legal (placeholder); a non-empty malformed entry is an
// error so a typo fails loudly at channel-build time instead of silently
// dropping a device.
func parseScoutDevices(raw string) ([]scoutDevice, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ";")
	out := make([]scoutDevice, 0, len(parts))
	for _, part := range parts {
		pair := strings.SplitN(part, ":", 2)
		if len(pair) != 2 {
			return nil, fmt.Errorf("scout devices: bad entry %q (want id:credential)", part)
		}
		id, cred := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		if id == "" || cred == "" {
			return nil, fmt.Errorf("scout devices: bad entry %q (id and credential required)", part)
		}
		out = append(out, scoutDevice{ID: id, Credential: cred})
	}
	return out, nil
}

func (s *scoutChannel) Name() string { return "scout" }
func (s *scoutChannel) RateLimit() (int, time.Duration) {
	return 1000, time.Minute
}

// Send fans the message out to every registered device. One device failing
// does not fail the channel (a stale vendor token must not take down every
// other device); the channel fails only when EVERY attempted device fails.
// With no transport installed (deliver == nil) it is a no-op success.
func (s *scoutChannel) Send(_ context.Context, m bellapi.RenderedMessage) error {
	if len(s.devices) == 0 || s.deliver == nil {
		return nil
	}
	ok := false
	var firstErr error
	for _, dev := range s.devices {
		if err := s.deliver(dev, m); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		ok = true
	}
	if !ok {
		return fmt.Errorf("scout: all %d device(s) failed: %w", len(s.devices), firstErr)
	}
	return nil
}
