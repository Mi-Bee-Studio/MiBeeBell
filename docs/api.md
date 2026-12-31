# HTTP / SSE API 契约（v0.1）

**中文** | [English](en/api.md)

> 约定：除摄取端点与管理登录外，全部 `/api/v1/*` 需 `Authorization: Bearer <JWT>`。
> 错误响应统一 `{"error":{"code":"...","message":"..."}}`；时间戳 unix ms；分页 `?limit=`（`before=` 游标未实现，列表按时间倒序取最近 N 条）。

## 1. 摄取端点（免 JWT，走 token）

| 方法 | 路径 | 说明 |
|---|---|---|
| ~~POST /api/ingest/webhook/{token}~~（v0.3 已删，改指 `/hook/{token}`） | — | MiBee 内部信封字段（`dedup_key` 覆盖默认去重键、`snapshot_url` 直传）语义不变，见 [ingest-guide.md](ingest-guide.md) |
| GET/POST/PUT | `/hook/{token}`<br>`/hook/{token}/{title}/{body}` | **通用智能摄取入口**：一个 URL 接收全部协议——按载荷特征自动识别并分发到对应解码器（级联：Bell 信封 → PagerDuty `routing_key` → 飞书 `msg_type` → 企微/钉钉 `msgtype` → `alerts[]`(Grafana 超集字段归 Grafana，否则 Alertmanager) → Bark `device_key`/路径式 → ntfy `topic`/Gotify `message`），**响应按识别出的协议回写对应信封**（飞书 `{code,msg}`、企微/钉钉 `{errcode,errmsg}`、PD `{"status":"success","dedup_key"}`、Bark `{code:200}`、其余 202 `{"event_id"}`）。**按令牌启用协议集门禁**（迁移 014，见 §2.3）：未启用的协议按该协议自己的信封报错（`protocol_disabled`）。企微/钉钉极简 text 同形载荷：按令牌启用集消歧（只启用其一归其一；双启用默认企微，事件打 `compat.ambiguous` 标签）；`at`/`link`/`actionCard`/`feedCard` 判钉钉，`news`/`template_card` 判企微。Bark 路径式（GET/POST `/hook/{token}/{标题}/{内容}`，query 参数 sound/group/level 等照旧）兼容存量 Bark 脚本——把原 `api.day.app` 换成 `http://<bell>/hook` 即可；ntfy 头模式（纯文本 body + `X-Title`/`X-Priority`/`X-Tags`/`X-Topic` 头）同样受理。旧五个免鉴权全局端点（`/api/ingest/{alertmanager,pagerduty,simple,grafana}`、根路径 Bark）与三个固定机器人路由（`/api/ingest/{feishu,wecom,dingtalk}-bot/{token}`，#86）**均已删除**，一律改指向本入口（v0.3 breaking）；钉钉加签发送方把机器人 webhook 换成 `/hook/{令牌}?`（**末尾保留 `?`**，发送方追加的 `&timestamp=…&sign=…` 才会落进 query 被校验） |
| POST | `/api/ingest/heartbeat/{token}` | **源心跳（dead man's switch，迁移 005）**：空 body，令牌鉴权同 webhook。令牌设 `heartbeat_timeout_s > 0` 后，源须在该窗口内定期心跳；超时由 watchdog 生成一条 `heartbeat.timeout`（error 级、`source`=令牌绑定源、dedup key `<source>/heartbeat.timeout`）走正常管道，恢复心跳自动配对 resolved。**首次心跳前不告警**（无基线）。响应 `{"status":"ok","source":"...","timeout_s":300,"recovered":false}`；未知令牌 404、超频 429 |
| GET | `/healthz` | 存活 + 版本 |

> `server.base_url` 当前为保留键（未参与快照/深链拼接），配置无副作用。

响应语义：摄取成功 = 事件已入总线（`202 {"event_id":"..."}`），**不代表已通知**（通知结果看 notifications/deliveries）——摄取与分发异步，接口永不因渠道故障而 5xx。

