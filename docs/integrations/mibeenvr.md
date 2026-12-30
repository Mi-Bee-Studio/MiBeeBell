# MiBeeNvr 集成指南

**中文** | [English](../en/integrations/mibeenvr.md)

MiBeeNvr（开源 NVR）内置「告警通知」外发能力：把相机离线/画面冻结、存储健康、移动侦测、AI 事件、门铃、GB28181 告警等以 `mibee-alert/1` JSON 报文 POST 到 webhook 接收端。MiBeeBell 是它开箱即用的接收端——零转换直连。

```
NVR ──POST /hook/{token}──▶ MiBeeBell 管道 ──▶ 渠道（企微/TG/邮件…）
```

## 1. 注册摄取 token

在蜂铃 Web **设置 → 接入与令牌 → 新建令牌** 为 NVR 创建专用令牌：名称/默认来源填 `mibee-nvr`（`source` 归因到 `mibee-nvr`，后续规则按它匹配），协议保持 `webhook`；完整令牌只在创建时显示一次。全新实例也可以在 `config.yaml` 预置（仅首启种子，此后由 Web/API 管理）：

```yaml
ingest:
  webhook_tokens:
    - token: "nvr-ingest-9f3k2"     # 任意随机串，只存在 NVR 与 Bell 两侧
      default_source: "mibee-nvr"
```

NVR 侧（设置 → 通知，或 `notifications:` 配置节）把接收端指向：

```yaml
notifications:
  enabled: true
  sinks:
    - name: "bell"
      url: "http://<bell-host>:9080/hook"   # NVR 自动把令牌拼到 URL 后：/hook/<token>
      token: "nvr-ingest-9f3k2"
```

在 NVR 的 **设置 → 通知** 中编辑/新增接收端：URL 填 `http://<bell-host>:9080/hook`（NVR 自动把令牌拼成 `/hook/<token>`），令牌填上面同一个值，事件类型留空表示接收全部；保存设置后按提示重启一次 NVR 使通知配置生效。两侧 token 一致即通。NVR 面板上的「发送测试告警」按钮发送 `notify.test` 类型，绕过 NVR 侧的事件过滤直达——**但 Bell 侧的管道闸照常工作**：

- 连续相似的测试会撞 **simagg**（相似聚合）与 **dedup**（所有 `notify.test` 共用 `mibee-nvr/notify.test/system` 去重键，60s 窗）——重复测试请换标题并间隔 60 秒以上；
- `notify.test` 默认 `warning` 级，UI 手建规则的持续过滤已默认 `1`（首条即通知），正常直达；只有把规则的持续过滤调大（N 次才报）时测试才会被压。

## 2. NVR 发什么

```json
{
  "schema": "mibee-alert/1",
  "event_id": "<uuid>",
  "occurred_at": "2026-10-25T04:05:06Z",
  "type": "camera.connection",
  "severity": "error",
  "title": "Camera offline: Studio",
  "source_ref": "cam-fa049182",
  "dedup_key": "mibee-nvr/connection/cam-fa049182",
  "resolved": false,
  "snapshot_url": "http://<nvr-host>:9090/api/ai/events/42/snapshot?api_key=mbv_...",
  "tags": { "camera_name": "Studio" }
}
```

Bell 的摄取映射：`type/severity/title/body/tags` 直传；`source_ref` 直传（= 相机 ID，冷却与路由维度）；`dedup_key` 覆盖默认键；`resolved:true` 穿透去抖/冷却/静默并标记恢复。

NVR 侧配置界面（设置 → 通知）：接收端 URL 填 `http://<bell>:9080/hook`、令牌单独一栏（不回显），「发送测试告警」显示已送达/失败计数（下图中 URL 主机已脱敏）：

![NVR 告警通知接收端配置](../images/nvr-alert-sink.webp)

**事件类型词汇表**（只增不改语义；未知类型走默认规则）：

| type | 说明 | 配对 |
|---|---|---|
| `camera.connection` | 离线 / 恢复 | 同 `dedup_key`，恢复侧 `resolved:true` |
| `camera.freeze` | 画面冻结 / 恢复 | 同上 |
| `camera.stream` / `camera.quality` | 码流异常 / 画质切换 | — |
| `camera.motion` | ONVIF 移动侦测（高频，靠管道聚合） | — |
| `ai.detection` | AI 事件（带 `snapshot_url`） | — |
| `doorbell.ring` | 门铃响铃 → 接听/拒接/挂断即恢复 | 同 `dedup_key` |
| `storage.health` | 存储故障 / 恢复 | 同 `dedup_key` |
| `gb28181.alarm` | 国标设备告警 | — |
| `camera.added` | 相机接入 | — |
| `notify.test` | NVR 测试按钮 | — |

