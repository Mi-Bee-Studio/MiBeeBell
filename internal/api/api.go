// REST endpoints (docs/api.md §2). JWT for /api/v1/*, stream token for
// /api/stream. JSON in/out; credentials masked on channel reads.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/digest"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/discovery"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/federation"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/qrconnect"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Handler serves the management API.
type Handler struct {
	db              *store.DB
	auth            *auth.Manager
	hub             *Hub
	qr              *qrconnect.Manager
	loginLimiter    *loginLimiter
	pwMu            sync.Mutex                       // guards password / baseCfg.Auth.PasswordHash
	password        string                           // bcrypt hash (guarded by pwMu)
	onReload        func()                           // dispatcher reload hook (may be nil)
	onConfigChanged func(section, name string)       // hot settings apply hook (may be nil)
	onSilenceChange func(op string, s store.Silence) // mesh sync hook (may be nil)
	meshStatusFn    func() any                       // /api/v1/mesh source (may be nil)
	aiStatusFn      func() pipeline.AIStatusSnapshot // /api/v1/ai/status source (may be nil)
	aiQueryFn       func(ctx context.Context, q string, sources []string, prev *ai.QueryFilter, prevQuestion string) (ai.QueryFilter, error)
	querySessions   *ai.QuerySessions // nl-query conversation state (#68; nil = single-turn only)
	aiCorrelateFn   func(ctx context.Context, clusters []ai.CorrelateCluster)
	ingestTokensReg *webhook.Registry                                        // hot ingest-token registry (may be nil)
	digestTick      func(ctx context.Context, manual bool) digest.TickResult // daily-digest trigger (settings test button; may be nil)
	baseCfg         *config.Config                                           // settings API source of truth
	cfgPath         string                                                   // yaml path the settings API persists to
	identity        *discovery.Identity                                      // /.well-known/mibee-service payload (may be nil)
	// federation M1: sites+status source (aggregator, may be nil) and the
	// outbound push hook a federated silence save/delete triggers.
	federationSitesFn  func() ([]config.FederationSite, []federation.SiteStatus)
	onSilenceFederated func(op string, s store.Silence)
	outcomesFn         func() []pipeline.Outcome // recent pipeline verdicts (setup self-test diagnosis, #108)
	cfgMu              *sync.RWMutex             // guards baseCfg against settings PUTs vs background readers (#116)
}

// Config assembles the handler.
type Config struct {
	DB                 *store.DB
	Auth               *auth.Manager
	Hub                *Hub
	QR                 *qrconnect.Manager               // optional injected QR manager (tests); nil = build default
	Password           string                           // bcrypt hash from config
	OnReload           func()                           // called after rule/channel mutations (dispatcher reload)
	OnConfigChanged    func(section, name string)       // called after settings saves (hot apply)
	OnSilenceChange    func(op string, s store.Silence) // mesh sync hook
	MeshStatus         func() any                       // /api/v1/mesh source
	AIStatus           func() pipeline.AIStatusSnapshot // /api/v1/ai/status source
	AIQuery            func(ctx context.Context, q string, sources []string, prev *ai.QueryFilter, prevQuestion string) (ai.QueryFilter, error)
	QuerySessions      *ai.QuerySessions // nl-query follow-up state (#68; nil = single-turn only)
	AICorrelate        func(ctx context.Context, clusters []ai.CorrelateCluster)
	IngestTokens       *webhook.Registry                                         // hot ingest-token registry
	DigestTick         func(ctx context.Context, manual bool) digest.TickResult  // manual digest trigger for the settings test button (reports sent/skipped)
	BaseCfg            *config.Config                                            // settings API source of truth
	CfgPath            string                                                    // yaml path for settings persistence
	Identity           *discovery.Identity                                       // /.well-known/mibee-service payload; nil = endpoint absent (404, App falls back to fingerprints)
	FederationSites    func() ([]config.FederationSite, []federation.SiteStatus) // site registry + push statuses (aggregator; nil = sites endpoint reports none)
	OnSilenceFederated func(op string, s store.Silence)                          // outbound push hook for federated silences
	Outcomes           func() []pipeline.Outcome                                 // recent pipeline outcomes (#108)
	CfgMu              *sync.RWMutex                                             // optional shared lock for BaseCfg hot reads (#116)
}

// New builds the handler.
func New(cfg Config) *Handler {
	mu := cfg.CfgMu
	if mu == nil {
		mu = &sync.RWMutex{}
	}
	h := &Handler{db: cfg.DB, auth: cfg.Auth, hub: cfg.Hub, password: cfg.Password,
		onReload: cfg.OnReload, onConfigChanged: cfg.OnConfigChanged, onSilenceChange: cfg.OnSilenceChange, meshStatusFn: cfg.MeshStatus,
		aiStatusFn: cfg.AIStatus, aiQueryFn: cfg.AIQuery, querySessions: cfg.QuerySessions, aiCorrelateFn: cfg.AICorrelate, ingestTokensReg: cfg.IngestTokens,
		baseCfg: cfg.BaseCfg, cfgPath: cfg.CfgPath, loginLimiter: newLoginLimiter(), digestTick: cfg.DigestTick,
		identity: cfg.Identity, federationSitesFn: cfg.FederationSites, onSilenceFederated: cfg.OnSilenceFederated,
		outcomesFn: cfg.Outcomes, cfgMu: mu}
	if cfg.QR != nil {
		h.qr = cfg.QR
	} else {
		h.qr = qrconnect.NewManager(qrconnect.Options{})
	}
	h.qr.SetSave(h.saveQRChannel)
	return h
}