## 2. 管理端点

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/auth/login` | `{"password":"..."}` → `{"token":JWT,"stream_token":"..."}`（生态同款单管理员 admin） |
| GET | `/api/v1/events` | `?since=&until=&source=&type=&severity=&dedup_key=&limit=` |
| GET | `/api/v1/events/{id}` | 单事件（含 type/tags——通知对象不带这两个字段，「以此建规则 / 静默此类」由它取真实事件类型） |
| GET | `/api/v1/notifications` | `?since=&severity=&unread=1&limit=`（`severity` 非法返回 400）；含聚合送达状态摘要；`?subscription_id=N` 按人过滤（该订阅者台账提及的通知，送达/沉淀/丢弃都算，新→旧） |
| GET | `/api/v1/deliveries?notification_id=` | 投递审计明细 |
| GET | `/api/v1/deliveries/stats?hours=N` | 渠道维度投递计数 `{"stats":[{"Channel","Sent","Failed","Skipped"}]}`（默认 24h，上限 30d；投递审计汇总） |
| GET | `/api/v1/overview?day_start_ms=N` | 全表权威计数（今日/未读/今日严重/活跃静默含 cron 周期窗/入口令牌与来源/规则/渠道）；`day_start_ms` 为客户端本地零点毫秒，非法或负数返回 400，缺省 0 关闭「今日」边界 |
| GET | `/api/v1/flow/stats` | 全量保留通知的来源/规则/边流量聚合 `{"sources":{},"rules":{},"edges":[{"source","rule_id","count"}],"pruned_sources":N}`；数据流图节点计数数据源。默认按 **7 天活跃窗**折叠无流量来源（计入 `pruned_sources`，图不再展示）；`?window_days=0` 关闭折叠 |
| GET/POST/PUT/DELETE | `/api/v1/rules[/{id}]` | 规则 CRUD（match 含可选 `expr` 条件表达式，语法见 [pipeline.md](pipeline.md) §1.1；保存时校验，非法 → 400） |
| POST | `/api/v1/rules/preview` | 规则命中预览（干跑，见 §2.8） |
| GET/POST/PUT/DELETE | `/api/v1/channels[/{id}]` | 渠道 CRUD；返回时凭证脱敏 `***`。`Mode` = `broadcast`（默认；收件人必填，可被规则/升级/日报/巡检引用）或 `template`（仅按人订阅模板，收件人可空、禁止被规则/升级/日报/巡检引用）；`/channels/{name}/test` 对 template 返回 400 `template_channel` |
| POST | `/api/v1/channels/{name}/test` | 发测试通知（标题 `🧪【信息】MiBeeBell 测试通知`，正文含渠道名/类型与当前时间） |
| POST | `/api/v1/channels/qr/start` | 启动渠道扫码接入会话：`{"type":"clawbot|qqbot","channel_id"?:N,"name"?:string}`（新建需 `name`，更新需 `channel_id` 且渠道类型一致）→ `{session_id,type,status,message?,qr_image?,qr_text?,expires_at?,channel_id?,channel_name?}`；`qr_image` 为 PNG data URL，响应永不返回凭据 |
| GET | `/api/v1/channels/qr/{session_id}` | 扫码会话快照（结构同上）；`status` ∈ `wait\|scaned\|need_verifycode\|confirmed\|expired\|blocked\|error\|cancelled`，`confirmed` 只带 `channel_id`/`channel_name` |
| POST | `/api/v1/channels/qr/{session_id}/verify` | 提交手机显示的验证码 `{"code":"..."}` → `{"status":"ok"}`（仅 `need_verifycode` 状态；否则 400；空码 400） |
| DELETE | `/api/v1/channels/qr/{session_id}` | 取消扫码会话（幂等）→ `{"status":"cancelled"}`；`confirmed` 的会话不再变化 |

扫码接入（`clawbot` / `qqbot`）：`start` 后服务端在后台驱动官方扫码协议（微信 iLink 或 QQ 开放平台绑定任务），前端轮询快照并在 `need_verifycode` 时调用 `verify`；`confirmed` 时凭据自动落库（新建渠道默认启用、`broadcast` 模式；指定 `channel_id` 时保留其余配置字段并合并新凭据）并触发分发器重载。
| GET/POST/DELETE | `/api/v1/silences[/{id}]` | 静默窗口；POST 用 `match` 限定作用域（`duration` 可同时给定时长），或 `{"global":true,"duration":"1h"}` **显式全局静默**（空 match；`dedup_key` 参数已删除，传了会 400 `dedup_key_removed`）；`{"cron":"23:00-06:00"}` 每日时间窗（跨午夜）；联邦聚合站可加 `"federate":true` 同步下发成员站 |
| GET/POST/PUT/DELETE | `/api/v1/subscriptions[/{id}]` | 按人订阅 CRUD（P2 订阅层，见 §2.9）：通知在规则渠道之外按人扇出，每条记录 = 人 × 选择器 × 渠道收件覆盖 × 免打扰 |
| POST | `/api/v1/events/{id}/feedback` | `{"action":"confirm|false_positive|ack"}`（已实现 M8：event→最新通知解析，actor 可选） |
| POST | `/api/v1/subscriptions/{id}/test` | 向该订阅者的专属收件地址发测试通知（同步，绕过免打扰） |
| GET/PUT | `/api/v1/settings/ai` | AI 设置读写（见 §2.1）；落盘回 bell.yaml 的 `ai:`/`enrich:` 段，重启生效 |
| GET | `/api/v1/auth/session` | 会话探测：`{"via":"jwt"}` 或经网关 `{"via":"gateway","username":...,"admin":...}` |
| GET | `/api/v1/auth/stream-token` | 刷新 SSE 短票 |
| GET | `/api/v1/mesh` | Mesh 集群视图（未启用时 `{"enabled":false}`） |
| GET | `/api/v1/federation/sites` | 联邦成员站总览：站点注册表 + 最近静默下发结果 + 按 `bell-<site>` source 的上报活性（联邦 M1） |
| POST | `/api/ingest/federation/silence` | **成员站接受面**（令牌鉴权，`federation.accept` 未开启时 404）：聚合站下发的静默 upsert/delete。接受策略=开关+令牌+origin 白名单+时长上限（默认 24h；cron 周期窗口默认拒绝，需 `federation.accept.allow_recurring: true` 显式授权）、`starts_at: 0` 缺省按当前时间；下发行以 `CreatedBy=federation/<origin>` 落库，delete 按 ID 或内容都只允许撤回**本 origin** 下发的行（跨 origin 403）（联邦 M1） |
| GET | `/metrics` | Prometheus（免 JWT，内网监听面） |

### 2.1 AI 设置（GET/PUT `/api/v1/settings/ai`）

请求/响应同形（snake_case；字段与 `config.ai` 一致）：

```json
{
  "ai": {
    "daily_budget": 100,
    "cache_ttl_seconds": 600,
    "breaker_failure_threshold": 3,
    "breaker_cooldown_seconds": 60,
    "decision": {
      "enabled": true, "embedded": true,
      "name": "", "base_url": "", "model": "",
      "timeout_seconds": 0, "instructions": "", "criteria": {},
      "downgrade_choices": [], "min_confidence": 0.7
    },
    "rewrite": { "enabled": false, "instructions": "", "styles": [] },
    "providers": [ { "name": "...", "base_url": "...", "api_key": "***", "model": "...", "lang": "", "timeout_seconds": 0 } ]
  },
  "enrich": [ { "name": "...", "url": "...", "headers": {"Authorization": "***"}, "timeout_seconds": 10, "stage": "pre_dispatch" } ]
}
```

- `decision.embedded: true` = 内嵌 System One 学生模型（编译进二进制，仅默认分诊问题——`instructions`/`criteria`/`downgrade_choices` 必须为空，否则 400）；false/缺省走 `base_url` 远端形态。详见 [决策模型文档](decision-model.md)。
- 凭证字段（`providers[].api_key`、`enrich[].headers`）读侧恒回 `***`；PUT 回传 `***` = 保留原值（keep-if-masked，与渠道凭证同语义）。
- 校验失败 400 `{"error":{"code":"invalid"}}`；落盘成功 200 回读侧形状。
- v0.3 起 `ai.gates`（ADR-036）已移除：未知字段被忽略，`GET` 不再返回 `gates` 节。

### 2.2 AI 运行状态（GET `/api/v1/ai/status`）

ADR-032 的"可发现"面：每个已挂载 analyzer 的实时健康 + tier-2 预算计数（AI 未挂载时 `analyzers` 为空数组）。

```json
{
  "degraded": false, "breaker_open": false,
  "daily_budget": 100, "tier2_used_today": 12,
  "analyzers": [
    { "name": "decision/embedded", "tier": 1, "state": "ok",
      "consecutive_errors": 0, "breaker_opens": 0 },
    { "name": "openai_compat/openrouter", "tier": 2, "state": "breaker_open",
      "consecutive_errors": 3, "last_reason": "timeout",
      "last_error": "openai_compat/openrouter: context deadline exceeded",
      "last_error_at": "2026-10-31T12:00:00Z", "last_ok_at": "2026-10-31T11:40:00Z",
      "breaker_opens": 1 }
  ]
}
```

`state` ∈ `ok` | `degraded`（有失败但未开熔断）| `half_open`（试探中）| `breaker_open`。**挂载未调用的分析器也从启动起列出**（零统计 `ok` 行）——健康卡不会等首个事件才出现。
通知对象（`GET /api/v1/notifications` 条目）新增 `AIStatus`（降级标注，空 = 健康）与 `TraceID`（OTel 管道 trace，见 [observability.md](observability.md)）。

### 2.2.2 自然语言查询（POST `/api/v1/ai/query`，ai-roadmap nl-query）

`{"q":"昨天的严重告警"}` → tier-2 LLM 把问题翻译成结构化过滤器并对最近 400 条执行（**模型只看问题与来源词表，永不接触告警内容**）：

```json
{ "filter": { "since_hours": 24, "severity": "critical", "source": "mibee-nvr" },
  "total": 3, "notifications": [ …最多 50 条… ] }
