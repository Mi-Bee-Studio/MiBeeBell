# 扩展架构：渠道 / 算法 / AI 的接入模型（ADR-028）

**中文** | [English](en/extensibility.md)

> 设计目标（owner 2026-10-23 要求）：**功能架构灵活——新增通知渠道、新增算法、接入 AI，都走"接入"而非"改核心"**。
> 手段：三条编译期插件轴（Channel / Processor / Analyzer，init() 自注册 + 配置启用）+ 一条运行时轴（HTTP 接入，免编译）。

## 1. 扩展矩阵（谁想加什么，怎么做）

| 我想接入… | 方式 | 需要编译? | 版本 |
|---|---|---|---|
| 新通知渠道（如 WxPusher、飞书应用消息） | Channel 插件：`internal/channel/<name>/` 新包 + init() 注册 + DB 配一段 | ✅（Go 包） | v0.1 |
| 新算法/管道阶段（自定义去抖、自定义抑制） | Processor 插件：实现接口 + 注册，config 声明挂载点与顺序 | ✅ | v0.1（接口随 M3 定型） |
| AI 能力（摘要/误报分类/语义聚类） | Analyzer 接入：L2 经 OpenAI 兼容 `ai.providers` 配置即用；L1 编译期注册 | L2 免编译 / L1 编译 | L2: v0.3；接口 v0.1 预留 |
| 外部服务参与事件处理（自建打标服务） | `http_enrich` processor：POST 事件 → 返回 tags/summary（免编译） | ❌ | v0.2（M9 已实现） |
| 转发到任意 HTTP 目标 | `webhook` 渠道（免编译，配置即用） | ❌ | v0.1 |

## 2. 轴一：Channel（渠道插件）—— [channels.md](channels.md) 已详述

```go
type Channel interface {
    Name() string
    Send(ctx context.Context, msg RenderedMessage) error  // 重试/限速/审计都在 dispatch，适配器保持哑
    RateLimit() (burst int, window time.Duration)
}
func Register(typeName string, f Factory)   // init() 自注册；DB channels 表配置启用
```

## 3. 轴二：Processor（算法/管道阶段插件）

**四道闸（silence/dedup/cooldown/escalation）与 L0 算法本身就是 Processor**——核心不带任何"写死在管道里"的阶段，一切都是链上的插件。这是"算法可通过接入增加"的实现方式：

```go
// internal/pipeline/processor.go
type Stage int
const (
    StagePreRoute    Stage = iota // 路由匹配前（规范化、持续N点过滤、EWMA 打标）
    StagePostRoute                // 命中规则后（silence、dedup、cooldown）
    StagePreDispatch              // 渲染前（共因归并、依赖抑制、Analyzer 挂点）
)

type Processor interface {
    Name() string
    Stage() Stage
    // 返回 Decision 指导链的走向；ev 可就地修改（Modified=true 时下游可见）
    Process(ctx context.Context, ev *Event, st *PipelineState) (Decision, error)
}

type Decision struct {
    Drop     bool   // 静默/抑制：事件入库但不通知
    Notify   bool   // 立即放行（resolved 事件的快速路径）
    Modified bool   // 已修改 ev（计数、severity 打标等）
    Reason   string // 审计原因（落 deliveries.skipped / 事件日志）
}

func RegisterProcessor(p Processor)  // init() 自注册
```

启用与顺序（config，默认即内置顺序，可增删第三方项）：

```yaml
pipeline:
  processors:
    pre_route:    [normalize, persist_filter, ewma_tagger]
    post_route:   [silence, dedup, cooldown]
    pre_dispatch: [common_cause, dependency_suppress, enrich]   # enrich = Analyzer 挂点
```

约束（评审可加强）：

- Processor 之间**无共享可变状态**，只经 `PipelineState`（本次事件的窗口查询接口：`RecentEvents(dedup_key, window)`、`RuleState(ruleID)`）交互——保证任何顺序组合下行为可预测、可单测。
- 第三方 Processor 出错 = 该插件跳过 + 审计事件，**链继续**（与 AI 同款"增强不闸门"哲学）。
- 顺序敏感的内置四闸默认固定，config 只允许在默认链**追加**，不允许删除内置四闸（防误配静默失效）。

## 4. 轴三：Analyzer（AI 中间入口，L1/L2 统一接口）

> 位置：`StagePreDispatch` 的 `enrich` Processor 内部按注册顺序调用（有算力/预算才调）。**AI 永不闸门**（ADR-009）：Analyzer 无权返回 Drop/Notify，只能往事件上"贴东西"。

