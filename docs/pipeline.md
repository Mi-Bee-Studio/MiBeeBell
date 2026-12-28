# 管道设计：四道闸 + L0 算法层（v0.1 设计稿，供评审）

**中文** | [English](en/pipeline.md)

> 管道是 MiBeeBell 的核心差异化（对 ntfy/Gotify 的"无管道"正面差异化，见调研 §8.8）。
> 设计原则：**全部纯函数 + 显式状态**，可表驱动测试；状态只依赖 SQLite 与内存窗口。

## 1. 事件规范化（进入管道前）

各摄取源统一产出 `model.Event`（字段见 [data-model.md](data-model.md) §2）。规范：

- `dedup_key` 默认 `source + "/" + type + "/" + source_ref`；Alertmanager 事件取其 `groupKey`。
- `severity ∈ {info, warning, error, critical}`，映射表内置于各 ingest 适配器（如 NVR `health.lost → error`）。
- `resolved` 事件：判定只依赖事件上的显式恢复标记（payload `"resolved": true` → 事件 `resolved_at` 非空），不依赖 severity 或 type 后缀；Alertmanager `status=resolved`、Grafana `state=ok/resolved`、PagerDuty `event_action=resolve`、NVR `health.restored` 等解码器都置该标记。恢复事件按 `dedup_key` 配对新近故障通知（回溯其规则与原始 severity），**在规则匹配之前**无条件清理 dedup 窗口、取消升级计时与冷却延期；即使恢复事件 severity 为 info 不满足 `severity_gte: error` 的规则，也能完成清理并按原规则投递恢复通知。

### 1.1 规则匹配器（match + 条件表达式）

每条规则（和每条静默）的匹配器是同一套 `match` 选择器：`source` / `type` / `severity_gte` / `tags`（子集匹配，全部精确等值，留空 = 任意）**再加一个可选的 `expr` 条件表达式**，各维度之间是与关系：

```
zone = lab and severity >= warning
(source = mibee-nvr or source = mibee-steward) and zone not in (prod, dmz)
type =~ "health\..*" and not camera_name = 前院
disk_pct > 90
```

语法要点（解析器 `internal/rule/expr.go`，表驱动测试覆盖）：

- 逻辑：`and` / `or` / `not`（大小写不敏感，可用 `&&` `||` `!`），括号分组；`not` 结合最紧，`and` 次之；
- 字段：裸词 = 标签名（`zone`、`camera_name`，也接受 `tags.<key>` 形式以引用与保留字同名的标签）；保留字段 `source` / `type` / `severity` / `source_ref`（别名 `ref`）/ `title` / `body`；
- 运算：`=` `==` `!=` 精确等值；`=~` `!~` 正则（RE2，**全匹配**，即自动锚定 `^…$`）；`> >= < <=` 对 `severity` 按级别比（info < warning < error < critical），对其他字段按数值比（事件值非数字则该比较恒为假）；`in (a, b)` / `not in (a, b)` 集合成员；
- 值：裸词或单双引号字符串（`\"` `\'` `\\` 转义，其余 `\x` 原样保留以便写正则）；**缺失的标签按空串读取**（与 Prometheus/Alertmanager 语义一致：`floor = ""` 可测"无此标签"）；
- 限额：长度 ≤ 2000 字符、嵌套（括号+否定）≤ 32 层；`severity` 的值与正则在**保存时编译校验**（API 400，`bad_expr` 错误码 + 字符级位置），**求值时永不 panic**；存量非法表达式（绕过 API 直接写库等）**失败即关**——规则不命中、静默不生效，宁可少通知不可错路由。

混版本兼容（网格滚动升级 / 降级读新库）：带表达式的选择器序列化时会在 `tags` 里附加保留键 `__bell_expr__`。旧版本（不认识 `expr`）会把它当成一个不可能满足的标签 → 选择器失败即关（尤其保护静默：不会把"表达式静默"误读成"全局静默"）；当前版本读写时自动摘除该键，UI 恒不显示。


## 2. 四道闸（顺序固定）

### 2.1 silence（静默）— 最先执行

维护窗口内的事件直接入库标记 `silenced`，不产生通知。

| 维度 | 设计 |
|---|---|
| 匹配器 | `match`（source/type/tags 子集匹配 + 可选 `expr` 条件表达式，同规则语法，见 §1.1）+ 时间窗（`starts_at`~`ends_at`，或 cron 表达式周期窗口，如 `0 2 * * *` 每晚 2-3 点） |
| 创建途径 | REST API（一键静默：按 dedup_key 生成 1h 静默）、Web UI、通知按钮（v0.2） |
| 恢复事件穿透 | `resolved` 事件**不受静默影响**（恢复必须可见，否则静默期结束时会有一波假告警） |

### 2.2 dedup（去抖聚合）

窗口内相同 `dedup_key` 的事件合并为**一条**通知，正文追加 `×N 次`；首条即发（低延迟）。汇总补发（`dedup_mode: first|summary|both`）**未实现**，当前恒为 `first` 行为（v0.1 实测口径）。

