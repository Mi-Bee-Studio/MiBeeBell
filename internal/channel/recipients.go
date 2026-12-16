package channel

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// recipientKeys declares, per channel type, the config fields that name a
// person rather than a service: the address a subscription may override so
// one channel (its server, credentials, proxy) serves many people — each
// their own ntfy topic, e-mail address, chat id. Types without such a field
// (group robots, incident services) take no overrides. Everything else in
// a channel's config stays out of reach: overriding a server or api_base
// would hand the channel's credentials to another endpoint.
var (
	recipientMu   sync.RWMutex
	recipientKeys = map[string][]string{
		"ntfy":       {"topic"},
		"bark":       {"key"},
		"pushover":   {"user"},
		"smtp":       {"to"},
		"telegram":   {"chat_id"},
		"wecom_app":  {"to_user"},
		"twilio":     {"to"},
		"line":       {"to"},
		"sms_aliyun": {"to"},
		"webhook":    {"url"},
	}
)

// RegisterRecipientKeys declares the per-person fields of a channel type
// registered elsewhere (extension channels, tests).
func RegisterRecipientKeys(typeName string, keys ...string) {
	recipientMu.Lock()
	defer recipientMu.Unlock()
	recipientKeys[typeName] = slices.Clone(keys)
}

// RecipientKeys lists the overridable recipient fields of a channel type
// (nil when the type has none).
func RecipientKeys(typeName string) []string {
	recipientMu.RLock()
	defer recipientMu.RUnlock()
	return slices.Clone(recipientKeys[typeName])
}

// AllRecipientKeys returns the full table (a copy) for the UI.
func AllRecipientKeys() map[string][]string {
	recipientMu.RLock()
	defer recipientMu.RUnlock()
	out := make(map[string][]string, len(recipientKeys))
	for k, v := range recipientKeys {
		out[k] = slices.Clone(v)
	}
	return out
}

// ValidateOverrides rejects override keys that are not recipient fields of
// the channel type.
func ValidateOverrides(typeName string, overrides map[string]string) error {
	allowed := RecipientKeys(typeName)
	for k := range overrides {
		if !slices.Contains(allowed, k) {
			if len(allowed) == 0 {
				return fmt.Errorf("channel type %s has no per-person recipient field to override", typeName)
			}
			return fmt.Errorf("channel type %s: %q is not a recipient field (allowed: %s)",
				typeName, k, strings.Join(allowed, ", "))
		}
	}
	return nil
}

// ApplyOverrides returns the channel config with a subscriber's recipient
// fields laid over it (a copy — base is never mutated). Blank overrides
// keep the channel's own value.
func ApplyOverrides(typeName string, base, overrides map[string]string) (map[string]string, error) {
	if err := ValidateOverrides(typeName, overrides); err != nil {
		return nil, err
	}
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range overrides {
		if strings.TrimSpace(v) != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out, nil
}

// BuildFor instantiates a channel from its stored config with a
// subscriber's recipient overrides applied.
func BuildFor(typeName string, cfg, overrides map[string]string) (bellapi.Channel, error) {
	merged, err := ApplyOverrides(typeName, cfg, overrides)
	if err != nil {
		return nil, err
	}
	return Build(typeName, merged)
}
