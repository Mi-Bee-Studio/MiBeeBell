# 邮件双向设计：多邮箱出口 + 邮箱入口（#72）

[English](../en/mail-design.md) | **中文**

> 状态：已实现（2026-12-15）。上游诉求：出口支持多发信邮箱（群发频率 / 同一收件人频率 /
> 每邮箱 时·天·月 限额），入口支持指定收发信人触发告警。

## 1. 出口：SMTP 多邮箱池（smtp 渠道升级）

一个 `smtp` 渠道实例内配置 N 个发信邮箱；**单邮箱老配置完全兼容**（解析为单账户池）。

```yaml
# UI：smtp 渠道卡片「多邮箱池（JSON 数组）」字段；凭据字段整体加密入库
accounts_json: |
  [
    {"host":"smtp.a.com","port":"465","username":"u","password":"p","from":"bell@a.com",
     "limits":{"hour":10,"day":100,"month":1000},"min_interval_seconds":60},
    {"host":"smtp.b.com","from":"bell@b.com"}
  ]
per_recipient_per_hour: 3   # 同一收件人每小时上限（池级，0=不限）
```

| 机制 | 行为 |
|---|---|
| 选择 | 轮询（round-robin），跳过配额满 / 处于群发间隔内的邮箱 |
| 每邮箱限额 | `limits.hour/day/month`：**日历桶**计数（整点/当地零点/每月 1 号重置），store 落库——重启不清零（ESP 侧数的是真实发送量） |
| 群发间隔 | `min_interval_seconds`：该邮箱两次发送的最小间隔（防 ESP 节流） |
| 收件人频率 | `per_recipient_per_hour`：池级，同一收件人超限后**该收件人从本轮剔除**（其余照发）；全部超限 → 显式报错（审计可见） |
| 配额满 | 跳该邮箱换下一个；全部满 → 投递失败（报错明确写 quota-capped） |
| 失败退款 | 发送失败自动退还本次预留计数——配额不因错误空烧 |

**架构约束**：计数器状态在适配器之外（渠道铁律：适配器不碰库）。新接口
`bellapi.QuotaLimiter`（Allow/Refund/LastStamp/Stamp），store 实现
（`mail_quota`/`mail_stamp` 表，迁移 012），main 里 `channel.SetMailQuota(db)`
注入；未注入 = 不限额（测试/老部署行为不变）。该机制日后可复用到付费渠道
（twilio 等）的通用限额。

## 2. 入口：邮箱作为摄取源（IMAP 轮询）

```yaml
ingest:
  email:                        # 缺省整节 = 邮箱入口关闭
    host: imap.example.com      #  implicit TLS 993（port 可改 143 等）
    username: bell@example.com
    password: plain-or-enc:...  # 支持 enc:（渠道凭据同一套 AES-GCM）
    mailbox: INBOX
    poll_seconds: 60            # 下限 30
    from_allowlist:             # 指定发信人（大小写不敏感精确匹配；空=不限）
      - alert@nvr.example.com
    to_match:                   # 指定收件人（catch-all 收件箱场景；空=不限）
      - bell@example.com
    severity_prefix: true       # 解析主题前缀 [CRIT]/【严重】→ 严重级（出标题）
    mark_seen: true             # 已处理邮件打 \Seen（默认 true）
    source: email               # 事件 source 标签（默认 email）
```

- 流程：UNSEEN 搜索 → FETCH（HEADER + TEXT + ENVELOPE）→ 过滤 → 解析 → 事件总线 →
  走正常管道（规则/静默/渠道/按人订阅全部生效）
- 主题 → 标题（RFC 2047 解码，GBK/UTF-8）；正文取 text/plain，缺则剥 HTML 标签兜底；
  正文 256KB 截断；附件计数忽略
- **去重**：`Message-ID → dedup_key("email:<mid>")`——重拉/服务器侧重投不会双发；
  二次防线是 mark_seen
- 依赖：`emersion/go-imap/v2` + `go-message/charset`（纯 Go，无 CGO）

## 3. 决策记录

- **多邮箱做成渠道内池而非多渠道实例**：限额/轮询/收件人频率是池级状态，跨实例无感知；单邮箱老路径零迁移。
- **日历桶而非滚动窗口**：与邮箱/SMS 供应商的配额口径一致，运维可心算。
- **store 落库而非内存**：重启清零会让配额失去意义（ESP 不认重启）。
- **IMAP 轮询而非 SMTP 收信**：Bell 不该也无权直接暴露 25 端口收公网邮件；IMAP 是零暴露面的标准姿势。IDLE 可后续增量。
- **入口不做 token 绑定**：邮箱本身就是凭据（口令在配置里），事件 source 固定可审计。

## 4. 验收对照

- [x] 池：配额计数重启后仍在（store 测试）；满额邮箱被跳过、下一个邮箱接管（mailpool 测试）
- [x] 失败退款：发送失败不烧配额（测试）
- [x] 收件人频率：超限收件人被剔除、其余照发；全部超限报错（测试）
- [x] 入口：allowlist 命中→事件入总线（单测）；未命中忽略；Message-ID 去重（实现，真机验收需真实邮箱——运维项）
