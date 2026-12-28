// Package config loads, defaults and validates the MiBeeBell YAML config
// (docs/data-model.md §3). Zero-config start is supported: a missing file
// yields defaults; validation is fail-fast (NVR validate.go convention).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

// Config is the full bootstrap configuration.
type Config struct {
	Server     Server           `yaml:"server"`
	Auth       Auth             `yaml:"auth"`
	Storage    Storage          `yaml:"storage"`
	Ingest     Ingest           `yaml:"ingest"`
	Render     Render           `yaml:"render"`
	Mesh       Mesh             `yaml:"mesh"`
	Crypto     Crypto           `yaml:"crypto"`
	Otel       Otel             `yaml:"otel"`
	Federation Federation       `yaml:"federation"`
	Rules      []RuleSeed       `yaml:"rules"`
	AI         AI               `yaml:"ai"`
	Enrich     []EnrichEndpoint `yaml:"enrich"`
	Channels   []ChannelSeed    `yaml:"channels"`
	// HealthCheck is the periodic channel probe (P0-2). Disabled unless
	// Enabled+IntervalSeconds are set — probing sends a real message to
	// every enabled channel, so it is strictly opt-in with a sane floor.
	HealthCheck HealthCheck `yaml:"health_check"`
	// Digest is the scheduled daily summary (P0-3): yesterday's
	// notifications aggregated and delivered straight to the listed
	// channels at the configured local hour. Opt-in.
	Digest Digest `yaml:"digest"`
}

// Digest configures the daily summary.
type Digest struct {
	Enabled  bool     `yaml:"enabled"`
	Hour     int      `yaml:"hour"`      // 0..23 local (render.timezone)
	Channels []string `yaml:"channels"`  // delivery targets (channel names)
	MinCount int      `yaml:"min_count"` // skip when fewer notifications; default 1
}

// HealthCheck configures the scheduled channel health probe.
type HealthCheck struct {
	Enabled         bool `yaml:"enabled"`
	IntervalSeconds int  `yaml:"interval_seconds"` // floor 300s, cap 604800s
	TimeoutSeconds  int  `yaml:"timeout_seconds"`  // default 10
}

// ValidatedInterval returns the probe interval in seconds (0 = disabled):
// the 5-minute floor keeps a misconfigured loop from messaging real
// group chats every few seconds.
func (h HealthCheck) ValidatedInterval() int {
	if !h.Enabled || h.IntervalSeconds < 300 {
		return 0
	}
	if h.IntervalSeconds > 604800 {
		return 604800
	}
	return h.IntervalSeconds
}

// ValidatedTimeout returns the per-probe send timeout (default 10s).
func (h HealthCheck) ValidatedTimeout() int {
	if h.TimeoutSeconds <= 0 {
		return 10
	}
	if h.TimeoutSeconds > 60 {
		return 60
	}
	return h.TimeoutSeconds
}

// Server holds HTTP listener settings.
type Server struct {
	Listen string `yaml:"listen"`
	// UnixSocket starts a second HTTP listener on a Unix domain socket at
	// this path, alongside the TCP listener — the fnOS unified-gateway
	// integration (same pattern as MiBeeNvr): the NAS gateway validates the
	// fnOS desktop session and forwards requests here with trusted
	// X-Trim-* identity headers, so the embedded UI opened from the NAS
	// desktop needs no Bell login while direct TCP access still does.
	// Empty = no socket listener.
	UnixSocket string `yaml:"unix_socket"`
	BaseURL    string `yaml:"base_url"`
	// DeviceName is the human-readable instance name announced on the LAN
	// (mDNS instance + well-known identity). Empty = derive from hostname
	// at startup; deliberately NOT defaulted in ApplyDefaults so an
	// in-memory default never leaks into a persisted config write.
	DeviceName string    `yaml:"device_name,omitempty"`
	Discovery  Discovery `yaml:"discovery"`
}

// Discovery controls LAN ecosystem discovery (LAN discovery contract): the
// well-known identity endpoint is always on (stateless, minimal disclosure);
// mDNS multicast can be switched off for multicast-hostile networks.
type Discovery struct {
	MDNS MDNSConfig `yaml:"mdns"`
}

// MDNSConfig configures the _mibee-bell._tcp announcement.
type MDNSConfig struct {
	// Enabled nil = enabled (default). Pointer so an explicit `false`
	// survives the yaml round-trip.
	Enabled *bool `yaml:"enabled,omitempty"`
}

// MDNSEnabled resolves the switch: on unless explicitly disabled.
func (m MDNSConfig) MDNSEnabled() bool { return m.Enabled == nil || *m.Enabled }

// Auth holds admin credentials (bcrypt hash only; ADR-015 single admin).
type Auth struct {
	PasswordHash string `yaml:"password_hash"`
}

