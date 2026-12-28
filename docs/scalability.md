# 容量基线与扩容路线（v0.3，#126）

**中文** | [English](en/scalability.md)

> 定位：单二进制零云依赖是 L1 铁律；企业超大规模按 L1→L2→L3→L4 分级演进，任何阶段不破坏「零云依赖、L0 纯算法永远在线、AI 永不闸门」。

## 1. 单机基线（2026-12-29 实测）

- 环境：WSL2 Linux（Kali），笔记本 1 核级测试负载，Go 单二进制 + SQLite WAL。
- 方法：`scripts/bench_ingest.py` 通过 keep-alive 并发 POST MiBee 内部信封到 `/hook/{token}`（512 个令牌绕过每令牌 5/s 限速额度，测量服务端摄取+落库吞吐）；无规则（事件经 bus sink 落 events 表后因无规则匹配丢弃），即**入口+持久化上限基线**。
- 复现：
  ```bash
  go build -o /tmp/bell-bench ./cmd/mibee-bell
  # config.yaml 配 ingest.webhook_tokens: bench-tok-0001..0512 + storage.path=/tmp/bell-bench.db
  /tmp/bell-bench --config /tmp/bell-bench.yaml --no-tray &
  TOKENS=$(seq -f "bench-tok-%04g" 1 512 | paste -sd, -)
  python3 scripts/bench_ingest.py --url http://127.0.0.1:19081 --token "$TOKENS" --concurrency 8 --duration 8
  ```

| 并发 | 成功请求 | 错误 | 吞吐 (EPS) | P50 | P95 | P99 | max | 常驻 RSS |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 8  | 33,026 | 0 | 4,128.2 | 1.81 ms | 3.44 ms | 4.40 ms | 8.20 ms | 28.3 MB → 42.4 MB |
| 32 | 33,210 | 0 | 4,151.2 | 7.23 ms | 14.48 ms | 18.51 ms | 37.58 ms | 约 42 MB |

- 8s 写入 events ~33k 行（WAL 约 6.7MB，checkpoint 后主库约 2MB 级）。
- 对照：单令牌入口防护为 burst 120 + sustained 5/s（`/hook` 内置限速，防失控发送方）；这是**有意护栏**而不是服务端吞吐上限——真实部署应按发送方拆令牌（或令牌池）。

### 瓶颈证据（2026-12-29 代码快照）

| 位置 | 现状 | 影响 |
|---|---|---|
| `internal/store/sqlite.go` | 单写连接 + WAL，单条 INSERT 串行 | 实测 ~4.1k EPS 平台（并发 8→32 吞吐不增、尾延迟线性上升） |
| `internal/store/store.go` | `Open("postgres")` 尚未接入驱动，postgres 迁移 005/006 毫秒列曾误用 INTEGER（#117 已修部分） | L4 外部状态后端未就绪 |
| `internal/pipeline/runner.go` | `runMu` 单线程串行 Handle，文档 worker 池 `min(4,NumCPU)` 未实装；deferred sweeps 共用 | 规则/闸门 CPU 密集或慢 enrich（超时 10s）会阻塞后续事件 |
| 内存态 | dedup/cooldown/EWMA/enrich cache/limiter/mesh claims 大多进程内无界 map（mesh claim 过期清理 #115 已补） | 多节点不共享、长时运行内存随基数增长，缺少 LRU/TTL 上限 |
| `internal/eventbus/eventbus.go` | 队列 1024 有界，满时丢弃/拒绝（心跳/邮件已确认入队） | 长时间 SQLite 卡顿会造成事件丢弃 |
| `internal/ingest/botcompat` | 每 token burst 120、5/s | 单令牌高频发送会被 429，需按发送方分令牌 |
| SSE Hub | ring 512，慢订阅者丢事件不阻塞 | 大盘多标签页可能丢部分非关键实时事件（可重连游标补齐） |

## 2. 分级扩容路线（讨论稿 → 后续实现单）

- **L1 单机 SQLite（当前，个人/中小企业）**：单二进制 + WAL + 单管理员，继续守住 <80MB 常驻与零云依赖；先做可观测阈值告警（EPS/P99/DB 写等待）。
- **L2 同域 mesh 全活（多节点在一个 cluster）**：把去重/冷却/persist 计数/租约/限速抽象为「共享状态接口」（单机实现=进程内，集群实现=mesh 广播/gossip + 原子租约）；插件按接口访问，不直接摸内存 map；完成 `runner.Handle` 并发 worker 池与 `runMu` 粒度拆分（按 dedup_key 分片锁）。
- **L3 跨域联邦 hub-spoke（多站点）**：沿用 M0（bell-forward 收事件）+ M1（跨站静默，origin 白名单 + 时长上限 + cron 显式授权），补规则/静默模板分级下发与聚合审计；站点完全自治，不引入多租户账号（A 方案，见 multi-tenant.md）。
- **L4 Postgres/外部状态后端（企业）**：实现 `Open("postgres")` 与完整迁移，闸门状态（dedup/cooldown/deferral/inhibition）可持久化/TTL/LRU；多实例共享同一 PG 做横向扩容；保持 SQLite 为默认零配置路径。

## 3. 后续压测/拆单建议

1. 带规则+落库+投递（本地 sink 渠道）端到端基准，测出规则匹配与 dispatch 真实上限；
2. 并发 64/128 与长稳 30 分钟 RSS/内存基数曲线（检验无界 map）；
3. 慢 enrich/慢渠道故障注入下的 eventbus 丢弃率与恢复时间；
4. 按 L2/L3/L4 分别拆实现 issue（共享状态接口、runner worker 池、PG 驱动、联邦规则模板）。
