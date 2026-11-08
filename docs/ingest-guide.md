# MiBeeBell 接入指南（事件怎么进 Bell）

**中文** | [English](en/ingest-guide.md)

> **令牌获取**：通用 webhook 令牌在 Bell 设置页「摄取令牌」管理（或 `POST /api/v1/ingest-tokens`），增删**即时生效**；`config.yaml` 的 `ingest.webhook_tokens` 仅首次启动播种用（ADR-034）。

> 面向接入方：任何监控/告警系统、脚本、IoT 服务。端点契约细节见 `docs/api.md`（摄取端点自 v0.1 起为**对外稳定契约**：字段只增不改语义）；本文回答"我这套东西怎么接"。
> 示例地址使用文档保留段 `192.0.2.10`，替换为你的 Bell 实例地址。

## 一、四个摄取入口总览

| 入口 | 端点 | 鉴权 | 格式 | 适用 |
|---|---|---|---|---|
| **通用 webhook** | `POST /api/ingest/webhook/{token}` | URL 内 token（配置 `ingest.webhook_tokens`，每个 token 绑定一个 `source`） | Bell 信封 JSON | 自研系统、脚本、任何能 POST JSON 的东西 |
| **Alertmanager 兼容** | `POST /api/ingest/alertmanager` | 无（内网暴露面，需开启 `ingest.alertmanager: true`） | Prometheus Alertmanager webhook 原生 JSON | **Prometheus / Alertmanager / Grafana 零改造** |
| **PagerDuty Events v2 兼容** | `POST /api/ingest/pagerduty` | 无（需开启 `ingest.pagerduty: true`） | PagerDuty Events API v2 原生 JSON | **一切内置"Send to PagerDuty"的工具**（NetApp/OpenSearch/…）零改造；Opsgenie 迁移落点 |
| **简单 JSON**（ntfy/Gotify 形） | `POST /api/ingest/simple` | 无（需开启 `ingest.simple: true`） | `{title,message,priority,tags}` 宽容别名 | homelab 桥接生态零改造 |
| **Grafana 原生** | `POST /api/ingest/grafana` | 无（需开启 `ingest.grafana: true`） | Grafana 统一告警/旧版面板告警双形状 | **Grafana 免配 Alertmanager contact 直连** |
| **Bark 兼容路由** | `GET/POST /{key}`、`/{key}/{title}/{body}`、`POST /{key}`(JSON) | key 即标识（`ingest.bark_compat: true`） | Bark 参数 | **存量 Bark 生态**（NAS/Docker 通知脚本）零改造迁入 |
| **MQTT** | `{prefix}/health/+`、`{prefix}/event/+` | broker 账号 | mibee-nvr 主题白名单 | MiBee NVR（生态内专用） |

摄取成功 = **202 `{"event_id":...}`**，只代表入总线，不代表已通知（通知结果看通知历史/投递记录）——摄取与分发异步，接口永不因渠道故障 5xx。

## 二、通用 webhook：Bell 信封契约

```bash
curl -X POST "http://192.0.2.10:9080/api/ingest/webhook/<你的token>" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"error","title":"客厅摄像头离线",
       "body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom",
       "tags":{"site":"home"},"resolved":false,
       "dedup_key":"myapp/device_lost/cam-livingroom"}'
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `type` / `title` | 至少其一 | 事件类型 / 标题（title 缺省取 type） |
| `severity` | 否 | `info\|warning\|error\|critical`，缺省 warning |
| `body` | 否 | 正文 |
| `source_ref` | 否 | 事件主体标识（冷却维度之一） |
| `tags` | 否 | 任意 k/v，规则可按子集匹配路由 |
| `resolved` | 否 | `true` = 恢复事件（跳过去抖/冷却、取消升级链与冷却延期补发） |
| `dedup_key` | 否 | 缺省自动 `source/type/source_ref`；**firing 与 resolved 用同一 key 即可配对关单**（Alertmanager groupKey 语义） |
| `lang` | 否 | 通知语言：`zh-CN`（缺省）/ `en-US`。**按发送方声明**——多团队共用一个 Bell 时各团队可各要各的语言；未声明则用全局 `render.default_lang`，未知值回落 `zh-CN` |

**多项目共用与路由隔离**：每个接入方发一个独立 token，token 绑定 `source`（如 `mibee-steward` / `mibee-nvr`）。Bell 规则按 `source` 匹配路由——不同项目可同机共用而互不串道（事件、静默、规则、升级全部按 source 分域）；通知语言同理按事件 `lang` 分域。

## 三、业界系统适配矩阵

| 系统 | 接法 | 改造成本 |
|---|---|---|
| **Prometheus / Alertmanager** | alertmanager.yml 加 `webhook_configs: - url: http://192.0.2.10:9080/api/ingest/alertmanager` | **零改造**（firing/resolved 自动配对） |
| **Grafana**（统一告警） | Contact point 选 **Alertmanager** 类型指向同一 URL | **零改造** |
| **任意脚本 / cron / CI** | curl POST 通用 webhook（上文模板；severity 容忍业界同义词 crit/down/fatal/sev1/…） | 一行 |
| **Zabbix 6+** | 部署 `deploy/zabbix/`（官方 media 脚本，Zabbix 侧打包） | 一次配置 |
| **Bark 生态存量脚本** | 把原 `api.day.app/yourkey` 换成 `http://192.0.2.10:9080/yourkey` | 改个域名 |
| **Zabbix / PRTG / Uptime Kuma / 企业微信机器人格式等** | 薄适配层：脚本/中间件把各家 JSON 映射成 Bell 信封再 POST 通用 webhook | 一个十几行的转换脚本（字段映射：各家 severity/title/body → 信封三件套 + dedup_key） |
| **syslog / SNMP trap / 邮件解析** | 同上，先落转换层 | 同上 |