// Storage selects the persistence driver and retention windows.
type Storage struct {
	Driver    string    `yaml:"driver"`
	Path      string    `yaml:"path"`
	Retention Retention `yaml:"retention"`
}

// Retention holds per-table retention durations ("30d" style, "0" = forever).
// StaleSources is the owner-ruled dynamic cleanup (2026-12-28): entryless
// sources idle for this long are purged entirely (notifications + deliveries
// + escalations + events). The flow graph folds idle sources out of sight
// after 7 days; the janitor deletes the rows after 30.
type Retention struct {
	Events        string `yaml:"events"`
	Notifications string `yaml:"notifications"`
	Deliveries    string `yaml:"deliveries"`
	StaleSources  string `yaml:"stale_sources"`
}

// MQTTBroker is one MQTT ingest subscription.
type MQTTBroker struct {
	Broker      string `yaml:"broker"`
	TopicPrefix string `yaml:"topic_prefix"`
	Username    string `yaml:"username"`
	Password    string `yaml:"password"`
}

// WebhookToken binds an ingest token to its default event source.
type WebhookToken struct {
	Token         string `yaml:"token"`
	DefaultSource string `yaml:"default_source"`
	// Protocols lists the /hook protocol keys this seeded token accepts.
	// Omitted = webhook only (the MiBee internal envelope); never "all".
	Protocols []string `yaml:"protocols"`
}

// EmailIngest is one IMAP mailbox polled for alert emails (#72): mails from
// from_allowlist (designated senders) addressed to to_match (designated
// recipient addresses) become events; both empty = accept everything.
type EmailIngest struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"` // 0 = 993 (implicit TLS)
	Username string `yaml:"username"`
	Password string `yaml:"password"` // supports enc: (channel cipher)
	Mailbox  string `yaml:"mailbox"`  // default INBOX

	// TLSSkipVerify accepts self-signed server certificates (self-hosted
	// mailbox servers on a LAN). Off by default.
	TLSSkipVerify bool `yaml:"tls_skip_verify"`

	PollSeconds int `yaml:"poll_seconds"` // default 60, floor 30

	// 指定收发信人: from_allowlist matches the envelope sender, to_match
	// matches any envelope recipient (catch-all inbox case). Both are
	// case-insensitive exact address matches; empty = no restriction.
	FromAllowlist []string `yaml:"from_allowlist"`
	ToMatch       []string `yaml:"to_match"`

	MarkSeen *bool `yaml:"mark_seen"` // default true: \Seen handled mails
	// SeverityPrefix parses [CRIT]/【严重】-style subject prefixes into
	// severity (stripped from the title); off = always warning.
	SeverityPrefix bool   `yaml:"severity_prefix"`
	Source         string `yaml:"source"` // event source label; default "email"
}

// Ingest configures all event sources.
type Ingest struct {
	MQTT          []MQTTBroker   `yaml:"mqtt"`
	WebhookTokens []WebhookToken `yaml:"webhook_tokens"`
	Email         *EmailIngest   `yaml:"email"` // nil = email ingest off
}

// Render holds i18n rendering defaults.
type Render struct {
	DefaultLang string `yaml:"default_lang"`
	Timezone    string `yaml:"timezone"`
}

// AI is the analyzer mount configuration (ADR-028 axis three, research
// §6.5): the optional tier-1 local decision model, L2 OpenAI-compatible
// providers, plus the budget/cache knobs.
type AI struct {
	DailyBudget     int          `yaml:"daily_budget"`      // analyzer calls/day; 0 = AI off
	CacheTTLSeconds int          `yaml:"cache_ttl_seconds"` // cluster-key cache
	Decision        AIDecision   `yaml:"decision"`          // System One decision model (local, optional)
	Providers       []AIProvider `yaml:"providers"`
	// ADR-036 controlled pipeline gates (HIGH RISK — every switch defaults
	// to false): let the AI decide whether an event is suppressed /
	// aggregated / dispatched with priority. shadow=true records decisions
	// without executing them (observe first, then enable for real).
	Gates AIGates `yaml:"gates"`
	// Rewrite (ai-roadmap v0.2.x, annotate tier): a tier-2 LLM rewrites
	// the rendered title/body for concision. Off by default; the original
	// notification always stays persisted.
	Rewrite AIRewrite `yaml:"rewrite"`
	// ADR-032 per-analyzer failure breaker: N consecutive failures
	// (error/timeout/panic) fast-fail that analyzer for the cooldown
	// window, then one half-open probe. 0/0 = defaults (3 / 60s);
	// threshold -1 disables the breaker.
	BreakerFailureThreshold int `yaml:"breaker_failure_threshold"`
	BreakerCooldownSeconds  int `yaml:"breaker_cooldown_seconds"`
}

