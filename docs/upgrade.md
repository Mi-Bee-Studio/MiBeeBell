# 升级与迁移指南

**中文** | [English](en/upgrade.md)

> 适用 v0.x → v0.x。升级的核心原则：**数据与配置分离、数据库迁移只增不改、升级前必备份**。

## 1. 升级前：备份（必做）

蜂铃的一切状态只有两样：

| 内容 | 位置 | 说明 |
|---|---|---|
| 配置 | `config.yaml`（install.sh 装在 `/opt/mibee-bell/`；Docker 在卷内 `/data/`；也可 `-config` 指定路径） | 密码哈希、AI 设置、摄取开关等；渠道/规则在 DB，设置页改动会自动写回本文件的对应段 |
| 数据 | SQLite 数据库（默认 `mibee-bell.db`，`storage.path` 可改） | 事件/通知/投递/规则/渠道/静默/升级定时器 |

备份方法（任选其一）：

```bash
# 方法 A：停服冷备（最稳妥）
systemctl stop mibee-bell
cp -a /opt/mibee-bell /backup/mibee-bell-$(date +%F)     # 目录含 config.yaml + mibee-bell.db
systemctl start mibee-bell

# 方法 B：不停服热备（SQLite online backup，一致性好）
sqlite3 /opt/mibee-bell/mibee-bell.db ".backup /backup/mibee-bell-$(date +%F).db"
cp /opt/mibee-bell/config.yaml /backup/

# Docker（命名卷 bell-data）：停容器后把卷打包出来
docker compose -f deploy/compose.cn.yml stop
docker run --rm -v bell-data:/data -v "$PWD":/backup alpine \
  tar -czf /backup/mibee-bell-$(date +%F).tgz -C /data .
docker compose -f deploy/compose.cn.yml start
```

> compose 的卷名带项目前缀（如 `deploy_bell-data`），以 `docker volume ls` 显示的为准。

飞牛应用形态：应用数据目录整体拷贝即可（升级本身不清数据，备份用于防升级失败回滚）。

## 2. 升级

### 2.1 飞牛（fnOS）

应用中心 → 蜂铃 → 升级（或手动安装新版 fpk 覆盖）。数据目录自动保留；升级完成后打开 Web 确认版本（设置页页脚或 `/healthz`）。

### 2.2 二进制

用 install.sh 装的（[用户手册](user-guide.md) §1.2），**再跑一遍即升级**：

```bash
curl -fsSL <install.sh 地址> | sudo sh                        # 升到最新稳定版
curl -fsSL <install.sh 地址> | sudo sh -s -- --version 0.2.0  # 升到指定版本
```

脚本会停服 → 校验下载 → 替换二进制（旧的留作 `/opt/mibee-bell/mibee-bell.bak`）→ 启动并探测 `/healthz`；配置与数据库不动。

手动替换：

```bash
# 1. 备份（见 §1）
# 2. 替换二进制
mv mibee-bell mibee-bell.old
mv mibee-bell-<新版> mibee-bell && chmod +x mibee-bell
# 3. 重启
systemctl restart mibee-bell
# 4. 验证
curl -s http://127.0.0.1:9080/healthz       # 版本串 + 存活
journalctl -u mibee-bell -n 50               # 启动日志：迁移执行、渠道加载
```

启动时自动执行数据库迁移（schema 只增不改——新列带默认值、新表独立），旧版本数据无需任何手工转换。**回滚**：停服 → 恢复旧二进制（install.sh 装的就是 `mibee-bell.bak`）→ 恢复 §1 备份的数据库文件（因为 schema 只增，新版跑过之后旧二进制读新库一般也能工作，但恢复备份最稳）→ 启动。

### 2.3 Docker

```bash
docker compose -f deploy/compose.cn.yml pull
docker compose -f deploy/compose.cn.yml up -d
```

数据卷（config + db）不动即保留。想锁版本就把镜像标签从 `latest` 换成 `X.Y.Z`；回滚 = 换回旧标签再 `up -d`（同样建议先按 §1 备份卷内的数据库）。

## 3. 版本间注意事项

- **v0.x 阶段**：`/api/v1/*` 管理端点允许破坏性调整（唯一生态内消费者是蜂探 App 与 Web UI，同发适配）；**摄取端点从 v0.1 起是对外稳定契约**（字段只增不改语义），升级不会破坏你的发送端脚本。
- **规则/静默的条件表达式（`match.expr`）与混版本**：新版本写入的带表达式行会在 `tags` 里带一个保留键 `__bell_expr__`。若集群滚动升级中旧版本节点（不认识表达式）读到这类行，该选择器**失败即关**（规则不命中、静默不生效）——这是有意为之，防止一条"表达式静默"在旧节点上退化成"全局静默"；滚动升级完成后恢复正常。回滚到不支持表达式的版本同理：带表达式的规则/静默保持关闭，需要它们生效就升回来或删掉表达式另存。UI 恒不显示该保留键。
- 配置文件缺键自动取默认值，升级无需手工合并 config；设置页保存时会把新键写回。
- **冷却延期（迁移 007 `cooldown_deferrals`）**：新版本会把冷却窗口内"恢复后又复发"的告警暂存到窗口结束时补发（不再丢弃，见 [pipeline.md](pipeline.md) §2.3）。回滚到旧版本后旧二进制不认识这张表——此刻正暂存着的补发不会被投递（与旧版本"直接丢弃"的行为一致，不会出错），表本身可留着，升回来后照常工作。
- **恢复通知标记（迁移 008 `notifications.resolved`）**：升级时按配对事件回填历史，通知中心里旧的"恢复"立即显示为 ✅ 已恢复。注意两处**对外可见的行为变化**：① 推送标题里恢复改为 `✅【已恢复】…`（不再是 `❌【错误】…`），按标题前缀做二次过滤的下游请同步调整（webhook 下游可改看新增的 `resolved` 字段）；② webhook 载荷的 `dedup_key` 以前恒为空串（缺陷），现在是真实去重键，PagerDuty/Opsgenie 的恢复会关闭对应事故。回滚后旧二进制不读该列，无副作用。
- 升级前看 Release Notes 的 **Breaking / 注意** 段。
- 数据保留期到期清理照常运行；升级不会触发历史数据清理重放。

## 4. 迁移到新机器

1. 新机装好同版本（或更高版本）蜂铃（二进制/fpk/Docker 任一）；
2. 停新机服务 → 拷贝旧机 `config.yaml` + `mibee-bell.db` 到新机对应位置 → 启动；
3. 核对：Web 登录、通知渠道「发送测试」、规则列表完整；
4. 发送端（脚本/Alertmanager/Bark 地址等）把目标地址改到新机；旧机可保留作回退观察一晚后下线。

跨架构迁移（如 x86 → ARM）同样简单：二进制无 CGO、SQLite 单文件，直接拷贝即可。

## 5. 导出/导入（备份的可读形态）

当前版本的配置导出方式：

- **规则/渠道**：直接 `GET /api/v1/rules` 与 `GET /api/v1/channels`（凭证字段脱敏为 `***`）拿到 JSON 快照，人工审阅或归档；
- **干净实例重建**：把 JSON 里的 rules/channels 转回 config.yaml 的同名段（首启 seed 语法），新实例首次启动自动导入；
- **凭证加密**：`mibee-bell encrypt-config` 可为配置文件生成/轮换加密钥（渠道凭证落库加密依赖它）。

> 原设计的 `mibee-bell export` 一键反向导出 YAML 子命令尚未实现（见 architecture.md §6 设计稿），当前以 API 导出替代。