**快照链接**：`snapshot_url` 是 NVR 侧可直接 GET 的图片 URL（key 在 query 串里）。AI/门铃帧不可变可缓存；`camera.motion` 的是实时帧（拉取即最新）。所有通知渠道均可直接展示。

## 3. 推荐规则包

按事件特性分级处理：状态型要冷却+升级链，高频型要聚合，恢复型要 `notify_resolved`。以下 `CHANNEL` 换成你的渠道名。

**方式 A：REST 导入**（运行中的实例；逐条 POST，脚本循环）：

```bash
BELL=http://127.0.0.1:9080
TOKEN=$(curl -s -X POST $BELL/api/v1/auth/login \
  -H 'Content-Type: application/json' -d '{"password":"<bell管理密码>"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
CH="chat"   # ← 换成你的渠道名

post_rule() { curl -s -X POST $BELL/api/v1/rules -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d "$1"; echo; }

# 1) 相机离线：冷却 5 分钟；持续离线 15 分钟升级到 critical 渠道；恢复要通知
post_rule "{\"Name\":\"nvr-camera-offline\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.connection\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"EscalateAfterSeconds\":900,\"EscalateTo\":[\"critical\"],\"NotifyResolved\":true}"

# 2) 画面冻结：同款状态型处理
post_rule "{\"Name\":\"nvr-camera-freeze\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.freeze\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"NotifyResolved\":true}"

# 3) 移动侦测：高频——60s 去重 + 300s 冷却
post_rule "{\"Name\":\"nvr-motion\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"camera.motion\"},\"Channels\":[\"$CH\"],\"DedupSeconds\":60,\"CooldownSeconds\":300}"

# 4) AI 事件：60s 去重（快照在通知里）
post_rule "{\"Name\":\"nvr-ai\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"ai.detection\"},\"Channels\":[\"$CH\"],\"DedupSeconds\":60}"

# 5) 门铃：即时通知（无冷却）
post_rule "{\"Name\":\"nvr-doorbell\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"doorbell.ring\"},\"Channels\":[\"$CH\"],\"NotifyResolved\":true}"

# 6) 存储健康：严重且要升级链
post_rule "{\"Name\":\"nvr-storage\",\"Match\":{\"source\":\"mibee-nvr\",\"type\":\"storage.health\"},\"Channels\":[\"$CH\"],\"CooldownSeconds\":300,\"EscalateAfterSeconds\":900,\"EscalateTo\":[\"critical\"],\"NotifyResolved\":true}"
```

临时免打扰（示例：把移动侦测静默 8 小时；`daily` 每日窗口 v0.1 API 暂未暴露，静默接口当前支持绝对窗口与 `dedup_key` 快捷键两种）：

```bash
curl -s -X POST $BELL/api/v1/silences -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"match":{"source":"mibee-nvr","type":"camera.motion"},"duration":"8h","comment":"夜间免打扰"}'; echo
```

**方式 B：首启 seed**（全新实例，`rules:` 表为空时导入一次，见 ADR-014）：

```yaml
rules:
  - name: nvr-camera-offline
    match: { source: mibee-nvr, type: camera.connection }
    channels: [chat]
    cooldown: 5m
    escalate_after: 15m
    escalate_to: [critical]
  - name: nvr-motion
    match: { source: mibee-nvr, type: camera.motion }
    channels: [chat]
    dedup: 60s
    cooldown: 5m
  - name: nvr-ai
    match: { source: mibee-nvr, type: ai.detection }
    channels: [chat]
    dedup: 60s
  - name: nvr-doorbell
    match: { source: mibee-nvr, type: doorbell.ring }
    channels: [chat]
  - name: nvr-storage
    match: { source: mibee-nvr, type: storage.health }
    channels: [chat]
    cooldown: 5m
    escalate_after: 15m
    escalate_to: [critical]
```

## 4. 调参建议

- **冷却/去重键**：Bell 的冷却键是 `{rule}|{source_ref}`——同一台相机的离线和冻结互不干扰，这正是 `source_ref`=相机 ID 的意义。
- **升级链与恢复**：`resolved` 事件穿透所有闸门；若不想要"相机恢复了"的打扰，把对应规则的 `notify_resolved` 关掉（POST 默认开）。
- **突发量**：NVR 侧已有 30 条/分钟限幅；`camera.motion`/`ai.detection` 成串时管道的聚合与去重窗口是主要防线。
- **验证**：`GET /api/v1/events?source=mibee-nvr` 看摄取侧、`GET /api/v1/deliveries?notification_id=` 看渠道侧；NVR 的 `GET /api/notifications/status` 有发送计数可对账。
