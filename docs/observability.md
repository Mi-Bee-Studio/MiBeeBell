# 可观测性（OTel 接入 + AI 降级契约）

**中文** | [English](en/observability.md)

> ADR-032（AI 降级契约与熔断）与 ADR-033（OpenTelemetry 接入）的落地文档。
> 一句话总纲：**观测能力永远不许绑架可用性** —— OTel 挂了 = 无 trace，AI 挂了 = 无增强；
> 告警管道本身永远在线。

## 1. AI 降级契约（ADR-032）

L1（内嵌/远端 System One 决策模型）与 L2（openai_compat 云摘要）出问题时：

| 铁律 | 行为 |
|---|---|
| **不阻塞** | 单个 analyzer 错误 / 超时 / **panic** 只损失它自己的贡献：其余 analyzer 照常参与，事件照常走完全部闸门并通知。panic 在 analyzer 级被隔离（不再击穿整个 enrich 闸）。 |
| **有上限** | 每 analyzer 有独立调用上限（默认 2s 铁律，云 provider 可声明至 30s）；连续失败 N 次（默认 3）触发**熔断**：打开后快速失败（不再触达端点，不吃满每事件预算），冷却期（默认 60s）后半开试探，成功即闭合。日预算熔断（tier-2 每日上限）独立生效。 |
| **可标注** | 每个受影响事件携带机器标注 `ai_degraded` 标签（`name:reason` 列表，reason ∈ `timeout` \| `panic` \| `error` \| `breaker_open`）+ 通知正文尾部人可读标记行 `[AI增强降级] …`；通知行落库 `notifications.ai_status`。同簇缓存命中的事件同样携带当前熔断状态标注（缓存的成功不掩盖当前的故障）。 |
| **可发现** | 四条独立发现路径，见 §1.2。 |

熔断打开时会发布自告警事件 `mibee-bell/ai.analyzer_degraded`（error 级，dedup key `ai-degraded-<analyzer>`）——**要真正通知到人需要一条匹配规则**（见 §3 runbook）。

### 1.1 失败分类与指标

`bell_ai_calls_total{analyzer,result}` 的 result 取值：

| result | 含义 |
|---|---|
| `ok` | 成功 |
| `timeout` | 超过该 analyzer 的调用上限 |
| `panic` | analyzer panic（已隔离） |
| `error` | 其它错误（网络 / HTTP 非 200 / 输出不合法） |
| `cache_hit` | 同簇缓存命中（不调用模型） |
| `budget_skipped` | tier-2 日预算耗尽，跳过 |
| `breaker_skipped` | 熔断打开，快速失败 |

新增指标：

- `bell_ai_breaker_opens_total{analyzer}` — 熔断打开次数（`increase()` 即"AI 层又挂了一次"）
- `bell_ai_breaker_state{analyzer,state}` — 当前熔断状态（closed/open/half_open，当前态=1）

### 1.2 四条发现路径

1. **指标**：`increase(bell_ai_breaker_opens_total[5m]) > 0` 或 `bell_ai_calls_total{result=~"timeout|panic|error"}` 持续增长。
2. **API**：`GET /api/v1/ai/status` → `{degraded, breaker_open, daily_budget, tier2_used_today, analyzers:[{name,tier,state,consecutive_errors,last_reason,last_error,last_error_at,last_ok_at,breaker_opens}]}`。
3. **UI**：设置页"AI 运行健康"卡片（实时状态/连败次数/最后错误）；通知中心列表"AI降级"徽章 + 详情里的 ai_status 与 trace id。
4. **自告警**：`ai.analyzer_degraded` 事件走普通管道（配规则后直达通知渠道）。

## 2. OpenTelemetry 接入（ADR-033）

### 2.1 配置（Web 设置页「可观测性」卡或 config.yaml，重启生效）

> 设置页 = `PUT /api/v1/settings/telemetry`（ADR-035），Header 值掩码往返；等价于直接编辑 yaml `otel:` 节。

```yaml
otel:
  enabled: true
  endpoint: "otel-collector:4317"   # host:port；LAN 采集器
  protocol: grpc                    # grpc（默认）| http
  insecure: true                    # LAN 明文传输；公网端点用 TLS + headers
  headers: {}                       # 例如采集器鉴权 {"authorization":"Bearer ..."}
  sample_ratio: 1.0                 # 0..1，ParentBased 比例采样
  service_name: mibee-bell          # 默认 mibee-bell
```

行为要点：

- **默认关闭**；`enabled: true` 且 endpoint 缺失/非法 → 启动校验失败（fail-fast，与其它配置一致）。
- **运行期 collector 不可达不致命**：OTLP 为异步批量导出，后台重试；setup 阶段的错误只降级为"无 trace"并打 WARN，进程照常服务。
- **W3C tracecontext 传播常开**：即使 otel 关闭，入口也会透传 `traceparent`（行为一致、零开销）。
- 指标保持 Prometheus 原生（`/metrics`）。Go 侧没有官方 prometheus→OTLP 桥；标准接法是 collector 的 **prometheus receiver 抓取 `/metrics`**（见 §2.4 采集器示例），trace 与 metric 在 collector 汇合。