```

过滤器逐项钳制（时间窗 ≤720h、severity 白名单、关键词 ≤80 字）。无 L2 provider `503 no_l2`；翻译失败 `502 ai_failed`。UI 入口：通知中心工具栏「AI」。

### 2.2.3 根因关联（GET `/api/v1/ai/correlate?hours=24`，ai-roadmap correlate）

近期通知按时间邻近 + 来源/引用关系聚成「事件簇」，每簇返回计数/最高严重度/来源/标题摘要/时间窗与一句话原因（配置 L2 时 AI 注解，否则算法摘要）。只读分析，不改动数据。UI 入口：通知中心工具栏「根因」图标。

### 2.2.4 AI 文案重写（`ai.rewrite`，默认关，ai-roadmap rewrite）

设置 → AI →「AI 文案重写」开启后，投递前由 LLM 重写标题/正文为简洁可执行版本：**只改文案**，严重度/快照/ID 不动；原始通知永久保留在历史；AI 失败自动回退模板原文（`bell_ai_rewrite_total{result=error}` 可观测）。风格指令可配置（留空用内置默认：保持原语言、不编造事实）。

### 2.2.5 Vision 桥接预设（ai-roadmap vision-bridge）

设置 → AI → HTTP 打标服务 →「从预设新建 → MiBeeNvr AI 检测打标」：按 [vision.md](integrations/vision.md) 的打标契约预填（URL/凭证由实例填写，预设不携带任何主机地址）。任何实现该契约的 HTTP 服务都能把检测结果标签注入通知。

### 2.2.1 通用 webhook 摄取的安全行为

- 每令牌**限速**：令牌桶突发 120、持续 5/s（≈300/分钟）——超限 `429 {"error":{"code":"rate_limited"}}` + `Retry-After: 1`；合法重扫风暴远低于此
- 未知令牌 `404`；两者都计入指标 `bell_ingest_rejected_total{reason=unknown_token|rate_limited}`（泄露/滥用的发现信号）
- trace 侧 `url.path` 恒脱敏为 `/hook/***`、`/api/ingest/heartbeat/***`（令牌不进任何 span）
- 泄露应急：设置页删除该令牌（**即时断权、免重启**）→ 新建令牌填回发送方

### 2.3 摄取令牌（`/api/v1/ingest-tokens`，ADR-034）

外部系统推送用的凭证，Web/DB 管理、**增删即时生效（免重启）**。首次启动自动播种**内置默认令牌**（name/default_source 均为 `mibee`，只启用 `webhook` 协议——MiBee 内部信封专属）；`config.yaml ingest.webhook_tokens` 仅在表为空的首次启动时播种；内置令牌经 meta 旗标保证只播种一次，删除后不复活。

- `GET /api/v1/ingest-tokens` → `{"tokens":[{"id":1,"name":"mibee","token":"***x4f","default_source":"mibee","protocols":["webhook"],"heartbeat":{...}}]}`（令牌恒掩码，只见尾 4 位；`protocols` = 通用入口启用的协议集，空数组 = 迁移前的遗留令牌 = 全协议）
- `POST` `{"name":"...","default_source":"mibee-nvr","protocols":["webhook","grafana"],"token":"","heartbeat_timeout_s":0}` → 201 回**完整令牌（仅此一次）**；`protocols` 留空 = `["webhook"]`；未知键丢弃、去重；token 留空 = 生成 `bell-` 前缀安全随机值；重复值 409；`heartbeat_timeout_s` 0..604800（0=不监护，上限 7 天）
- `PUT /{id}` `{"name":"...","default_source":"...","protocols":[...],"heartbeat_timeout_s":...}` → 改元数据/协议集/心跳超时（令牌值不可改，轮换 = 删除重建；`protocols` 缺省 = 保持原集合）
- `POST /{id}/reveal` → `{"token":"bell-..."}` 完整令牌（JWT 门禁；给内置默认令牌这类"没有创建时刻"的行取回完整值用，UI 显著提示）
- `DELETE /{id}` → 删除并立即从摄取热路径摘除（该令牌请求即刻 404；心跳状态行随删）

### 2.4 可观测性（GET/PUT `/api/v1/settings/telemetry`）

`otel:` 节（ADR-033）。Header 值读侧掩码 `***`、PUT 回传 `***` = 保留原值。保存后**重启生效**。

```json
{"enabled":true,"endpoint":"otel-collector:4317","protocol":"grpc","insecure":true,
 "headers":{"authorization":"***"},"sample_ratio":1}
```

### 2.5 摄取配置（GET/PUT `/api/v1/settings/ingest`）

`{"mqtt_brokers":N,"webhook_tokens":N}` 计数（列表本身由令牌页/yaml 各自管理，改写时从磁盘随行保真）。v0.2.x 的五个兼容路由开关（`alertmanager`/`pagerduty`/`simple`/`grafana`/`bark_compat`）**已随免鉴权端点一并移除**（v0.3 breaking，yaml 里的旧键被忽略）；兼容入口的启用与否现在按令牌的 `protocols` 集合控制（§2.3）。保存后**重启生效**。

### 2.6 渲染 / 保留期（GET/PUT `/api/v1/settings/render`、`/api/v1/settings/retention`）

render：`default_lang`（zh-CN|en-US）+ `timezone`。retention：`events`/`notifications`/`deliveries`（"30d" 风格，"0"=永久，空=默认 30d/90d/30d）。保存后**重启生效**。

### 2.7 管理密码：首装设置与修改

**首次设置**（fresh install，`auth.password_hash` 为空时）：

- `GET /api/v1/auth/setup-status`（免鉴权）→ `{"needs_setup":true}`——登录页据此显示首装设密表单而非登录墙
- `POST /api/v1/auth/setup`（免鉴权，**仅无哈希时接受**）`{"password":"...（≥8位）"}` → bcrypt 落盘 config.yaml 并即时返回 `{"token","stream_token"}`（与 login 同契约，设完直接进）；已配置的实例返回 403 `already_configured`，须走登录+改密
- 未配置哈希时 `login` 返回 403 `setup_required`（语义化，不再是模糊的 bad_credentials）

**日常修改**（POST `/api/v1/auth/password`，热生效）：

`{"current_password":"...","new_password":"...（≥8位）"}` → 校验当前密码 → 新 bcrypt 落盘 → **JWT 签名钥热轮换，全部既有会话即刻失效**（响应 `relogin_required:true`），需用新密码重新登录。

> CLI 备选：`mibee-bell hash-password` 读 stdin（或 `-password`）打印 bcrypt 哈希，手工填 `auth.password_hash`——适合无 Web 可达的初始化场景。
>
> 登录限速：同一客户端连续 5 次失败锁定 15 分钟（锁定期间正确密码同样拒绝）——`password grant` 类客户端失败**勿自动重试**。

### 2.8 规则命中预览（POST `/api/v1/rules/preview`）

把一个选择器对近期事件干跑（只读，不发通知）。规则编辑器与静默表单的实时预览即此端点：

```json
{ "match": { "expr": "zone = lab" }, "priority": 40, "rule_id": 1, "limit": 500 }
```

- `match`：与规则/静默相同的 `match` 选择器（必填；非法表达式 → 400 `bad_expr`，见下）；
- `priority`：给出才做优先级推演（`ranked:true`）——预演这条规则在 Pick 序下能"接管"多少事件、多少会被更高优先级规则接走；省略则为纯选择器计数（静默场景）；
- `rule_id`：编辑既有规则时排除自身（否则它与自己竞争）；
- `limit`：扫描最近 N 条事件（默认 500，上限 2000）；resolve 事件跳过。

响应要点：`scanned` / `matched`；ranked 时 `wins` / `unrouted`（此前无规则路由）/ `taken_from`（从哪些规则接管，按规则计数）/ `shadowed` / `shadowed_by`；`samples` 最多 10 条（含 `current`——没有这条规则时事件归谁）。

**选择器校验错误**（规则/静默保存与 preview 同款）：

```json
{ "error": { "code": "bad_expr", "expr_code": "unclosed_paren", "pos": 8, "detail": "(", "message": "expr: unclosed_paren at 8: (" } }
```

`expr_code` ∈ `unexpected_token|unterminated_string|expected_operator|expected_value|unclosed_paren|empty_list|unknown_severity|bad_regex|bad_number|too_long|too_deep`；`pos` 为 0 基**字符**偏移（CJK/emoji 按一个字符计，方便 UI 放光标）。`severity_gte` 值非法时为 `bad_match`（无 expr_* 字段）。

### 2.9 按人订阅（`/api/v1/subscriptions`，P2 订阅层 M0）

订阅回答「谁、在哪、何时收到」：规则照旧决定要不要告警，闸门（去重/冷却/静默）不按人重跑；
每条订阅在自己的选择器命中时，把通知投到「已有渠道 + 该人收件字段覆盖」的目的地。

```json
{
  "Name": "张三 夜班",
  "Match": {"source": "mibee-nvr", "severity_gte": "warning", "expr": "zone = lab"},
  "Channel": "ntfy-ops",
  "Overrides": {"topic": "zhang-night"},
  "QuietHours": "23:00-07:00",
  "CriticalBypass": true,
  "QuietDigest": true,
  "NotifyResolved": true,
  "Enabled": true
}
```

- **目的地**：`Channel` 引用已有渠道（服务端/凭据/代理沿用）；`Overrides` 只允许该渠道类型的
  **收件字段**（ntfy `topic`、bark `key`、smtp `to`、telegram `chat_id`、webhook `url` 等，
  `GET /subscriptions` 的 `recipient_keys` 给出全表）——覆盖 `server`/`api_base` 之类会被 400 拒绝。
  凭据类覆盖读取时脱敏 `***`，原样传回 = 保持已存值。
- **免打扰**（render 时区，跨午夜）：`critical` 默认立即送达（`CriticalBypass`）；`error` 延后到
  窗口结束时的**汇总**，绝不丢弃；`warning`/`info` 沉淀进汇总（`QuietDigest` 关闭则丢弃）。
  汇总失败下轮重试，订阅停用/删除即弃置。
- **恢复**：收到过告警的订阅者一定收到对应恢复（按 dedup_key 配对，即使恢复报文丢了标签）；
  免打扰期内恢复跟随原告警级别处理。
- **审计**：`deliveries` 行带 `SubscriptionID`（0=规则渠道投递）；扇出决策记
  `notification_recipients` 台账；指标 `bell_subscription_fanout_total{outcome}`、
  `bell_subscription_quiet_summaries_total{result}`。
- 保存校验：名称必填且唯一（≤64 字符）、渠道必须存在、选择器与 `QuietHours` 格式合法；非法表达式 → 400 `bad_expr`。
- **升级链打到人**：规则 `escalate_to` 条目可用 `@订阅名` 指到某个订阅——升级触发时该人按自己的目的地被呼叫（**豁免免打扰**：升级即大声路径；`@` 指向的订阅不存在则跳过并告警日志）。

## 3. SSE 流

```
GET /api/stream?token=<stream_token>&since=<unix-ms>
```

- `stream_token`：登录返回，5 分钟有效，可通过 `POST /api/v1/auth/stream-token` 刷新（EventSource 无法带 header、不便轮换主 JWT，故独立短票）。
- 事件类型（SSE `event:` 字段）：
  - `notification` —— 新通知（含 title/body/severity/snapshot_url；任意客户端消费同一流）
  - `delivery` —— 送达状态变更（渠道 ok/degraded）
  - `silence` / `escalation` —— 窗口生效/升级触发（UI 实时徽标）
- 断线重连：客户端带 `Last-Event-ID` **请求头**（服务端按通知 id 续传）；服务端保留内存环形缓冲最近 512 条。`since=` 查询参数未实现。
- 流上的注释行（以 `:` 开头，EventSource 自动忽略）：连接建立即刻写一行 `: connected`（让会缓冲到首个正文字节的反向代理——如 NAS 桌面网关——立刻放行响应头，客户端不必等到首个心跳才进入"实时"）；此后每 15 秒一行 `: ping` 保活。

## 3.1 通知对象（完整样例）

`GET /api/v1/notifications` 条目与 SSE `notification` 事件同构（同一结构序列化）：

```json
{
  "ID": "d7e00e14-4e09-430e-a928-fd04c51a2788",
  "EventID": "7fa7f6ed-bee6-4a18-912e-d07b615ef6ae",
  "RuleID": 1,
  "Severity": "warning",
  "Title": "服务器 CPU 温度过高",
  "Body": "CPU 82°C 超过阈值 75°C，持续 5 分钟",
  "Lang": "zh-CN",
  "Escalated": false,
  "CreatedAt": "2026-11-04T19:45:48.602+08:00",
  "SnapshotURL": "http://192.0.2.10/snap/cam-01.jpg?api_key=...",
  "Source": "server-monitor",
  "SourceRef": "nvr-host",
  "ReadAt": null,
  "Resolved": false,
  "AIStatus": "",
  "TraceID": "4bf92f3577b34da6a3ce929d0e0e4736"
}
```

- `ReadAt`：`null`=未读（`POST /api/v1/notifications/{id}/read` 标记后落时间戳，客户端未读列表即按此过滤）；
- `Resolved`：`true` = 恢复通知（其事件带 `resolved_at`）。`Severity` 仍是原告警级别（说明"什么恢复了"），客户端应按恢复样式展示、不计入告警/严重统计；SSE `notification` 事件同样携带该字段。迁移 008 已把升级前的历史恢复通知回填为 `true`；
- `AIStatus`：AI 降级标注，**空串 = 健康**（非空说明该通知发出时 AI 层处于熔断/降级，摘要缺失）；
- `TraceID`：OTel 管道 trace（未开启 telemetry 时为空），与日志 trace_id 对应，用于端到端排障。

## 4. 通知中心

- `GET /api/v1/notifications/{id}/trace`：单事件全链路追踪（#125），返回 `notification`、`event`、`rule`、`outcome`（最近一次闸门判定）、`deliveries`、`recipients`、`escalations`、`silences`、`trace_id`。
- `GET /api/stream` 新增查询游标 `last_event_id=<id>|latest`：`latest` 为仅实时（跳过回放环），数字为断线续传；前端重连时携带，并按事件 id 抑制重复回放（#120/#125）。 API（客户端拉取，M8 已实现）

- `GET /api/v1/notifications?since=&unread=1` 分页拉取：`unread=1` 只返回未读；行内含 `SnapshotURL`/`Source`/`SourceRef`（稳定承诺字段）与 `ReadAt`（null=未读）。
- `POST /api/v1/notifications/{id}/read` 标记已读（幂等；未知 id 404）。
- `POST /api/v1/notifications/read-all` 一次性标记全部未读为已读，返回 `{"status":"read","count":N}`（保证「全部已读」按钮与全表未读计数一致）。
- SSE `notification` 事件（§3）与上述行字段一致（同一结构序列化）。
- 深链（点击跳事件源/回放）由客户端自行定义，Bell 只保证 `snapshot_url` 与事件源引用字段稳定。

## 5. 生态服务发现（LAN ecosystem discovery）

MiBee 生态的局域网发现契约：一次扫描识别所有服务类型，
Bell 侧三件套中的两件（UDP 广播路径端口未登记，暂不实现——mDNS + 身份端点已够用）。

- `GET /.well-known/mibee-service` —— **无鉴权身份端点**（最小披露，无任何敏感字段）：

  ```json
  {"service":"bell","name":"<实例名>","ver":"<构建版本>","id":"<稳定设备ID>"}
  ```

  - `id` 首启生成 UUIDv4 并持久化（DB meta 表），重启/升级/换 IP 不变——客户端绑定与归并的锚点；
  - `name` = `server.device_name`（可选配置），缺省取主机名；
  - 子网扫描命中即按 `service` 分类，未实现该端点的服务由客户端按既有指纹兜底。
  - **mesh 组键**：mesh 组网实例广播 `mesh`（组标识）与
    `mesh_name`（组显示名，可选）——客户端把同 `mesh` 的实例折叠为一个逻辑服务
    条目（选节点绑定 + 同密码候选 failover）。**组标识只认显式
    `mesh.cluster_id` 配置**（同一 mesh 的所有节点配置同一个值；不派生——
    成员集跨节点视角不一致，派生必分叉，联调实证 2026-11-10）；未配置时
    两键省略（单机语义，宁缺毋错）。mDNS TXT 第 6 键 `mesh=<cluster_id>`
    同步（仅显式配置时）。
- **mDNS**：注册 `_mibee-bell._tcp`（TXT 与 NVR 的 `_mibee-nvr._tcp` 同形：
  `ver=1` / `id` / `name`（URL 编码）/ `tls=0|1` / `api=<HTTP端口>`），客户端解析器零新路径复用。
  `server.discovery.mdns.enabled: false` 可关（缺省开）；广播失败只记日志不阻塞服务。
- `tls` 反映 `server.base_url` 是否 https（Bell 自身不终结 TLS，反代场景为 1）。

## 6. 兼容性承诺

- 摄取端点（§1）从 v0.1 起视为**对外稳定契约**：字段只增不改语义。
- `/api/v1/*` 在 v0.x 阶段允许破坏性调整（仅 Web UI 与生态内工具消费），v1.0 起冻结。

## v0.3 新增管理接口（#128 #129 #130）

- **摄取令牌心跳计划**（#128）：`POST/PUT /api/v1/ingest-tokens` 支持 `heartbeat_schedule`（`cron:0 9 * * *` / `oncalendar:*-*-* 09:00:00` / `daily|hourly|weekly` / `interval:30m`，也可用简写 `schedule`）、`heartbeat_timezone`（`timezone`）、`heartbeat_grace_s`（`grace_period_s`）、`heartbeat_missed_n`（`missed_n`）、`heartbeat_source_ref`（`expected_source_ref`）；列表 DTO `heartbeat` 回显 `schedule/timezone/grace_period_s/missed_n/expected_source_ref` 与 `state`（ok/late/alerted）。
- **显式抑制**（#130）：`GET/POST /api/v1/inhibitions`、`GET/PUT/DELETE /api/v1/inhibitions/{id}`、`GET /api/v1/inhibitions/audit?limit=`。字段 `{name, source_match, triggers_on, suppress_match, expires_after_s, enabled}`；触发器事件（同 source + dedup_key）恢复时解除，被抑制事件保留在 events 表并写审计。
- **命名时间窗**（#130）：`GET/POST /api/v1/mute-intervals`、`GET/PUT/DELETE /api/v1/mute-intervals/{id}`，字段 `{name, cron_expr:"HH:MM-HH:MM", timezone, exceptions:["YYYY-MM-DD"]}`；静默 `cron` 与订阅 `QuietHours` 可用 `@名称` 引用。
- **规则包**（#130）：`GET /api/v1/rules/export[?format=yaml]`（versioned snake_case bundle）、`POST /api/v1/rules/import[?dry_run=1]`（差异报告 created/updated/unchanged/errors）、`POST /api/v1/rules/preview` 支持批量 `{rules:[{name,match,rule_id,priority}]}`。
- **通用渠道/迁移导入**（#129）：`POST /api/v1/channels/import`、`GET /api/v1/channels/export?include_secrets=`、`POST /api/v1/channels/{name}/notify`、`POST /api/v1/import?format=auto|channels|rules|alertmanager|oncall|opsgenie&apply=1`（默认 dry-run）。
- **审计扩展位**（#132）：管理 API 接受可选 `X-Bell-Actor` / `X-Bell-Scope` 标签写入请求 Principal 上下文；v0.3 恒为单管理员 full 权限。
