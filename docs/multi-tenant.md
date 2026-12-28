# 多团队接入、多站联邦与路由规范（v1；非多租户：单管理员 ADR-010/015）

**中文** | [English](en/multi-tenant.md)

> 一个 Bell 实例服务多个团队（按 `source` 分域）；跨站协作靠 federation（多实例），**不是多账号/多租户系统**（单管理员，ADR-010/015）。
> 隔离的边界是 `source`——事件、静默、规则匹配、升级链全部按 source 分域。

## 接入五步（每团队一次）

1. **建摄取令牌**：管理 API `POST /api/v1/ingest-tokens`（或设置页「摄取令牌」）——
   `name` = 团队名，`default_source` = `mibee-<team>`（**小写连字符，mibee- 前缀**）。
   令牌即时生效，交给该团队的发送端。
2. **发送端对接**：POST `/hook/<token>`，信封见
   [ingest-guide.md](ingest-guide.md)。需要非中文通知的团队在信封带 `"lang": "en-US"`。
3. **建渠道**（若该团队要独立渠道）：渠道名 `<type>-<owner>`（如 `feishu-ops`、
   `ntfy-infra`）。多团队共用一个通知群时**不建新渠道**，复用现有渠道即可。
4. **建路由规则**：规则名 `<team>-<purpose>`，`match.source` 绑定该团队；
   需要语言隔离时发送端自带 lang（规则不管语言）。
5. **验收**：发送一条真实事件 → 通知历史可见 + 渠道送达（deliveries 审计）。

## 路由优先级约定（数值越小越优先）

| 段 | 用途 | 示例 |
|---|---|---|
| 40 | 系统自告警（Bell 自身） | `bell-self-alert` |
| 50–90 | 团队精细规则（按 type/tags 收窄） | `steward-device-lost-flap` |
| 100 | 团队默认规则（按 source 收留本团队全部事件） | `<team>-default` |
| 200 | 全局兜底（catch-all，未匹配任何规则的流量） | `feishu-default` |

- **具体优先于宽泛**：`match` 越 narrow priority 越小，保证精细规则不被团队默认/兜底遮蔽。
- 单事件**只选一条**规则（最优匹配）——要双投递就在一条规则的 `channels` 里放多个渠道。
- 兜底规则**必须存在**（否则未匹配事件静默丢弃——设计如此，兜底规则是运维责任）。

### 条件表达式（跨团队维度路由）

`match.expr` 让一条规则按标签/级别跨 source 收拢（语法见 [pipeline.md](pipeline.md) §1.1）。典型多团队用法：

```yaml
- name: lab-all-teams        # 两团队的 lab 区严重告警归同一条值班规则（优先级 50 < 各团队默认 100）
  match: { expr: "zone = lab and severity >= error and source in (mibee-nvr, mibee-steward)" }
  channels: [feishu-lab-duty]
  priority: 50
- name: nonprod-quiet        # 非生产区的 info 不打扰任何人：静默而非规则
  # → 建静默 match.expr = "zone in (lab, dev) and severity <= info"
```

要点：表达式规则**收窄要显式**（`source in (...)` 列出团队，别无 source 条件地跨全量）；保存前用规则页「命中预览」核对接管范围（会显示从哪些团队默认规则接管多少条）；冷却按"规则 × 来源 × 设备"记账，跨团队规则不会让 A 团队的设备压制 B 团队的首报。

## 闸门参数约定

| 参数 | 建议值 | 说明 |
|---|---|---|
| `cooldown_seconds` | 精细 300 / 默认 600 | rule 级锚点，重启后仍生效（持久 last_triggered_at） |
| `dedup_seconds` | 60 | 同 dedup_key 窗口内合并为 ×N 一条通知 |
| `persist_filter` | 1 | **warning 及以下**需要连续 N 点才放行；error/critical 不受此闸。默认 1（首条即通知），仅显式调大才做持续 N 点防抖 |
| `notify_resolved` | 1 | firing/resolved 同 dedup_key 自动配对关单 |

## 命名规范汇总

- source：`mibee-<team>`（生态内）/ `<org>-<team>`（外部）
- 规则：`<team>-<purpose>`
- 渠道：`<type>-<owner>`
- 静默：按 zone/source 建短窗，避免全局长静默掩盖他团队告警

