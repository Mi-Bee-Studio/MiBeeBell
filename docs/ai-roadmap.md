# AI 能力矩阵与安全设计（ADR-036 已废止 → v0.3 裁定：AI 永不闸门）

**中文** | [English](en/ai-roadmap.md)

> v0.3 裁定（owner 2026-12-28，选 B；issue #123）：退回 ADR-009/031 的「**AI 永不闸门**」铁律——
> AI 只做增强与辅助，**永不**抑制/合并/改变分发优先级/静默任何事件。ADR-036 的 AI 管道介入
> （suppress/aggregate/dispatch 三闸、shadow 统计、`ai.gates` 配置、`ai_gate` SSE 事件与
> `bell_ai_gate_total` 指标、设置页高危分区）已在 v0.3 全部移除。

## 总览：AI 分层能力矩阵

| 层 | 能力 | 介入点 | 风险等级 | 默认 | 状态 |
|---|---|---|---|---|---|
| 注解（ADR-009/031/032） | 摘要 / 严重度降级提示 / 语义标签 / 聚类提示 | PreDispatch enrich | 低（不拦截） | 关 | ✅ v0.1 已落地 |
| rewrite | 通知正文按渠道/接收人风格化重写 | Render 后投递前 | 低（原文保留在历史） | 关 | ✅ 已落地（`ai.rewrite`，失败回退模板原文） |
| correlate | 多事件根因关联（事件簇+一句话原因） | 只读查询 | 低 | — | ✅ 已落地（GET /ai/correlate，算法簇+可选 LLM 注解） |
| nl-query | 自然语言查询告警历史 | 只读 API | 低 | — | ✅ 已落地（POST /ai/query，LLM 只翻译过滤器不接触数据） |
| vision-bridge | MiBeeNvr AI 检测结果打标接入 | http_enrich 预设 | 低 | 关 | ✅ Bell 侧就绪（预设+契约文档 integrations/vision.md；NVR 侧端点由集成方按契约实现） |

## 安全边界（硬约束）

1. **AI 永不闸门**：AI 的产出（摘要、标签、降级提示、重写文案、根因说明、查询过滤器）只能增强展示或辅助操作；任何 AI 输出都不能 drop、延迟、合并、改优先级或静默事件。
2. **默认关闭**：`ai.rewrite` 与各 analyzer 默认关闭；`ai.daily_budget=0` 时 AI 全关，管道行为与无 AI 完全一致。
3. **降级不丢告警**：analyzer 超时/失败/熔断只丢增强；每次降级标注在事件标签 `ai_degraded`、通知 `AIStatus` 与 `GET /api/v1/ai/status`，并触发 `ai.analyzer_degraded` 自告警。
4. **只读与预算**：L2 云模型受日预算、缓存与熔断约束；nl-query 只翻译过滤器、模型不接触告警内容；correlate 只读；rewrite 原文永久留库。

## 落地记录

- ✅ v0.1：注解层（L1 本地决策模型 / L2 OpenAI 兼容）与 enrich 闸门；
- ✅ v0.2.x：rewrite / correlate / nl-query / vision-bridge 全部落地；
- ✅ v0.3（#123）：移除 ADR-036 AI 管道介入（代码、配置、API、SSE、指标、UI 与文档）；
- ✅ #31 规则表达式、#89 nl-query 多轮追问与跨源关联、#68 按渠道 rewrite 风格均已交付。