// Register mounts everything under mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/auth/login", h.login)
	mux.HandleFunc("/api/v1/auth/setup-status", h.setupStatus)
	mux.HandleFunc("/api/v1/auth/setup", h.setupPassword)
	mux.HandleFunc("/api/v1/auth/session", h.authed(h.session))
	mux.HandleFunc("/api/v1/auth/stream-token", h.authed(h.streamToken))
	mux.HandleFunc("/api/v1/events", h.authed(h.listEvents))
	mux.HandleFunc("/api/v1/events/", h.authed(h.eventsByID))
	mux.HandleFunc("/api/v1/notifications", h.authed(h.listNotifications))
	mux.HandleFunc("/api/v1/notifications/", h.authed(h.notificationsByID))
	mux.HandleFunc("/api/v1/deliveries", h.authed(h.listDeliveries))
	mux.HandleFunc("/api/v1/deliveries/stats", h.authed(h.deliveryStats))
	mux.HandleFunc("/api/v1/overview", h.authed(h.overview))
	mux.HandleFunc("/api/v1/flow/stats", h.authed(h.flowStats))
	mux.HandleFunc("/api/v1/rules", h.authed(h.rules))
	mux.HandleFunc("/api/v1/rules/preview", h.authed(h.rulesPreview))
	mux.HandleFunc("/api/v1/rules/export", h.authed(h.rulesExport))
	mux.HandleFunc("/api/v1/rules/import", h.authed(h.rulesImport))
	mux.HandleFunc("/api/v1/import", h.authed(h.importAny))
	mux.HandleFunc("/api/v1/channels/import", h.authed(h.channelsImport))
	mux.HandleFunc("/api/v1/channels/export", h.authed(h.channelsExport))
	mux.HandleFunc("/api/v1/inhibitions", h.authed(h.inhibitions))
	mux.HandleFunc("/api/v1/inhibitions/", h.authed(h.inhibitions))
	mux.HandleFunc("/api/v1/mute-intervals", h.authed(h.muteIntervals))
	mux.HandleFunc("/api/v1/mute-intervals/", h.authed(h.muteIntervals))
	mux.HandleFunc("/api/v1/rules/", h.authed(h.rulesByID))
	mux.HandleFunc("/api/v1/channels/qr/start", h.authed(h.channelQRStart))
	mux.HandleFunc("/api/v1/channels/qr/", h.authed(h.channelQRByID))
	mux.HandleFunc("/api/v1/channels", h.authed(h.channels))
	mux.HandleFunc("/api/v1/channels/", h.authed(h.channelsByID))
	mux.HandleFunc("/api/v1/silences", h.authed(h.silences))
	mux.HandleFunc("/api/v1/silences/", h.authed(h.silencesByID))
	mux.HandleFunc("/api/v1/subscriptions", h.authed(h.subscriptions))
	mux.HandleFunc("/api/v1/subscriptions/", h.authed(h.subscriptionsByID))
	mux.HandleFunc("/api/v1/extensions", h.authed(h.extensions))
	mux.HandleFunc("/api/v1/settings/ai", h.authed(h.settingsAI))
	mux.HandleFunc("/api/v1/settings/telemetry", h.authed(h.settingsTelemetry))
	mux.HandleFunc("/api/v1/settings/ingest", h.authed(h.settingsIngest))
	mux.HandleFunc("/api/v1/settings/render", h.authed(h.settingsRender))
	mux.HandleFunc("/api/v1/settings/retention", h.authed(h.settingsRetention))
	mux.HandleFunc("/api/v1/settings/health-check", h.authed(h.settingsHealthCheck))
	mux.HandleFunc("/api/v1/settings/digest", h.authed(h.settingsDigest))
	mux.HandleFunc("/api/v1/settings/digest/test", h.authed(h.settingsDigestTest))
	mux.HandleFunc("/api/v1/auth/password", h.authed(h.changePassword))
	mux.HandleFunc("/api/v1/ai/status", h.authed(h.aiStatus))
	mux.HandleFunc("/api/v1/ai/query", h.authed(h.aiQuery))
	mux.HandleFunc("/api/v1/ai/correlate", h.authed(h.aiCorrelate))
	mux.HandleFunc("/api/v1/ingest-tokens", h.authed(h.ingestTokens))
	mux.HandleFunc("/api/v1/ingest-tokens/", h.authed(h.ingestTokens))
	mux.HandleFunc("/api/v1/mesh", h.authed(h.meshStatus))
	mux.HandleFunc("/api/v1/federation/sites", h.authed(h.federationSites))
	mux.HandleFunc("/api/v1/setup/status", h.authed(h.setupStatusAPI))
	mux.HandleFunc("/api/v1/setup/diagnose", h.authed(h.setupDiagnose))
	mux.HandleFunc("/api/ingest/federation/silence", h.federationSilencePush)
	mux.HandleFunc("/api/stream", h.stream)
	// Ecosystem identity endpoint (LAN discovery contract): unauthenticated and
	// minimal by design — it exists precisely so LAN scanners can classify
	// this host without credentials. Nil identity (tests, embeds that opted
	// out) leaves the route unmounted: 404, App falls back to fingerprints.
	if h.identity != nil && h.identity.ID != "" {
		mux.HandleFunc("/.well-known/mibee-service", h.wellKnownService)
	}
}

