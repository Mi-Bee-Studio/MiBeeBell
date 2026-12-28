// Package webhook holds the live ingest-token registry and the MiBee
// envelope decoder shared by the universal /hook/{token} ingest entry
// (docs/api.md §1). The legacy POST /api/ingest/webhook/{token} route was
// removed in v0.3 (#110); every sender uses /hook/{token} now.
package webhook

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Registry is the live token set (token → default source + compat bot
// secret), safe for concurrent use: the ingest hot path reads, the
// management API writes.
type Registry struct {
	mu sync.RWMutex
	m  map[string]string
	// entries carries the extended per-token data (compat robot routes,
	// #86): secrets live here, keyed by token; entries[token].Source always
	// mirrors m[token] so the two views cannot drift.
	entries map[string]Entry
}

// Entry is the full per-token data set: the hook entry needs Source for
// default event source, BotSecret for signature verification on the robot
// protocols, and Protocols to gate per-protocol acceptance.
type Entry struct {
	Source    string
	BotSecret string
	Protocols []string
}

// Accepts reports whether the entry's protocol set admits proto (empty set
// = no protocol enabled; tokens must list their protocols explicitly).
func (e Entry) Accepts(proto string) bool {
	for _, p := range e.Protocols {
		if p == proto {
			return true
		}
	}
	return false
}

// NewRegistry builds an empty Registry; seed it via Replace / ReplaceEntries.
func NewRegistry() *Registry {
	return &Registry{m: map[string]string{}, entries: map[string]Entry{}}
}

// Add registers (or re-keys) one token (no bot secret — see AddEntry).
func (r *Registry) Add(token, source string) {
	r.AddEntry(token, source, "")
}

// AddEntry registers (or re-keys) one token with its bot secret.
func (r *Registry) AddEntry(token, source, botSecret string) {
	r.AddFullEntry(token, Entry{Source: source, BotSecret: botSecret})
}

// AddFullEntry registers (or re-keys) one token with its complete data set.
func (r *Registry) AddFullEntry(token string, entry Entry) {
	r.mu.Lock()
	r.m[token] = entry.Source
	r.entries[token] = entry
	r.mu.Unlock()
}

// Remove drops one token (unknown tokens are a no-op).
func (r *Registry) Remove(token string) {
	r.mu.Lock()
	delete(r.m, token)
	delete(r.entries, token)
	r.mu.Unlock()
}

// Replace swaps the whole set (startup load), dropping any bot secrets —
// use ReplaceEntries when the secrets are known.
func (r *Registry) Replace(m map[string]string) {
	next := make(map[string]Entry, len(m))
	for k, v := range m {
		next[k] = Entry{Source: v}
	}
	r.ReplaceEntries(next)
}

// ReplaceEntries swaps the whole set including bot secrets (startup load).
func (r *Registry) ReplaceEntries(entries map[string]Entry) {
	next := make(map[string]string, len(entries))
	for k, v := range entries {
		next[k] = v.Source
	}
	r.mu.Lock()
	r.m = next
	r.entries = entries
	r.mu.Unlock()
}

// Source implements the flat token→source lookup (diagnostics, tests).
func (r *Registry) Source(token string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	src, ok := r.m[token]
	return src, ok
}

// FullEntry resolves the full per-token data set (universal hook entry);
// the signature matches hook.EntrySource.
func (r *Registry) FullEntry(token string) (Entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, found := r.entries[token]
	return e, found
}

// Entry resolves the flat (source, secret) view of a token; the signature
// matches botcompat.EntrySource so *Registry plugs in directly without an
// adapter.
func (r *Registry) Entry(token string) (source, botSecret string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, found := r.entries[token]
	return e.Source, e.BotSecret, found
}

// Len reports the live token count (diagnostics).
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.m)
}