- 窗口默认 60s（rule 可覆盖）；窗口状态在内存（进程重启丢失 = 最多重发一条，可接受，不落库）。
- 聚合计数落 `events.dedup_count`，供 UI 显示"该摄像头 1 小时内离线 12 次"。
- **恢复事件关闭本次发生**：同去重键的 `resolved` 到达即清掉该键的合并窗口——"故障→恢复→再故障"中的第二次故障是**新的发生**而不是重复，即使三者都落在 60s 窗口内也不会被合并吞掉（随后照常进入冷却判定，见 §2.3）。

### 2.3 cooldown（冷却）

per `(rule × source × source_ref)` 的 anti-flap 窗口：窗口内重复事件**只更新计数不重发**（与 dedup 的区别：cooldown 作用于"已发过通知后的复发"，窗口默认 5m，NVR `health.alerts.cooldown=5m` 与 Steward `notification_rules.cooldown_minutes` 同语义）。

- 进程内按 `(rule × source × source_ref)` 精确记账：同一规则下**不同设备/来源互不压制**（一条规则跨多个团队时，A 团队的第一条告警不会被 B 团队刚发过的告警吞掉；心跳超时这类不带 `source_ref` 的事件按来源区分——两个源同时掉线，两条都会到）；
- `last_triggered_at` 落 rules 关联状态表：**只有前一进程留下的锚点**在重启后继续生效（防重启刷屏）；本进程内的通过只更新各自的记账，不回压其他来源的首次告警；
- 恢复事件**永不冷却**，立即放行（与 NVR/Steward 先例一致）；
- **冷却只压重复，不吞状态变化**——窗口内被拦下的告警按"用户最后看到的状态"（该去重键最新一条通知是故障还是恢复）分三种：

| 用户最后看到 | 含义 | 处理 |
|---|---|---|
| 故障（firing） | 用户已知它在告警 → 重复 | 丢弃（只更新计数） |
| 从未通知过 | 同规则同主体的另一类告警 → 抖动 | 丢弃（anti-flap，同上） |
| **已恢复（resolved）** | **恢复后又复发**——用户以为好了，实际又坏了 | **延期到窗口结束时补发**（不丢） |

延期补发的实现：暂存到 `cooldown_deferrals` 表（按去重键一行，持久化，**重启不丢**）；同键 `resolved` 先到 → 取消（这次复发在被展示前就结束了）；到期由 runner 每 15s 扫描一次投递——补发前**重新检查静默**（窗口期间新建的维护窗口照样生效）、按当前规则重新选路，再走冷却之后的各级闸与 pre_dispatch，与实时事件同一条路。日志 `deferred re-opening delivered / cancelled / discarded`，指标 `bell_cooldown_deferrals_total{outcome=deferred|delivered|cancelled|discarded}`。典型场景：心跳源 13:29 超时 → 13:29:46 恢复 → 13:30:36 再次超时（距首报不足 5 分钟）——旧版本这条被冷却永久丢弃（看门狗每次掉线只报一次，再无补发），通知中心最后一句停在"心跳恢复"；现在它会在 13:34 前后（首报 + 5m）补发。

### 2.4 escalation（升级）

`error` 级通知发出后，若规则级 `escalate_after`（**>0 才调度，无全局默认**）内未收到配对 `resolved`：

1. severity 升 `critical`，原通知追加"已升级"标记；
2. 追加发送 `escalate_to` 渠道组（付费渠道只允许出现在这里，见调研 §5.3）；
3. 升级链最多 1 跳（v0.1 不做多级升级）。

实现：`escalations` 表（`due_at`、`fired`、`cancelled`）+ 单 goroutine 每 30s 扫描；**进程重启后计时继续**（与 §2.3 的冷却延期并列为两项持久化的管道状态）。resolved 配对 → `cancelled=1`。

**恢复也要通知到被升级惊动的人**：若该去重键当前这次发作的通知已升级（`escalate_to` 已被呼叫），它的恢复通知除规则渠道外**也投递到 `escalate_to`**——否则升级时在 PagerDuty/Opsgenie 开出的事故永远收不到关闭（事故类渠道按 `dedup_key` resolve/close，见 [channels.md](channels.md) §4）。未升级的发作，恢复只走规则渠道。升级重发同样携带源事件上下文（去重键/来源/快照），网格模式下的投递租约因此对升级也生效。

## 3. L0 算法层（纯 Go，永远在线）

> 定位：不依赖任何模型/网络的"动态管理"。v0.1 全量内置（调研 §4.11），参数全部 rule 级可覆盖。
> 架构形态（ADR-028）：**四道闸与 L0 算法统一实现 `pkg/bellapi.Processor` 接口，挂在 Processor 链上**——新增算法 = 接入新 Processor，不改核心（见 [extensibility.md](extensibility.md) §3）。