// wellKnownService serves GET /.well-known/mibee-service — the LAN ecosystem
// discovery identity ({"service":"bell",name,ver,id}). Deliberately public:
// a scanner that already has credentials would not need it.
func (h *Handler) wellKnownService(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	writeJSON(w, http.StatusOK, h.identity)
}

// ── helpers ────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// writeMatchErr answers 400 for a selector that fails rule.Match.Validate.
// Expression errors carry the parser's stable code and rune position so the
// editor can localize the message and point at the offending spot.
func writeMatchErr(w http.ResponseWriter, err error) {
	var xe *rule.ExprError
	if errors.As(err, &xe) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"code": "bad_expr", "message": xe.Error(),
			"expr_code": xe.Code, "pos": xe.Pos, "detail": xe.Detail,
		}})
		return
	}
	writeErr(w, http.StatusBadRequest, "bad_match", err.Error())
}

func (h *Handler) authed(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// #132 B extension seam: authenticated callers carry an auditable
		// Principal in context (single-admin full scope in v0.3; CLI/MCP may
		// supply an actor label). Authorization behaviour is unchanged.
		principal := auth.AdminPrincipal()
		if actor := strings.TrimSpace(r.Header.Get("X-Bell-Actor")); actor != "" {
			principal.Name = actor
		}
		if scope := strings.TrimSpace(r.Header.Get("X-Bell-Scope")); scope != "" {
			principal.Scope = scope
		}
		r = r.WithContext(auth.WithPrincipal(r.Context(), principal))
		// fnOS gateway path: identity headers are only trusted on the
		// Unix-socket listener (GatewayAuthMiddleware mount point), where
		// the gateway has already validated the fnOS desktop session. A
		// gateway admin passes without any Bell password configured — the
		// "manage from the NAS desktop, no second login" contract. A fnOS
		// non-admin user gets a clear 403 (Bell is a single-admin model).
		if id := gatewayIdentityFrom(r.Context()); id != nil {
			if !id.Admin {
				writeErr(w, http.StatusForbidden, "forbidden", "fnOS admin required")
				return
			}
			next(w, r)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || h.auth == nil || h.auth.VerifyToken(token) != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
			return
		}
		next(w, r)
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_body", err.Error())
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return false
	}
	return true
}

func pathID(suffix string) (int64, string) {
	trimmed := strings.Trim(strings.TrimPrefix(suffix, "/"), "/")
	if trimmed == "" {
		return 0, ""
	}
	parts := strings.SplitN(trimmed, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	rest := ""
	if len(parts) > 1 {
		rest = parts[1]
	}
	return id, rest
}

// ── auth ───────────────────────────────────────────────────────────────

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	key := clientKey(r)
	if h.loginLimiter.locked(key) {
		writeErr(w, http.StatusTooManyRequests, "locked", "too many failed attempts; try again later")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	hash := h.passwordHash()
	if hash == "" {
		writeErr(w, http.StatusForbidden, "setup_required", "no admin password configured; set one via POST /api/v1/auth/setup")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil {
		h.loginLimiter.recordFailure(key)
		writeErr(w, http.StatusUnauthorized, "bad_credentials", "wrong password")
		return
	}
	h.loginLimiter.recordSuccess(key)
	token, err1 := h.auth.IssueToken()
	stream, err2 := h.auth.IssueStreamToken()
	if err1 != nil || err2 != nil {
		writeErr(w, http.StatusInternalServerError, "issue", "token generation failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "stream_token": stream})
}

func (h *Handler) streamToken(w http.ResponseWriter, _ *http.Request) {
	stream, err := h.auth.IssueStreamToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "issue", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"stream_token": stream})
}

// setupStatus serves GET /api/v1/auth/setup-status — public: the login
// page needs it before it can authenticate at all. needs_setup=true
// means no admin password exists yet (fresh install), so the UI offers
// the first-run password form instead of a login wall.
func (h *Handler) setupStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"needs_setup": h.passwordHash() == ""})
}

// passwordHash atomically reads the current admin bcrypt hash.
func (h *Handler) passwordHash() string {
	h.pwMu.Lock()
	defer h.pwMu.Unlock()
	return h.password
}

