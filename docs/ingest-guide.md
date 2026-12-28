# MiBeeBell 接入指南（事件怎么进 Bell）

**中文** | [English](en/ingest-guide.md)

> **令牌获取**：摄取令牌在 Bell 设置页「摄取令牌」管理（或 `POST /api/v1/ingest-tokens`），增删**即时生效**。**首装即有内置默认令牌 `mibee`**（只讲 MiBee 内部信封协议），登录后在设置页点「显示完整 URL」即可取回接入地址；`config.yaml` 的 `ingest.webhook_tokens` 仅首次启动播种用（ADR-034）。

> 面向接入方：任何监控/告警系统、脚本、IoT 服务。端点契约细节见 `docs/api.md`（摄取端点自 v0.1 起为**对外稳定契约**：字段只增不改语义）；本文回答"我这套东西怎么接"。
> 示例地址使用文档保留段 `192.0.2.10`，替换为你的 Bell 实例地址。

## 一、入口总览：一个通用 URL + 一个内部契约 URL

| 入口 | 端点 | 鉴权 | 格式 | 适用 |
|---|---|---|---|---|
| **通用智能入口** | `GET/POST /hook/{token}`（Bark 路径式再加 `/{标题}/{内容}`） | URL 内 token + **按令牌启用的协议集** | 自动识别：MiBee 信封 / Alertmanager / Grafana / PagerDuty / ntfy·Gotify / Bark / 飞书 / 企微 / 钉钉 | **一个 URL 给所有系统**——响应还按协议回写对应信封，发送方的错误处理照常工作 |
| **MiBee 内部协议** | `POST /hook/{token}`（令牌仅启用 webhook 协议） | URL 内 token | Bell 信封 JSON（纯信封，无识别） | Steward / NVR / 相机等 MiBee 系列的稳定契约；与通用入口对信封载荷等效 |
| **源心跳** | `POST /api/ingest/heartbeat/{token}` | URL 内 token | 空 body | dead man's switch（见 §四点五） |
| MQTT / 邮件 | broker 账号 / IMAP | 见 config | 生态内专用 |

摄取成功 = 入总线（响应按协议回写，Bell 系为 `202 {"event_id":...}`），**不代表已通知**（通知结果看通知历史/投递记录）——摄取与分发异步，接口永不因渠道故障 5xx。

### 通用入口怎么识别

按载荷**特征级联**判定。七种协议（MiBee 信封 / Alertmanager / Grafana / PagerDuty / ntfy·Gotify / Bark / 飞书）特征互不冲突，可同时启用共存于同一个 URL——建令牌时以**点亮标签多选**；唯一的例外是企微/钉钉：两者极简 text/markdown 字节级同形、无法在同一 URL 无歧义共存，故 UI 为**单选框二选一**（可都不选）。存量升级令牌若同时启用了两者，识别按默认企微兜底并在事件上打 `compat.ambiguous` 标签，编辑令牌保存后即收敛。`at`/`link`/`actionCard`/`feedCard` 判钉钉、`news`/`template_card` 判企微、URL 带 `?timestamp=&sign=` 判钉钉加签。

未启用的协议按该协议自己的信封报错（`protocol_disabled`）。给 Grafana 的令牌就只勾 grafana，给钉钉加签机器人的令牌选 dingtalk 并配 `bot_secret`，互不串道。**钉钉加签发送方注意**：发送方工具通常在 URL 后追加 `&timestamp=…&sign=…`，请把机器人 webhook 填成 `/hook/{令牌}?`（末尾带 `?`），追加参数才会落进 query 被校验。

## 二、MiBee 内部协议：Bell 信封契约

```bash
curl -X POST "http://192.0.2.10:9080/hook/<你的token>" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"error","title":"客厅摄像头离线",
       "body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom",
       "tags":{"site":"home"},"resolved":false,
       "dedup_key":"myapp/device_lost/cam-livingroom"}'
```

