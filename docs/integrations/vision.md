# MiBeeNvr Vision 桥接（AI 检测结果打标）

**中文** | [English](../en/integrations/vision.md)

> ai-roadmap v0.2.x `vision-bridge`。Bell 侧已就绪：任何 HTTP 服务只要
> 说 Bell 的打标契约（http_enrich），就能把 AI 检测结果（人形/车形类别、
> 置信度等）作为标签注进通知——本文件同时是该契约的对接规范。

## 架构（松耦合，双向各自独立演进）

```
MiBeeNvr（事件源）                你的打标服务                 MiBeeBell
  │ 告警事件 ──webhook 摄取──────────────────────────────────▶ │
  │                                                            │ pre_dispatch:
  │                              ◀── POST 事件 JSON ──────────│ http_enrich
  │（NVR/Vision 检测）             ── {"tags":{...}} 返回 ───▶ │ 标签并入通知
```

- Bell **不感知** NVR 内部 API：打标服务是一个独立的 HTTP 端点（可以是
  NVR 侧自带的小适配器，也可以是你自己写的任何服务），它决定如何取检测
  结果——查 NVR、查帧、查缓存都行。
- Bell 侧配置零代码：设置 → AI → HTTP 打标服务 →「从预设新建」选
  `MiBeeNvr AI 检测打标`，填入你的端点地址与凭证即可。

## 打标契约（与 http_enrich 一致，ADR-028 运行时接入轴）

**请求**（Bell → 你的服务，POST，事件信封）：

```json
{
  "source": "mibee-nvr",
  "source_ref": "cam-01",
  "type": "motion.person",
  "severity": "warning",
  "title": "客厅 移动侦测：人员",
  "body": "…",
  "dedup_key": "mibee-nvr/motion.person/cam-01",
  "tags": { }
}
```

**响应**（你的服务 → Bell，`200` + JSON，≤ 配置超时秒数）：

```json
{
  "tags": {
    "vision_class": "person",
    "vision_confidence": "0.92",
    "vision_snapshot": "https://…/frame.jpg"
  },
  "summary": "AI 判定：1 名人员，置信度 0.92"
}
```

- `tags` 逐键并入事件标签（通知正文/规则匹配可见）；`summary` 可选，
  会作为 AI 摘要优先展示。
- 非 200 / 超时 / 非法 JSON = 该次打标静默跳过（**注解失败不拦通知**，
  与 ADR-009 一致）。
- 鉴权由你定义（如 `Authorization: Bearer <token>` 头），在服务的
  headers 里配置——**凭证只存你的 Bell 本地**。

## NVR 侧实现建议（给 NVR/集成方）

1. 暴露 `POST /api/bell/enrich`（路径自定义）：收事件 JSON，按
   `source_ref`（相机 id）查询该时间点的检测结果，映射成上面的响应。
2. 检测数据源不限：MiBee Vision 的结构化事件、NVR 侧快照+分类器、
   第三方 CPAI 均可——契约只约束 HTTP 形状。
3. 响应务必快（建议 <2s）：打标在 pre_dispatch 阶段同步执行，超时即跳过。

## 示例规则用法

打标就位后，规则即可按标签路由，例如「AI 判定人员且置信度 ≥0.9 → 飞书
快通道」：规则匹配类型 `motion.person`，渠道选飞书；进阶（按标签条件路由）
在路线图 v0.3 的规则表达式中。