// setupPassword serves POST /api/v1/auth/setup — first-run admin
// password creation. Only accepted while no password hash exists (a
// configured install must go through the authenticated password
// change); persists the bcrypt hash to config.yaml and arms auth
// without dropping the caller to a separate login round-trip — the
// response carries fresh tokens, mirroring login.
func (h *Handler) setupPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	h.pwMu.Lock()
	defer h.pwMu.Unlock()
	if h.password != "" {
		writeErr(w, http.StatusForbidden, "already_configured", "admin password already set; use login and POST /api/v1/auth/password to change it")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" || h.auth == nil {
		writeErr(w, http.StatusInternalServerError, "no_config", "config/auth source not wired")
		return
	}
	key := clientKey(r)
	if h.loginLimiter.locked(key) {
		writeErr(w, http.StatusTooManyRequests, "locked", "too many failed attempts; try again later")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "too_short", "password must be at least 8 characters")
		return
	}
	hash, err := config.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{
		"auth": config.Auth{PasswordHash: hash},
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.password = hash
	h.cfgMu.Lock()
	h.baseCfg.Auth.PasswordHash = hash
	h.cfgMu.Unlock()
	if h.auth != nil {
		h.auth.Reset(hash) // arm the signing key before issuing tokens
	}
	token, err1 := h.auth.IssueToken()
	stream, err2 := h.auth.IssueStreamToken()
	if err1 != nil || err2 != nil {
		writeErr(w, http.StatusInternalServerError, "issue", "token generation failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "stream_token": stream})
}

// ── read endpoints ─────────────────────────────────────────────────────

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	evs, err := h.db.ListEvents(r.Context(), store.EventFilter{
		Since:    parseMS(q.Get("since")),
		Until:    parseMS(q.Get("until")),
		Source:   q.Get("source"),
		Type:     q.Get("type"),
		Severity: q.Get("severity"),
		DedupKey: q.Get("dedup_key"),
		Limit:    limit,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}

func (h *Handler) listNotifications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	// per-person view (P2): ?subscription_id=N narrows to the notifications
	// that subscriber's ledger mentions, newest first
	if sid := q.Get("subscription_id"); sid != "" {
		id, err := strconv.ParseInt(sid, 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusBadRequest, "bad_subscription", "subscription_id must be a positive number")
			return
		}
		ids, err := h.db.NotificationsForSubscription(r.Context(), id, limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		ns := make([]store.Notification, 0, len(ids))
		for _, nid := range ids {
			n, err := h.db.GetNotification(r.Context(), nid)
			if err != nil {
				continue // pruned notification: its ledger row stays, the view skips it
			}
			ns = append(ns, *n)
		}
		writeJSON(w, http.StatusOK, map[string]any{"notifications": ns})
		return
	}
	sev := strings.TrimSpace(q.Get("severity"))
	if sev != "" && bellapi.SeverityRank(sev) == 0 {
		writeErr(w, http.StatusBadRequest, "bad_severity", "severity must be info|warning|error|critical")
		return
	}
	ns, err := h.db.ListNotifications(r.Context(), store.NotificationFilter{
		Since: parseMS(q.Get("since")), Limit: limit, Severity: sev,
		UnreadOnly: q.Get("unread") == "1" || q.Get("unread") == "true",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": ns})
}

func (h *Handler) listDeliveries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	id := r.URL.Query().Get("notification_id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing", "notification_id required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := h.db.ListDeliveries(r.Context(), id, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": rows})
}

// deliveryStats serves GET /api/v1/deliveries/stats?hours=N — per-channel
// sent/failed/skipped counters for the channel health towers (default
// window 24h, clamped to the 30d delivery retention).
func (h *Handler) deliveryStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	hours, err := strconv.Atoi(r.URL.Query().Get("hours"))
	if err != nil || hours <= 0 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	rows, err := h.db.ListDeliveryStats(r.Context(), since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": rows})
}

// ── rules CRUD ─────────────────────────────────────────────────────────

// decodeRuleWrite decodes a rule body and reports whether NotifyResolved was
// explicitly provided (pointer) so omission can default to true (ADR-017)
// while an explicit false is honored — v0.3 stopped force-overwriting it.
func decodeRuleWrite(w http.ResponseWriter, r *http.Request) (*rule.Rule, *bool, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_body", err.Error())
		return nil, nil, false
	}
	var rl rule.Rule
	if err := json.Unmarshal(body, &rl); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return nil, nil, false
	}
	var meta struct {
		Pascal *bool `json:"NotifyResolved"`
		Snake  *bool `json:"notify_resolved"`
	}
	_ = json.Unmarshal(body, &meta)
	ptr := meta.Pascal
	if ptr == nil {
		ptr = meta.Snake
	}
	return &rl, ptr, true
}

func (h *Handler) rules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rs, err := h.db.ListRules(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"rules": rs})
	case http.MethodPost:
		rlp, nr, ok := decodeRuleWrite(w, r)
		if !ok {
			return
		}
		rl := *rlp
		if rl.Name == "" || len(rl.Channels) == 0 {
			writeErr(w, http.StatusBadRequest, "missing", "name and channels required")
			return
		}
		if err := rl.Match.Validate(); err != nil {
			writeMatchErr(w, err)
			return
		}
		if !h.validateRuleChannelRefs(w, r.Context(), &rl) {
			return
		}
		rl.Enabled = true
		if nr != nil {
			rl.NotifyResolved = *nr
		} else {
			rl.NotifyResolved = true // ADR-017 default
		}
		if err := h.db.InsertRule(r.Context(), &rl); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		h.reload()
		h.configChanged("rules", "created", rl.ID, rl.Name)
		writeJSON(w, http.StatusCreated, rl)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
	}
}