// AIRewriteStyle overrides the rewrite tone for one channel: match by exact
// channel name (takes precedence) or by channel type; the first matching
// entry wins and its instructions are APPENDED to the base instructions (the
// base hard rules — never invent facts, keep severity — always hold).
type AIRewriteStyle struct {
	Name         string `yaml:"name"`
	Type         string `yaml:"type"`
	Instructions string `yaml:"instructions"`
}

// AIRewrite configures the annotate-tier text rewrite (off by default).
type AIRewrite struct {
	Enabled      bool   `yaml:"enabled"`
	Instructions string `yaml:"instructions"` // style instructions; empty = built-in default
	// Styles (#68): per-channel tone overrides evaluated at delivery time —
	// terse for SMS-like channels, verbose for Feishu, etc.
	Styles []AIRewriteStyle `yaml:"styles"`
}

// AIGates is the ADR-036 controlled pipeline intervention. Every switch
// defaults to false; the settings UI marks this section high-risk. With
// shadow on, decisions are audited (ai_gate SSE + metrics) but never
// executed — the recommended way to evaluate before real intervention.
type AIGates struct {
	Enabled       bool    `yaml:"enabled"`        // master switch; false = gates inert
	Shadow        bool    `yaml:"shadow"`         // default true: audit only, do not execute
	Suppress      bool    `yaml:"suppress"`       // AI says false alarm → drop the notification
	Aggregate     bool    `yaml:"aggregate"`      // AI says same-cause → merge into one
	Dispatch      bool    `yaml:"dispatch"`       // AI triage → critical fast-lane vs queued
	MinConfidence float64 `yaml:"min_confidence"` // default 0.8 (higher than enrich 0.7)
}

// AIDecision mounts a tier-1 System One decision model (e.g. Laya via
// laya-serve) running OUTSIDE the Bell process on the LAN or the same host —
// the CGO-free iron rule keeps inference out of the binary. enabled +
// base_url mount the analyzer (checked before L2 providers: local answers
// are cheaper and the enrich gate uses first success). Chinese alerts
// should pin model: multilingual.
type AIDecision struct {
	Enabled bool `yaml:"enabled"`
	// Embedded selects the in-process distilled triage model (compiled into
	// the binary, default question only) instead of a remote laya-serve —
	// "no external service" mode. Custom question fields require remote.
	Embedded         bool              `yaml:"embedded"`
	Name             string            `yaml:"name"`              // registry suffix, default laya
	BaseURL          string            `yaml:"base_url"`          // laya-serve endpoint, e.g. http://127.0.0.1:8000
	Model            string            `yaml:"model"`             // optional checkpoint pin (multilingual)
	TimeoutSeconds   int               `yaml:"timeout_seconds"`   // default 2 (iron rule), max 30
	Instructions     string            `yaml:"instructions"`      // triage question; empty = built-in default
	Criteria         map[string]string `yaml:"criteria"`          // choice → criteria; empty = built-in default
	DowngradeChoices []string          `yaml:"downgrade_choices"` // hits may hint severity DOWNGRADE
	MinConfidence    float64           `yaml:"min_confidence"`    // default 0.7
}

// AIProvider is one OpenAI-compatible endpoint. api_key accepts an enc:
// ciphertext (decrypted with the channel crypto.key at startup).
type AIProvider struct {
	Name           string `yaml:"name"`
	BaseURL        string `yaml:"base_url"`
	APIKey         string `yaml:"api_key"`
	Model          string `yaml:"model"`
	TimeoutSeconds int    `yaml:"timeout_seconds"` // default 2 (research §6.1 iron rule), max 30
	Lang           string `yaml:"lang"`            // prompt language, default zh-CN
}

// Crypto holds the channel-credential master key (data-model.md §4).

// EnrichEndpoint is one external tagging service (ADR-028 runtime HTTP
// axis): POST the event, expect {"tags":{...},"summary":"..."} back.
type EnrichEndpoint struct {
	Name           string            `yaml:"name"`
	URL            string            `yaml:"url"`
	Headers        map[string]string `yaml:"headers"`
	TimeoutSeconds int               `yaml:"timeout_seconds"` // default 10, max 30
	Stage          string            `yaml:"stage"`           // pre_route|post_route|pre_dispatch (default)
	Disabled       bool              `yaml:"disabled"`
}

// Crypto holds the channel-credential master key (data-model.md §4).
type Crypto struct {
	Key string `yaml:"key"`
}

// Mesh is the HA configuration (ADR-029); v0.1 only accepts disabled state.
// ClusterID/ClusterName feed the discovery layer (LAN discovery contract): the
// App folds mesh members into one logical service by the cluster id.
// ClusterID empty = derived from the member set (self + peers, order- and
// node-stable); ClusterName empty = the App falls back to a member-count
// subtitle instead of a group title.
type Mesh struct {
	Enabled     bool     `yaml:"enabled"`
	NodeName    string   `yaml:"node_name"`
	BindPort    int      `yaml:"bind_port"`
	Peers       []string `yaml:"peers"`
	ClusterID   string   `yaml:"cluster_id"`
	ClusterName string   `yaml:"cluster_name"`
}

