# Data Model and Configuration Model (v0.3 current state; historical design notes included)

[中文](../data-model.md) | **English**

> SQLite (modernc.org/sqlite, pure Go) · WAL mode · embedded migrations (embed `migrations/sqlite/*.sql`, same as the ecosystem) · single write connection.

## 1a. Dialect portability constraints (ADR-026: PostgreSQL migration reserved)

The DDL below and all repository SQL obey:

1. **ANSI SQL only**: timestamps are always unix-millisecond integers (SQLite INTEGER ↔ psql BIGINT); JSON is always TEXT, (un)marshaled on the application side (a psql migration can swap in JSONB smoothly; queries must not use SQLite JSON functions); booleans are INTEGER 0/1; text primary-key ids are application-generated uuid v7 (avoids disputes); auto-increment integer primary keys use `INTEGER PRIMARY KEY` in SQLite and `BIGINT GENERATED ALWAYS AS IDENTITY` in the postgres migration directory.
2. **Uniform `?` placeholders**: repositories write `?`; the store layer rebinds to `$1..$n` per dialect (identity for sqlite).
3. **INSERT always uses `RETURNING id`** (both drivers support it); last_insert_rowid() is not used.
4. **SQLite specifics live only in the connector**: `PRAGMA journal_mode=WAL`, `busy_timeout`, `foreign_keys` appear only in the `store/sqlite/` open function.
5. **Twin migration directories in the same PR**: `migrations/sqlite/NNN_x.sql` and `migrations/postgres/NNN_x.sql` must be committed together (the pg directory lands an isomorphic 001 first in v0.1, then stays in sync).
6. The `storage.driver` config slot is reserved: `postgres` in v0.1 explicitly fails fast with "not implemented" (driver and connector arrive in later v0.x releases; the interface layer is already in place).

## 1. Table schema (v0.1 migration 001)

> The single authoritative source for the implemented DDL: `internal/store/migrations/sqlite/001_init.sql` (embedded in place via go:embed; the isomorphic postgres version sits alongside). Differences from this document: auto-increment primary keys carry no `AUTOINCREMENT` (SQLite-dialect sugar dropped for portability, see §1a); `events` includes a `node` column (reserved for mesh, ADR-029).