func (h *Handler) rulesByID(w http.ResponseWriter, r *http.Request) {
	id, rest := pathID(r.URL.Path[len("/api/v1/rules/"):])
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		rlp, nr, ok := decodeRuleWrite(w, r)
		if !ok {
			return
		}
		rl := *rlp
		if err := rl.Match.Validate(); err != nil {
			writeMatchErr(w, err)
			return
		}
		if !h.validateRuleChannelRefs(w, r.Context(), &rl) {
			return
		}
		rl.ID = id
		if nr != nil {
			rl.NotifyResolved = *nr
		} else {
			rl.NotifyResolved = true
		}
		if err := h.db.UpdateRule(r.Context(), &rl); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("rules", "updated", rl.ID, rl.Name)
		writeJSON(w, http.StatusOK, rl)
	case http.MethodDelete:
		if err := h.db.DeleteRule(r.Context(), id); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("rules", "deleted", id, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		if rest == "" && r.Method == http.MethodGet {
			rs, _ := h.db.ListRules(r.Context())
			for i := range rs {
				if rs[i].ID == id {
					writeJSON(w, http.StatusOK, rs[i])
					return
				}
			}
			writeErr(w, http.StatusNotFound, "not_found", "no such rule")
			return
		}
		writeErr(w, http.StatusMethodNotAllowed, "method", "PUT/DELETE/GET only")
	}
}

// ── channels CRUD (+test) ──────────────────────────────────────────────

// maskSentinel is the placeholder maskConfig writes over credential values.
const maskSentinel = "***"

// mergeMaskedConfig restores stored values for incoming values equal to the
// mask sentinel, so an edit round-trip of an untouched secret is a no-op.
// Any other JSON shape or parse failure returns the incoming string as-is.
func mergeMaskedConfig(stored, incoming string) string {
	if stored == "" || incoming == "" {
		return incoming
	}
	var s, n map[string]string
	if json.Unmarshal([]byte(stored), &s) != nil || json.Unmarshal([]byte(incoming), &n) != nil {
		return incoming
	}
	changed := false
	for k, v := range n {
		if v == maskSentinel {
			if sv, ok := s[k]; ok && sv != "" {
				n[k] = sv
				changed = true
			}
		}
	}
	if !changed {
		return incoming
	}
	b, err := json.Marshal(n)
	if err != nil {
		return incoming
	}
	return string(b)
}

// maskConfig blanks credential-ish keys for API responses, sharing the
// encryption key list with internal/secret so nothing encrypted at rest can
// leak back in plaintext (user/devices/accounts_json included).
func maskConfig(cfgJSON string) string { return secret.MaskConfig(cfgJSON) }

// validateChannelMode normalizes and validates a channel write against the
// v0.3 mode contract (#111): broadcast channels require every recipient
// field of their type (creation-time validation; rules/digest/health-check
// only accept broadcast); template channels are subscription-only and may
// leave recipient fields empty (subscriber overrides supply them). An empty
// incoming mode keeps the stored mode on PUT (existingMode) and defaults to
// broadcast on create. Answers 400 itself on failure.
func (h *Handler) validateChannelMode(w http.ResponseWriter, c *store.Channel, existingMode string) bool {
	mode := strings.TrimSpace(c.Mode)
	if mode == "" {
		if existingMode != "" {
			mode = existingMode
		} else {
			mode = store.ChannelModeBroadcast
		}
	}
	if mode != store.ChannelModeBroadcast && mode != store.ChannelModeTemplate {
		writeErr(w, http.StatusBadRequest, "bad_mode", "mode must be broadcast or template")
		return false
	}
	var cfg map[string]string
	if strings.TrimSpace(c.ConfigJSON) != "" {
		if err := json.Unmarshal([]byte(c.ConfigJSON), &cfg); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_config", "ConfigJSON must be a JSON object: "+err.Error())
			return false
		}
	}
	keys := channel.RecipientKeys(c.Type)
	if mode == store.ChannelModeTemplate {
		if len(keys) == 0 {
			writeErr(w, http.StatusBadRequest, "no_recipient_fields",
				fmt.Sprintf("channel type %q has no per-person recipient field and cannot be a subscription template", c.Type))
			return false
		}
	} else {
		for _, k := range keys {
			if strings.TrimSpace(cfg[k]) == "" {
				writeErr(w, http.StatusBadRequest, "recipient_required",
					fmt.Sprintf("broadcast channel %q requires recipient field %q (or create it as mode=template for per-person subscriptions)", c.Type, k))
				return false
			}
		}
	}
	c.Mode = mode
	return true
}

// validateRuleChannelRefs rejects rules/escalations pointing at template
// channels (those are per-person subscription destinations only). Unknown
// names stay allowed (a rule may reference a not-yet-created channel).
func (h *Handler) validateRuleChannelRefs(w http.ResponseWriter, ctx context.Context, rl *rule.Rule) bool {
	chs, err := h.db.ListChannels(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return false
	}
	modes := make(map[string]string, len(chs))
	for _, c := range chs {
		modes[c.Name] = c.EffectiveMode()
	}
	check := func(name string) bool {
		if modes[name] == store.ChannelModeTemplate {
			writeErr(w, http.StatusBadRequest, "template_channel",
				fmt.Sprintf("channel %q is a subscription template and cannot be referenced by rules or escalate_to", name))
			return false
		}
		return true
	}
	for _, n := range rl.Channels {
		if !check(n) {
			return false
		}
	}
	for _, n := range rl.EscalateTo {
		if strings.HasPrefix(n, "@") {
			continue
		}
		if !check(n) {
			return false
		}
	}
	return true
}