## 运维注意

- 规则/渠道/令牌改动走管理 API 或 Web UI 即时生效（免重启）；直改 DB 需重启。
- 每团队的 token 可独立吊销（删除令牌即断流入），不影响他团队。
- 通知历史按 source 过滤即可看单团队视图（`GET /api/v1/events?source=`）。

## 多 Bell 联邦：聚合站接入（联邦 M0，2026-11-09）

家里 NAS、公司机房、老家树莓派各跑一台 Bell 时，聚合站（中心）收齐各成员站的告警：
成员站把**已通知的事件**转发上来——聚合站侧**零改动、零新协议**，就是一次普通的
webhook 摄取，多团队按 source 分域的全部约定原样适用。

**聚合站（一次配置）**

1. 建摄取令牌：设置 → 摄取令牌 → 新建，`default_source` 填 `bell-<site>`（如 `bell-home`）
   ——成员站的一切上报都以这个 source 落库，路由/静默/订阅按它分域；
2. 建路由规则：match `source=bell-home` → 中心值守渠道（每个成员站一条，或一条
   `severity_gte=error` 合并规则）；
3. （建议）给每个成员站令牌设心跳监护：成员站 30 分钟无转发即 `heartbeat.timeout`。

**成员站（一个渠道 + 一条规则）**

1. 渠道新建选「Bell 联邦转发」（`bell-forward`）：聚合站摄取地址
   `http://<hub>:9080/hook/<token>`、本站名称 `site=home`；
   可选过滤与规则同语法（`source`/`type`/`severity_gte`/`tags`/`expr`，全部留空 = 全转）；
2. 规则把「需要上报」的事件路由到它（例：`severity_gte=error` → `fwd-hub`）。

**语义边界（设计稿 docs/p2-design.md §2，owner 评审采纳）**

- 转发的是**通知后的事件**：去重/冷却/静默已在成员站完成，聚合站不重复防抖；
- `dedup_key` 带站点前缀（`home/<原键>`）：跨站同名键永不互撞，恢复照常配对关单；
- 恢复（resolved）随故障一起转发；
- **防回环**：来源以 `bell-` 开头的事件（别的 Bell 转来的）不再转发——聚合站不要把
  `bell-*` 来源路由回任何 bell-forward 渠道；
- 站间不共享闸门状态；聚合站自己的规则/静默独立生效（「重复通知优于静默」）。

## 跨站静默下发（联邦 M1，2026-11-10）

聚合站可以把一个维护窗口一键下发到全部成员站（「全家升级网络，三个站都别叫」）。
跨域静默是高危操作（中心的失误会静默别人的告警），因此**两侧都显式配置才生效**：

**成员站（接受侧，默认关）**——`bell.yaml`：

```yaml
federation:
  accept:
    enabled: true            # 关=端点 404，面不存在
    token: "<共享令牌>"        # 聚合站出示
    allowed_origins: [center] # 只接受这些站下发（按聚合站 origin 名）
    max_duration_hours: 24    # 下发窗口的时长上限（爆炸半径限位）
    allow_recurring: false    # 默认禁止下发每日 cron 周期窗口（无终止时间会绕过时长上限）；需要时显式开启
```

**聚合站（推送侧）**——`bell.yaml`：

```yaml
federation:
  origin: center             # 成员站白名单里的名字（缺省=主机名）
  sites:
    - name: home
      url: https://bell-home.local:9080   # 必须 https；纯内网实验可加 allow_insecure: true
      token: "<成员站 accept.token>"
```

用法：静默管理新建窗口时勾「跨站下发」（或 API `federate:true`）→ 保存后异步推送，
删除该窗口自动同步删除成员站上的对应行。通知中心的「联邦站点」卡展示每站
最近下发结果（成功/失败+时间）与上报活性（24h 条数、最近上报），点按站点名过滤。
成员站侧下发行带 `federation/<origin>` 来源标记，中心只能撤回自己下发的行，
永远碰不到成员站的本地静默。

聚合站通知中心的「联邦站点」卡（推送状态 + 上报活性，点按按站过滤）：

![联邦站点](images/fed-sites.webp)

静默管理的「跨站下发」开关（聚合站才显示）：

![跨站下发](images/silence-federate.webp)