// Federation is cross-domain collaboration (P2 design §2). Event forwarding
// is the bell-forward channel (M0, no config here); this section holds the
// M1 control plane: inbound silence acceptance on the member station and
// the member-site registry for outbound pushes on the aggregator. Both are
// strictly opt-in — a cross-domain silence is a high-trust operation (the
// center's mistake would mute somebody else's alerts), so acceptance is
// off unless explicitly configured.
type Federation struct {
	// Origin is this station's federation name — what member stations'
	// accept allow-lists know it as. Empty = derive from the hostname at
	// startup (not persisted, like server.device_name).
	Origin string           `yaml:"origin"`
	Accept FederationAccept `yaml:"accept"`
	Sites  []FederationSite `yaml:"sites"`
}

// FederationAccept is the member-station side: which aggregator pushes this
// station is willing to honor. Enabled=false (the default) leaves the
// ingest endpoint answering 404 — the surface does not exist.
type FederationAccept struct {
	Enabled        bool     `yaml:"enabled"`
	Token          string   `yaml:"token"`           // shared secret the aggregator presents
	AllowedOrigins []string `yaml:"allowed_origins"` // site names allowed to push (empty = reject all)
	// MaxDurationHours caps how long an inbound silence may run (default
	// 24, 0 = default) — the blast-radius limiter for a compromised or
	// fat-fingered center.
	MaxDurationHours int `yaml:"max_duration_hours"`
	// AllowRecurring permits pushing daily cron silences (Cron "HH:MM-HH:MM").
	// Off by default: a recurring window has no end, so it would bypass
	// MaxDurationHours forever; opt in explicitly when the trust warrants it.
	AllowRecurring bool `yaml:"allow_recurring"`
}

// ValidatedMaxDurationHours applies the default and floor.
func (a FederationAccept) ValidatedMaxDurationHours() int {
	if a.MaxDurationHours <= 0 {
		return 24
	}
	return a.MaxDurationHours
}

// FederationSite is one member station the local Bell (as aggregator)
// pushes federated silences to.
type FederationSite struct {
	Name  string `yaml:"name"`
	URL   string `yaml:"url"` // base URL, e.g. https://bell-home.local:9080
	Token string `yaml:"token"`
	// AllowInsecure permits a plain-http URL. Cross-domain pushes default
	// to TLS-only; the escape hatch exists for pure-LAN labs.
	AllowInsecure bool `yaml:"allow_insecure"`
}

// Otel is the OpenTelemetry section (ADR-033): OTLP trace export + W3C
// propagation. Disabled by default; changes need a restart (infra-level
// setting, deliberately NOT hot-reloadable via the settings API).
type Otel struct {
	Enabled     bool              `yaml:"enabled"`
	Endpoint    string            `yaml:"endpoint"`     // host:port, e.g. otel-collector:4317
	Protocol    string            `yaml:"protocol"`     // grpc (default) | http
	Insecure    bool              `yaml:"insecure"`     // plain transport for LAN collectors
	Headers     map[string]string `yaml:"headers"`      // e.g. collector auth
	SampleRatio float64           `yaml:"sample_ratio"` // 0..1, default 1.0
	ServiceName string            `yaml:"service_name"` // default mibee-bell
}

// RuleSeed is one rules entry in config.yaml (first-boot seed only,
// ADR-014: after seeding the DB is the source of truth).
type RuleSeed struct {
	Name           string     `yaml:"name"`
	Match          rule.Match `yaml:"match"`
	Channels       []string   `yaml:"channels"`
	Cooldown       string     `yaml:"cooldown"`       // "5m"
	Dedup          string     `yaml:"dedup"`          // "60s"
	EscalateAfter  string     `yaml:"escalate_after"` // "15m", empty = none
	EscalateTo     []string   `yaml:"escalate_to"`
	PersistFilter  int        `yaml:"persist_filter"`  // 0 = default 3
	NotifyResolved *bool      `yaml:"notify_resolved"` // nil = true
	Priority       int        `yaml:"priority"`        // 0 = default 100
}

// ChannelSeed is one channels entry in config.yaml (first-boot seed only).
// Config values are plain in v0.1; encrypt-config lands with the vault work.
type ChannelSeed struct {
	Name   string            `yaml:"name"`
	Type   string            `yaml:"type"`
	Config map[string]string `yaml:"config"`
	Proxy  string            `yaml:"proxy"`
}

// Default returns the built-in defaults (zero-config start).
func Default() Config {
	return Config{
		Server:  Server{Listen: ":9080"},
		Storage: Storage{Driver: "sqlite", Path: "mibee-bell.db", Retention: Retention{Events: "30d", Notifications: "90d", Deliveries: "30d", StaleSources: "30d"}},
		Render:  Render{DefaultLang: "zh-CN", Timezone: "Asia/Shanghai"},
	}
}