| 算法 | 位置 | 解决 | v0.1 参数默认 | 复用先例 |
|---|---|---|---|---|
| **持续 N 点过滤** | 事件计数 | 毛刺误报（单次采样跳变不通知） | N=3（仅对 `warning` 及以下生效；`error/critical` 不过滤） | — |
| **EWMA 动态基线 + 滚动 3σ** | `ingest` 打标 | 同类事件频率突增检测（如摄像头一晚掉线 50 次 = 网络问题而非 N 次独立故障） | `alpha=0.3`（NVR `ema_alpha` 语义），窗口 24h | NVR `internal/config/config_ai.go` |
| **签名相似度聚合（simagg）** | dedup 增强 | 30 秒 30 条移动侦测 → 1 条（**v0.1 验收标准**） | type+标题 token 的 Jaccard 型签名相似度，阈值 0.85，窗口 60s，仅限同 source_ref | — |
| **共因归并** | 分发前 | 一次根因（交换机断电）派生 30 条设备告警 → 归并为 1 条"区域事件" | 60s 窗口，归并键 = `tags.zone` ∨ 同 `tags.upstream` | — |
| **依赖抑制** | 分发前 | NVR 离线 → 抑制其下所有摄像头的派生告警 | 依赖拓扑 `tags.depends_on`，需显式声明（v0.1 不自动发现） | — |
| **令牌桶 + 日预算** | dispatch | 渠道限频 + 付费渠道账单保护 | 渠道自报限速；`daily_budget` 仅付费渠道必填 | — |

### 处理顺序总览

实际执行的 Processor 链分三段（`internal/pipeline/runner.go`，ADR-028：config 只能追加，不能移除内置闸门）：

```mermaid
flowchart LR
    EV[事件] --> EWMA["ewma_tagger\n(EWMA 打标, pre-route)"]
    EWMA --> ROUTE{{规则路由\n命中一条, 优先级小者先}}
    ROUTE -- "未命中: 只入库不通知" --> DONE0[/events 表/]
    ROUTE -- resolved --> RES[/恢复配对处理/]
    ROUTE --> SIL[silence]
    SIL --> L0["持续N点过滤\n(warning 及以下, 默认 N=3)"]
    L0 --> DEDUP[dedup 去重]
    DEDUP --> COOL[cooldown 冷却]
    COOL --> AIG["ai_gate_suppress\n(ADR-036, 默认关)"]
    AIG --> SIM["simagg 相似聚合"]
    SIM --> CC["common_cause 共因归并"]
    CC --> DEP["dependency_suppress 依赖抑制"]
    DEP --> ENR["enrich\n(AI 摘要/打标, 失败直通)"]
    ENR --> AG["ai_gate_aggregate\n(ADR-036, 默认关)"]
    AG --> DISP["dispatch 分发\n(令牌桶限速 + escalation 挂起)"]
    AG --> AIGD["ai_gate_dispatch\n(ADR-036, 默认关)"]
    AIGD --> DISP
    DISP --> CH[[渠道]]
```

要点（与早期设计稿的差异已按实现校准）：

- **持续 N 点过滤（L0）在规则路由之后**（post-route，取规则的 `persist_filter`），而非链首；`error/critical` 恒直通，warning 及以下同去重键 10 分钟窗口内凑满 N 点才放行；
- **silence 在路由后重查一次**（pre-route 无 silence；静默窗口匹配带规则的 match 语法）；
- **AI 管道介入三闸（ADR-036）**：`suppress` 在 post-route 尾部、`aggregate`/`dispatch` 在 pre-dispatch——**默认全部关闭**，开启前必须先跑观察模式（shadow：只记数与审计事件，不实际生效）；关闭时这三个节点零开销直通；
- EWMA 打标实际在链首（pre-route，进入路由前完成异常频率标记），供后续闸门与 UI 使用。

## 4. 降级与自愈

- 管道任何 stage panic → recover → 事件按"无管道模式"直发默认渠道组 + 审计事件 `pipeline_degraded`。
- L1/L2 经 `pkg/bellapi.Analyzer` 中间入口挂在 `enrich` Processor 里：AI 失败/超时/日预算熔断 → 直接走 L0 模板，**事件照发**（三铁律：只增强、不拦截、AI 建议永不抬升 severity）。
- AI 只降不升 severity；自然语言生成规则需人工确认（不做静默生效）。
- AI 管道介入闸（ADR-036）独立于 enrich 熔断：每个 action（suppress/aggregate/dispatch）有自己的开关、shadow 模式与统计，闸内分析器失败按 fail-open 处理（放行事件），闸的健康与计数实时暴露在 `GET /api/v1/ai/status` 的 `gates` 节与数据流图节点上。

## 5. 测试策略（v0.1 验收的一部分）

- 每道闸表驱动单测（命中/不命中/边界窗口）。
- 端到端压测脚本（复用 NVR `loadgen` 思路）：30s 注入 30 条同源事件 → 断言仅 1 条通知 + `×30` 计数。
- escalation：模拟重启（杀进程）后计时恢复正确。
