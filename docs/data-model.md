# 数据模型与配置模型（v0.1 设计稿）

**中文** | [English](en/data-model.md)

> SQLite（modernc.org/sqlite，纯 Go）· WAL 模式 · 内嵌迁移（embed `migrations/sqlite/*.sql`，生态同款）· 单写连接。

## 1a. 方言可移植性约束（ADR-026：预留 PostgreSQL 迁移）

下述 DDL 与所有仓储 SQL 遵守：

1. **只用 ANSI SQL**：时间戳一律 unix 毫秒整数（SQLite INTEGER ↔ psql BIGINT）；JSON 一律 TEXT 应用侧 (un)marshal（psql 迁移时可平滑换 JSONB，查询不用 SQLite JSON 函数）；布尔用 INTEGER 0/1；主键文本 id 用应用侧生成的 uuid v7（免争议），自增整数主键 SQLite 用 `INTEGER PRIMARY KEY`、postgres 迁移目录对应 `BIGINT GENERATED ALWAYS AS IDENTITY`。
2. **占位符统一 `?`**：仓储写 `?`，store 层 rebind 按方言转 `$1..$n`（sqlite 恒等）。
3. **INSERT 一律 `RETURNING id`**（两驱动都支持），不用 last_insert_rowid()。
4. **SQLite 专属只进连接器**：`PRAGMA journal_mode=WAL`、`busy_timeout`、`foreign_keys` 只出现在 `store/sqlite/` 打开函数。
5. **迁移双目录同 PR**：`migrations/sqlite/NNN_x.sql` 与 `migrations/postgres/NNN_x.sql` 必须同时提交（pg 目录 v0.1 先落 001 同构版，此后同步）。
6. `storage.driver` 配置位预留：`postgres` 在 v0.1 明确 fail-fast 报 "not implemented"（驱动与连接器 v0.x 后续版本补齐，接口层已就绪）。

## 1. 表结构（v0.1 迁移 001）

> 实现 DDL 的唯一权威源：`internal/store/migrations/sqlite/001_init.sql`（go:embed 就近内嵌；postgres 同构版同目录）。与本文差异：自增主键不带 `AUTOINCREMENT`（SQLite 方言，移植性让路，见 §1a）；`events` 含 `node` 列（mesh 预留，ADR-029）。