// ApplyDefaults fills unset/empty fields with defaults (in place).
func (c *Config) ApplyDefaults() {
	if len(c.AI.Providers) > 0 {
		if c.AI.DailyBudget == 0 {
			c.AI.DailyBudget = 100
		}
		if c.AI.CacheTTLSeconds == 0 {
			c.AI.CacheTTLSeconds = 600
		}
	}
	d := Default()
	if c.Server.Listen == "" {
		c.Server.Listen = d.Server.Listen
	}
	// fnOS package pins the bind host via BELL_LISTEN_HOST (IPv4 by default).
	// Applying it at config load covers both newly generated bell.yaml and
	// upgraded configs that still contain ":9080".
	c.Server.Listen = ApplyListenHost(c.Server.Listen)
	if c.Storage.Driver == "" {
		c.Storage.Driver = d.Storage.Driver
	}
	if c.Storage.Path == "" {
		c.Storage.Path = d.Storage.Path
	}
	if c.Storage.Retention.Events == "" {
		c.Storage.Retention.Events = d.Storage.Retention.Events
	}
	if c.Storage.Retention.Notifications == "" {
		c.Storage.Retention.Notifications = d.Storage.Retention.Notifications
	}
	if c.Storage.Retention.Deliveries == "" {
		c.Storage.Retention.Deliveries = d.Storage.Retention.Deliveries
	}
	if c.Storage.Retention.StaleSources == "" {
		c.Storage.Retention.StaleSources = d.Storage.Retention.StaleSources
	}
	if c.Render.DefaultLang == "" {
		c.Render.DefaultLang = d.Render.DefaultLang
	}
	if c.Render.Timezone == "" {
		c.Render.Timezone = d.Render.Timezone
	}
	for i := range c.Ingest.MQTT {
		if c.Ingest.MQTT[i].TopicPrefix == "" {
			c.Ingest.MQTT[i].TopicPrefix = "mibee"
		}
	}
	if c.Otel.Enabled {
		if c.Otel.Protocol == "" {
			c.Otel.Protocol = "grpc"
		}
		if c.Otel.SampleRatio == 0 {
			c.Otel.SampleRatio = 1
		}
		if c.Otel.ServiceName == "" {
			c.Otel.ServiceName = "mibee-bell"
		}
	}
}

