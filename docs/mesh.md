# 高可用 Mesh 设计（ADR-029）：告警中心自身不能挂

**中文** | [English](en/mesh.md)

> **状态（2026-10-23）：v0.2 M6 已落地并通过双实例真机验收**（双节点真机：互斥 ✓ / 杀主接管 ✓ / 30s 宽限后 node_down 通知送达 ✓ / 单实例 RSS ~15–21MB）。本文件其余部分保留为设计依据。
> owner 要求（2026-10-23）："这类告警通知的不能挂的。"——Bell 单点死亡 = 全生态静默，是告警系统最恶劣的故障形态（无声死亡，调研 §3.4"爆炸半径最大"的自指版本）。

## 0. 设计立场

1. **单机模式依旧是一等公民**：`mesh:` 配置段为空 = 单节点，零额外依赖（树莓派用户不受累）。
2. 目标是"**任一节点死亡，通知不中断**"，不是"零重复"。
3. **重复通知优于静默**：分区/接管窗口宁可双发，绝不漏发——告警域的正确取舍，与 README 威胁模型同列。
4. 不引入 etcd/raft 类重基建：SQLite 单机 + gossip 组网，符合生态基因（CGO-free、树莓派可跑）。

## 1. 拓扑：全活无主（active-active mesh）

```mermaid
flowchart TB
    subgraph sources[事件源 · 多播摄取]
        NVR[MiBeeNvr] -- "MQTT 天然多订阅者<br/>（发布一次，所有节点收到）" --> B1 & B2 & B3
        STE[MiBeeSteward / 任意 webhook] -- "调用方配 2+ Bell 端点" --> B1 & B2
    end
    subgraph mesh[Mesh 2–5 节点 · memberlist SWIM gossip]
        B1[Bell A 家庭主机<br/>全量管道+SQLite] <-.心跳/claim/silences 同步.-> B2[Bell B NAS<br/>全量管道+SQLite]
        B2 <-.-> B3[Bell C VPS<br/>全量管道+SQLite]
    end
    B1 & B2 & B3 --> CH[各自独立渠道配置<br/>（任一节点活着就能通知）]
```

- 2–5 节点（家庭主机 / NAS / VPS / 树莓派），**每节点完全自治**：全量管道 + 独立 SQLite + 独立渠道配置——没有"主节点"概念。
- 摄取天然多播：MQTT 是 pub/sub，NVR 发布一次全体收到；webhook 类来源把调用方（如 Steward 通知规则）配置成 2+ 个 Bell 端点即可，无单点。

## 2. Claim 协议（跨节点通知唯一性）

所有节点都收到事件、都跑管道，**通知权靠 claim 竞争**：

1. 节点决定发通知前，向 mesh 广播 `claim{dedup_key, node, lease=90s}`；
2. 其他节点收到有效租约 → 本节点只入库不投递（deliveries 记 `skipped:mesh_claim`）；
3. 租约到期且未收到 `sent` 确认 → 其余节点接管投递（**节点死亡时的通知自愈**）；
4. claim/sent 状态为内存态：节点重启最多重发一条（与 dedup 窗口同哲学，不落库）。

## 3. 死亡开关（dead man's switch）

- 节点间心跳：memberlist SWIM（默认 1s probe / 5s suspicion / 二次确认）。
- peer 确认死亡 → 幸存者发 **`bell.node_down`（critical）**事件走自己的渠道；恢复发 `bell.node_up`（info）——"看门狗互相咬"。
- 误报抑制：node_down 延迟 30s 且需第二 peer 佐证（网络分区两侧各活着时互不冤告）。
- **全灭兜底**（mesh 自己也全挂）：外部监控服务上加定时探测任务（dead man's switch 三指标先例），经独立渠道告警；Scout 端直连检测列 v0.3。

## 4. 数据一致性分级（不同步的东西决定 mesh 是不是摆设）

| 数据 | v0.2 mesh | v1.0 联邦 |
|---|---|---|
| **silences** | **必须同步**（不同步 = 静默失效：A 节点静默、B 节点照发） | 同 |
| rules / channels | 各节点独立 + **drift 检测**（不一致时 UI 警示 + node 内建告警） | 版本向量同步 |
| events / deliveries | 各自留存（历史分片可容忍，`events.node` 列标记处理节点） | 联邦汇聚（家庭各节点 → 中心）可选 |

## 5. 故障矩阵

| 故障 | 行为 |
|---|---|
| 单节点死亡 | 事件照收（多播摄取）；claim 租约到期其余节点接管未完成通知；node_down 告警 |
| 网络分区 | 两侧各自投递（**重复优于静默**）+ 双 peer 佐证机制抑制 node_down 误报 |
| 全部死亡 | 外部 watchdog 兜底告警 |
| 单节点 SQLite 损坏 | 节点自治：其余节点不受影响；损坏节点从外部冷备恢复 |
| mesh 配置错误（孤岛） | 30s 内 node_down 提示（多节点静默孤岛比单机更醒目） |

## 6. 依赖与 v0.1 预留

- **memberlist**（hashicorp，MIT，纯 Go CGO-free，SWIM 实现）——通过依赖准入（quality.md §5：许可证兼容 + 维护活跃 + 必要性）。
- v0.1 已预留：`events.node` 字段；config `mesh:` 段。**v0.2 M6 实装**：memberlist 组网（自探测 UDP 端口避开 OS 保留段）+ 心跳（self 回声过滤——gossip 会回流自身成员信息，不过滤会给自己发 node_down）+ node_down/up（30s 宽限防分区误报）+ claim 租约（90s，投递前 gate 检查、授权后广播、他持有效租约记 `skipped:mesh_claim`）+ silences 同步（upsert/delete 按内容键 + join 快照）+ `/api/v1/mesh` 观测端点。
- 实测教训：memberlist 回调（NotifyMsg/NotifyJoin）在持内部锁的 goroutine 上执行，回调内同步调用 Members/SendBestEffort 会死锁——全部异步派发。
- 分期：**v1.0**（rules/channels 版本向量同步 + 联邦汇聚）。
