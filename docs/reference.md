# 单一事实源参考表（概念 / 默认值 / 端点 / 版本 / 许可）

> v0.3（#121）：其它文档与 UI 若与本表冲突，以本表为准（并应提 issue/PR 修正文档）。

## 版本与许可

| 项 | 事实 |
|---|---|
| 当前版本 | v0.3.1（2026-12-31；相对 v0.3.0 新增 13 个渠道与恢复事件 AI 摘要等，见 CHANGELOG 与 Release Notes） |
| 许可 | **AGPL-3.0-only**（`LICENSE`；ADR-003/011）；闭源嵌入需版权方书面许可，不是第二套开源许可 |
| 管理员模型 | 单管理员（ADR-010/015）；多团队按 `source` 分域，跨站用 federation 多实例——不是多租户账号体系 |
| 渠道类型 | 31 个注册类型 = 30 个消息渠道 + `bell-forward` 联邦转发（另有历史兼容 `scout` 占位，不在 UI 显示） |
| 渠道模式 | `broadcast`（默认，收件人必填，可挂规则/升级/日报/巡检）与 `template`（仅按人订阅模板，收件人由订阅覆盖，禁止被规则/升级/日报/巡检引用） |
| 管道内置链 | 10+ Processor：ewma_tagger → 路由 → silence → persist_filter → dedup → cooldown → simagg → common_cause → dependency_suppress → enrich → dispatch（`http_enrich` 可追加） |
| AI 边界 | AI 永不闸门（ADR-036 已于 v0.3 废止）：仅注解/重写/关联/自然语言查询辅助 |

## 默认值

| 配置/字段 | 默认 | 说明 |
|---|---|---|
| `rule.cooldown_seconds` | 300 | 冷却窗口（秒） |
| `rule.dedup_seconds` | 60 | 去重窗口（秒） |
| `rule.persist_filter` | **1** | warning 及以下需 10 分钟内 N 点才通知；1 = 首条即通知（全局统一；显式调大才防抖） |
| `rule.notify_resolved` | **true** | 恢复通知（ADR-017；POST/PUT 省略默认 true，显式 false 保留） |
| `rule.priority` | 100 | 数值越小越优先 |
| `rule.escalate_after_seconds` | 0 | 0 = 不升级 |
| `history/notifications` 保留 | events 30d / notifications 90d / deliveries 30d / stale_sources 30d | `0` = 永久；`stale_sources` 清理无令牌来源 |
| `ai.daily_budget` | 0（关） | 每日 tier-2 调用预算 |
| `ai.rewrite.enabled` | false | 投递前文案重写 |
| `federation.accept.max_duration_hours` | 24 | 联邦下发静默时长上限；cron 周期窗口默认拒绝（`allow_recurring: false`） |
| `ingest token protocols` | 新建默认 `["webhook"]` | 显式集合；空集合 = 不接受任何协议（不再有「空=全协议」） |

## 端点（v0.3 摄取面）

| 端点 | 说明 |
|---|---|
| `POST /hook/{token}` | 唯一通用摄取入口（协议集合门禁，4 MiB，每令牌限流） |
| `POST /api/ingest/heartbeat/{token}` | 死手开关心跳（恢复 beat 发布配对 resolved） |
| `POST /api/ingest/federation/silence` | 联邦成员接受面（默认关闭；origin 白名单 + 时长上限） |
| 旧 `/api/ingest/webhook/{token}` | **v0.3 已删除**（404） |

## 文档地图

- API 契约：[api.md](api.md) · 管道：[pipeline.md](pipeline.md) · 渠道：[channels.md](channels.md) · 数据模型：[data-model.md](data-model.md)
- 多团队/联邦：[multi-tenant.md](multi-tenant.md) · P2（已实施）：[p2-design.md](p2-design.md) · AI：[ai-roadmap.md](ai-roadmap.md) · 决策记录：[decisions.md](decisions.md)