// Validate checks the config and returns the first violation (fail-fast).
func (c *Config) Validate() error {
	if c.Server.Listen == "" {
		return errors.New("server.listen is required")
	}
	switch strings.ToLower(c.Storage.Driver) {
	case "sqlite":
		if c.Storage.Path == "" {
			return errors.New("storage.path is required for sqlite driver")
		}
	case "postgres":
		return fmt.Errorf("storage driver %q not implemented yet (ADR-026: postgres arrives in a later release)", c.Storage.Driver)
	default:
		return fmt.Errorf("unknown storage driver %q (want sqlite)", c.Storage.Driver)
	}
	if k := c.Crypto.EffectiveKey(); k != "" {
		if _, err := secret.FromBase64(k); err != nil {
			return fmt.Errorf("crypto.key: %w", err)
		}
	}
	for what, d := range map[string]string{
		"storage.retention.events":        c.Storage.Retention.Events,
		"storage.retention.notifications": c.Storage.Retention.Notifications,
		"storage.retention.deliveries":    c.Storage.Retention.Deliveries,
		"storage.retention.stale_sources": c.Storage.Retention.StaleSources,
	} {
		if _, err := ParseRetention(d); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	for i, b := range c.Ingest.MQTT {
		if !strings.HasPrefix(b.Broker, "tcp://") && !strings.HasPrefix(b.Broker, "ssl://") {
			return fmt.Errorf("ingest.mqtt[%d].broker must start with tcp:// or ssl://, got %q", i, b.Broker)
		}
		if b.TopicPrefix == "" {
			return fmt.Errorf("ingest.mqtt[%d].topic_prefix is required", i)
		}
	}
	if err := c.validateFederation(); err != nil {
		return err
	}
	seenAI := make(map[string]bool)
	for i, p := range c.AI.Providers {
		if p.Name == "" {
			return fmt.Errorf("ai.providers[%d].name is required", i)
		}
		if seenAI[p.Name] {
			return fmt.Errorf("ai.providers[%d].name %q duplicates an earlier entry", i, p.Name)
		}
		seenAI[p.Name] = true
		if !strings.HasPrefix(p.BaseURL, "http://") && !strings.HasPrefix(p.BaseURL, "https://") {
			return fmt.Errorf("ai.providers[%d] %s: base_url must start with http:// or https://, got %q", i, p.Name, p.BaseURL)
		}
		if p.TimeoutSeconds < 0 || p.TimeoutSeconds > 30 {
			return fmt.Errorf("ai.providers[%d] %s: timeout_seconds must be 0 (default 2) .. 30", i, p.Name)
		}
	}
	if c.AI.DailyBudget < 0 || c.AI.DailyBudget > 100000 {
		return fmt.Errorf("ai.daily_budget must be 0 (off) .. 100000, got %d", c.AI.DailyBudget)
	}
	seenEnrich := make(map[string]bool)
	for i, e := range c.Enrich {
		if e.Name == "" {
			return fmt.Errorf("enrich[%d].name is required", i)
		}
		if seenEnrich[e.Name] {
			return fmt.Errorf("enrich[%d].name %q duplicates an earlier entry", i, e.Name)
		}
		seenEnrich[e.Name] = true
		if !strings.HasPrefix(e.URL, "http://") && !strings.HasPrefix(e.URL, "https://") {
			return fmt.Errorf("enrich[%d] %s: url must start with http:// or https://, got %q", i, e.Name, e.URL)
		}
		switch e.Stage {
		case "", "pre_route", "post_route", "pre_dispatch":
		default:
			return fmt.Errorf("enrich[%d] %s: stage must be pre_route|post_route|pre_dispatch, got %q", i, e.Name, e.Stage)
		}
		if e.TimeoutSeconds < 0 || e.TimeoutSeconds > 30 {
			return fmt.Errorf("enrich[%d] %s: timeout_seconds must be 0 (default 10) .. 30", i, e.Name)
		}
	}
	if err := c.AI.validateBreaker(); err != nil {
		return err
	}
	if err := c.Otel.validate(); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for i, t := range c.Ingest.WebhookTokens {
		if t.Token == "" {
			return fmt.Errorf("ingest.webhook_tokens[%d].token must not be empty", i)
		}
		if seen[t.Token] {
			return fmt.Errorf("ingest.webhook_tokens[%d].token duplicates an earlier token", i)
		}
		seen[t.Token] = true
	}
	switch c.Render.DefaultLang {
	case "zh-CN", "en-US":
	default:
		return fmt.Errorf("render.default_lang must be zh-CN or en-US, got %q", c.Render.DefaultLang)
	}
	if _, err := time.LoadLocation(c.Render.Timezone); err != nil {
		return fmt.Errorf("render.timezone invalid: %w", err)
	}
	if c.Mesh.Enabled {
		for i, p := range c.Mesh.Peers {
			if !strings.Contains(p, ":") {
				return fmt.Errorf("mesh.peers[%d] must be host:port, got %q", i, p)
			}
		}
	}
	for i, rs := range c.Rules {
		if rs.Name == "" {
			return fmt.Errorf("rules[%d].name is required", i)
		}
		if len(rs.Channels) == 0 {
			return fmt.Errorf("rules[%d] (%s): channels is required", i, rs.Name)
		}
		for what, d := range map[string]string{
			"cooldown": rs.Cooldown, "dedup": rs.Dedup, "escalate_after": rs.EscalateAfter,
		} {
			if d == "" {
				continue
			}
			if _, err := time.ParseDuration(d); err != nil {
				return fmt.Errorf("rules[%d] (%s): %s %q invalid: %w", i, rs.Name, what, d, err)
			}
		}
	}
	for i, cs := range c.Channels {
		if cs.Name == "" || cs.Type == "" {
			return fmt.Errorf("channels[%d].name and .type are required", i)
		}
	}
	return nil
}

// Load reads the YAML file at path, applies defaults and validates.
// A missing file means zero-config start: defaults only, no error.
func Load(path string) (Config, error) {
	c := Default()
	if path != "" {
		data, err := os.ReadFile(path) // #nosec G304 -- path comes from the operator's -config flag
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// zero-config start; fall through to defaults
			} else {
				return Config{}, fmt.Errorf("read config: %w", err)
			}
		} else {
			if err := yaml.Unmarshal(data, &c); err != nil {
				return Config{}, fmt.Errorf("parse config %s: %w", path, err)
			}
		}
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config: %w", err)
	}
	return c, nil
}

var retentionUnit = regexp.MustCompile(`^([0-9]+)([smhdw])$`)

// ParseRetention parses retention durations like "30d", "1w", "45m", "24h".
// A plain "0" (or "0<unit>") disables cleanup. It exists because
// time.ParseDuration rejects day/week units.
func ParseRetention(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "0" {
		return 0, nil
	}
	m := retentionUnit.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid retention %q (want e.g. 30d, 24h, 45m, 1w, 0)", s)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, fmt.Errorf("invalid retention %q: %w", s, err)
	}
	var unit time.Duration
	switch m[2] {
	case "s":
		unit = time.Second
	case "m":
		unit = time.Minute
	case "h":
		unit = time.Hour
	case "d":
		unit = 24 * time.Hour
	case "w":
		unit = 7 * 24 * time.Hour
	}
	return time.Duration(n) * unit, nil
}

