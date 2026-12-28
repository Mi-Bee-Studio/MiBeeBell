// Package rulepack is the portable rules pack format (#130): a versioned
// bundle with stable snake_case fields (JSON and YAML) so export → import
// round-trips without depending on the in-memory rule.Rule JSON shape.
package rulepack

import (
	"encoding/json"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
)

// Wire is one rule in the portable pack.
type Wire struct {
	ID                   int64      `json:"id,omitempty" yaml:"id,omitempty"`
	Name                 string     `json:"name" yaml:"name"`
	Match                rule.Match `json:"match" yaml:"match"`
	Channels             []string   `json:"channels" yaml:"channels"`
	CooldownSeconds      int        `json:"cooldown_seconds,omitempty" yaml:"cooldown_seconds,omitempty"`
	DedupSeconds         int        `json:"dedup_seconds,omitempty" yaml:"dedup_seconds,omitempty"`
	EscalateAfterSeconds int        `json:"escalate_after_seconds,omitempty" yaml:"escalate_after_seconds,omitempty"`
	EscalateTo           []string   `json:"escalate_to,omitempty" yaml:"escalate_to,omitempty"`
	PersistFilter        int        `json:"persist_filter,omitempty" yaml:"persist_filter,omitempty"`
	NotifyResolved       bool       `json:"notify_resolved" yaml:"notify_resolved"`
	Enabled              bool       `json:"enabled" yaml:"enabled"`
	Priority             int        `json:"priority,omitempty" yaml:"priority,omitempty"`
}

// Bundle is the versioned pack envelope.
type Bundle struct {
	Version    int    `json:"version" yaml:"version"`
	ExportedAt string `json:"exported_at,omitempty" yaml:"exported_at,omitempty"`
	Rules      []Wire `json:"rules" yaml:"rules"`
}

// ToWire converts a rule.Rule into its portable form.
func ToWire(r rule.Rule) Wire {
	return Wire{
		ID: r.ID, Name: r.Name, Match: r.Match, Channels: r.Channels,
		CooldownSeconds: r.CooldownSeconds, DedupSeconds: r.DedupSeconds,
		EscalateAfterSeconds: r.EscalateAfterSeconds, EscalateTo: r.EscalateTo,
		PersistFilter: r.PersistFilter, NotifyResolved: r.NotifyResolved,
		Enabled: r.Enabled, Priority: r.Priority,
	}
}

// FromWire converts back to the internal rule value.
func FromWire(w Wire) rule.Rule {
	return rule.Rule{
		ID: w.ID, Name: w.Name, Match: w.Match, Channels: w.Channels,
		CooldownSeconds: w.CooldownSeconds, DedupSeconds: w.DedupSeconds,
		EscalateAfterSeconds: w.EscalateAfterSeconds, EscalateTo: w.EscalateTo,
		PersistFilter: w.PersistFilter, NotifyResolved: w.NotifyResolved,
		Enabled: w.Enabled, Priority: w.Priority,
	}
}

// BundleOf builds a Bundle from rules.
func BundleOf(rules []rule.Rule) Bundle {
	b := Bundle{Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), Rules: make([]Wire, 0, len(rules))}
	for _, r := range rules {
		b.Rules = append(b.Rules, ToWire(r))
	}
	return b
}

// Parse accepts a JSON/YAML bundle or a bare array of rules.
func Parse(content []byte) ([]rule.Rule, error) {
	var bundle Bundle
	if err := yaml.Unmarshal(content, &bundle); err == nil && len(bundle.Rules) > 0 {
		return wireOrLegacy(bundle.Rules, content), nil
	}
	var arr []Wire
	if err := yaml.Unmarshal(content, &arr); err != nil {
		return nil, fmt.Errorf("bad rules bundle: %w", err)
	}
	if len(arr) == 0 {
		// JSON fallback for callers that posted a raw []rule.Rule packet
		var raw []rule.Rule
		if jerr := json.Unmarshal(content, &raw); jerr == nil && len(raw) > 0 {
			return raw, nil
		}
		return []rule.Rule{}, nil
	}
	return wireOrLegacy(arr, content), nil
}

// wireOrLegacy converts wire rules; if every wire rule came out nameless the
// input used the legacy PascalCase rule.Rule JSON shape — decode it directly.
func wireOrLegacy(in []Wire, content []byte) []rule.Rule {
	out := make([]rule.Rule, 0, len(in))
	named := false
	for _, wr := range in {
		r := FromWire(wr)
		if r.Name != "" {
			named = true
		}
		out = append(out, r)
	}
	if !named {
		var raw []rule.Rule
		if jerr := json.Unmarshal(content, &raw); jerr == nil && len(raw) > 0 {
			return raw
		}
	}
	return out
}