### 2.2 Span 目录

| Span | 挂点 | 关键属性 |
|---|---|---|
| `bell.http` | 所有 HTTP 入口（管理 API / 全部摄取入口 / 响应回注 traceparent） | `http.request.method`、`url.path`、`http.response.status_code`、`bell.route` |
| `bell.pipeline` | 每事件一个（sink 起） | `bell.event_id`、`bell.source`、`bell.type`、`bell.severity`、`bell.dedup_key`、`bell.rule` |
| `bell.gate` | 每闸门一次 | `bell.gate`、`bell.gate.drop`、`bell.gate.reason` |
| `bell.ai.analyzer` | 每 analyzer 一次 | `bell.analyzer`、`bell.tier`、`bell.ai.result`（ok/timeout/panic/error） |
| `bell.channel` | 每渠道投递一次（异步 worker，经 remote span context 挂回原 trace） | `bell.channel`、`bell.notification_id`、`bell.channel.result`（sent/failed/skipped:*）、`bell.channel.attempts` |

关联关系：

- **通知 ↔ trace**：`notifications.trace_id` 与 `bell.pipeline` span 同 id；span 属性带 `bell.event_id`（摄取 HTTP trace 与管道 trace 经 event_id 属性互相检索——事件总线是异步解耦的，HTTP span 与管道 span 分属两条 trace）。
- **日志 ↔ trace**：span 上下文内的日志行自动携带 `trace_id`/`span_id`（slog 包装 handler）。

### 2.3 通知行新字段（迁移 003）

`notifications` 表新增 `ai_status`（降级标注，空 = 增强 fully healthy）与 `trace_id`（可回查整条链路），API/JSON 同名输出（PascalCase：`AIStatus`/`TraceID`）。

### 2.4 最小采集器（示例）

```yaml
# otelcol-config.yaml — trace 走 OTLP，指标抓 /metrics，汇合后任选后端
receivers:
  otlp:
    protocols:
      grpc: { endpoint: 0.0.0.0:4317 }
      http: { endpoint: 0.0.0.0:4318 }
  prometheus:
    config:
      scrape_configs:
        - job_name: mibee-bell
          scrape_interval: 15s
          static_configs: [{ targets: ["bell-host:9080"] }]
processors:
  batch: {}
exporters:
  debug: { verbosity: basic }   # 换成你的后端（otlphttp/jaeger/prometheusremotewrite…）
service:
  pipelines:
    traces:  { receivers: [otlp], processors: [batch], exporters: [debug] }
    metrics: { receivers: [prometheus], processors: [batch], exporters: [debug] }
```

## 3. Runbook：AI 层挂了怎么确认与恢复

> **令牌泄露 runbook（摄取安全）**：`increase(bell_ingest_rejected_total[5m]) > 0` 或某 source 事件量异常 → 设置页删除对应令牌（即时断权）→ 新建并回填发送方；trace/日志已确认不落令牌本体（url.path 脱敏）。

1. **确认**：`GET /api/v1/ai/status` 看 `analyzers[].state` 与 `last_error`；或 UI 设置页健康卡片。
2. **不需要做任何事来保住告警流**——降级是设计内行为，通知一直在发（带 [AI增强降级] 标注）。
3. 修复端点（key/网络/base_url）后，等熔断冷却（默认 60s）自动半开试探；成功即恢复，标注消失。也可重启进程立即重置熔断器。
4. 自告警要通知到人：加一条规则，例如 source=`mibee-bell` → 运维渠道（ntfy-ops）。
5. 想彻底关掉某个 analyzer：settings/ai 里移除对应 provider（重启生效）；`breaker_failure_threshold: -1` 可关闭熔断器（不建议）。

## 4. 相关

- 决策记录：[decisions.md](decisions.md) ADR-032 / ADR-033
- [architecture.md](architecture.md) §8 可观测性 · [api.md](api.md) §2 管理端点 · [data-model.md](data-model.md) §3 配置模型

### v0.3 新增指标与 SSE 事件（#125）

- `bell_ingest_protocol_total{protocol}`：通用入口 /hook 按检测协议统计；
- `bell_events_dropped_total{stage}`：L0 闸门拦截（silence / persist_filter / dedup / cooldown / routing）；
- `bell_subscription_fanout_total{outcome}`：按人订阅扇出结果；
- `bell_federation_push_total{site,result}`：联邦 M1 跨站静默推送；
- SSE 事件面扩展：`config`（规则/渠道/令牌/静默/设置变更）、`gate`（L0 闸门丢弃与原因）、`heartbeat`（心跳状态/恢复）、`mesh`、`federation`、`silence`，前端实时拓扑与全链路轨消费这些事件；
- 单事件追踪：`GET /api/v1/notifications/{id}/trace` 汇总事件、闸门判定、规则、投递、订阅扇出、升级与 TraceID；`deploy/grafana-bell.json` 增加入口协议分布、闸门抑制率、订阅扇出、跨站流量面板。