```sql
-- Normalized events (the pipeline's input and history)
CREATE TABLE events (
    id           TEXT PRIMARY KEY,            -- uuid v7 (time-ordered, index-friendly)
    source       TEXT NOT NULL,               -- mibee-nvr / mibee-steward / prometheus / custom-*
    source_ref   TEXT NOT NULL DEFAULT '',    -- camera ID / device UUID (a cooldown dimension)
    type         TEXT NOT NULL,               -- health.lost / motion.person / device_lost ...
    severity     TEXT NOT NULL,               -- info | warning | error | critical
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    tags_json    TEXT NOT NULL DEFAULT '{}',
    dedup_key    TEXT NOT NULL,               -- index: resolved pairing + dedup window
    dedup_count  INTEGER NOT NULL DEFAULT 1,  -- occurrences merged inside the dedup window
    snapshot_url TEXT NOT NULL DEFAULT '',
    node         TEXT NOT NULL DEFAULT '',    -- processing node (reserved for mesh, ADR-029)
    fired_at     INTEGER NOT NULL,            -- unix ms
    resolved_at  INTEGER,                     -- non-NULL = recovery event
    raw_json     TEXT NOT NULL DEFAULT '',    -- raw payload (audit/replay)
    created_at   INTEGER NOT NULL
);
CREATE INDEX idx_events_dedup  ON events(dedup_key, created_at);
CREATE INDEX idx_events_query  ON events(created_at DESC, severity);
CREATE INDEX idx_events_source ON events(source, type);

-- Routing rules (UI-editable, see decisions.md OPEN-1)
CREATE TABLE rules (
    id                        INTEGER PRIMARY KEY AUTOINCREMENT,
    name                      TEXT NOT NULL UNIQUE,
    match_json                TEXT NOT NULL,   -- {"source":"mibee-nvr","type":"health.lost","tags":{"zone":"front-door"},"severity_gte":"warning","expr":"zone = lab"}; rows with expr carry an extra reserved tag __bell_expr__ (a compatibility guard so old versions fail closed; the current version strips it automatically on read/write)
    channels                  TEXT NOT NULL,   -- JSON array: channel names
    cooldown_seconds          INTEGER NOT NULL DEFAULT 300,
    dedup_seconds             INTEGER NOT NULL DEFAULT 60,
    escalate_after_seconds    INTEGER,         -- NULL = no escalation
    escalate_to               TEXT,            -- JSON array
    persist_filter            INTEGER NOT NULL DEFAULT 3,  -- L0 sustained-N
    enabled                   INTEGER NOT NULL DEFAULT 1,
    priority                  INTEGER NOT NULL DEFAULT 100, -- with multiple hits the smallest priority wins; ties go to the smallest id
    last_triggered_at         INTEGER,         -- cooldown state (survives restarts)
    created_at                INTEGER NOT NULL,
    updated_at                INTEGER NOT NULL
);

-- Channel configuration (credentials encrypted at rest)
CREATE TABLE channels (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL UNIQUE,        -- wecom-ops / tg-family ...
    type          TEXT NOT NULL,               -- wecom_robot / dingtalk_robot / ...
    config_json   TEXT NOT NULL,               -- sensitive fields carry the enc: prefix (AES-GCM)
    proxy         TEXT NOT NULL DEFAULT '',    -- per-channel outbound proxy
    enabled       INTEGER NOT NULL DEFAULT 1,
    health_status TEXT NOT NULL DEFAULT 'ok',  -- ok | degraded | disabled
    last_probe_at INTEGER,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

-- Silence windows
CREATE TABLE silences (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    match_json  TEXT NOT NULL,
    starts_at   INTEGER NOT NULL,
    ends_at     INTEGER NOT NULL,
    cron_expr   TEXT NOT NULL DEFAULT '',      -- non-empty = recurring window (daily HH:MM-HH:MM)
    created_by  TEXT NOT NULL DEFAULT 'admin',
    comment     TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

-- Human-facing notifications (one event / one cluster of events → one notification)
CREATE TABLE notifications (
    id         TEXT PRIMARY KEY,               -- uuid v7
    event_id   TEXT NOT NULL REFERENCES events(id),
    rule_id    INTEGER,
    severity   TEXT NOT NULL,                  -- may already be escalated
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,                  -- final rendered text (including ×N)
    lang       TEXT NOT NULL DEFAULT 'zh-CN',
    escalated  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_notifications_time ON notifications(created_at DESC);
-- Added by migration 002: snapshot_url / source / source_ref / read_at (notification center)
-- Added by migration 003: ai_status (ADR-032 degradation annotation, empty = healthy) / trace_id (ADR-033 pipeline trace, index idx_notifications_trace)
-- Added by migration 008: resolved INTEGER NOT NULL DEFAULT 0 (1 = recovery notification: channels render it as a recovery / incident-style channels close the incident, UI/digest do not count it as an alert; history backfilled from the paired event's resolved_at at migration time)
-- Migration 004 new table ingest_tokens (ADR-034: webhook ingest tokens move into the DB, web add/remove takes effect live; yaml is first-boot seed only):
--   id / name / token UNIQUE / default_source / created_at / updated_at

-- Delivery audit (one row per attempt)
CREATE TABLE deliveries (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    channel_name    TEXT NOT NULL,
    status          TEXT NOT NULL,             -- pending | sent | failed | skipped(rate|budget|silenced)
    attempt         INTEGER NOT NULL DEFAULT 0,
    next_retry_at   INTEGER,
    response_code   INTEGER,
    error           TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_deliveries_notif ON deliveries(notification_id);
CREATE INDEX idx_deliveries_status ON deliveries(status, updated_at);

-- Escalation timers (one of the persisted pipeline states, restored on restart; the other is cooldown_deferrals below)
CREATE TABLE escalations (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    dedup_key       TEXT NOT NULL,
    due_at          INTEGER NOT NULL,
    fired           INTEGER NOT NULL DEFAULT 0,
    cancelled       INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL
);
CREATE INDEX idx_escalations_due ON escalations(fired, cancelled, due_at);

-- Cooldown deferrals (migration 007, restored on restart): alerts that recur after resolving inside a cooldown window (the user last saw them resolved)
-- are not dropped but parked per dedup key until the window ends and then re-sent; a resolved arriving under the same key deletes the row (cancels it).
-- Another recurrence under the same key only replaces event_id (delivers the latest content); due_at is not pushed back.
CREATE TABLE cooldown_deferrals (
    dedup_key  TEXT PRIMARY KEY,
    event_id   TEXT NOT NULL,                 -- the event waiting to be re-sent (events.id)
    rule_id    INTEGER NOT NULL,              -- the rule that matched when parked (re-routed by current rules at re-send time)
    due_at     INTEGER NOT NULL,              -- when the cooldown window ends (unix ms)
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_cooldown_deferrals_due ON cooldown_deferrals(due_at);
CREATE INDEX idx_notifications_event ON notifications(event_id);  -- look up "what the user last saw" by dedup key

-- Feedback (v0.2 per-person views / UI confirmation; table created in v0.1 as a reserved placeholder)
CREATE TABLE feedback (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    action          TEXT NOT NULL,             -- confirm | false_positive | ack
    actor           TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
```

Retention policy (configurable via `storage.retention`, "30d" style, "0" = forever; the defaults are the ones listed): `events` defaults to 30d, `notifications` 90d, `deliveries` 30d, `feedback` forever; a once-daily cleanup job.

## 2. Event structure (Go)

