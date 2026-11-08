# 决策记录（ADR）

**中文** | [English](en/decisions.md)

> 更新：2026-10-23 owner 评审拍板（"SQLite 路线 + 预留 psql 迁移；其余按推荐；TDD ≥85% 覆盖率 + 质量门禁；渠道/算法/AI 接入式扩展"）——原 OPEN-1~12 全部转正为 ADR-014~025，新增要求落为 ADR-026~028。**设计已锁定，开发按 [roadmap-v0.1.md](roadmap-v0.1.md) M1 开工。**

## 已定决策（DECIDED）

### 立项层（调研已定）

| # | 决策 | 依据 |
|---|---|---|
| ADR-001 | Go 1.26 单二进制、CGO_ENABLED=0、linux/arm64+armv7+amd64 | 调研 C1；树莓派 3B 512MB 常驻 <80MB |
| ADR-002 | SQLite 用 modernc.org/sqlite（纯 Go），内嵌迁移 | 生态同款（NVR/Steward） |
| ADR-003 | AGPL-3.0，无非商用条款 | 生态一致性；PushDeer 许可自伤的反面 |
| ADR-004 | **零云依赖**：任何功能不依赖运营方云服务中转 | Grafana OnCall"伪自托管"尸检结论 |
| ADR-005 | MQTT 摄取一等公民（订阅 `mibee/health/+`、`mibee/event/+`） | NVR 已在 MQTT 上发事件；全网无竞品满足 |
| ADR-006 | 兼容白嫖三件套：Alertmanager JSON、Bark 路由、通用 webhook | 存量生态零成本接入 |
| ADR-007 | 背压策略：有界队列满丢最旧，永不阻塞发布者 | NVR eventbus 同款语义 |
| ADR-008 | 渠道插件化（一渠道一文件一接口），重试/限速/审计集中在 dispatch | 平台政策风险隔离 |
| ADR-009 | L0 纯算法永远在线；AI（L1/L2）只增强、可关闭、日预算熔断 | 调研 §6 三铁律 |
| ADR-010 | 不做：监控/拨测/排班/多租户/自研 App 客户端 | 最小维护面 |
| ADR-011 | 单一代码库，开源即产品；商业化（若有）只挂生态增值 | 双轨制成本死法免疫 |
| ADR-012 | 命名 MiBeeBell（蜂铃），端口 :9080 | 已检索无同名；与生态既有服务端口错开 |
| ADR-013 | 双远端：GitHub（主）+ 自建 Gitea（镜像），推送两端 | 2026-10-23 立项建仓 |

### 评审拍板（2026-10-23，原 OPEN-1~12）

| # | 决策（原问题） | 结论 |
|---|---|---|
| ADR-014 | 规则/渠道存储 | **方案 A**：v0.1 起存 SQLite，config.yaml 仅首启 seed + 引导配置；UI 从第一天可编辑；`export` 子命令反向导出 YAML |
| ADR-015 | 认证 | 单管理员 admin + bcrypt + JWT 12h（生态同款）；按人路由留 v1.0 |
| ADR-016 | Bark 范围 | v0.1 仅路由兼容（转发用户自建/公共服务）；内置 APNs 直推 v0.3 评估 |
| ADR-017 | 恢复通知 | 只发给发过对应告警的渠道（配对 dedup_key）+ rule 级 `notify_resolved`（默认 true） |
| ADR-018 | SSE 鉴权 | 5 分钟 stream_token（可刷新）；不引入内网免鉴权模式 |
| ADR-019 | 升级计时 | 持久化 `escalations` 表，重启恢复 |
| ADR-020 | 保留策略 | events 30d / notifications 90d / deliveries 30d / feedback 永久，每日清理 |
| ADR-021 | v0.1 渠道 | 8 个：wecom/dingtalk/feishu 机器人、SMTP、Telegram、Slack、Discord、通用 Webhook + `scout` 占位 |
| ADR-022 | 前端 | Svelte 5 + Vite + go:embed，暗色优先，zh/en，三页 + 登录 |
| ADR-023 | CI | GitHub Actions：lint → vet → test+coverage 门禁 → build 矩阵；tag 触发 goreleaser；Gitea 端无 CI |
| ADR-024 | 验收环境 | 局域网 ARM64 小主机双节点（端口 9080 与其他服务不冲突）承载 v0.1 端到端验收 |
| ADR-025 | MQTT 白名单 | `health/*`、`camera.added`、`camera.quality`、`storage.health.changed`；AI 侦测类走 NVR webhook 直投；实现时对 NVR `status_publisher` 再核一遍 |

