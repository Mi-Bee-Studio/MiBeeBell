// Package federation implements the cross-domain control plane (P2 design
// §2.3 M1): pushing silences from an aggregator to its member stations and
// remembering how each site last answered. The data plane stays where M0
// put it — the bell-forward channel — so this package is deliberately small:
// one HTTP client, one status map, and the wire shape both sides share.
package federation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
)

// AcceptPath is the member-station ingest endpoint for federated silences.
// It lives on the ingest plane (token-authenticated, no admin JWT) like
// every other machine-to-machine surface.
const AcceptPath = "/api/ingest/federation/silence"

// Wire is the push payload: what changed, by whom. The silence body uses
// the rule-selector syntax the member station already validates.
type Wire struct {
	Origin  string      `json:"origin"` // aggregator's site name as known to the member
	Op      string      `json:"op"`     // "upsert" | "delete"
	Silence WireSilence `json:"silence"`
}

// WireSilence is the transport form of store.Silence (millisecond epochs,
// no DB-local fields). ID is only meaningful for delete, where it refers to
// the row the accepting station created for this push.
type WireSilence struct {
	ID       int64      `json:"id,omitempty"`
	Match    rule.Match `json:"match"`
	StartsAt int64      `json:"starts_at"` // ms
	EndsAt   int64      `json:"ends_at"`   // ms
	Cron     string     `json:"cron,omitempty"`
	Comment  string     `json:"comment,omitempty"`
}

// SiteStatus is the per-site push bookkeeping surfaced by the sites API.
type SiteStatus struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	LastAt  int64  `json:"last_at,omitempty"` // ms, last push attempt
	LastOK  bool   `json:"last_ok"`
	HasPush bool   `json:"has_push"` // any attempt ever recorded
	Error   string `json:"error,omitempty"`
}

// Pusher fans federated silence operations out to the configured member
// sites. Pushes are best-effort and asynchronous: a site being down must
// not block the admin API call that triggered the push — the failure lands
// in the site status (and the operator's eyes) instead.
type Pusher struct {
	origin string
	sites  []config.FederationSite
	client *http.Client
	logger *slog.Logger

	mu       sync.Mutex
	status   map[string]*SiteStatus
	onResult func(site, op string, ok bool, errMsg string) // SSE + metrics (#125)
}

// NewPusher builds a pusher; origin is this aggregator's site name as the
// member stations' accept allow-lists know it.
func NewPusher(origin string, sites []config.FederationSite, logger *slog.Logger) *Pusher {
	return &Pusher{
		origin: origin, sites: sites, logger: logger,
		client: &http.Client{Timeout: 5 * time.Second},
		status: make(map[string]*SiteStatus, len(sites)),
	}
}

// WithResultHook registers a push outcome observer.
func (p *Pusher) WithResultHook(fn func(site, op string, ok bool, errMsg string)) *Pusher {
	p.onResult = fn
	return p
}

// Sites returns the configured site registry (name+url as-is).
func (p *Pusher) Sites() []config.FederationSite { return p.sites }

// Statuses snapshots the per-site push bookkeeping.
func (p *Pusher) Statuses() []SiteStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SiteStatus, 0, len(p.sites))
	for _, s := range p.sites {
		st := SiteStatus{Name: s.Name, URL: s.URL}
		if cur, ok := p.status[s.Name]; ok {
			st.LastAt, st.LastOK, st.HasPush, st.Error = cur.LastAt, cur.LastOK, cur.HasPush, cur.Error
		}
		out = append(out, st)
	}
	return out
}

func (p *Pusher) record(name, op string, ok bool, errMsg string) {
	p.mu.Lock()
	cur := p.status[name]
	if cur == nil {
		cur = &SiteStatus{Name: name}
		p.status[name] = cur
	}
	cur.LastAt, cur.LastOK, cur.HasPush, cur.Error = time.Now().UnixMilli(), ok, true, errMsg
	hook := p.onResult
	p.mu.Unlock()
	if hook != nil {
		hook(name, op, ok, errMsg)
	}
}

// PushSilence delivers one operation to every site concurrently and returns
// immediately; outcomes are recorded per site.
func (p *Pusher) PushSilence(op string, ws WireSilence) {
	if len(p.sites) == 0 {
		return
	}
	body, err := json.Marshal(Wire{Origin: p.origin, Op: op, Silence: ws})
	if err != nil {
		p.logger.Error("federation: encode push", "err", err)
		return
	}
	for _, s := range p.sites {
		go p.deliver(s, body, op)
	}
}

func (p *Pusher) deliver(s config.FederationSite, body []byte, op string) {
	// background context: pushes outlive the API call that spawned them;
	// the client timeout governs.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, s.URL+AcceptPath, bytes.NewReader(body))
	if err != nil {
		p.record(s.Name, op, false, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, err := p.client.Do(req)
	if err != nil {
		p.record(s.Name, op, false, err.Error())
		p.logger.Warn("federation: push failed", "site", s.Name, "op", op, "err", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		p.record(s.Name, op, false, fmt.Sprintf("HTTP %d", resp.StatusCode))
		p.logger.Warn("federation: push rejected", "site", s.Name, "op", op, "status", resp.StatusCode)
		return
	}
	p.record(s.Name, op, true, "")
	p.logger.Info("federation: silence pushed", "site", s.Name, "op", op)
}

// TokenMatches compares a presented token against the expected one in
// constant time (both sides hashed, so the comparison length is uniform).
func TokenMatches(expected, presented string) bool {
	if expected == "" {
		return false
	}
	h := func(s string) []byte {
		d := sha256.Sum256([]byte(s))
		return d[:]
	}
	return subtle.ConstantTimeCompare(h(expected), h(presented)) == 1
}