```go
type Event struct {
    ID          string            // uuid v7
    Source      string            // mibee-nvr | mibee-steward | prometheus | custom-<token-name>
    SourceRef   string            // camera ID / device UUID / scene ID — the cooldown-window dimension
    Type        string            // health.lost | motion.person | device_lost ...
    Severity    string            // info | warning | error | critical
    Title, Body string
    Tags        map[string]string // camera_name, zone, network, depends_on ...
    DedupKey    string            // defaults to source+"/"+type+"/"+source_ref; Alertmanager takes groupKey
    SnapshotURL string
    Node        string            // processing node name (reserved for mesh; single node = hostname)
    FiredAt     time.Time
    ResolvedAt  *time.Time        // non-nil = recovery event
}
```

## 3. Configuration model (config.yaml)

> **Web-managed first (ADR-035)**: `ai` (including the breaker knobs), `enrich`, `otel`, the five compat switches under `ingest`, `render`, `storage.retention`, ingest tokens and the admin password are all managed on the Settings page / API (persisted back into this file; sections marked restart_required take effect after a restart); hand-editing the yaml still works (ingest tokens are DB-authoritative — the yaml seeds them on first boot only). Kept in yaml: `server`, `auth` (first boot), `crypto`, `mesh`, `storage.driver/path`, `ingest.mqtt`.



```yaml
server:
  listen: ":9080"
  base_url: ""            # used to build snapshot links / deep links; empty = inferred from the request Host

auth:
  password_hash: ""       # bcrypt; generated by mibee-bell hash-password; while empty the admin API/UI is disabled (with a log warning), enabled once set

storage:
  driver: sqlite            # the only v0.1 implementation; postgres reserved (ADR-026)
  path: ./mibee-bell.db     # sqlite only (file path)
  retention:
    events: 30d
    notifications: 90d
    deliveries: 30d

ingest:
  mqtt:                   # list: subscribe to multiple brokers
    - broker: "tcp://192.0.2.10:1883"
      topic_prefix: "mibee"
      username: ""
      password: "enc:..."
  webhook_tokens:         # seeds the ingest_tokens table on first boot only; managed via Web/API afterwards (ADR-034)
    - token: "steward-xxxxxx"
      default_source: mibee-steward
  # (the alertmanager / bark_compat global-endpoint switches were removed with the
  #  #91/#93 ingest rework: all HTTP ingest goes through the token-gated /hook/{token};
  #  legacy yaml keys are silently ignored)

render:
  default_lang: zh-CN     # fallback language when the channel specifies none
  timezone: Asia/Shanghai

otel:                    # OpenTelemetry traces (ADR-033, see docs/observability.md); off by default, takes effect on restart
  enabled: false
  endpoint: "otel-collector:4317"   # host:port
  protocol: grpc         # grpc | http
  insecure: true         # plaintext for the LAN; set false for public endpoints to use TLS + headers
  headers: {}
  sample_ratio: 1.0      # 0..1
  service_name: mibee-bell

ai:                       # AI enhancement (everything beyond L0 optional; see docs/decision-model.md)
  daily_budget: 100       # counts only tier-2 cloud analysis calls per UTC day; the tier-1 local model is free and untolled; 0 = cloud analysis off
  cache_ttl_seconds: 600  # cluster-key cache TTL (seconds)
  breaker_failure_threshold: 3   # ADR-032: trip this analyzer's breaker after N consecutive failures; -1 disables
  breaker_cooldown_seconds: 60   # breaker cooldown (half-open probe interval)
  decision:               # L1 System One triage, one of two shapes
    enabled: true
    embedded: true        # shape A: embedded distilled student model (compiled into the binary, zero external services, default questions only)
    # base_url: http://<lan-box>:8000  # shape B: remote laya-serve (use this tier for custom questions)
    # model: multilingual
    # timeout_seconds: 5
    min_confidence: 0.7   # downgrade suggestions only at or above this confidence (downgrade-only, ADR-009)
  providers: []           # L2 openai_compat (GLM/DeepSeek/Ollama…): name/base_url/api_key/model
enrich: []                # generic HTTP enrich endpoints (name/url/headers/stage/timeout_seconds)

# First-boot seed (imported once while the DB is empty; the DB is authoritative afterwards — see OPEN-1)
rules: [ ... ]
channels:
  wecom-ops: { type: wecom_robot, key: "enc:..." }
  tg:        { type: telegram, token: "enc:...", chat_id: "123", proxy: "socks5://127.0.0.1:1080" }
```

Config load order: built-in defaults → config.yaml → DB runtime state (rules/channels) merged on top; full validation at startup (duration formats / channel type existence / existence of the channels referenced by rules), and any error refuses to start (fail-fast, same as the NVR's `validate.go`).

## 4. Credential encryption

- The `mibee-bell encrypt-config` subcommand generates it interactively: the master key is written to `crypto.key` in `config.yaml` (or overridden by the `MIBEEBELL_KEY` environment variable), and channel credentials are stored in config.yaml or the DB as `enc:<base64(nonce+ciphertext)>`.
- Algorithm AES-256-GCM; whenever channel configuration is emitted through the API or logs, credential fields always show `***` (encrypt on write, mask on read — same semantics as the Steward vault).