// HashPassword returns a bcrypt hash for the admin password (hash-password
// subcommand and future vault share it).
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("bcrypt: %w", err)
	}
	return string(h), nil
}

// CheckPassword verifies a password against the stored hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// EffectiveKey resolves the channel-credential master key: the
// MIBEEBELL_KEY environment variable overrides crypto.key when set
// (data-model.md §4).
func (c Crypto) EffectiveKey() string {
	if env := os.Getenv("MIBEEBELL_KEY"); env != "" {
		return env
	}
	return c.Key
}

// validateFederation checks the M1 control-plane section (P2 design §2.2:
// cross-domain pushes are TLS by default; acceptance needs a token and an
// explicit origin allow-list).
func (c *Config) validateFederation() error {
	a := c.Federation.Accept
	if a.Enabled {
		if a.Token == "" {
			return errors.New("federation.accept.enabled requires federation.accept.token")
		}
		if len(a.AllowedOrigins) == 0 {
			return errors.New("federation.accept.enabled requires federation.accept.allowed_origins (the sites allowed to push)")
		}
	}
	seen := make(map[string]bool)
	for i, s := range c.Federation.Sites {
		if s.Name == "" {
			return fmt.Errorf("federation.sites[%d].name is required", i)
		}
		if seen[s.Name] {
			return fmt.Errorf("federation.sites[%d].name %q duplicates an earlier entry", i, s.Name)
		}
		seen[s.Name] = true
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("federation.sites[%d].url must be an absolute URL, got %q", i, s.URL)
		}
		if u.Scheme != "https" && !s.AllowInsecure {
			return fmt.Errorf("federation.sites[%d].url must be https (or set allow_insecure for a plain-LAN lab), got %q", i, s.URL)
		}
		if s.Token == "" {
			return fmt.Errorf("federation.sites[%d].token is required", i)
		}
	}
	return nil
}

// ValidateAIEnrich checks only the AI + Enrich sections (the settings API
// persists partial updates and must not require a fully-populated config).
func (c *Config) ValidateAIEnrich() error {
	probe := &Config{AI: c.AI, Enrich: c.Enrich}
	return probe.validateAIEnrich()
}

func (c *Config) validateAIEnrich() error {
	seenAI := make(map[string]bool)
	for i, p := range c.AI.Providers {
		if p.Name == "" {
			return fmt.Errorf("ai.providers[%d].name is required", i)
		}
		if seenAI[p.Name] {
			return fmt.Errorf("ai.providers[%d].name %q duplicates an earlier entry", i, p.Name)
		}
		seenAI[p.Name] = true
		if !strings.HasPrefix(p.BaseURL, "http://") && !strings.HasPrefix(p.BaseURL, "https://") {
			return fmt.Errorf("ai.providers[%d] %s: base_url must start with http:// or https://, got %q", i, p.Name, p.BaseURL)
		}
		if p.TimeoutSeconds < 0 || p.TimeoutSeconds > 30 {
			return fmt.Errorf("ai.providers[%d] %s: timeout_seconds must be 0 (default 2) .. 30", i, p.Name)
		}
	}
	if c.AI.DailyBudget < 0 || c.AI.DailyBudget > 100000 {
		return fmt.Errorf("ai.daily_budget must be 0 (off) .. 100000, got %d", c.AI.DailyBudget)
	}
	seenEnrich := make(map[string]bool)
	for i, e := range c.Enrich {
		if e.Name == "" {
			return fmt.Errorf("enrich[%d].name is required", i)
		}
		if seenEnrich[e.Name] {
			return fmt.Errorf("enrich[%d].name %q duplicates an earlier entry", i, e.Name)
		}
		seenEnrich[e.Name] = true
		if !strings.HasPrefix(e.URL, "http://") && !strings.HasPrefix(e.URL, "https://") {
			return fmt.Errorf("enrich[%d] %s: url must start with http:// or https://, got %q", i, e.Name, e.URL)
		}
		switch e.Stage {
		case "", "pre_route", "post_route", "pre_dispatch":
		default:
			return fmt.Errorf("enrich[%d] %s: stage must be pre_route|post_route|pre_dispatch, got %q", i, e.Name, e.Stage)
		}
		if e.TimeoutSeconds < 0 || e.TimeoutSeconds > 30 {
			return fmt.Errorf("enrich[%d] %s: timeout_seconds must be 0 .. 30, got %d", i, e.Name, e.TimeoutSeconds)
		}
	}
	if err := c.AI.validateBreaker(); err != nil {
		return err
	}
	if d := c.AI.Decision; d.Enabled {
		if d.Embedded {
			if d.Instructions != "" || len(d.Criteria) > 0 || len(d.DowngradeChoices) > 0 {
				return fmt.Errorf("ai.decision.embedded only answers the built-in triage question: clear instructions/criteria/downgrade_choices or use remote mode")
			}
		} else if d.BaseURL != "" && !strings.HasPrefix(d.BaseURL, "http://") && !strings.HasPrefix(d.BaseURL, "https://") {
			return fmt.Errorf("ai.decision.base_url must start with http:// or https://, got %q", d.BaseURL)
		}
	}
	return nil
}

