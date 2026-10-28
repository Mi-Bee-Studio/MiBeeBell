// Package channel hosts the notification sink plugins (ADR-028 axis one):
// one file per family, factory-registered, config-enabled. Adapters are
// dumb — retry/rate-limit/audit live in internal/dispatch.
package channel

import (
	"fmt"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Factory builds a channel from its config map (from channels.config_json)
// plus an optional outbound proxy URL (research §5.4).
type Factory func(cfg map[string]string) (bellapi.Channel, error)

var (
	regMu   sync.RWMutex
	factory = map[string]Factory{}
)

// Register adds a factory for a channel type (init-time).
func Register(typeName string, f Factory) {
	regMu.Lock()
	defer regMu.Unlock()
	factory[typeName] = f
}

// Build instantiates a registered channel type.
func Build(typeName string, cfg map[string]string) (bellapi.Channel, error) {
	regMu.RLock()
	f, ok := factory[typeName]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown channel type %q", typeName)
	}
	return f(cfg)
}

// Types lists registered channel types.
func Types() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(factory))
	for k := range factory {
		out = append(out, k)
	}
	return out
}

// mustCfg fetches a required config key.
func mustCfg(cfg map[string]string, key, typeName string) (string, error) {
	v := cfg[key]
	if v == "" {
		return "", fmt.Errorf("channel %s: config key %q is required", typeName, key)
	}
	return v, nil
}
