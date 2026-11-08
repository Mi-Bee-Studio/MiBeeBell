# MiBeeBell 总体架构（v0.1 设计稿，供评审）

**中文** | [English](en/architecture.md)

> 状态：**DESIGN-DRAFT** —— 先讨论定稿，再开发。配套：[管道设计](pipeline.md) · [渠道规范](channels.md) · [数据模型](data-model.md) · [API 契约](api.md) · [决策记录](decisions.md) · [v0.1 任务分解](roadmap-v0.1.md)
> 依据：立项调研（2026-10-22，内部存档）§4–§6

## 1. 一句话架构

单进程 Go 二进制：**摄取层（多源）→ 事件总线（有界、满丢最旧）→ 管道（静默/去抖/冷却/升级/L0 算法）→ 分发器（重试/限速/审计）→ 渠道插件（多渠道）**；SQLite 横切存储；REST + SSE + 嵌入式 UI 出口。

## 2. 进程内数据流

```mermaid
flowchart LR
    subgraph ingest[摄取层 每源一个 goroutine 池]
        A1[MQTT 订阅<br/>mibee/health/+ · mibee/event/+]
        A2[Webhook<br/>POST /api/ingest/webhook/{token}]
        A3[Alertmanager JSON<br/>POST /api/ingest/alertmanager]
        A4[Bark 兼容路由<br/>POST /{key}/{title}/{body}]
    end
    A1 & A2 & A3 & A4 --> N[规范化 normalize<br/>→ model.Event]
    N --> BUS{{事件总线<br/>有界 channel · 满丢最旧<br/>永不阻塞发布者}}
    BUS --> P[管道 worker 池]
    subgraph pipeline[管道四闸 + L0]
        P1[enrich 规则打标] --> P2[silence 静默]
        P2 --> P3[dedup 去抖聚合<br/>×N 合并]
        P3 --> P4[cooldown 冷却窗口<br/>rule × source × source_ref<br/>恢复后复发 → 期满补发]
        P4 --> P5[escalation 升级计时<br/>持久化 · 可被 resolved 取消]
        P5 -.L0 增强.-> P6[EWMA 基线 · simagg 签名聚合<br/>共因归并 · 依赖抑制]
    end
    P --> R[i18n 模板渲染<br/>zh-CN / en-US]
    R --> D[分发器 dispatch queue<br/>per-channel 令牌桶]
    D --> C1[企微/钉钉/飞书] & C2[SMTP] & C3[TG/Slack/Discord] & C4[通用 Webhook] & C5[Scout 占位]
    D --> DB[(SQLite<br/>WAL · modernc)]
    P --> DB
    subgraph egress[出口]
        E1[REST /api/v1] & E2[SSE /api/stream] & E3[/metrics Prometheus] & E4[嵌入式 Web UI]
    end
    DB --> E1 & E2 & E4
```

关键不变量（来自生态先例，见 decisions.md ADR-007）：

1. **发布者永不阻塞**：MQTT 回调 / webhook handler 只做 normalize + 非阻塞投递，超时即丢并计数（`bell_events_dropped_total`）。
2. **恢复事件立即放行**：`resolved` 事件配对成功后跳过冷却/去抖（只走静默闸），并取消对应 escalation 计时与冷却延期补发（[pipeline.md](pipeline.md) §2.3）。
3. **任何管道环节故障 ≠ 事件丢失**：管道 panic recovery 兜底直发默认渠道组（降级为无管道模式，记审计事件）。

## 3. 事件生命周期（时序）

```mermaid
sequenceDiagram
    participant SRC as NVR(MQTT)
    participant ING as ingest.mqtt
    participant BUS as eventbus
    participant PL as pipeline
    participant DSP as dispatch
    participant CH as 渠道
    SRC->>ING: publish mibee/health/cam-01 {status:"lost"}
    ING->>BUS: Event{type:health.lost, severity:error, dedup_key:"mibee-nvr/health.lost/cam-01"}
    BUS->>PL: 取事件
    PL->>PL: 静默检查 → 去抖窗口 → 冷却检查(rule×mibee-nvr×cam-01)
    PL->>DSP: Notification（渲染后）→ 渠道组 [wecom-ops, scout]
    DSP->>CH: 企微机器人 send（限速 18/60s，指数退避重试×5）
    CH-->>DSP: 200 OK
    DSP->>DSP: delivery 落库 + SSE 广播
    Note over PL: 若规则级 escalate_after 内无 resolved → escalation 触发<br/>severity 升 critical → escalate_to 渠道组
    SRC->>ING: publish {status:"restored"}
    ING->>BUS: Event{type:health.restored, resolved 配对 dedup_key}
    BUS->>PL: 恢复事件 → 取消 escalation → 立即放行恢复通知
```

## 4. 包结构（对齐 NVR/Steward 惯例：internal/ 扁平领域包）