func (h *Handler) channels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cs, err := h.db.ListChannels(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		for i := range cs {
			cs[i].ConfigJSON = maskConfig(cs[i].ConfigJSON)
		}
		writeJSON(w, http.StatusOK, map[string]any{"channels": cs})
	case http.MethodPost:
		var c store.Channel
		if !decodeBody(w, r, &c) {
			return
		}
		if c.Name == "" || c.Type == "" {
			writeErr(w, http.StatusBadRequest, "missing", "name and type required")
			return
		}
		c.Enabled = true
		if !h.validateChannelMode(w, &c, "") {
			return
		}
		if err := h.db.InsertChannel(r.Context(), &c); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		h.reload()
		h.configChanged("channels", "created", c.ID, c.Name)
		c.ConfigJSON = maskConfig(c.ConfigJSON)
		writeJSON(w, http.StatusCreated, c)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
	}
}

func (h *Handler) channelsByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(r.URL.Path[len("/api/v1/channels/"):], "/")
	parts := strings.SplitN(rest, "/", 2)
	nameOrID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	if action == "test" {
		h.channelTest(w, r, nameOrID)
		return
	}
	if action == "notify" {
		h.channelNotify(w, r, nameOrID)
		return
	}
	id, _ := strconv.ParseInt(nameOrID, 10, 64)
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var c store.Channel
		if !decodeBody(w, r, &c) {
			return
		}
		c.ID = id
		// keep-if-masked: reads mask credential-ish values with "***", so an
		// edit round-trip that did not touch the secret must not destroy the
		// stored config — substitute stored values back for masked ones.
		existingMode := ""
		if existing, err := h.db.GetChannel(r.Context(), id); err == nil {
			c.ConfigJSON = mergeMaskedConfig(existing.ConfigJSON, c.ConfigJSON)
			existingMode = existing.Mode
		}
		if !h.validateChannelMode(w, &c, existingMode) {
			return
		}
		if err := h.db.UpdateChannel(r.Context(), &c); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("channels", "updated", c.ID, c.Name)
		c.ConfigJSON = maskConfig(c.ConfigJSON)
		writeJSON(w, http.StatusOK, c)
	case http.MethodDelete:
		if err := h.db.DeleteChannel(r.Context(), id); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("channels", "deleted", id, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "PUT/DELETE only")
	}
}

// channelTest sends a test message through a stored channel, synchronously
// (bypasses the dispatcher so the caller sees the error).
func (h *Handler) channelTest(w http.ResponseWriter, r *http.Request, name string) {
	cs, err := h.db.ListChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	var row *store.Channel
	for i := range cs {
		if cs[i].Name == name {
			row = &cs[i]
			break
		}
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, "not_found", "no such channel")
		return
	}
	if row.EffectiveMode() == store.ChannelModeTemplate {
		writeErr(w, http.StatusBadRequest, "template_channel",
			"template channels are per-person subscription destinations only — test them via POST /api/v1/subscriptions/{id}/test")
		return
	}
	var cfg map[string]string
	_ = json.Unmarshal([]byte(row.ConfigJSON), &cfg)
	ch, err := channel.Build(row.Type, cfg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "build", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	now := time.Now().Format("2006-01-02 15:04:05 -07:00")
	msg := bellapi.RenderedMessage{
		Title: "🧪【信息】MiBeeBell 测试通知",
		Body: "这是一条来自蜂铃 MiBeeBell 的渠道连通性测试通知，用于确认本渠道可正常接收告警。\n\n" +
			"渠道：" + name + "（" + row.Type + "）\n发送时间：" + now + "\n— MiBeeBell · 渠道测试",
		Severity: bellapi.SeverityInfo, Lang: "zh-CN",
	}
	if err := ch.Send(ctx, msg); err != nil {
		writeErr(w, http.StatusBadGateway, "send", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "channel": name})
}

// parseDailyWindowAPI validates the "HH:MM-HH:MM" daily silence window
// (mirrors the pipeline gate's parser; kept local so the API layer does not
// reach into pipeline internals).
func parseDailyWindowAPI(s string) error {
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return fmt.Errorf("bad daily window %q", s)
	}
	parse := func(hm string) error {
		ps := strings.SplitN(strings.TrimSpace(hm), ":", 2)
		if len(ps) != 2 {
			return fmt.Errorf("bad time %q", hm)
		}
		h, err1 := strconv.Atoi(strings.TrimSpace(ps[0]))
		m, err2 := strconv.Atoi(strings.TrimSpace(ps[1]))
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return fmt.Errorf("bad time %q", hm)
		}
		return nil
	}
	if err := parse(parts[0]); err != nil {
		return err
	}
	if err := parse(parts[1]); err != nil {
		return err
	}
	return nil
}

// ── silences ───────────────────────────────────────────────────────────

