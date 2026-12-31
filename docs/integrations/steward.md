# MiBeeSteward 集成指南

**中文** | [English](../en/integrations/steward.md)

MiBeeSteward（现场探测 / 拨测平台）在「设置 → 通知设置」中支持把资产变化、拨测与采集器存活事件以**标准告警信封**（Webhook 渠道的 `alert` 载荷格式）POST 到外部告警中心。MiBeeBell 是它的标准接收端：Steward 负责发现与判定并投递事件，蜂铃负责去重、冷却、静默、升级与多渠道分发。

```
Steward ──POST /hook/{token} (alert 信封)──▶ 蜂铃管道 ──▶ 渠道（飞书 / QQ 机器人 / ClawBot…）
```

## 1. 在蜂铃注册摄取令牌

蜂铃 **设置 → 接入与令牌 → 新建令牌**：名称与默认来源填 `mibee-steward`，协议保持 `webhook`（MiBee 信封与标准告警信封都由该协议解码）。完整令牌只在创建时显示一次，复制备用：

```
http://<bell-host>:9080/hook/<mibee-steward 令牌>
```

## 2. 在 Steward 创建 Webhook 渠道

Steward **设置 → 通知设置 → 通知渠道 → 创建渠道**：

- **渠道类型**：Webhook
- **Webhook 地址**：`http://<bell-host>:9080/hook/<令牌>`（注意路径是蜂铃的 `/hook/<token>`，不是旧版 `/api/ingest/webhook/<token>`）
- **载荷格式**：标准告警信封（`format: alert`）
- **事件来源标识**：`mibee-steward`（可保留默认；多个 Steward 实例汇入同一蜂铃时用于区分）
- 请求头留空，启用开关打开后保存。

保存后点渠道行的「测试渠道」：Steward 发出 `type: test` 的测试通知，蜂铃通知中心应出现来源为 `mibee-steward` 的通知。

## 3. 在 Steward 配置通知规则

在同一页面切到「通知规则」→「创建规则」，按事件逐条创建：规则名称自定（如 `bell-device-lost`），**作用范围**选「全部设备」，**渠道**选上一步创建的 `mibee-bell`，**冷却时间**建议 30 分钟。需要覆盖全部 12 种事件类型：

| 事件类型 | 中文 | 级别 | 说明 |
|---|---|---|---|
| `device_lost` | 设备掉线 | error | 设备失联，按 `source_ref` 配对恢复 |
| `device_recovered` | 设备恢复 | info | `resolved: true` 且与失联同 `dedup_key` |
| `device_added` | 设备新增 | info | 新发现设备入库 |
| `device_changed` | 设备变更 | warning | 身份 / 属性变化 |
| `speaks_with_new` | 新设备会话 | warning | 被动观测到新的会话对端 |
| `listen_port_added` | 新监听端口 | warning | 设备新开监听端口 |
| `probe_failed` | 拨测失败 | error | 同一（目标 × 视角）连续 3 次失败 |
| `probe_recovered` | 拨测恢复 | info | 失败后首次成功 |
| `agent_offline` | 采集器离线 | error | 超过 10 分钟未上报 |
| `agent_recovered` | 采集器恢复 | info | 离线后恢复上报 |
| `quality_degraded` | 质量劣化 | error | 15 分钟窗相对基线劣化并经交叉确认 |
| `quality_recovered` | 质量恢复 | info | 质量劣化段结束 |

![Steward 通知规则：12 类事件全部绑定到蜂铃渠道（已脱敏）](../images/steward-notifications.webp)

> 恢复类事件的 `dedup_key` 与对应故障事件一致（例如 `device_recovered` 仍用 `mibee-steward/device_lost/<source_ref>`），蜂铃会按 `dedup_key` 与最近一次故障通知配对，使用故障命中的规则、原级别与升级目标发送「已恢复」，无需为恢复事件单独维护另一套渠道。

## 4. 告警信封契约与蜂铃路由

Steward `alert` 格式发出的字段：

```json
{
  "type": "device_lost",
  "severity": "error",
  "title": "Device Lost: cam-01",
  "body": "Device: cam-01\nIP: 192.0.2.10\n...",
  "source": "mibee-steward",
  "source_ref": "aa:bb:cc:dd:ee:ff",
  "tags": { "device_name": "cam-01", "ip_address": "192.0.2.10", "device_type": "camera" },
  "resolved": false,
  "dedup_key": "mibee-steward/device_lost/aa:bb:cc:dd:ee:ff",
  "occurred_at": "2026-08-22T00:02:43Z"
}
```

- `severity` 固定映射：`device_lost` / `probe_failed` / `agent_offline` / `quality_degraded` → error；恢复与新增 → info；身份变更 / 新会话 / 新端口 → warning；Steward 不会发 critical（升级由蜂铃侧规则与升级链负责）。
- `source_ref` 是设备稳定标识（MAC，缺失时回退 IP / 名称）；`dedup_key` 形如 `<source>/<type>/<source_ref>`，蜂铃规则按 source × 设备做冷却记账。

**蜂铃侧路由规则**（按事件分级投递，渠道按实际命名替换）：

| 蜂铃规则示例 | 匹配 | 渠道建议 |
|---|---|---|
| `steward-test` | `source=mibee-steward, type=test` | 全部渠道（飞书 + QQ + 微信 ClawBot），去重/冷却可设 0 便于反复测试 |
| `steward-device-lost` / `steward-agent-offline` | 对应类型 | 飞书 + QQ + 微信 ClawBot（关键状态类） |
| `steward-probe-failed`、恢复/变更/会话/端口/质量类 | 对应类型 | 飞书 + QQ 机器人（主推送） |
| `steward-fallback` | `source=mibee-steward` | 兜底主推送渠道，优先级数字放在具体规则之后（如 140） |

恢复类事件按 `dedup_key` 配对故障规则投递；未配对时仍可由对应 `steward-*-recovered` 规则处理。

## 5. 验证

1. Steward 渠道行「测试渠道」→ 蜂铃通知中心出现 `Test Notification`（来源 `mibee-steward`），展开后逐渠道投递明细均应为已送达；
2. 等下一次设备失联 / 拨测失败等真实事件，或触发 Steward 测试规则；在蜂铃「通知中心 → 查看全链路」中确认来源 `mibee-steward` 与命中的规则；
3. 可在 Steward 侧通知铃铛 / 通知日志看到 `sent` 记录，与蜂铃通知记录一一对应。

相关文档：[渠道说明](../channels.md) · [路由规则字段与优先级](../user-guide.md#74-接入-mibeenvr-与-mibeesteward) · [通用摄取入口](../ingest-guide.md)