```sql
-- 规范化事件（管道的输入与历史）
CREATE TABLE events (
    id           TEXT PRIMARY KEY,            -- uuid v7（时间有序，索引友好）
    source       TEXT NOT NULL,               -- mibee-nvr / mibee-steward / prometheus / custom-*
    source_ref   TEXT NOT NULL DEFAULT '',    -- 摄像头ID/设备UUID（冷却维度）
    type         TEXT NOT NULL,               -- health.lost / motion.person / device_lost ...
    severity     TEXT NOT NULL,               -- info | warning | error | critical
    title        TEXT NOT NULL,
    body         TEXT NOT NULL DEFAULT '',
    tags_json    TEXT NOT NULL DEFAULT '{}',
    dedup_key    TEXT NOT NULL,               -- 索引：resolved 配对 + dedup 窗口
    dedup_count  INTEGER NOT NULL DEFAULT 1,  -- 去抖窗口内合并的次数
    snapshot_url TEXT NOT NULL DEFAULT '',
    node         TEXT NOT NULL DEFAULT '',    -- 处理节点（mesh 预留，ADR-029）
    fired_at     INTEGER NOT NULL,            -- unix ms
    resolved_at  INTEGER,                     -- 非空 = 恢复事件
    raw_json     TEXT NOT NULL DEFAULT '',    -- 原始 payload（审计/重放）
    created_at   INTEGER NOT NULL
);
CREATE INDEX idx_events_dedup  ON events(dedup_key, created_at);
CREATE INDEX idx_events_query  ON events(created_at DESC, severity);
CREATE INDEX idx_events_source ON events(source, type);

-- 路由规则（UI 可编辑，见 decisions.md OPEN-1）
CREATE TABLE rules (
    id                        INTEGER PRIMARY KEY AUTOINCREMENT,
    name                      TEXT NOT NULL UNIQUE,
    match_json                TEXT NOT NULL,   -- {"source":"mibee-nvr","type":"health.lost","tags":{"zone":"front-door"},"severity_gte":"warning","expr":"zone = lab"}；带 expr 的行附加保留标签 __bell_expr__（旧版本失败即关的兼容守卫，当前版本读写时自动摘除）
    channels                  TEXT NOT NULL,   -- JSON 数组：渠道名
    cooldown_seconds          INTEGER NOT NULL DEFAULT 300,
    dedup_seconds             INTEGER NOT NULL DEFAULT 60,
    escalate_after_seconds    INTEGER,         -- NULL = 不升级
    escalate_to               TEXT,            -- JSON 数组
    persist_filter            INTEGER NOT NULL DEFAULT 3,  -- L0 持续N点
    enabled                   INTEGER NOT NULL DEFAULT 1,
    priority                  INTEGER NOT NULL DEFAULT 100, -- 多条命中取 priority 最小者；同值取 id 小者
    last_triggered_at         INTEGER,         -- 冷却状态（重启保持）
    created_at                INTEGER NOT NULL,
    updated_at                INTEGER NOT NULL
);

-- 渠道配置（凭证加密落库）
CREATE TABLE channels (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT NOT NULL UNIQUE,        -- wecom-ops / tg-family ...
    type          TEXT NOT NULL,               -- wecom_robot / dingtalk_robot / ...
    config_json   TEXT NOT NULL,               -- 敏感字段 enc: 前缀（AES-GCM）
    proxy         TEXT NOT NULL DEFAULT '',    -- 渠道级出站代理
    enabled       INTEGER NOT NULL DEFAULT 1,
    health_status TEXT NOT NULL DEFAULT 'ok',  -- ok | degraded | disabled
    last_probe_at INTEGER,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

-- 静默窗口
CREATE TABLE silences (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    match_json  TEXT NOT NULL,
    starts_at   INTEGER NOT NULL,
    ends_at     INTEGER NOT NULL,
    cron_expr   TEXT NOT NULL DEFAULT '',      -- 非空 = 周期窗口（每日 HH:MM-HH:MM）
    created_by  TEXT NOT NULL DEFAULT 'admin',
    comment     TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

-- 面向人的通知（一条/一簇事件 → 一条通知）
CREATE TABLE notifications (
    id         TEXT PRIMARY KEY,               -- uuid v7
    event_id   TEXT NOT NULL REFERENCES events(id),
    rule_id    INTEGER,
    severity   TEXT NOT NULL,                  -- 可能已升级
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,                  -- 渲染终稿（含 ×N）
    lang       TEXT NOT NULL DEFAULT 'zh-CN',
    escalated  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_notifications_time ON notifications(created_at DESC);
-- 迁移 002 追加：snapshot_url / source / source_ref / read_at（Scout 通知中心）
-- 迁移 003 追加：ai_status（ADR-032 降级标注，空=健康）/ trace_id（ADR-033 管道 trace，索引 idx_notifications_trace）
-- 迁移 008 追加：resolved INTEGER NOT NULL DEFAULT 0（1 = 恢复通知：渠道按恢复渲染/事故类关单，UI/日报不计入告警；迁移时按配对事件 resolved_at 回填历史）
-- 迁移 004 新表 ingest_tokens（ADR-034：webhook 摄取令牌 DB 化，web 增删热生效；yaml 仅首启种子）：
--   id / name / token UNIQUE / default_source / created_at / updated_at

-- 投递审计（每次尝试一行）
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

-- 升级计时（持久化的管道状态之一，重启恢复；另一张见下方 cooldown_deferrals）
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

-- 冷却延期（迁移 007，重启恢复）：冷却窗口内"恢复后又复发"的告警（用户最后看到的是已恢复）
-- 不丢弃，按去重键暂存到窗口结束时补发；同键 resolved 到达即删除（取消）。
-- 同键再次复发只替换 event_id（投递最新内容），due_at 不后延。
CREATE TABLE cooldown_deferrals (
    dedup_key  TEXT PRIMARY KEY,
    event_id   TEXT NOT NULL,                 -- 待补发的事件（events.id）
    rule_id    INTEGER NOT NULL,              -- 暂存时命中的规则（补发时按当前规则重新选路）
    due_at     INTEGER NOT NULL,              -- 冷却窗口结束时刻（unix ms）
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_cooldown_deferrals_due ON cooldown_deferrals(due_at);
CREATE INDEX idx_notifications_event ON notifications(event_id);  -- "用户最后看到什么"按去重键回查

-- 反馈（v0.2 Scout 按钮 / UI 确认；v0.1 建表预留）
CREATE TABLE feedback (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id TEXT NOT NULL REFERENCES notifications(id),
    action          TEXT NOT NULL,             -- confirm | false_positive | ack
    actor           TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
```

保留策略（`storage.retention` 可配，"30d" 风格、"0"=永久；默认值即下列）：`events` 默认 30d、`notifications` 90d、`deliveries` 30d、`feedback` 永久；每日一次清理任务。

## 2. Event 结构（Go）

```go
type Event struct {
    ID          string            // uuid v7
    Source      string            // mibee-nvr | mibee-steward | prometheus | custom-<token-name>
    SourceRef   string            // 摄像头ID / 设备UUID / 场景ID —— 冷却窗口维度
    Type        string            // health.lost | motion.person | device_lost ...
    Severity    string            // info | warning | error | critical
    Title, Body string
    Tags        map[string]string // camera_name, zone, network, depends_on ...
    DedupKey    string            // 默认 source+"/"+type+"/"+source_ref；Alertmanager 取 groupKey
    SnapshotURL string
    Node        string            // 处理节点名（mesh 预留；单机 = hostname）
    FiredAt     time.Time
    ResolvedAt  *time.Time        // 非空 = 恢复事件
}
```