```
MiBeeBell/
├── cmd/mibee-bell/          # 入口：flag 解析、装配、优雅退出
├── internal/
│   ├── config/              # YAML 加载/校验/默认值 + encrypt-config 凭证加密子命令
│   ├── model/               # Event / Notification / Delivery / Rule / Channel / Silence（纯数据）
│   ├── eventbus/            # 有界总线（满丢最旧，NVR eventbus 同款语义）
│   ├── mesh/                # memberlist 组网 + claim 协议 + 死亡开关（ADR-029，已上线：多节点全活集群）
│   ├── ingest/              # 每源一个子包：mqtt/ webhook/ alertmanager/ bark/ + 兼容路由（grafana/pagerduty/simple）
│   ├── rule/                # 规则匹配（source×type×severity×tags → 渠道组），纯函数
│   ├── pipeline/            # Processor 链 + 内置闸门与 L0（ewma, simagg, commoncause, dependency, ai_gate_*）——核心，纯函数可表驱动测试
│   ├── dispatch/            # 分发器：重试退避、令牌桶限速、投递审计、渠道健康探测
│   ├── channel/             # 渠道插件（17 类）：wecom_robot/ dingtalk_robot/ feishu_robot/ smtp/ telegram/ slack_webhook/ discord_webhook/ webhook/ scout/ bark/ ntfy/ pushover/ wecom_app/ twilio/ pagerduty/ opsgenie/ line + registry.go
│   ├── ai/                  # Analyzer 挂点 + openai_compat provider（L2 配置即用）+ decision.go（L1 远端 laya）+ ai/embedded（L1 内嵌蒸馏学生，编译进二进制）
│   ├── store/               # database/sql 仓储（modernc sqlite 实现；postgres 预留）+ 迁移执行器
│   ├── render/              # i18n 模板（go:embed templates/，zh-CN/en-US，severity 映射）
│   ├── api/                 # REST handler + SSE + JWT 鉴权中间件
│   ├── ui/                  # go:embed web/dist
│   └── metrics/             # Prometheus 指标注册
├── web/                     # Svelte 5 + Vite SPA（暗色优先，zh/en）
├── pkg/bellapi/             # Channel / Processor / Analyzer 三接口——对外稳定契约（第三方扩展 import 点，internal 禁外访）
├── migrations/
│   ├── sqlite/              # 001_*.sql …
│   └── postgres/            # 与 sqlite 同 PR 同步维护（ADR-026）
├── deploy/                  # systemd unit / Dockerfile / install.sh / compose（国内、海外两套拓扑示例）
├── docs/                    # 本文档集
└── .github/workflows/       # CI：go test + lint + goreleaser
```

依赖方向（单向，禁止反向）：`ingest → eventbus → pipeline → dispatch → channel`；`store` 只被 pipeline/dispatch/api 依赖；`model` 被所有人依赖、不依赖任何人。

## 5. 并发与背压模型

| 队列 | 容量（默认） | 满时行为 |
|---|---|---|
| eventbus（ingest→pipeline） | 1024 | 丢最旧 + `bell_events_dropped_total{stage=bus}` |
| dispatch queue（pipeline→渠道） | per-channel 256 | 丢最旧 + 计数 + 通知管理员（可选） |
| escalation 定时器 | 持久化表 `escalations`，进程重启后扫描恢复 | 不丢（持久化队列） |
| 冷却延期补发 | 持久化表 `cooldown_deferrals`（按去重键一行），runner 每 15s 扫描到期项 | 不丢（持久化队列；同键 resolved 取消） |

- SQLite：WAL 模式、`busy_timeout=5s`、单写连接（写路径串行化），读多连接；百条/天量级富余（调研 §7 结论）。
- **数据库可迁移（ADR-026）**：仓储只依赖 `database/sql`，SQL 全 ANSI（unix-ms 整数、TEXT JSON 应用侧编解码、`RETURNING id`），占位符统一写 `?` 由 rebind 层按方言转 `$n`；SQLite 方言特性（WAL/busy_timeout pragma）只出现在 sqlite 连接器内。迁移到 PostgreSQL = 实现一个 pg 连接器 + 同步 postgres 迁移目录，仓储与管道零改动。
- 管道 worker 池 = `min(4, NumCPU)`；dispatch 每渠道独立 goroutine + 令牌桶（渠道自报限速，如企微 20/min → 保守 18/60s）。

## 6. 配置与运行态的边界（关键设计，见 decisions.md OPEN-1）