// validateBreaker checks the ADR-032 breaker knobs (-1 disables threshold).
func (a AI) validateBreaker() error {
	if a.BreakerFailureThreshold < -1 || a.BreakerFailureThreshold > 10 {
		return fmt.Errorf("ai.breaker_failure_threshold must be -1 (off) .. 10, got %d", a.BreakerFailureThreshold)
	}
	if a.BreakerCooldownSeconds < 0 || a.BreakerCooldownSeconds > 3600 {
		return fmt.Errorf("ai.breaker_cooldown_seconds must be 0 (default 60) .. 3600, got %d", a.BreakerCooldownSeconds)
	}
	return nil
}

// ValidateOtelSection checks one otel section in isolation (settings API).
func ValidateOtelSection(o Otel) error { return o.validate() }

// ValidateRenderSection checks one render section (settings API).
func ValidateRenderSection(r Render) error {
	switch r.DefaultLang {
	case "", "zh-CN", "en-US":
	default:
		return fmt.Errorf("render.default_lang must be zh-CN or en-US, got %q", r.DefaultLang)
	}
	tz := r.Timezone
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return fmt.Errorf("render.timezone invalid: %w", err)
	}
	return nil
}

// ValidateRetentionSection checks the three retention windows (settings
// API); empty strings mean "keep the boot default".
func ValidateRetentionSection(rt Retention) error {
	fill := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	for what, d := range map[string]string{
		"storage.retention.events":        fill(rt.Events, "30d"),
		"storage.retention.notifications": fill(rt.Notifications, "90d"),
		"storage.retention.deliveries":    fill(rt.Deliveries, "30d"),
		"storage.retention.stale_sources": fill(rt.StaleSources, "30d"),
	} {
		if _, err := ParseRetention(d); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	return nil
}

// validate checks the otel section (only meaningful when enabled).
func (o Otel) validate() error {
	if !o.Enabled {
		return nil
	}
	if o.Endpoint == "" {
		return errors.New("otel.enabled=true requires otel.endpoint (host:port, e.g. otel-collector:4317)")
	}
	if !strings.Contains(o.Endpoint, ":") {
		return fmt.Errorf("otel.endpoint must be host:port, got %q", o.Endpoint)
	}
	switch strings.ToLower(o.Protocol) {
	case "", "grpc", "http":
	default:
		return fmt.Errorf("otel.protocol must be grpc or http, got %q", o.Protocol)
	}
	if o.SampleRatio < 0 || o.SampleRatio > 1 {
		return fmt.Errorf("otel.sample_ratio must be within 0..1, got %v", o.SampleRatio)
	}
	return nil
}

// WriteSections persists selected top-level sections into the yaml at path
// via node-level replacement — comments and unrelated sections survive.
// Sections are marshalled from Go values (e.g. config.AI / []EnrichEndpoint).
// When path does not exist the sections become the whole document.
func WriteSections(path string, sections map[string]any) error {
	var doc yaml.Node
	raw, err := os.ReadFile(path) // #nosec G304 -- path is the admin-owned config file the server booted from
	switch {
	case err == nil:
		if uerr := yaml.Unmarshal(raw, &doc); uerr != nil {
			return fmt.Errorf("parse existing config: %w", uerr)
		}
		if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("existing config is not a yaml mapping")
		}
	case errors.Is(err, os.ErrNotExist):
		doc.Kind = yaml.DocumentNode
		doc.Content = append(doc.Content, &yaml.Node{Kind: yaml.MappingNode})
	default:
		return err
	}
	root := doc.Content[0]

	for key, val := range sections {
		var node yaml.Node
		if merr := node.Encode(val); merr != nil {
			return fmt.Errorf("encode section %s: %w", key, merr)
		}
		replaced := false
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == key {
				root.Content[i+1] = &node
				replaced = true
				break
			}
		}
		if !replaced {
			kn := &yaml.Node{Kind: yaml.ScalarNode, Value: key, HeadComment: " managed by settings API "}
			root.Content = append(root.Content, kn, &node)
		}
	}

	out, merr := yaml.Marshal(&doc)
	if merr != nil {
		return merr
	}
	mode := os.FileMode(0o600)
	if st, serr := os.Stat(path); serr == nil {
		mode = st.Mode().Perm()
	}
	tmp := path + ".tmp"
	if werr := os.WriteFile(tmp, out, mode); werr != nil {
		return werr
	}
	return os.Rename(tmp, path)
}
