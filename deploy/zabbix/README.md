# Zabbix → MiBeeBell

按业界惯例，Zabbix 的集成由**发送侧**完成：Zabbix webhook media type 用脚本把
事件打包成接收方格式再 POST（Zabbix 官方对 PagerDuty/Telegram/企业微信等全是
这个模式）。本目录提供官方脚本，Bell 侧不需要任何 Zabbix 相关代码。

## 安装

1. Bell 侧：在 `bell.yaml` 的 `ingest.webhook_tokens` 里登记一个 token（建议
   `default_source: "zabbix"`），使路由隔离按 source 分域。
2. Zabbix 侧（6.0+）：Administration → Media types → Create webhook：
   - Name: `MiBeeBell`
   - Parameters（顺序与脚本 `params` 键对应）：

     | Name | Value |
     |---|---|
     | bellUrl | `http://<bell>:9080/api/ingest/webhook/<token>` |
     | zbxEventId | `{EVENT.ID}` |
     | zbxTriggerId | `{TRIGGER.ID}` |
     | zbxEventSeverity | `{TRIGGER.SEVERITY}` |
     | zbxEventName | `{EVENT.NAME}` |
     | zbxEventValue | `{EVENT.VALUE}` |
     | zbxEventDate | `{EVENT.DATE}` |
     | zbxEventTime | `{EVENT.TIME}` |
     | zbxHostName | `{HOST.NAME}` |

   - Script：粘贴 `mibeebell.js` 内容。
3. 给需要告警的用户/用户组挂上该 media（SendTo 填 Bell URL 同值即可）。

## 语义

- **配对**：dedup_key = `zabbix/{TRIGGER.ID}`——problem 与 resolution 自动在
  Bell 侧配对关单（`resolved: true` 走恢复通道，跳过去抖/冷却、取消升级链）。
- **severity 映射**：Zabbix 0/1→info，2/3→warning，4→error，5→critical。
- 脚本对 Zabbix 6/7 的 webhook 环境（`CurlHttpRequest`）编写；媒体类型参数名
  可按贵司模板微调，唯一必须保持的是 `bellUrl` 与 payload 字段名。