```mermaid
flowchart TB
    subgraph YAML["config.yaml（引导 + 首启种子）"]
        Y1["server / auth / storage / ingest 连接<br/>（MQTT broker、监听端口）"]
        Y2["rules / channels 段<br/>（仅 DB 为空的首启导入一次）"]
    end
    subgraph DB["SQLite（唯一运行态来源，ADR-014）"]
        D1["rules 表<br/>路由规则（UI 可编辑）"]
        D2["channels 表<br/>渠道配置（凭证 enc: 加密落库，UI 可编辑）"]
        D3["events / notifications / deliveries / silences / escalations"]
    end
    Y1 --> BOOT["启动装配"]
    Y2 -- "seed 一次" --> D1
    Y2 -- "seed 一次" --> D2
    D1 --> RUN[运行时读取]
    D2 --> RUN
    UI["Web 设置页修改"] -- "写回" --> D1 & D2
    UI -- "settings 段写回 yaml" --> Y1
    EXP["GET /api/v1/rules|channels"] -- "JSON 快照（凭证脱敏）导出" --> Y3["归档/审阅"]
```

## 7. 安全模型

- **管理面**：单管理员 `admin` + bcrypt `auth.password_hash`（生态同款），登录发 JWT（12h）；所有 `/api/v1/*` 需 Bearer。
- **摄取面**：per-source 长随机 token（路径携带，`/api/ingest/webhook/{token}`），与 JWT 体系分离；token 只授"投递事件"权限。
- **SSE**：EventSource 不能带 header → 登录后换取 5 分钟短期 `stream_token`（`GET /api/stream?token=`），可刷新。
- **凭证加密**：渠道 secret/token 以 AES-GCM 加密落 `channels.config_json`（`enc:` 前缀），密钥由 `mibee-bell encrypt-config` 生成存 config.yaml（Steward vault 同款思路）；日志与 API 返回一律脱敏。
- **威胁模型声明**（README 已写）：断网、官方域名失效、公司消失三种情况下全部功能依然可用——即任何路径不出现对运营方服务的强制依赖。

## 8. 可观测性

详见 **[observability.md](observability.md)**（ADR-032 AI 降级契约 + ADR-033 OpenTelemetry 接入）。

- `/metrics`（Prometheus）：`bell_events_ingested_total{source}`、`bell_notifications_total{channel,status}`、`bell_events_dropped_total{stage}`、`bell_ai_calls_total{analyzer,result}`（result 含 timeout/panic/breaker_skipped）、`bell_ai_breaker_state{analyzer,state}`、`bell_escalation_pending`、`bell_cooldown_deferrals_total{outcome}`（冷却窗口内"恢复后复发"的暂存/补发/取消/作废计数）。
- **OTel traces**（`otel:` 配置段）：span 树 `bell.http → bell.pipeline → bell.gate / bell.ai.analyzer`，异步渠道投递 `bell.channel` 经 remote span context 挂回原 trace；W3C traceparent 全入口透传；span 内日志行自动携带 trace_id/span_id；`notifications.trace_id` 打通通知↔trace。
- **AI 降级契约**：analyzer 错误/超时/panic 不阻塞管道；连败熔断（快速失败+半开试探）；每次降级标注在事件标签、通知正文与 `notifications.ai_status`；发现面 = 指标 + `GET /api/v1/ai/status` + UI 健康卡片/徽章 + `ai.analyzer_degraded` 自告警事件。
- 结构化日志 slog（JSON 可选），关键决策（丢弃/升级/静默命中/渠道降级）全部带 event_id。
- 渠道健康探测：连续 N 次失败 → 状态 `degraded` → UI 标记 + 可选通知管理员（调研 §5.4）。

## 9. 部署形态

- 单二进制（`CGO_ENABLED=0`，linux/arm64 · armv7 · amd64，windows/amd64）+ `deploy/` 提供 systemd / Docker（ghcr）/ install.sh。
- 默认端口 `:9080`（与生态既有服务错开：NVR 9090、Steward 8080）。
- 国内/海外两套拓扑的 compose 示例（调研 §5.4：海外 VPS 全渠道可达；国内实例 Telegram 走渠道级出站代理）。

## 10. 扩展模型与质量基线（ADR-027/028）

- **三轴接入式扩展**：渠道（Channel）/ 算法（Processor，四道闸与 L0 本身也是插件）/ AI（Analyzer 中间入口，永不闸门化）+ 运行时 HTTP 接入（webhook 渠道、http_enrich processor）。三接口放 `pkg/bellapi/` 作为对外稳定契约——详见 [extensibility.md](extensibility.md)。
- **Mesh 高可用（ADR-029）**：告警中心自身不能挂——全活无主 mesh + claim 协议 + 死亡开关，v0.2 M6 落地，v0.1 预留 `events.node` 与 `mesh:` 配置段，详见 [mesh.md](mesh.md)。
- **开发纪律**：TDD 红-绿-重构；`internal/` 总覆盖率 ≥85%（关键包 ≥80%）；golangci-lint 精选集 + go vet + 交叉编译冒烟全部 CI 硬门禁——详见 [quality.md](quality.md)。
