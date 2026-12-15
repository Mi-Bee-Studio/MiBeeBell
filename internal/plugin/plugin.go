// Package plugin governs extension registration (#73): a Manifest
// (identity, contract version, config surface) alongside the raw factory
// registry in internal/channel. Extension channels register BOTH — the
// manifest here (validated against the bellapi contract) and the factory
// via channel.Register. The pair is exercised together by the plugintest
// conformance kit. Built-in channels keep their plain Register() calls
// (back-compat — migrating them adds churn without behavior).
//
// Explicit non-goal: out-of-process plugins / .so loading. They break the
// single-binary CGO_ENABLED=0 release constraint (see docs/plugin-dev.md).
package plugin

import (
	"fmt"
	"sort"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Manifest describes one extension plugin.
type Manifest struct {
	Name string `json:"name"` // channel type identifier, e.g. "sms_aliyun"
	Kind string `json:"kind"` // "channel" (ingest kind comes with the first ingest plugin)
	// Version is the plugin's own semver — independent of Bell releases.
	Version string `json:"version"`
	// APIVersion is the bellapi contract the plugin was written against.
	APIVersion int `json:"api_version"`
	// SecretFields lists the config keys that hold credentials (docs and
	// masking lists derive from this).
	SecretFields []string `json:"secret_fields"`
	// Docs anchors the plugin's documentation section.
	Docs string `json:"docs"`
	// Summary is the one-line human description.
	Summary string `json:"summary"`
}

var (
	mu               sync.Mutex
	channelManifests = map[string]Manifest{}
)

// RegisterChannelManifest validates and records an extension channel's
// manifest. A manifest whose APIVersion differs from bellapi.APIVersion is
// refused — the plugin was built for a different contract and must be
// re-validated against the current plugin-dev spec. The factory itself is
// registered separately via channel.Register (the two calls together make
// one plugin; the conformance kit exercises both).
func RegisterChannelManifest(m Manifest) error {
	if m.Name == "" {
		return fmt.Errorf("plugin manifest: name is required")
	}
	if m.Kind != "channel" {
		return fmt.Errorf("plugin manifest: unsupported kind %q (want \"channel\")", m.Kind)
	}
	if m.APIVersion != bellapi.APIVersion {
		return fmt.Errorf("plugin %s: api_version %d does not match bellapi contract %d — re-validate against the current plugin-dev spec",
			m.Name, m.APIVersion, bellapi.APIVersion)
	}
	mu.Lock()
	channelManifests[m.Name] = m
	mu.Unlock()
	return nil
}

// ChannelManifests returns all registered extension channel manifests,
// sorted by name (UI/docs listing).
func ChannelManifests() []Manifest {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Manifest, 0, len(channelManifests))
	for _, m := range channelManifests {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