同一信封发给 `/hook/{token}` 效果完全一致（信封识别在级联首位，内部发送方永不被误判）。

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
| **Prometheus / Alertmanager** | alertmanager.yml 加 `webhook_configs: - url: http://192.0.2.10:9080/hook/<token>` | **零改造**（firing/resolved 自动配对） |
| **Grafana**（统一告警） | Contact point 类型选 **webhook** 指向 `/hook/<token>`（或选 Alertmanager 类型——同形载荷归 Alertmanager 解码，效果一致） | **零改造** |
| **一切内置 "Send to PagerDuty" 的工具** | 把 PD URL 换成 `http://192.0.2.10:9080/hook/<token>` | 改个 URL（`trigger/resolve` 经 `dedup_key` 自动配对，`acknowledge` 记 info 不打扰） |
| **ntfy / Gotify 桥** | ntfy JSON（含 `topic`）或 Gotify（`title/message/priority`）POST 到 `/hook/<token>`；ntfy 头模式（纯文本 + `X-Title` 等头）同样受理 | 改个 URL |
| **Bark 存量脚本** | 把原 `api.day.app/yourkey` 换成 `http://192.0.2.10:9080/hook/<令牌>`（`yourkey` = 你的 Bell 令牌） | 改个 URL |
| **发往飞书/企微/钉钉群机器人的存量脚本** | 把机器人 webhook 换成 `/hook/<token>`（响应仍按平台信封回写；钉钉加签末尾带 `?`） | 改个 URL；钉钉加签模式配 `bot_secret` |
| **任意脚本 / cron / CI** | curl POST 信封（上文模板；severity 容忍 crit/down/fatal/sev1/… 同义词） | 一行 |
| **Zabbix 6+** | 部署 `deploy/zabbix/`（官方 media 脚本，Zabbix 侧打包） | 一次配置 |
| **Uptime Kuma / PRTG / syslog / SNMP trap** | 薄适配层映射成信封再 POST | 一个十几行的转换脚本 |

> 适配层不需要部署在 Bell 旁——任何能同时访问源系统和 Bell 的机器均可；Bell 只认到达的载荷。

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
        "http://192.0.2.10:9080/hook/<你的token>", body,
        {"Content-Type": "application/json"}))
```

## 四、验证与排障

```bash
curl http://192.0.2.10:9080/healthz                       # 存活
# 事件是否入库：登录后
curl -H "Authorization: Bearer $TOKEN" "http://192.0.2.10:9080/api/v1/events?source=<你的source>&limit=5"
# 令牌错了 → 404；格式错（如 severity 越界）→ 400；协议未启用 → 403（IM 机器人信封内报错）
# 进去了但没通知 → 查规则是否匹配该 source/type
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

## 五、v0.2.x → v0.3 迁移（breaking）

- 五个免鉴权全局端点与三个固定机器人路由**已删除**：`POST /api/ingest/{alertmanager,pagerduty,simple,grafana}`、根路径 Bark 路由、`/api/ingest/{feishu,wecom,dingtalk}-bot/{token}`——一律改发 `/hook/{token}`（对应协议在该令牌上启用即可，载荷与响应形状完全不变）
- `config.yaml` 的 `ingest.{alertmanager,pagerduty,simple,grafana,bark_compat}` 开关键失效（忽略不报错）
- Bark 存量脚本：`api.day.app/<key>/...` → `http://<bell>/hook/<令牌>/...`
- 令牌协议集：升级时存量令牌自动回填为全协议（行为不变）；新令牌默认只启用 `webhook`

## 七、扩展入口（新增协议接入清单）

新增协议的完整清单见 [extensibility.md §7](extensibility.md#7-新增协议接入清单v03issue124)：解码器 → protocol 枚举 → 响应信封 → 特征检测（歧义必须显式 fallback）→ 令牌协议集门禁 → 指标与测试 → 文档；巡检/心跳/静默等配套入口共用 `/hook/{token}` 与 `/api/ingest/heartbeat/{token}`，不新增私有旧端点。

## 八、心跳计划（#128）

`/api/ingest/heartbeat/{token}` 除固定超时 `heartbeat_timeout_s` 外，令牌可配置 `heartbeat_schedule`（`cron:0 9 * * *`、`oncalendar:*-*-* 09:00:00`、`daily`/`hourly`/`weekly`、`interval:30m`）、`heartbeat_timezone`、`heartbeat_grace_s`、`heartbeat_missed_n`、`heartbeat_source_ref`。首次心跳前保持 unknown 不告警；状态机 unknown→healthy→late→down→recovered，超时与恢复共用 `{source}/heartbeat.timeout` dedup_key；宽限期/错过 N 次容忍抖动；总线满时先确认入队再改状态，不脱节。
