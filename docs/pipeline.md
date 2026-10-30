# 管道设计：四道闸 + L0 算法层（v0.1 设计稿，供评审）

> 管道是 MiBeeBell 的核心差异化（对 ntfy/Gotify 的"无管道"正面差异化，见调研 §8.8）。
> 设计原则：**全部纯函数 + 显式状态**，可表驱动测试；状态只依赖 SQLite 与内存窗口。

## 1. 事件规范化（进入管道前）

各摄取源统一产出 `model.Event`（字段见 [data-model.md](data-model.md) §2）。规范：

- `dedup_key` 默认 `source + "/" + type + "/" + source_ref`；Alertmanager 事件取其 `groupKey`。
- `severity ∈ {info, warning, error, critical}`，映射表内置于各 ingest 适配器（如 NVR `health.lost → error`）。
- `resolved` 事件：Alertmanager `status=resolved`、NVR `health.restored`、自定义 payload 带 `"resolved": true` 或同 `dedup_key` 且 `type` 后缀 `.restored`。

## 2. 四道闸（顺序固定）

### 2.1 silence（静默）— 最先执行

维护窗口内的事件直接入库标记 `silenced`，不产生通知。

| 维度 | 设计 |
|---|---|
| 匹配器 | `match`（source/type/tags 子集匹配，同规则语法）+ 时间窗（`starts_at`~`ends_at`，或 cron 表达式周期窗口，如 `0 2 * * *` 每晚 2-3 点） |
| 创建途径 | REST API（一键静默：按 dedup_key 生成 1h 静默）、Web UI、Scout 通知按钮（v0.2） |
| 恢复事件穿透 | `resolved` 事件**不受静默影响**（恢复必须可见，否则静默期结束时会有一波假告警） |

### 2.2 dedup（去抖聚合）

窗口内相同 `dedup_key` 的事件合并为**一条**通知，正文追加 `×N 次`；首条即发（低延迟）。汇总补发（`dedup_mode: first|summary|both`）**未实现**，当前恒为 `first` 行为（v0.1 实测口径）。

- 窗口默认 60s（rule 可覆盖）；窗口状态在内存（进程重启丢失 = 最多重发一条，可接受，不落库）。
- 聚合计数落 `events.dedup_count`，供 UI 显示"该摄像头 1 小时内离线 12 次"。

### 2.3 cooldown（冷却）

per `(rule × source_ref)` 的 anti-flap 窗口：窗口内重复事件**只更新计数不重发**（与 dedup 的区别：cooldown 作用于"已发过通知后的复发"，窗口默认 5m，NVR `health.alerts.cooldown=5m` 与 Steward `notification_rules.cooldown_minutes` 同语义）。

- `last_triggered_at` 落 rules 关联状态表（重启后冷却仍有效）。
- 恢复事件**永不冷却**，立即放行（与 NVR/Steward 先例一致）。

### 2.4 escalation（升级）

`error` 级通知发出后，若规则级 `escalate_after`（**>0 才调度，无全局默认**）内未收到配对 `resolved`：

1. severity 升 `critical`，原通知追加"已升级"标记；
2. 追加发送 `escalate_to` 渠道组（付费渠道只允许出现在这里，见调研 §5.3）；
3. 升级链最多 1 跳（v0.1 不做多级升级）。

实现：`escalations` 表（`due_at`、`fired`、`cancelled`）+ 单 goroutine 每 30s 扫描；**进程重启后计时继续**（唯一持久化的管道状态）。resolved 配对 → `cancelled=1`。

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

```
事件 → [silence] → [持续N点] → [dedup + simagg] → [cooldown] → [EWMA打标] → [共因归并] → [依赖抑制]
     → 规则路由复核 → 渲染 → dispatch（escalation 计时挂起）
```

（EWMA 打标在共因归并前：先判断"这是异常频率"，再决定归并呈现方式。）

## 4. 降级与自愈

- 管道任何 stage panic → recover → 事件按"无管道模式"直发默认渠道组 + 审计事件 `pipeline_degraded`。
- L1/L2（v0.3 AI 增强包）经 `pkg/bellapi.Analyzer` 中间入口挂在 `enrich` Processor 里（v0.1 预留 no-op 实现）：AI 失败/超时 2s/日预算熔断 → 直接走 L0 模板，**事件照发**（调研 §6.1 三铁律）。
- AI 只降不升 severity；自然语言生成规则需人工确认（不做静默生效）。

## 5. 测试策略（v0.1 验收的一部分）

- 每道闸表驱动单测（命中/不命中/边界窗口）。
- 端到端压测脚本（复用 NVR `loadgen` 思路）：30s 注入 30 条同源事件 → 断言仅 1 条通知 + `×30` 计数。
- escalation：模拟重启（杀进程）后计时恢复正确。
