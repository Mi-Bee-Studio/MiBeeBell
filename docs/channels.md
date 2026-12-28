# 渠道适配器规范（v0.3 现状；含历史设计说明）

**中文** | [English](en/channels.md)

> 原则（设计铁律 3）：**一个渠道一个文件一个接口**。渠道平台政策变化，死的只是适配器。

## 1. 插件接口

```go
// internal/channel/channel.go
type Channel interface {
    Name() string                                   // 配置里的 type 标识，如 "wecom_robot"
    Send(ctx context.Context, msg RenderedMessage) error  // 单次投递；重试由 dispatch 统一负责，适配器不做重试
    RateLimit() (burst int, window time.Duration)   // 渠道自身限频声明（令牌桶参数）
}

type Factory func(cfg map[string]string, r Renderer) (Channel, error)

// internal/channel/registry.go —— init() 自注册
func Register(typeName string, f Factory)
```

约束：

- 适配器**禁止**自己起 goroutine、写库、访问其他渠道；只做"渲染后的消息 → 该平台 API 调用"。
- 每渠道独立配置 `proxy` / `timeout`（默认 10s）——国内实例发 Telegram 走渠道级出站代理（调研 §5.4）。
- 凭证字段（key/token/secret/webhook url）由 store 层加密，适配器收到的是解密后配置。
### 1.1 渠道模式：广播渠道 vs 订阅模板渠道（v0.3，#111）

同一个 Channel 接口、注册表、适配器、凭证加密、代理、限速、健康巡检、脱敏与订阅 `Overrides` 机制；v0.3 起每个渠道显式带 `mode` 字段（DB `channels.mode` / API `Mode`，值 `broadcast` | `template`，缺省 `broadcast`，旧行迁移时按有无收件人一次性归类）：

| 维度 | 广播渠道 `broadcast` | 订阅模板渠道 `template` |
|---|---|---|
| 定位 | 规则第一层：事件→通知→群共享目的地（飞书群/企微群/邮件组等） | 按人订阅第二层：仅作个人投递的目的地模板 |
| 收件人字段 | **必填**，创建时即校验（url/chat_id/topic/to/key…） | **可空**，空值由订阅 `Overrides` 逐人提供 |
| 规则 `Channels` / `escalate_to` / 日报 / 健康巡检 | 可选 | **禁止**（校验 400 `template_channel`；巡检跳过） |
| 渠道测试 `/channels/{name}/test` | 保存即发真实测试消息 | 不适用（400 引导去订阅页测试） |
| 订阅 `Overrides` | 可选覆盖（个人另投一份，与群广播叠加） | 必须覆盖收件人（未覆盖 400 `recipient_required`；发送期 `mustRecipient` 仍兜底显式报错） |

向导只创建 `broadcast`（强制收件人必填、保存即测）；渠道页可创建 `template` 并标注「仅供按人订阅」；没有收件人字段的类型（群机器人/工单等）不能作为模板。

## 2. v0.1 渠道名单（8 个，见 decisions.md ADR-021）

| type | 渠道 | 限速声明（默认） | 备注 |
|---|---|---|---|
| `wecom_robot` | 企业微信群机器人 | 18 / 60s | 官方 20/min，留安全余量 |
| `dingtalk_robot` | 钉钉自定义机器人 | 18 / 60s | 加签（secret + timestamp） |
| `feishu_robot` | 飞书自定义机器人 | 18 / 60s | 支持签名校验（可选） |
| `smtp` | SMTP 邮件 | 6 / 60s | QQ/163/SES/Resend 通吃；正文 Markdown→HTML |
| `telegram` | Telegram Bot | 20 / 60s | 支持 per-channel proxy（socks5/http） |
| `slack` | Slack Incoming Webhook | 1 / 1s | |
| `discord` | Discord Webhook | 5 / 60s（官方 50/min） | |
| `webhook` | 通用 Webhook | 10 / 60s | JSON POST + 可选 HMAC-SHA256 签名头；国内外共用 |

## 2a. v0.2 渠道（3 个，2026-10-29 落地）

| type | 渠道 | 限速声明（默认） | 备注 |
|---|---|---|---|
| `bark` | Bark（iOS 推送） | 20 / 60s | JSON `/push`；`server` 可自建；critical → timeSensitive 级别穿透专注模式（**恢复不穿透**）；成功信封 `code==200` 自判 |
| `ntfy` | ntfy（ntfy.sh / 自建） | 12 / 60s | JSON 发布打根路径；severity→priority（info/warning→3、error→4、critical→5）+ 标签映射；**恢复恒为 priority 3 + `white_check_mark` 标签**；`token` 支持 Bearer 鉴权（受保护主题/自建鉴权） |
| `pushover` | Pushover | 60 / 60s | form-encoded `messages.json`；severity→priority（info→-1、warning→0、error→1、critical→2 emergency 附带 retry=60/expire=3600）；**恢复恒为 priority 0（绝不 emergency）**；title 50 / message 1024 截断 |

