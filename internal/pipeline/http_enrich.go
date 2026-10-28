package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// EnricherConfig describes one external tagging service (config.yaml
// `enrich:` entry, ADR-028 runtime HTTP axis; extensibility.md §4.2).
type EnricherConfig struct {
	Name    string // instance name; processor registers as http_enrich/<name>
	URL     string
	Headers map[string]string // e.g. Authorization
	Timeout time.Duration     // default/maximum 10s
}

// enrichRequest is the wire body POSTed to the service: the same field
// names the webhook ingest accepts, plus identity context.
type enrichRequest struct {
	ID          string            `json:"id"`
	Source      string            `json:"source"`
	SourceRef   string            `json:"source_ref"`
	Type        string            `json:"type"`
	Severity    string            `json:"severity"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	Tags        map[string]string `json:"tags"`
	DedupKey    string            `json:"dedup_key"`
	SnapshotURL string            `json:"snapshot_url"`
	FiredAt     int64             `json:"fired_at"`
}

// enrichResponse is the expected answer: `200 {"tags":{...},"summary":"..."}`.
type enrichResponse struct {
	Tags    map[string]string `json:"tags"`
	Summary string            `json:"summary"`
}

// HTTPEnricher is the config-driven runtime processor: it asks an external
// service to tag/summarize an event. Fail-open by contract (extensibility
// §4.2): any error leaves the event untouched and surfaces for the runner
// to log — enrichment may never block or drop a notification.
type HTTPEnricher struct {
	cfg    EnricherConfig
	client *http.Client
}

// NewHTTPEnricher builds one enricher instance.
func NewHTTPEnricher(cfg EnricherConfig) *HTTPEnricher {
	if cfg.Timeout <= 0 || cfg.Timeout > 10*time.Second {
		cfg.Timeout = 10 * time.Second
	}
	return &HTTPEnricher{cfg: cfg, client: &http.Client{Timeout: cfg.Timeout}}
}

// Name is the registry key: http_enrich/<instance>.
func (e *HTTPEnricher) Name() string { return "http_enrich/" + e.cfg.Name }

// Stage defaults to PreDispatch (after the L0 algorithms, before dispatch).
func (e *HTTPEnricher) Stage() bellapi.Stage { return bellapi.StagePreDispatch }

// Process calls the endpoint and applies tags/summary; errors fail open.
func (e *HTTPEnricher) Process(ctx context.Context, ev *bellapi.Event, _ bellapi.PipelineState) (bellapi.Decision, error) {
	d, err := e.apply(ctx, ev)
	switch {
	case err != nil:
		metrics.Enrich.WithLabelValues(e.cfg.Name, enrichError).Inc()
	case d.Modified:
		metrics.Enrich.WithLabelValues(e.cfg.Name, enrichApplied).Inc()
	default:
		metrics.Enrich.WithLabelValues(e.cfg.Name, enrichNoop).Inc()
	}
	return d, err
}

func (e *HTTPEnricher) apply(ctx context.Context, ev *bellapi.Event) (bellapi.Decision, error) {
	req := enrichRequest{
		ID: ev.ID, Source: ev.Source, SourceRef: ev.SourceRef, Type: ev.Type,
		Severity: ev.Severity, Title: ev.Title, Body: ev.Body, Tags: ev.Tags,
		DedupKey: ev.DedupKey, SnapshotURL: ev.SnapshotURL,
	}
	if !ev.FiredAt.IsZero() {
		req.FiredAt = ev.FiredAt.UnixMilli()
	}
	body, err := json.Marshal(req)
	if err != nil {
		return bellapi.Decision{}, fmt.Errorf("http_enrich/%s: marshal request: %w", e.cfg.Name, err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return bellapi.Decision{}, fmt.Errorf("http_enrich/%s: build request: %w", e.cfg.Name, err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	for k, v := range e.cfg.Headers {
		hreq.Header.Set(k, v)
	}
	resp, err := e.client.Do(hreq)
	if err != nil {
		return bellapi.Decision{}, fmt.Errorf("http_enrich/%s: call %s: %w", e.cfg.Name, e.cfg.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return bellapi.Decision{}, fmt.Errorf("http_enrich/%s: status %d from %s", e.cfg.Name, resp.StatusCode, e.cfg.URL)
	}
	var out enrichResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return bellapi.Decision{}, fmt.Errorf("http_enrich/%s: decode response: %w", e.cfg.Name, err)
	}

	modified := false
	if ev.Tags == nil && len(out.Tags) > 0 {
		ev.Tags = map[string]string{}
	}
	for k, v := range out.Tags {
		if _, exists := ev.Tags[k]; exists {
			continue // enrichment is append-only: authoritative tags win
		}
		ev.Tags[k] = v
		modified = true
	}
	if out.Summary != "" {
		ev.Body = strings.TrimSpace(out.Summary) + "\n\n" + ev.Body
		modified = true
	}
	return bellapi.Decision{Modified: modified}, nil
}

// enrichResult metrics labels (fail-open visibility, extensibility §4.2).
const (
	enrichApplied = "applied"
	enrichNoop    = "noop"
	enrichError   = "error"
)
