# MiBeeBell 蜂铃

**中文** | [English](README.md)

<p align="center">
  <img src="web/public/favicon.svg" width="120" alt="MiBeeBell logo" />
</p>

[![CI](https://img.shields.io/github/actions/workflow/status/Mi-Bee-Studio/MiBeeBell/ci.yml?style=flat&label=CI)](https://github.com/Mi-Bee-Studio/MiBeeBell/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-00ADD8?style=flat&logo=go&logoColor=white)](https://go.dev/)
[![Svelte](https://img.shields.io/badge/Svelte-FF3E00?style=flat&logo=svelte&logoColor=white)](https://svelte.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-003B57?style=flat&logo=sqlite&logoColor=white)](https://www.sqlite.org/)
[![MQTT](https://img.shields.io/badge/MQTT-660066?style=flat)](https://mqtt.org/)
[![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat&logo=docker&logoColor=white)](https://www.docker.com/)
[![ARM](https://img.shields.io/badge/ARM-0091BD?style=flat&logo=arm&logoColor=white)](https://www.arm.com/)
[![Coverage](https://img.shields.io/badge/Coverage-85%25%2B_gate-2ea44f?style=flat)](docs/quality.md)
[![License: AGPL-3.0-only](https://img.shields.io/badge/License-AGPL--3.0--only-blue?style=flat)](LICENSE)
[![Contributors](https://img.shields.io/github/contributors/Mi-Bee-Studio/MiBeeBell?style=flat&label=Contributors)](https://github.com/Mi-Bee-Studio/MiBeeBell/graphs/contributors)

轻量自托管告警通知中心（MiBee 生态的通知中枢）：**事件进（通用 Webhook / MQTT / Alertmanager 兼容 / PagerDuty Events v2 兼容 / Grafana 原生 / 简单 JSON（ntfy·Gotify 形）/ Bark 兼容路由——七类入口见 [接入指南](docs/ingest-guide.md)）→ 去抖 / 冷却 / 升级 / 静默 → 通知出（国内外多渠道）**。

> 状态：立项于 2026-10-23；**v0.2.1 为首个公开版本（2026-12-10，见 Releases）**；**v0.3.0 为最新版本（2026-12-29，见 Releases 与 CHANGELOG）**。
> 立项依据：2026-10-22 全网调研与自建评估。

## 为什么是 MiBeeBell（生存位）

2026-10 全网调研结论（对比快照已于 2026-12 复核，范围限单二进制自托管形态）：没有任何一个开源项目同时占据以下位置——

| 能力 | ntfy | Gotify | 夜莺 | Alertmanager | **MiBeeBell** |
|---|---|---|---|---|---|
| 单二进制 SQLite，树莓派可跑 | ✅ | ✅ | ❌ 需 MySQL+Redis | ✅ | ✅ |
| 告警管道（去抖/聚合/冷却/静默/升级） | ❌ | ❌ | ✅ | ✅ | ✅ |
| 国内渠道（企微/钉钉/飞书） | ❌ | ❌ | ✅ | ❌ | ✅ |
| MQTT 摄取一等公民 | ❌ | ❌ | ❌ | ❌ | ✅ |

同时，赛道正值动荡窗口：Opsgenie 已宣布 2027-12 停服（官方只导向 Jira Service Management）、Grafana OnCall 自托管版已归档（2026-03）、PushDeer 功能停滞——**"还活着的轻量自托管告警中心"本身成了稀缺标签**。

## 设计铁律（来自竞品尸检）

1. **真自托管 = 零云依赖**：任何功能不依赖运营方云服务中转；渠道凭证全部落用户本地磁盘。本软件的每个功能在**断网、官方域名失效、公司消失**三种情况下依然完整可用。
2. **单一代码库，开源即产品**：AGPL-3.0 全量开源，无社区版/企业版双轨。
3. **渠道层可替换**：一个渠道一个文件一个接口；任何渠道平台政策变化，死的只是那个适配器，不是项目。
4. **AI 只做增强不做闸门**：L0 纯算法层永远在线；L1/L2 可插拔可关闭；降级丢的是"增强"，不丢事件。
5. **最小维护面**：不做监控、不做拨测、不做 on-call 排班、不做自研移动客户端。

## 里程碑（已交付）

| 版本 | 交付内容 | 验证方式 |
|---|---|---|
| **v0.1** | MQTT + 通用 webhook + Alertmanager 兼容 + Bark 兼容路由摄取；企微/钉钉/飞书/SMTP + Telegram/Slack/Discord 渠道；dedup/cooldown/silence；L0 算法层全量；SQLite 历史 + SSE + 嵌入式 UI（规则/渠道/历史） | 摄像头离线 → 企微/TG 收到且不重复轰炸；树莓派 3B 常驻内存 < 80MB；30 秒 30 条移动侦测 → 1 条聚合通知 |
| **v0.2** | escalation 升级链；Bark/ntfy/Pushover 渠道；通知中心 API（任意客户端可拉取通知与已读状态）；渠道级出站代理；/metrics | 外部客户端拉取到通知并可标记已读；国内实例经代理发 TG 成功 |
| **v0.3** | ✅ **已交付——三条主线**：**① 渠道（2026-10-30）**：付费 critical 通道（Twilio SMS / PagerDuty Events v2 / Opsgenie）、企微应用消息（`wecom_app`）、LINE Messaging API——共 **18 种渠道类型**（含插件体系 SMS 试点 `sms_aliyun`），见[渠道适配器规范 §2b](docs/channels.md)；**② AI 增强包**（~~L1 嵌入聚类~~ → **已提前落地为 L1 System One 决策模型：内嵌蒸馏学生 + 远端 laya 双形态**；L2 LLM 摘要走 openai_compat），外加按渠道改写风格与 nl-query 多轮追问 + 跨源 depends_on 关联（#68）；analyzer 级熔断/隔离/标注 + OTel 全链 trace（见[可观测性文档](docs/observability.md)）；**③ 摄取层重构（2026-12，Breaking）**：通用 `/hook/{token}` 单入口——一个 URL 九种载荷协议特征识别、按协议回写信封、按令牌协议集、首启播种默认令牌 + JWT 门禁 reveal；五个免鉴权全局端点与固定机器人路由**已删除**（发送方改指 /hook）；兼容机器人入口原生接管 IM 机器人 webhook（平台信封、可选签名）；见 [api.md](docs/api.md) 与[接入指南](docs/ingest-guide.md) | 国内外全渠道；海外渠道经代理真机可达（Telegram 已于 2026-12-16 实测；Twilio/LINE/Opsgenie 付费账号真机验收属运维验证项）；AI 熔断演练通过；PWA M1 离线推送**裁定延后**（部署画像维持纯内网 HTTP——移动端离线推送由 ntfy/Bark 渠道覆盖；仅当部署转 HTTPS 再议） |
| **v1.0** | 通知分组按人路由、多 Bell 联邦、中英双语文档、GitHub Release + Docker + install.sh（**发布面已落地**：三架构镜像 + 校验型一键安装脚本，见[用户手册 §1](docs/user-guide.md)）；✅ **转公开已达成（2026-12-10 开源）**（P2 按 [P2 设计（已实施：按人订阅/联邦/PWA M0；PWA M1 延后）](docs/p2-design.md) owner 评审结论已落地：按人订阅 M0+M1（订阅层扇出/免打扰汇总/升级链 @人/按人视图，[api.md §2.9](docs/api.md)）、联邦 M0（bell-forward 转发渠道，[multi-tenant.md](docs/multi-tenant.md) 联邦节）、PWA M0（manifest+页面内浏览器通知+深链）；联邦 M1（跨站静默，已落地）已并入；PWA M1（离线推送）维持延后——见 v0.3 行） | 国内外用户零成本起步 |

## 技术栈

Go 1.27 · `CGO_ENABLED=0` 单二进制 · [modernc.org/sqlite](https://github.com/modernc.org/sqlite)（纯 Go）· paho.mqtt.golang · Svelte 5 + `go:embed` 嵌入式 UI · AGPL-3.0

```bash
go build -o mibee-bell ./cmd/mibee-bell
./mibee-bell -listen :9080
curl http://127.0.0.1:9080/healthz
```

**管理员密码**：首次打开 Web 界面会进入「设置管理员密码」页（≥8 位，哈希落盘 config.yaml，后续在设置里随时改）；CLI 备选 `./mibee-bell hash-password` 手工填 `auth.password_hash`。未配置密码时 API 登录返回 `setup_required`，登录功能关闭。

**初始化向导**：设密后自动弹出，四步配齐整条告警管道——建渠道（保存即发测试消息）→ 建兜底规则 → 生成推送令牌（附可复制 `curl`）→ 一键发送测试告警做端到端自检（SSE 实时确认回流）。每步可跳过，通知中心的「初始化进度」卡会持续引导直至四件套配齐。

**源心跳监护（dead man's switch）**：设备离线时往往什么都不再推送——给摄取令牌设一个心跳超时，源定期 `POST /api/ingest/heartbeat/<令牌>`，超时自动产生 error 级告警走正常管道（规则/静默/渠道照常生效），恢复自动配对 resolved；首次心跳前不告警。指标 `bell_heartbeat_*`。

**定时摘要（日报）**：每天设定时刻把昨日通知聚合（严重度/主要来源/严重条目）直发所选渠道——报告不过规则管道；少于 N 条自动跳过；重启不重发（当日槽位持久化）；支持「试发」即时验收。指标 `bell_digest_sent_total{channel,result}`。

**渠道自动巡检**：投递路径只在真实流量时才知道渠道健康——设置→系统与留存开启定时巡检（默认关，间隔下限 5 分钟），安静期也能发现凭证过期/被踢的渠道；失败/恢复自动产生自告警（同 dedup key 配对），结果写渠道卡健康点。指标 `bell_channel_checks_total{channel,result}`。

## AI 能力（全部默认关闭，故障自动熔断、告警照发）

- **分诊注解**：L1 本地决策模型（编译进二进制，零外接）+ L2 云端 LLM（OpenAI 兼容端点，日预算+熔断+缓存）；摘要/标签/降级提示只注解不拦截
- **AI 问答查询**：通知中心一句话查历史（"昨天摄像头的严重告警"）——LLM 只翻译过滤器，**永不接触告警内容**
- **根因关联**：近期告警聚成事件簇 + 一句话最可能原因（算法簇 + 可选 LLM 注解）
- **文案重写**：投递前 LLM 改写得简洁可执行；原文永久在库，失败回退模板
- **检测桥接预设**：任何说 Bell 打标契约的 HTTP 服务（如 NVR AI 检测）可把检测结果标签注入通知

详见 [AI 能力矩阵](docs/ai-roadmap.md) 与 [ADR](docs/decisions.md)（ADR-031/032/037；ADR-036 AI 管道介入已废止）。

## 快速验证（v0.1 设计目标）

```bash
curl -X POST "http://192.0.2.10:9080/hook/steward-xxxx" \
  -H "Content-Type: application/json" \
  -d '{"type":"device_lost","severity":"warning","title":"客厅摄像头离线",
       "body":"NVR-01 已失联 10 分钟","source_ref":"cam-livingroom"}'
```

## 文档

全部文档中英双语：每篇顶部可切换语言，英文版在 [docs/en/](docs/en/)（术语对照见 [术语表](docs/en/glossary.md)）。

**用户侧：**

- [用户手册](docs/user-guide.md)（安装/首装/界面导览/接入/FAQ，随发版附带）
- [升级与迁移指南](docs/upgrade.md)（备份/升级/跨机迁移）
- [故障排除手册](docs/troubleshooting.md)（按症状定位的展开版 runbook）

**设计与开发侧（2026-10-23 owner 评审拍板，ADR 全量见决策记录）：**

- [总体架构](docs/architecture.md) · [管道设计（闸门 + L0 算法层）](docs/pipeline.md) · [渠道适配器规范](docs/channels.md)
- [扩展架构（渠道/算法/AI 接入模型）](docs/extensibility.md) · [质量规范（TDD + 85% 覆盖率门禁）](docs/quality.md) · [Mesh 高可用设计](docs/mesh.md)
- [数据模型与配置](docs/data-model.md)（含 PostgreSQL 可迁移约束）· [API 契约](docs/api.md) · [v0.1 任务分解](docs/roadmap-v0.1.md)
- [接入指南](docs/ingest-guide.md)（七类摄取入口 + Bell 信封契约 + 业界系统适配矩阵）
- [可观测性](docs/observability.md)（OTel 接入 + AI 降级契约与熔断 runbook）
- [单一事实源参考表（默认值/端点/版本/许可）](docs/reference.md)
- [决策记录 ADR](docs/decisions.md) · [AI 能力矩阵（L0/L1/L2；AI 永不闸门）](docs/ai-roadmap.md) · [内嵌决策模型](docs/decision-model.md)
- [集成指南：MiBeeNvr](docs/integrations/mibeenvr.md)（告警摄取直连 + 推荐规则包）· [集成指南：MiBeeSteward](docs/integrations/steward.md)（标准告警信封 + 12 类事件规则）· [多团队接入约定](docs/multi-tenant.md)

## License

**AGPL-3.0-only**（见 `LICENSE`；ADR-003/011）。版权所有 (c) Mi-Bee Studio。

- 可在 AGPL-3.0-only 下使用、修改、自托管与再分发；分发的修改必须保持 AGPL-3.0 开源。
- 将 MiBeeBell（或其衍生品）闭源嵌入固件/设备/产品 **不由 AGPL 授权**，需事先取得版权方书面许可（开一个标记 `licensing` 的 GitHub issue）；这是 AGPL 的例外安排，不是第二套开源许可。
提交即表示同意贡献内容以 AGPL-3.0-only 授权，并可由版权方按上述商业条款另行许可。