## 3. 配置模型（config.yaml）

> **Web 管理优先（ADR-035）**：`ai`（含熔断钮）、`enrich`、`otel`、`ingest` 的五个兼容开关、`render`、`storage.retention`、摄取令牌与管理密码均可在设置页/API 管理（落盘回此文件，标注 restart_required 的节重启生效）；yaml 手改仍有效（ingest 令牌以 DB 为准，yaml 仅首启种子）。留 yaml 的：`server`、`auth`（首启）、`crypto`、`mesh`、`storage.driver/path`、`ingest.mqtt`。



```yaml
server:
  listen: ":9080"
  base_url: ""            # 快照链接/深链拼接用；空 = 请求 Host 推断

auth:
  password_hash: ""       # bcrypt；mibee-bell hash-password 生成；为空时管理 API/UI 停用（日志警告），配置后启用

storage:
  driver: sqlite            # v0.1 唯一实现；postgres 预留（ADR-026）
  path: ./mibee-bell.db     # sqlite 专用（文件路径）
  retention:
    events: 30d
    notifications: 90d
    deliveries: 30d

ingest:
  mqtt:                   # 列表：可订阅多个 broker
    - broker: "tcp://192.168.1.10:1883"
      topic_prefix: "mibee"
      username: ""
      password: "enc:..."
  webhook_tokens:         # 仅首启种子 ingest_tokens 表；此后 Web/API 管理（ADR-034）
    - token: "steward-xxxxxx"
      default_source: mibee-steward
  alertmanager: true      # POST /api/ingest/alertmanager
  bark_compat: true       # POST /:key/:title/:body → 路由到 bark 类渠道或默认渠道组

render:
  default_lang: zh-CN     # 渠道未指定时的回落语言
  timezone: Asia/Shanghai

otel:                    # OpenTelemetry traces（ADR-033，详见 docs/observability.md）；默认关闭，重启生效
  enabled: false
  endpoint: "otel-collector:4317"   # host:port
  protocol: grpc         # grpc | http
  insecure: true         # LAN 明文；公网端点置 false 走 TLS + headers
  headers: {}
  sample_ratio: 1.0      # 0..1
  service_name: mibee-bell

ai:                       # AI 增强（L0 之外全部可选；详见 docs/decision-model.md）
  daily_budget: 100       # 只计 tier-2 云分析调用/UTC 日；tier-1 本地模型免费不计；0 = 云分析关
  cache_ttl_seconds: 600  # 聚类键缓存 TTL（秒）
  breaker_failure_threshold: 3   # ADR-032：连续失败 N 次熔断该 analyzer；-1 关闭
  breaker_cooldown_seconds: 60   # 熔断冷却（半开试探间隔）
  decision:               # L1 System One 分诊，二选一形态
    enabled: true
    embedded: true        # 形态 A：内嵌蒸馏学生（编译进二进制，零外接，仅默认问题）
    # base_url: http://<lan-box>:8000  # 形态 B：远端 laya-serve（自定义问题用这档）
    # model: multilingual
    # timeout_seconds: 5
    min_confidence: 0.7   # 置信达标才允许降级建议（只降不升，ADR-009）
  providers: []           # L2 openai_compat（GLM/DeepSeek/Ollama…）：name/base_url/api_key/model
enrich: []                # 通用 HTTP enrich 端点（name/url/headers/stage/timeout_seconds）

# 首启 seed（DB 为空时导入一次；之后以 DB 为准 —— 见 OPEN-1）
rules: [ ... ]
channels:
  wecom-ops: { type: wecom_robot, key: "enc:..." }
  tg:        { type: telegram, token: "enc:...", chat_id: "123", proxy: "socks5://127.0.0.1:1080" }
```

配置加载顺序：内置默认值 → config.yaml → DB 运行态（rules/channels）覆盖合并；启动时全量校验（时长格式/渠道 type 存在性/规则引用的渠道存在），错误即拒启（fail-fast，NVR `validate.go` 同款）。

## 4. 凭证加密

- `mibee-bell encrypt-config` 子命令交互式生成：主密钥写入 `config.yaml` 的 `crypto.key`（或环境变量 `MIBEEBELL_KEY` 覆盖），渠道凭证以 `enc:<base64(nonce+ciphertext)>` 形式存 config.yaml 或 DB。
- 算法 AES-256-GCM；API/日志输出渠道配置时凭证字段一律显示 `***`（写时加密、读时脱敏，Steward vault 同款语义）。
