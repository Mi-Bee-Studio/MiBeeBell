# AI 能力矩阵与安全设计（ADR-036，2026-11-04 裁定）

**中文** | [English](en/ai-roadmap.md)

> 用户裁定（2026-11-04）：注解层四方向全部规划实施；新增**受控 AI 管道介入**（高危）能力——
> 修正 ADR-009 的边界（详见 decisions.md ADR-035）。每个介入点独立开关、默认关闭、
> 界面明确风险提示、shadow 观察模式先行、fail-open、全链可视化。

## 总览：AI 分层能力矩阵

| 层 | 能力 | 介入点 | 风险等级 | 默认 | 状态 |
|---|---|---|---|---|---|
| 注解（ADR-009/031/032） | 摘要 / 严重度降级提示 / 语义标签 / 聚类提示 | PreDispatch enrich | 低（不拦截） | 关 | ✅ v0.1 已落地 |
| **gate-suppress** | AI 判定误报 → 抑制通知（记录但不发） | PostRoute | **高**（丢通知风险） | **关** | ✅ 已落地（ADR-036 + bell_ai_gate_total 指标） |
| **gate-aggregate** | AI 判定同源事件 → 合并为一条 | PreDispatch | **高**（信息合并风险） | **关** | ✅ 已落地（同上） |
| **gate-dispatch** | AI 分诊决定分发优先级（critical 快通道/普通排队） | PreDispatch | 中（延迟风险） | **关** | ✅ 已落地（同上） |
| rewrite | 通知正文按渠道/接收人风格化重写 | Render 后投递前 | 低（原文保留在历史） | 关 | ✅ 已落地（`ai.rewrite`，失败回退模板原文） |
| correlate | 多事件根因关联（事件簇+一句话原因） | 只读查询 | 低 | — | ✅ 已落地（GET /ai/correlate，算法簇+可选 LLM 注解） |
| nl-query | 自然语言查询告警历史 | 只读 API | 低 | — | ✅ 已落地（POST /ai/query，LLM 只翻译过滤器不接触数据） |
| vision-bridge | MiBeeNvr AI 检测结果打标接入 | http_enrich 预设 | 低 | 关 | ✅ Bell 侧就绪（预设+契约文档 integrations/vision.md；NVR 侧端点由集成方按契约实现） |

## 受控管道介入（AI Gates）——安全设计（ADR-036）

打破"AI 永不 gate"的铁律需要五道防线，缺一不可：

1. **默认全关**：`ai.gates.*` 三个开关出厂均为 false；配置文件里不写 = 不介入。
2. **shadow 观察模式先行**：`ai.gates.shadow=true`（默认 true）时 AI 照常决策但**只记录不执行**——
   设置页展示"AI 本会抑制 X 条 / 放行 Y 条"的对比统计，owner 看过数据再决定是否真介入。
3. **每个介入点独立开关 + 界面红色风险提示**：设置页"AI 管道介入（高危）"分区，
   每个开关旁写明最坏后果（suppress=丢通知；aggregate=信息合并；dispatch=非 critical 延迟）。
4. **fail-open**：AI 超时/失败/熔断/关闭 → gate 自动旁路放行（复用 runner 既有 fail-open 语义，
   gate 永远不可能因为 AI 故障变成静默黑洞）。
5. **全量审计**：每个 gate 决策（含 shadow）发 `ai_gate` SSE 事件 + Prometheus 指标
   （`bell_ai_gate_total{action,decision,shadow}`），数据流图 AI 节点实时显示
   （2D 徽标数字 + tooltip 明细；3D 节点按介入状态着色、决策瞬间脉冲）。

### 配置形状

```yaml
ai:
  gates:
    enabled: false      # 总开关（false 时下面全部无效）
    shadow: true        # true = 只记录决策不执行（观察模式）
    suppress: false     # AI 判误报 → 抑制通知
    aggregate: false    # AI 判同源 → 合并
    dispatch: false     # AI 分诊 → 分发优先级
    min_confidence: 0.8 # gate 决策的置信度下限（高于注解层的 0.7）
```

### 决策问法（复用 L1 决策模型的 typed question 机制）

gate 用独立 DecisionQuestion：criteria 为 `suppress`（明确误报特征）/
`aggregate`（与去重键近邻事件同源）/ `dispatch_now`（需要立即送达），
MinConfidence 0.8；tier-2 云端仅在 tier-1 置信度不足且预算允许时介入。

## 落地记录

- ~~v0.2.0：gate 框架（suppress/aggregate/dispatch 三介入点 + shadow + 审计 + 可视化 + 设置 UI）~~ ✅
- ~~v0.2.x：rewrite / correlate / nl-query / vision-bridge~~ ✅ 全部落地
- ✅ 按标签条件路由的规则表达式（#31，Match.Expr 布尔语言 + 命中预览）
- ✅ nl-query 多轮追问与跨源 depends_on 关联（#89）；rewrite 按渠道差异化风格（#88）——
  原计划的「后续候选」至此全部交付，本文不再保留前瞻条目。
- 验收口径：全关时行为与 v0.1.2 完全一致（回归钉死）；任一 gate 开启后 shadow 统计可见；
  fail-open 注入演练（杀掉分析器服务，通知照发）——均已实测过（真机 shadow E2E + DNS 故障降级）。