三者均支持 `proxy` 出站代理与自建服务端覆盖。

## 2b. v0.3 渠道（5 个，2026-10-30 落地——路线图渠道全部接线完毕）

| type | 渠道 | 限速声明（默认） | 备注 |
|---|---|---|---|
| `wecom_app` | 企微应用消息 | 100 / 60s | 自建应用推送成员（含微信插件）；access_token 缓存 + 40014/42001 自动刷新重试一次；`corpid`+`agentid`+`secret`，`to_user` 默认 `@all`（竖线分隔多人） |
| `twilio` | Twilio 短信 | 30 / 60s | Basic auth + form-encoded `Messages.json`；E.164 号码；**付费，建议只挂 `escalate_to`** |
| `pagerduty` | PagerDuty Events v2 | 60 / 60s | `routing_key` 走请求体；`dedup_key` 透传（PD 侧自动关联去重）；severity 直传（PD 四级与 Bell 同名）；**恢复 = `event_action: resolve`（按同一 dedup_key 关闭事故）**，无 dedup_key 的恢复无可关联→不发；**建议只挂 `escalate_to`** |
| `opsgenie` | Opsgenie | 60 / 60s | `GenieKey` 头；severity→P1（critical）/P2（error）/P3（warning）/P4（info）；告警以 `alias` = dedup_key 创建（同一告警未关闭时重复通知在 Opsgenie 侧合并计数）；**恢复 = 按 alias 关闭**（`POST /v2/alerts/{alias}/close?identifierType=alias`）；**建议只挂 `escalate_to`** |
| `line` | LINE Messaging API | 60 / 60s | Bearer token 文本 push（5000 字截断）；`to` = 用户/群组 ID |

五者均支持 `proxy` 出站代理与 `api_base` 覆盖。至此 v0.1–v0.3 路线图渠道（8+3+5 = 16 类）全部接线；加上插件渠道 `sms_aliyun` 与 `bell-forward` 共 18 个注册类型；长尾经 nikoksr/notify 兜底适配器另行扩展（外包其 Send，自控重试/审计，见调研 §2.3）。

## 2c. 插件体系渠道（#73，2026-12-15）

| type | 渠道 | 限流声明 | 说明 |
|---|---|---|---|
| `sms_aliyun` | 阿里云短信（插件试点） | 30 / 60s | Dysmsapi SendSms 签名 GET（HMAC-SHA1，纯 Go 无 SDK）；模板 `${content}` 变量=渲染标题+正文（500 字截断，恢复带【已恢复】前缀）；错误只透传 API 的 Code/Message；支持 `api_base`/`proxy`。基于插件 manifest 契约构建——见[插件开发规范](plugin-dev.md)。

## 3. 分发器职责（适配器不管的事）

1. **重试**：指数退避（1s/2s/4s/8s/16s），最多 5 次；4xx（除 429）不重试（配置错误重试也没用）。
2. **限速**：per-channel 令牌桶（参数取 `RateLimit()` 与配置较小值）。
3. **审计**：每次尝试落 `deliveries`（状态/attempt/响应码/错误摘要）。
4. **健康探测**：连续 5 次失败 → `channels.health_status=degraded` → UI 标记 + 可选通知管理员"该换渠道了"（调研战略报告原则 5：默认配置永远 ≥2 渠道）。
5. **日预算**：付费渠道按 `daily_budget_events` 熔断（触顶 → 跳过并记审计，不阻塞其他渠道）。

## 4. 消息渲染（render 包）