### 新增要求（2026-10-23 owner 提出）

| # | 决策 | 落点 |
|---|---|---|
| ADR-026 | **SQLite 为 v0.1 唯一驱动，但存储层第一天起按 PostgreSQL 可迁移设计**：仓储走 `database/sql`（不绑 modernc API）；SQL 全 ANSI（unix-ms 整数时间戳、TEXT JSON 应用侧编解码、`RETURNING id`）；占位符写 `?` 由 rebind 层转 `$n`；迁移文件 `migrations/sqlite/` 与 `migrations/postgres/` 双目录同步维护；`storage.driver` 配置位预留（填 `postgres` 时 v0.1 fail-fast 提示未实现）。禁用 SQLite 方言函数（json_extract/strftime 等） | [data-model.md](data-model.md) §1a |
| ADR-027 | **TDD + 覆盖率门禁 ≥85% + 质量门禁**：红-绿-重构流程；`internal/` 总覆盖率 ≥85%，pipeline/rule/dispatch/store 每包 ≥80%（atomic 模式，CI 硬门禁）；golangci-lint 全套门禁（errcheck/staticcheck/revive/gosec 等）不过即拒 | [quality.md](quality.md) |
| ADR-028 | **扩展架构三轴，全部接入式**：①渠道（Channel 插件注册）②算法（Processor 插件接入管道，四道闸与 L0 自身也实现该接口）③AI（Analyzer 中间入口，L1/L2 供应商经注册 + OpenAI 兼容配置接入，永不闸门化）；另有运行时 HTTP 接入（免编译）：webhook 渠道 + `http_enrich` processor（v0.2） | [extensibility.md](extensibility.md) |
| ADR-029 | **Mesh 高可用（owner 2026-10-23："告警通知的不能挂"）**：全活无主 mesh（2–5 节点全自治 + MQTT 天然多播摄取 + webhook 多端点）+ 跨节点 claim 租约协议（通知唯一性 + 死亡接管）+ 死亡开关（peer 心跳互告 node_down，外部 watchdog 兜底全灭）+ silences 强制同步/rules drift 检测；**重复通知优于静默**；单机模式仍为一等公民（mesh 空配置）。v0.1 预留 `events.node` 与 `mesh:` 配置段，落地 v0.2 M6 | [mesh.md](mesh.md) |
| ADR-030 | **渠道凭证落库加密（AES-256-GCM）**：`internal/secret` 提供 `enc:<base64(nonce+ct)>` 封装；主密钥 `crypto.key`（base64 32 字节）配置于 config.yaml，`MIBEEBELL_KEY` 环境变量可覆盖；store 层写时加密敏感键（key/token/secret/password/webhook/url）、读时按前缀解密（任意键名的 enc: 值均可解）；无密钥 = 明文直通（向后兼容），已加密库缺/错密钥在启动 channels load 时 fail-fast；`mibee-bell encrypt-config` 子命令生成密钥 + 存量迁移（幂等）；API/日志输出仍一律 `***` 脱敏 | [data-model.md](data-model.md) §4 |
| ADR-031 | **AI 增强包 L2（openai_compat Analyzer）**：`ai.providers` 配 OpenAI 兼容端点（api_key 支持 enc: 密文）；enrich Processor（ADR-028 轴三挂点）内置调研 §6.5 五机制——日预算熔断（UTC 日计数，触顶发 `mibee-bell/ai.budget_exhausted` 内部事件走普通管道）、簇键缓存（dedup_key TTL 复用）、漏斗由四闸前置结构性保证；三铁律=默认关闭/永不闸门/2s 超时降级 L0；severity_hint 只降不升且原值入 `ai_severity_from` 标签；反馈闭环调参留 v1.0 | [extensibility.md](extensibility.md) §4 |
| ADR-032 | **AI 降级契约（不阻塞/有上限/可标注/可发现）**：analyzer 错误/超时/panic 一律降级为"零贡献"且 panic 在 analyzer 级隔离（其余 analyzer 与全部闸门照常）；每 analyzer 失败熔断器（默认 3 连败开、60s 冷却、半开试探，`ai.breaker_*` 可调）；每次降级同时落在三处——事件标签 `ai_degraded`（name:reason，reason=timeout/panic/error/breaker_open）+ 通知正文标记行 + `notifications.ai_status` 列；发现面四条（指标 bell_ai_calls_total 新 result 与 bell_ai_breaker_*、GET /api/v1/ai/status、UI 健康卡片/徽章、`ai.analyzer_degraded` 自告警事件） | [observability.md](observability.md) §1 |
| ADR-033 | **全面接入 OpenTelemetry（观测不绑架可用性）**：`otel:` 配置段（OTLP gRPC/HTTP、ParentBased 采样、W3C 传播常开）；span 树 bell.http→bell.pipeline→bell.gate/bell.ai.analyzer + bell.channel（异步投递经 remote span context 挂回原 trace）；`notifications.trace_id` + span 属性 `bell.event_id` 打通通知↔trace↔日志（slog 行自动带 trace_id）；指标保持 Prometheus 原生，由 collector prometheus receiver 汇入（Go 无官方 prom→OTLP 桥，collector 是标准汇合点）；collector 不可达只降级为"无 trace"绝不拒启 | [observability.md](observability.md) §2 |
| ADR-034 | **摄取令牌 DB 化 + Web 热管理**：webhook 摄取令牌从 yaml 静态表迁为 `ingest_tokens` 表（迁移 004），ADR-014 同款首次种子语义（yaml 只在空表时播种，此后 DB 为准）；运行期经 RWMutex 热注册表（摄取热路径读、管理 API 写），`/api/v1/ingest-tokens` 增删改**即时生效免重启**；令牌明文存库（摄取即比对键）、列表恒掩码 `***尾4`、完整值仅创建响应回显一次；token 值不可改（轮换=删+建），name/default_source 可改 | [api.md](api.md) §2.3 |
| ADR-035 | **设置中心全量 Web 化（运维项不落 SSH）**：`/api/v1/settings/{telemetry,ingest,render,retention}` 四节（snake_case DTO——config 结构体只有 yaml tag，直接吃 JSON 会静默丢下划线键）+ AI 节并入熔断钮；ingest 节改写前从**磁盘**重读 mqtt/webhook_tokens 随行保真（防进程外手改被清）；所有节落盘即回 `restart_required:true`（组装型配置重启生效是明示语义非缺陷）；唯一热项=改密码 `POST /api/v1/auth/password`（验旧bcrypt→落盘→auth.Manager 热轮换签名钥→**全部旧会话即刻失效强制重登**）；header 类凭证读侧掩码/写侧 keep-if-masked 与渠道一致 | [api.md](api.md) §2.4–2.7 |
| ADR-036 | **受控 AI 管道介入（修正 ADR-009/031 的"永不闸门"边界，owner 2026-11-04 裁定）**：AI 可作为 gate 决定**抑制/聚合/分发优先级**，但五道防线缺一不可——①`ai.gates.*` 三介入点独立开关且默认全关 ②shadow 观察模式默认开（决策只记录不执行，UI 展示"AI 本会抑制 X 条"对比统计供 owner 复核后再真介入）③设置界面高危分区红色风险提示（写明最坏后果）④fail-open（AI 超时/失败/熔断/关闭 → gate 自动旁路放行，复用 runner 既有 fail-open 语义，AI 故障不可能变成静默黑洞）⑤全量审计（每个决策含 shadow 发 `ai_gate` SSE 事件 + `bell_ai_gate_total` 指标，数据流图 AI 节点 2D/3D 实时可视化）；gate 决策用独立 DecisionQuestion（MinConfidence 0.8 高于注解层 0.7）；tier-2 仅在 tier-1 置信度不足且预算允许时介入；全关时行为与 v0.1.2 完全一致（回归钉死） | [ai-roadmap.md](ai-roadmap.md) |
| ADR-037 | **AI 注解层四扩展（rewrite/correlate/nl-query/vision-bridge，owner 2026-11-04 "都做"裁定）**：全部保持 ADR-009 注解语义——不拦截、失败降级、默认关（只读查询除外）。①rewrite：`ai.rewrite` LLM 投递前只改标题/正文，严重度/快照/ID 不动，原文永久在库，失败回退模板（`bell_ai_rewrite_total`）；②correlate：`GET /ai/correlate` 纯算法簇（时间邻近+来源/引用/去重键前缀关系）+可选 LLM 一句话注解（只喂元数据与标题，失败保算法摘要）；③nl-query：`POST /ai/query` LLM 只把问题翻译成结构化过滤器（逐项钳制），执行在 Go 侧——**模型永不接触告警内容**；④vision-bridge：http_enrich 预设机制（`enrichPresets` 纯数据，测试钉死无主机/凭证硬编码），契约文档 integrations/vision.md，NVR 侧端点由集成方实现 | [ai-roadmap.md](ai-roadmap.md) · [api.md](api.md) §2.2.x |