> 适配层不需要部署在 Bell 旁——任何能同时访问源系统和 Bell 的机器均可；Bell 只认到达的信封。

### 薄适配示例（Uptime Kuma → Bell，Python 十行）

```python
# Uptime Kuma 的 webhook payload -> Bell 信封
import json, urllib.request
def handler(payload):  # 挂在任意小服务/云函数上
    body = json.dumps({
        "type": "uptime_monitor", "severity": "error" if payload["heartbeat"]["status"] == 0 else "info",
        "title": f'{payload["monitor"]["name"]}: {"DOWN" if payload["heartbeat"]["status"] == 0 else "UP"}',
        "source_ref": payload["monitor"]["name"],
        "resolved": payload["heartbeat"]["status"] == 1,
    }).encode()
    urllib.request.urlopen(urllib.request.Request(
        "http://192.0.2.10:9080/api/ingest/webhook/<你的token>", body,
        {"Content-Type": "application/json"}))
```

## 四、验证与排障

```bash
curl http://192.0.2.10:9080/healthz                       # 存活
# 事件是否入库：登录后
curl -H "Authorization: Bearer $TOKEN" "http://192.0.2.10:9080/api/v1/events?source=<你的source>&limit=5"
# 令牌错了 → 404；格式错（如 severity 越界）→ 400；进去了但没通知 → 查规则是否匹配该 source/type
```

管理端日志（fnOS 部署）：`/var/log/apps/mibee-bell.log`。

## 四点五、源心跳监护（dead man's switch）

事件推送回答「出了什么事」，心跳回答「**源头还活着吗**」——设备离线往往什么都不再推送，恰恰是最该告警的时刻。

1. 给摄取令牌设超时（设置 → 摄取令牌 → 编辑 → 心跳超时，如 `300` 秒；API `PUT /api/v1/ingest-tokens/{id}` 带 `heartbeat_timeout_s`）；
2. 发送端按 **超时的 1/3~1/2** 节奏定期打点（cron/systemd timer 皆可）：

```bash
# crontab：每 2 分钟心跳一次（对应超时 300s）
*/2 * * * * curl -s -X POST http://192.0.2.10:9080/api/ingest/heartbeat/<令牌> >/dev/null
```

3. 超过阈值未心跳 → Bell 自动生成一条 `heartbeat.timeout`（error 级，`source` = 令牌绑定源）**走正常管道**——按该源的规则路由、可被静默、恢复时自动配对 resolved；首次心跳前不告警（无基线）。

判读：`404` = 令牌写错；`429` = 打点过频（>0.5/s）；通知中心搜 `heartbeat` 看历史超时。

## 五、PagerDuty v2 端点要点

`POST /api/ingest/pagerduty`（`ingest.pagerduty: true` 开启），载荷形状对齐
`events.pagerduty.com/v2/enqueue`：

- `event_action`：`trigger` → 告警；`resolve` → 恢复（与 trigger 同
  `dedup_key` 自动配对）；`acknowledge` → 记为 info 级、带 `pd_action` 标签
  （可见但不打扰）
- `payload.severity` 四级词汇与 Bell 一致直映射；`payload.summary/source` →
  标题/SourceRef；`payload.custom_details` 浅层展开为 `pd_detail_*` 标签；
  `images[0].src` → `snapshot_url`
- 响应 202 带 PD 兼容的 `{"status":"success","dedup_key":...}`
- Bell 侧 `source` 固定为 `pagerduty`（路由/静默/隔离按 source 分域）

## 六、简单 JSON 端点要点

`POST /api/ingest/simple`（`ingest.simple: true` 开启）。字段宽容：正文取
`message`/`body`/`text` 之一，`title` 缺省 "notification"；severity 优先级 =
显式 `severity` > `tags` 中的级别词（ntfy 惯例）> `priority`（数字 0-3→info、
4-6→warning、7-10→critical；或字符串 low/default/high/urgent/max）> info。
`topic`（ntfy 惯例）可作 `source_ref` 载体。`source` 固定为 `simple`。

## 七、Grafana 端点要点

`POST /api/ingest/grafana`（`ingest.grafana: true` 开启）。统一告警形状
（`status: firing|resolved` + `alertUid`）与旧版面板告警形状（`state:
alerting|ok` + `ruleId`）都认：`ruleTags.severity` 优先，缺省 firing→error、
no_data/execution_error→warning、其余→info；`imageUrl` → `snapshot_url`；
firing/resolved 经 `alertUid`（或 ruleId）配对。`source` 固定为 `grafana`。
