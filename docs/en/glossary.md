# Glossary · 术语表

The English documentation uses these terms consistently. UI labels follow the English locale of the web UI (top-right language switch).

英文文档统一使用下列术语；界面名称以 Web 界面英文语言包为准（右上角语言切换）。

| 中文 | English | Notes |
|---|---|---|
| 蜂铃 | MiBeeBell | Product name. On fnOS the desktop app is labelled "BeeBell". |
| 事件 | event | What a source sends in. |
| 通知 | notification | What the pipeline creates for an event that passes every gate. |
| 投递 | delivery | One attempt to send a notification to one channel (audited). |
| 摄取 / 入口 | ingest / ingest endpoint | `/api/ingest/...` |
| 摄取令牌 | ingest token | The credential in a webhook URL; doubles as the heartbeat credential. |
| 来源 | source | `source` field; defaults to the token's bound source. |
| 主体 / 对象 | source ref | `source_ref`: the camera / device / host the event is about. |
| 去重键 | dedup key | `dedup_key`; pairs a fault with its recovery. |
| 渠道 | channel | A delivery target (Feishu, ntfy, SMTP, webhook...). |
| 路由规则 / 规则 | routing rule / rule | Matches events to channels, with cooldown / dedup / escalation knobs. |
| 匹配器 / 选择器 | matcher / selector | `match`: source / type / severity / tags / expression. |
| 条件表达式 | condition expression | `match.expr`. |
| 命中预览 | match preview | Dry run of a rule or silence against recent events. |
| 优先级 | priority | Lower number matches first; an event takes the first matching rule. |
| 管道 | pipeline | The gate chain every event passes. |
| 闸门 | gate | One pipeline stage that may drop an event. |
| 静默 | silence | A maintenance window that suppresses matching alerts. |
| 去重 / 去抖 | dedup | Merge repeats of one dedup key inside a window. |
| 冷却 | cooldown | Anti-flap window per rule × source × source ref. |
| 冷却延期补发 | cooldown deferral | A re-opened alert held until the cooldown window ends. |
| 升级 / 升级到 | escalation / escalate to | Re-send to the escalation channels when unresolved. |
| 恢复 / 已恢复 | recovery / resolved | The paired "back to normal" event and its notification. |
| 持续 N 点过滤 | sustained-N filter | `persist_filter`. |
| 相似聚合 | similarity aggregation | `simagg`. |
| 共因归并 | common-cause grouping | `common_cause`. |
| 依赖抑制 | dependency suppression | `dependency_suppress`. |
| 心跳监护 | heartbeat monitoring | Dead man's switch on an ingest token. |
| 渠道巡检 | channel health check | Periodic test message to every channel. |
| 日报 / 定时摘要 | daily digest | Yesterday's summary sent at a set hour. |
| 通知中心 | Notification Center | Main page. |
| 数据流图 | data-flow graph | Sources → rules → channels view. |
| 初始化向导 | setup wizard | First-run guide after the password is set. |
| 管理密码 | admin password | Created on the first visit. |
| 飞牛（fnOS） | fnOS | The NAS operating system. |
| 桌面网关 | desktop gateway | fnOS's single sign-on reverse proxy. |
| 蜂探 | MiBeeScout (Scout) | The mobile app. |
| 集群 / 网格 | mesh (cluster) | Active-active HA of several Bell nodes. |
| 联邦 | federation | Bells of different admin domains forwarding to each other. |
| 分诊 | triage | AI annotation of an event. |
| 决策模型 | decision model | The embedded L1 model. |
| 降级 | degradation / degraded | AI layer failure mode: annotation missing, alert still delivered. |
| 熔断 | circuit breaker (trip) | Per-analyzer failure breaker. |
| AI 介入 | AI intervention / AI gates | Opt-in AI suppress / aggregate / dispatch gates. |
| 影子模式 | shadow mode | AI gates decide and record but do not act. |
| 保留期 | retention | How long events / notifications / deliveries are kept. |
