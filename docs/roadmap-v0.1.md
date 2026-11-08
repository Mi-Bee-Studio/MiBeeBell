# v0.1 任务分解（设计已锁定 2026-10-23，按此开工）

**中文** | [English](en/roadmap-v0.1.md)

> **开发纪律（ADR-027，硬性）**：全程 TDD（红-绿-重构，每任务先写失败测试）；每个里程碑合并前覆盖率门禁必须过（`internal/` 总 ≥85%，pipeline/rule/dispatch/store/ingest 每包 ≥80%）；lint/vet/coverage 全在 CI 硬门禁——见 [quality.md](quality.md)。
>
> 总验收（来自调研 §4.11 + §8.8）：
> 1. 摄像头离线 → 企微/TG 收到通知且不重复轰炸（冷却生效）；
> 2. 树莓派级硬件常驻内存 < 80MB；
> 3. **30 秒 30 条同源事件 → 1 条聚合通知**；
> 4. 全链路一条 curl 可验证（webhook 摄取 → 双渠道送达 + 投递审计可见）。

## M1 基座（约 1 周）

| 任务 | 产出 |
|---|---|
| 配置层 | `internal/config`：加载/默认值/校验（fail-fast）+ `hash-password`、`encrypt-config` 子命令 |
| 存储层 | `internal/store`：database/sql 方言抽象（rebind `?`→`$n`、连接器接口 sqlite/postgres）+ 双迁移目录 001 + 各表仓储 + 单测（文件 SQLite，非内存库） |
| 骨架装配 | `cmd/mibee-bell`：config→store→bus→pipeline(Processor 链)→dispatch 装配、优雅退出、slog |
| 工程 | Makefile（build/test/lint/check）、GitHub Actions（lint→vet→test+coverage 门禁→build 矩阵）、golangci-lint 配置、`pkg/bellapi` 三接口定型 |

**验收**：空配置启动即健康；迁移幂等；CI 绿。

## M2 摄取层（约 1 周）

| 任务 | 产出 |
|---|---|
| 事件总线 | `internal/eventbus`：有界、满丢最旧、丢弃计数 |
| webhook 摄取 | token 校验、通用 JSON → Event、202 语义 |
| Alertmanager 摄取 | 原生 JSON 解析、firing/resolved 配对（groupKey→dedup_key） |
| MQTT 摄取 | paho 订阅 `mibee/health/+`、`mibee/event/+`，白名单映射（OPEN-12），断线重连退避 |
| Bark 兼容路由 | `/{key}/{title}/{body}` + 参数透传 |

**验收**：四种来源注入的事件在 `events` 表可见且字段规范化一致；MQTT broker 断连不 panic 自动重连。

## M3 管道（约 1.5 周，核心）

| 任务 | 产出 |
|---|---|
| Processor 链 | `pkg/bellapi.Processor` 接口落地 + 链装配（三 Stage、注册表、config 顺序）——四道闸与 L0 全部以插件形态实现 |
| 规则引擎 | match（source/type/severity_gte/tags 子集）→ 渠道组；priority 冲突消解 |
| 四道闸 | silence（含 cron 窗口）→ dedup（first/summary 模式）→ cooldown（rule×source_ref，持久 last_triggered_at）→ escalation（持久化计时 + resolved 取消） |
| L0 算法 | 持续 N 点过滤、DTW 聚合、共因归并（zone/upstream 键）、依赖抑制（tags.depends_on）、EWMA 频率打标 |
| 降级兜底 | panic recovery → 无管道直发 + 审计事件 |

**验收**：每道闸表驱动单测全绿；30s/30 条压测收敛为 1 条；escalation 重启恢复。

## M4 分发与渠道（约 1 周）

| 任务 | 产出 |
|---|---|
| 分发器 | 指数退避重试、per-channel 令牌桶、投递审计、健康探测、日预算 |
| 8 渠道 | wecom/dingtalk/feishu/smtp/telegram/slack/discord/webhook + scout 占位（每渠道 httptest mock 三例） |
| 渲染 | i18n 模板矩阵（severity×family×lang）、快照链接、时区 |

**验收**：企微+TG 双渠道真机收到（含 ×N 聚合与快照）；限速下事件风暴不丢关键通知（排队不阻塞）。

## M5 出口与发布（约 1 周）

| 任务 | 产出 |
|---|---|
| REST API | api.md §2 全量端点 + JWT 中间件 |
| SSE | /api/stream + stream_token + Last-Event-ID 续传 |
| Web UI | Svelte 5：登录页、历史（含静默管理）、规则、渠道三页；暗色；zh/en |
| 可观测 | /metrics 全量指标 + Grafana 面板 JSON（deploy/） |
| 发布 | goreleaser 五平台、Docker（ghcr）、systemd、install.sh、双语文档（README.zh/en） |

**验收**：树莓派级小主机端到端演练全绿 + 常驻内存 < 80MB 实测截图；**总验收 4 条全过**。

---

节奏：M1–M5 串行推进（单人维护带宽现实）。**tag / 发布由 owner 决定**（2026-10-23 指令：agent 不得自行打标签，里程碑完成只提交推送，直到 owner 认为值得发布才打 tag）。

## v0.2 预告：M6 = Mesh 高可用（ADR-029）

owner 2026-10-23 新增硬需求"告警通知的不能挂"：memberlist 组网 + claim 租约协议 + 死亡开关 + silences 同步，验收 = 杀掉主通知节点通知不中断。设计全文见 [mesh.md](mesh.md)；v0.1 已做架构预留（`events.node` 字段、`mesh:` 配置段 fail-fast）。

## v0.2 续：M7 = 渠道凭证落库加密（ADR-030）

补齐 v0.1 遗留的硬约束欠账（"凭证全部本地加密存储"）：`internal/secret`（AES-256-GCM，`enc:` 前缀自描述）+ store 层写读加解密 + `crypto.key`/`MIBEEBELL_KEY` + `mibee-bell encrypt-config` 存量迁移子命令。验收：迁移幂等、无密钥直通、错密钥 fail-fast、API 恒脱敏、投递路径拿到解密后配置。后续 M8 = Scout 通知中心 API（api.md §4）。

## v0.2 续：M9 = http_enrich processor（ADR-028 运行时 HTTP 轴）

config `enrich:` 配置即接入外部打标/摘要服务：POST 事件 → `{"tags":{},"summary":""}`，tags 追加不覆盖、summary 前置正文、超时/失败 fail-open（10s 默认），`bell_enrich_total{instance,result}` 指标可见。验收 = 外部微服务打标后通知携带 tags+summary。

## v0.3 提前落地：M10 = AI 增强包 L2（ADR-031）

`internal/ai` openai_compat Analyzer（chat/completions 严格 JSON 输出）+ enrich 挂点五机制（预算熔断/簇键缓存/结构性漏斗）。验收 = mock OpenAI 端点端到端：AI 摘要/标签/降级建议生效、缓存命中、预算熔断事件；真实 provider（DeepSeek 等）待 owner 配置后即用。L1 本地模型仍预留。