- 模板矩阵：`(severity × channel_family × lang)`；内嵌 zh-CN / en-US 两套，缺省回落 zh-CN。
- 渠道家族差异：IM 类用各自 Markdown 方言（企微 markdown / 钉钉 markdown / 飞书 post / TG HTML）；SMTP 用 HTML；webhook 用结构化 JSON。
- 通知必含：标题（severity 图标 + camera_name/zone + 事件摘要）、正文、快照缩略图（`snapshot_url` 存在且渠道支持时）、时间戳（RFC 3339 + 本地时区）、来源标识（MiBeeBell footer + rule 名）。
- **标题前缀**：故障 = `<图标>【<级别>】<原标题>`（如 `❌【错误】`、`🚨【CRITICAL】`）；**恢复 = `✅【已恢复】` / `✅【RESOLVED】`**——不再沿用故障的级别图标（以前"心跳恢复"会以 `❌【错误】` 发出，Alertmanager 的 resolved 与 firing 标题完全相同，推送端无法区分）。来源标题自带的 `【…】` 标签（`【生产】`、`【P1】`）是内容，原样保留；只有渲染器自己的级别/恢复前缀在重渲染时会被识别去重。
- **恢复的投递约定**（`RenderedMessage.Resolved`）：severity 字段保留原告警级别（说明"什么恢复了"），但渠道不得按故障处理——推送类恒为普通优先级（不 emergency、不穿透专注模式），事故类按 `dedup_key` 关闭（PagerDuty resolve / Opsgenie close），见 §2a/§2b 表。
- **webhook 载荷**（`POST` JSON，可选 `X-MiBeeBell-Signature: sha256=<HMAC>`）：

  | 字段 | 说明 |
  |---|---|
  | `title` / `body` | 渲染后的标题与正文 |
  | `severity` | 原告警级别（恢复也保留） |
  | `resolved` | `true` = 恢复通知 |
  | `dedup_key` | 故障↔恢复配对键（与摄取侧同一去重键） |
  | `event_id` | 触发该通知的事件 id |
  | `lang` / `snapshot_url` | 渲染语言 / 快照地址 |

- v0.1 模板固定内置；模板市场（自定义模板）v0.3。

## 5. 新增渠道流程（贡献者视角）

1. `internal/channel/<name>/` 新建包，实现 `Channel` + `init()` 注册；
2. `config.yaml` 的 `channels:` 段加一段配置即可启用——**不改核心代码**；
3. 单测：httptest 模拟平台 API（成功/限流/4xx 三例）；
4. 文档表格补一行（限速声明 + 凭证字段）。

## Bell 联邦转发（bell-forward，联邦 M0）

成员站 → 聚合站的上报渠道：把**已通知的事件**以平铺 webhook 载荷 POST 到聚合站摄取地址
（联邦元数据 `version/origin/site/forwarded_at` 作为附加顶层键随行，摄取端自动忽略）。聚合站零改动；限速 30/min；出站代理可选。

- 配置：`url`（必填）、`site`（站名，进 dedup_key 前缀与信封，默认 `bell`）、
  可选过滤 `source`/`type`/`severity_gte`/`tags`/`expr`（与规则同语法，留空 = 全转；
  非法表达式构建即报错，失败封闭不转发）、`proxy`；
- 语义：`dedup_key` 带站点前缀防跨站互撞；恢复随故障转发（聚合站事件型渠道照常关单）；
  来源 `bell-*` 的事件不再转发（防回环，静默跳过）；
- 聚合站接入全流程见 [multi-tenant.md](multi-tenant.md) 联邦节。

## 渠道自动巡检（P0-2，默认关）

设置 → 系统与留存 → 渠道自动巡检（`health_check:` 节）。启用后按间隔对每个 enabled 渠道发送巡检消息（与手动「测试」同路径，标题带 🩺 标记）；ok↔degraded 翻转产生 `mibee-bell/channel.unhealthy` 自告警（dedup key `channel-unhealthy-<名>` 配对 resolved），健康态写 `channels.health_status`（投递路径同样维护该列）。指标 `bell_channel_checks_total{channel,result}`。

## 通用 URL 导入/导出与脚本通知（#129）

- Channels 页「导入 URL」或 `POST /api/v1/channels/import` 接受每行一条 Apprise / Shoutrrr / `bell://` URL（`discord://`、`slack://`、`tgram://`、`ntfy://`、`bark://`、`pushover://`、`smtp://`、`webhook://`、`feishu://`、`wecom://`、`dingtalk://`、`line://`、`twilio://`、`pagerduty://`、`opsgenie://`）；不支持的 scheme 进入报告 `unsupported` 而不静默丢弃。
- `GET /api/v1/channels/export?include_secrets=1` 导出 `bell://<type>?k=v` 往返格式；默认掩码凭据字段。
- `POST /api/v1/channels/{name}/notify`（CLI `mibee-bell notify`）按任意标题/正文/级别经渠道发送；`mibee-bell import <file>` 支持渠道 URL 清单、规则包、Alertmanager、Grafana OnCall、Opsgenie 导入并输出可读未支持清单（见 [automation.md](automation.md)）。