func (h *Handler) silences(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ss, err := h.db.ListSilences(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"silences": ss})
	case http.MethodPost:
		var req struct {
			Match rule.Match `json:"match"`
			// Deprecated/removed: the old quick path accepted dedup_key and
			// silently created a GLOBAL silence. Kept only to reject it with
			// an explicit error (#121).
			DedupKey string `json:"dedup_key"`
			// Global=true creates an explicit catch-all silence window (empty
			// match); match and global are mutually exclusive.
			Global   bool   `json:"global"`
			Duration string `json:"duration"` // with global or as a convenience end = starts + duration
			StartsAt int64  `json:"starts_at"`
			EndsAt   int64  `json:"ends_at"`
			Cron     string `json:"cron"` // daily window "HH:MM-HH:MM", wraps midnight
			Comment  string `json:"comment"`
			// Federate pushes this window to the configured federation
			// sites (aggregator side, M1). Meaningful only when
			// federation.sites is configured; otherwise the flag is
			// stored but nothing is pushed.
			Federate bool `json:"federate"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.DedupKey != "" {
			writeErr(w, http.StatusBadRequest, "dedup_key_removed",
				"dedup_key is not a silence target: scope with match (see docs/api.md) or pass global:true for an explicit catch-all silence")
			return
		}
		if err := req.Match.Validate(); err != nil {
			writeMatchErr(w, err)
			return
		}
		now := time.Now()
		s := &store.Silence{Match: req.Match, StartsAt: now, Comment: req.Comment, CreatedBy: auth.FromContext(r.Context()).Name}
		if req.Global {
			s.Match = rule.Match{} // explicit catch-all
			if req.Comment == "" {
				s.Comment = "global silence"
			}
		}
		if req.StartsAt > 0 {
			s.StartsAt = time.UnixMilli(req.StartsAt)
		}
		switch {
		case req.Duration != "":
			d, err := time.ParseDuration(req.Duration)
			if err != nil || d <= 0 {
				writeErr(w, http.StatusBadRequest, "bad_duration", "duration must be a positive Go duration (e.g. 30m, 1h)")
				return
			}
			s.EndsAt = s.StartsAt.Add(d)
		case req.EndsAt > 0:
			s.EndsAt = time.UnixMilli(req.EndsAt)
		default:
			s.EndsAt = now.Add(time.Hour)
		}
		if req.Cron != "" {
			if err := h.validateCronExpr(r.Context(), req.Cron); err != nil {
				writeErr(w, http.StatusBadRequest, "bad_cron", err.Error())
				return
			}
			s.CronExpr = req.Cron
			// A daily window ignores the absolute bounds; keep the row honest
			// with a nominal day so list views still sort sensibly.
			s.StartsAt = now
			s.EndsAt = now.Add(24 * time.Hour)
		}
		if !s.EndsAt.After(s.StartsAt) {
			writeErr(w, http.StatusBadRequest, "bad_window", "ends must be after starts")
			return
		}
		s.Federated = req.Federate
		if err := h.db.InsertSilence(r.Context(), s); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		h.configChanged("silences", "upsert", s.ID, "")
		h.publish("silence", map[string]any{"action": "upsert", "silence": s})
		if h.onSilenceChange != nil {
			h.onSilenceChange("upsert", *s)
		}
		if s.Federated && h.onSilenceFederated != nil {
			h.onSilenceFederated("upsert", *s)
		}
		writeJSON(w, http.StatusCreated, s)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
	}
}

func (h *Handler) silencesByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method", "DELETE only")
		return
	}
	id, _ := strconv.ParseInt(strings.Trim(r.URL.Path[len("/api/v1/silences/"):], "/"), 10, 64)
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	// fetch before delete so mesh deletion can match by content
	deleted := h.findSilence(id)
	if err := h.db.DeleteSilence(r.Context(), id); err != nil {
		statusAndWrite(w, err)
		return
	}
	h.configChanged("silences", "delete", id, "")
	h.publish("silence", map[string]any{"action": "delete", "id": id})
	if h.onSilenceChange != nil && deleted != nil {
		h.onSilenceChange("delete", *deleted)
	}
	// a federated window's deletion propagates to the member sites
	if deleted != nil && deleted.Federated && h.onSilenceFederated != nil {
		h.onSilenceFederated("delete", *deleted)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) findSilence(id int64) *store.Silence {
	list, err := h.db.ListSilences(context.Background())
	if err != nil {
		return nil
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

// ── extensions (ADR-028 audit) ─────────────────────────────────────────

func (h *Handler) extensions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"channel_types": channel.Types(),
		"processors":    pipeline.Names(),
	})
}

// meshStatus reports the cluster view (nil when mesh is disabled).
func (h *Handler) meshStatus(w http.ResponseWriter, _ *http.Request) {
	if h.meshStatusFn == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, h.meshStatusFn())
}

// aiStatus serves GET /api/v1/ai/status — the ADR-032 "可发现" surface: one
// health row per mounted analyzer (state, failure streak, breaker) plus the
// tier-2 budget counters. Empty analyzers = AI not mounted.
func (h *Handler) aiStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	if h.aiStatusFn == nil {
		writeJSON(w, http.StatusOK, pipeline.AIStatusSnapshot{Analyzers: []pipeline.AnalyzerStatus{}})
		return
	}
	writeJSON(w, http.StatusOK, h.aiStatusFn())
}

// ── SSE stream ─────────────────────────────────────────────────────────

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" || h.auth == nil || h.auth.VerifyStreamToken(token) != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "valid stream_token required")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Cursor: standard Last-Event-ID header, or the query fallback the
	// frontend uses because rebuilding an EventSource never sends the header.
	// "latest" = live-only: skip the replay ring on first connect (#120).
	after := uint64(0)
	rawLast := r.Header.Get("Last-Event-ID")
	if rawLast == "" {
		rawLast = r.URL.Query().Get("last_event_id")
	}
	if rawLast == "latest" {
		after = h.hub.Seq()
	} else if v, err := strconv.ParseUint(rawLast, 10, 64); err == nil {
		after = v
	}
	// a comment first puts body bytes on the wire at once: a buffering
	// reverse proxy (the NAS desktop gateway holds the headers until the
	// first body byte) then opens the browser's EventSource immediately
	// instead of at the first heartbeat 15s later
	_, _ = io.WriteString(w, ": connected\n\n")
	for _, ev := range h.hub.Replay(after) {
		writeSSE(w, ev)
	}
	flusher.Flush()

	ch, cancel := h.hub.Subscribe()
	defer cancel()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			writeSSE(w, ev)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func writeSSE(w io.Writer, ev hubEvent) {
	_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Kind, ev.Data)
}

// ── misc ───────────────────────────────────────────────────────────────

func (h *Handler) reload() {
	if h.onReload != nil {
		h.onReload()
	}
}

// publish emits a hub event when the SSE hub is wired (tests may omit it).
func (h *Handler) publish(kind string, payload any) {
	if h.hub != nil {
		h.hub.Publish(kind, payload)
	}
}

// configChanged broadcasts a configuration mutation so live topology
// consumers refresh immediately instead of waiting for the 120s poll (#125/#130).
func (h *Handler) configChanged(section, action string, id int64, name string) {
	if h.onConfigChanged != nil {
		// Async: callers may still hold CfgMu.Lock() during the save, so a
		// synchronous RLock inside the hook would self-deadlock.
		hot := section
		if section == "settings" {
			hot = name
		}
		go h.onConfigChanged(section, hot)
	}
	h.publish("config", map[string]any{
		"section": section, "action": action, "id": id, "name": name, "at": time.Now().UnixMilli(),
	})
}

func statusAndWrite(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "not_found", "no such row")
		return
	}
	writeErr(w, http.StatusInternalServerError, "db", err.Error())
}

func parseMS(s string) int64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// notificationsByID serves the notification-center sub-resources
// (api.md §4): POST /api/v1/notifications/{id}/read.
func (h *Handler) notificationsByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/notifications/"), "/")
	if rest == "read-all" {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
			return
		}
		n, err := h.db.MarkAllNotificationsRead(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "read", "count": n})
		return
	}
	id, action, _ := strings.Cut(rest, "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "bad_id", "notification id required")
		return
	}
	if action == "trace" {
		h.notificationTrace(w, r, id)
		return
	}
	if action != "read" || r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST /{id}/read only")
		return
	}
	if err := h.db.MarkNotificationRead(r.Context(), id); err != nil {
		statusAndWrite(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "read", "id": id})
}

// eventsByID serves GET /api/v1/events/{id} (one event with type and tags)
// and POST /api/v1/events/{id}/feedback (api.md §2, notification reaction
// buttons). The event's latest notification receives the feedback
// (feedback.notification_id FK, ADR-020).
func (h *Handler) eventsByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/events/"), "/")
	id, action, _ := strings.Cut(rest, "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "bad_id", "event id required")
		return
	}
	if action == "" && r.Method == http.MethodGet {
		// single event (type + tags): notifications carry neither, so the
		// "rule from this" / "silence this kind" actions resolve them here
		ev, err := h.db.GetEvent(r.Context(), id)
		if err != nil {
			statusAndWrite(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ev)
		return
	}
	if action != "feedback" || r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET /{id} or POST /{id}/feedback only")
		return
	}
	var req struct {
		Action string `json:"action"`
		Actor  string `json:"actor"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	switch req.Action {
	case "confirm", "false_positive", "ack":
	default:
		writeErr(w, http.StatusBadRequest, "action", "action must be confirm|false_positive|ack")
		return
	}
	n, err := h.db.LatestNotificationForEvent(r.Context(), id)
	if err != nil {
		statusAndWrite(w, err)
		return
	}
	if err := h.db.InsertFeedback(r.Context(), n.ID, req.Action, req.Actor); err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded", "notification_id": n.ID})
}

// session reports how the caller is authenticated. The SPA probes it on
// startup when no stored token exists: a 200 via the fnOS gateway means the
// app was opened from the NAS desktop and needs no login screen.
func (h *Handler) session(w http.ResponseWriter, r *http.Request) {
	if id := gatewayIdentityFrom(r.Context()); id != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"via": "gateway", "username": id.Username, "admin": id.Admin,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"via": "jwt", "admin": true})
}

// validateCronExpr accepts either a daily HH:MM-HH:MM window or a named
// mute interval reference `@name` (#130).
func (h *Handler) validateCronExpr(ctx context.Context, cron string) error {
	if strings.HasPrefix(cron, "@") {
		name := strings.TrimPrefix(cron, "@")
		ivs, err := h.db.ListMuteIntervals(ctx)
		if err != nil {
			return err
		}
		for _, iv := range ivs {
			if iv.Name == name {
				return nil
			}
		}
		return fmt.Errorf("unknown mute interval %q", name)
	}
	return parseDailyWindowAPI(cron)
}