```go
// internal/ai/analyzer.go
type Analyzer interface {
    Name() string
    Tier() int                                  // 1 = 本地模型（ONNX/Ollama），2 = 云端 LLM
    Analyze(ctx context.Context, ev *Event) (Enrichment, error)
}

type Enrichment struct {
    Summary      string            // "前院 23:14 有人逗留 40 秒"（渲染时优先于人话模板）
    SeverityHint string            // 只降不升（ADR-009；AI 建议 critical→warning 需人工确认语义由 UI 标注）
    Tags         map[string]string // 语义打标（"光影误报""同簇第 3 次"）
    ClusterHint  string            // 语义聚类建议（供 dedup 增强参考，不强制）
}
```
**M10 已落地（L2）**：`ai.providers` 配 OpenAI 兼容端点（DeepSeek/通义/OpenAI/远程 Ollama），内置 `openai_compat` Analyzer（internal/ai）按需启用；api_key 支持 `enc:` 密文（M7 同款解密）。调研 §6.5 五机制在 enrich Processor 内实现、对 Analyzer 透明，当前状态：

| 机制 | 状态 | 实现 |
|---|---|---|
| 漏斗分级触发 | ✅（结构性） | 四闸+L0 在链前段，只有过闸事件才到达 AI（目标 1–5% 由管道前置保证） |
| 簇级批量推理 | ✅（简化） | 请求单位 = dedup 簇（dedup_count 入提示词；同簇上游已被闸合并） |
| 语义缓存 | ✅（v1 键缓存） | 按 dedup_key（缺省 type+source_ref）TTL 缓存复用结论；嵌入级近邻缓存待 L1 |
| 日预算熔断 | ✅ | `ai.daily_budget`（默认 100）按 UTC 日计数，触顶发 `mibee-bell/ai.budget_exhausted` 事件走管道（配规则即可收通知） |
| 反馈闭环调参 | ⏳ v1.0 | feedback API 已备（M8），L0 参数回写未做 |

三铁律落实：默认关闭（无 providers 即纯 L0）、AI 只贴标签永不闸门（enrich 无权 Drop/Notify）、2s 超时即降级 L0 模板；severity_hint 只降不升（ADR-009，原值记入 `ai_severity_from` 标签）。指标：`bell_ai_calls_total{analyzer,result=ok|error|cache_hit|budget_skipped}`。L1（本地 ONNX/Ollama HTTP）仍为编译期注册预留。
L2 接入零编译：`ai.providers` 配 OpenAI 兼容端点（DeepSeek/通义/OpenAI/远程 Ollama），内置 `openai_compat` Analyzer 按需启用；L1（本地 ONNX/Ollama HTTP）编译期注册、config 启用。日预算熔断/语义缓存/簇级批量（调研 §6.5 五机制）实现在 enrich Processor 内，对 Analyzer 透明。

## 5. 运行时轴：HTTP 接入（免编译）

1. `webhook` 渠道（v0.1）：任何 HTTP 目标当渠道。
2. `http_enrich` processor（M9 已实现，ADR-028）：`POST {url}` 事件 → `200 {"tags":{...},"summary":"..."}` 即完成外部打标/摘要（默认 10s 超时、失败跳过 fail-open、可配鉴权头；tags 追加不覆盖事件原值，summary 前置到正文）——外部用任何语言写"算法微服务"都能接入管道。配置即用：

```yaml
enrich:
  - name: cmdb
    url: http://steward:8080/api/enrich
    headers:
      Authorization: "Bearer ..."
    timeout_seconds: 5        # 默认 10，上限 30
    stage: pre_dispatch       # 默认；pre_route/post_route 可选
    # disabled: true          # 临时停用
```
3. L2 `openai_compat` provider（v0.3）：配置即用。

## 6. 反向约束（防止"灵活"变"失控"）

- 所有注册项必须在 `/api/v1/extensions` 可枚举（渠道/处理器/分析器三类 + 版本 + 来源内置/第三方），UI 扩展页可见——可审计的灵活性。
- 第三方扩展不进本仓库主干（生态内维护 own repo）；本仓库只保证接口稳定：`Channel`/`Processor`/`Analyzer` 三个接口自 v0.1 起视为**对外稳定契约**（go.mod module path 已定，第三方可 `import .../internal/...`？——**否**，internal 禁止外部 import；故接口包放 `pkg/bellapi/`，v0.1 定型）。