type payload struct {
	Type        string            `json:"type"`
	Severity    string            `json:"severity"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	SourceRef   string            `json:"source_ref"`
	Tags        map[string]string `json:"tags"`
	Resolved    bool              `json:"resolved"`
	SnapshotURL string            `json:"snapshot_url"`
	DedupKey    string            `json:"dedup_key"`
	Lang        string            `json:"lang"` // optional notification language, passed through verbatim
}

// StatusError carries an HTTP status and Bell error code for envelope
// decode failures; the universal /hook entry answers it verbatim.
type StatusError struct {
	Status  int
	Code    string
	Message string
}

func (e *StatusError) Error() string { return e.Message }

// DecodeEnvelope converts a Bell envelope JSON body (docs/api.md §1) into a
// normalized event; the universal /hook entry's webhook protocol uses it.
// source is the token's bound default source (already defaulted by the
// caller).
func DecodeEnvelope(body []byte, source, node string, now time.Time) (*bellapi.Event, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, &StatusError{http.StatusBadRequest, "bad_json", "body must be a JSON object: " + err.Error()}
	}
	if p.Title == "" && p.Type == "" {
		return nil, &StatusError{http.StatusBadRequest, "missing_fields", "at least one of title/type is required"}
	}
	severity := p.Severity
	if severity == "" {
		severity = bellapi.SeverityWarning
	} else {
		// Synonym tolerance (issue #5): known industry words map onto the
		// Bell vocabulary; genuinely unknown words still 400.
		severity = NormalizeSeverity(severity)
		if severity == "" {
			return nil, &StatusError{http.StatusBadRequest, "bad_severity", "severity must be info|warning|error|critical"}
		}
	}
	if bellapi.SeverityRank(severity) == 0 {
		return nil, &StatusError{http.StatusBadRequest, "bad_severity", "severity must be info|warning|error|critical"}
	}

	ev := &bellapi.Event{
		ID:          bellapi.NewEventID(),
		Source:      source,
		SourceRef:   p.SourceRef,
		Type:        p.Type,
		Severity:    severity,
		Title:       p.Title,
		Body:        p.Body,
		Tags:        p.Tags,
		SnapshotURL: p.SnapshotURL,
		Node:        node,
		Lang:        p.Lang,
		FiredAt:     now,
		CreatedAt:   now,
		RawJSON:     string(body),
	}
	if ev.Type == "" {
		ev.Type = "custom"
	}
	if ev.Title == "" {
		ev.Title = ev.Type
	}
	if p.Resolved {
		resolved := now
		ev.ResolvedAt = &resolved
	}
	if p.DedupKey != "" {
		ev.DedupKey = p.DedupKey
	} else {
		ev.DedupKey = bellapi.AutoDedupKey(ev.Source, ev.Type, ev.SourceRef)
	}
	return ev, nil
}

// severitySynonyms widens tolerance for scripted senders that speak other
// vocabularies (issue #5): exact Bell names win; common industry synonyms
// (case-insensitive, trimmed) map onto them; anything else returns "" so the
// caller keeps its validation behavior.
var severitySynonyms = map[string]string{
	// critical tier
	"crit": "critical", "fatal": "critical", "emergency": "critical",
	"down": "critical", "sev1": "critical", "urgent": "critical",
	"disaster": "critical", "page": "critical",
	// error tier
	"err": "error", "fail": "error", "failing": "error", "failed": "error",
	"major": "error", "sev2": "error", "high": "error", "alert": "error",
	// warning tier
	"warn": "warning", "degraded": "warning", "caution": "warning",
	"minor": "warning", "sev3": "warning", "average": "warning",
	"medium": "warning", "notice": "warning",
	// info tier
	"information": "info", "low": "info", "min": "info", "ok": "info",
	"up": "info", "verbose": "info", "debug": "info",
}

// NormalizeSeverity canonicalizes a severity word to the Bell vocabulary;
// exported for the universal /hook entry which decodes Bell envelopes too.
func NormalizeSeverity(s string) string {
	if s == "" {
		return ""
	}
	if bellapi.SeverityRank(s) > 0 {
		return s // exact (incl. proper case)
	}
	if v, ok := severitySynonyms[strings.ToLower(strings.TrimSpace(s))]; ok {
		return v
	}
	return ""
}
