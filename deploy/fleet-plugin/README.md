# MiBeeBell × incus-fleet 插件包

把 MiBeeBell 作为 [incus-fleet](https://github.com/mickeyzzc/incus-fleet) 服务插件（`fleet-plugin/v1`）安装：fleet 在目标集群建容器（镜像含二进制+unit）、在实例内执行 `install.sh`（渲染配置 + 起 systemd）、把 UI 挂到 `/plugin/mibeebell` 并做 `/healthz` 健康检查。

> **id 必须是 `mibeebell`**：fleet 内置同 id `bell` 的 descriptor-only 占位清单
> （镜像指向 example.com 占位、端口 9090、健康路径 /health，与 bell 实际的
> 9080//healthz 不符），且内置项在安装解析时优先于 plugins.dir 目录包——
> 目录包用 `bell` 作 id 会永远装到内置占位（任务在 image 步失败）。

## 包结构

| 文件 | 作用 |
| --- | --- |
| `manifest.yaml` | 插件清单（id `mibeebell`，community tier，无宿主深度接线） |
| `install.sh` | 实例内 root 执行：启用镜像自带 unit 并自检 `/healthz`（fleet 任务链不跑它；供手动安装/排障用） |
| `config-render.sh` | 烤进镜像的 `ExecStartPre`：从 `/etc/fleet-plugin/config.env` 渲染配置（幂等） |
| `mibee-bell.service` | 打进镜像的 systemd unit 模板 |
| `build-image.sh` | 构建 bell 二进制 → 烤进 debian/13 → `incus publish` 为集群本地别名 |
| `build.sh` | 打 `.fleetplugin` 包（优先用 fleet 仓 `scripts/pack-plugin.sh`） |

镜像分发方式：**不经 OCI registry**——`artifact.image.source: local-tarball`，`reference` 是目标集群上的镜像别名（fleet 安装时按别名/指纹在集群内解析）。

**插件镜像契约**：fleet 任务链创建容器后只注入模板值（`/etc/fleet-plugin/config.env`）并探活，不执行 install.sh——镜像必须自带已启用的 systemd unit，且服务能消费注入值完成配置（本包由 `config-render.sh` 在 `ExecStartPre` 完成）。

## 上架与安装（测试流程）

```bash
# 0) WSL 构建（仓库根）
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -ldflags "-s -w -X main.version=<ver>" -o build/mibee-bell-linux-amd64 ./cmd/mibee-bell

# 1) 镜像（在有 incus 免密的宿主上；二进制先 scp 过去）
scp build/mibee-bell-linux-amd64 <host>:/tmp/
./build-image.sh /tmp/mibee-bell-linux-amd64 mibeebell-test

# 2) 打包并放入 fleet 的 plugins.dir（默认 <fleet 数据目录>/data/plugins/<id>/）
./build.sh
#   解包：mkdir -p <plugins.dir>/bell && tar -xzf bell-*.fleetplugin -C <plugins.dir>/bell

# 3) fleet 配置启用插件（plugins.enabled + plugins.dir），重启 fleet；
#    Web → 插件商店 → 蜂铃 → 安装（选集群/实例名/端口/管理员密码）。
```

## 安装模板

| 模板 | 类型 | 说明 |
| --- | --- | --- |
| `listen_port` | port | bell 监听端口（默认 9080），同时是 `proxy_ui.upstream_port` |
| `admin_password` | text | 首次安装设置管理员口令（≥8 位）；**留空 = Web 登录保持关闭** |

凭据只在安装请求与实例内配置文件（0600）出现，不进 unit、不进日志。

## 验证

- 实例内：`curl -s http://127.0.0.1:<port>/healthz`
- fleet 侧：插件健康为绿、`/plugin/bell` 打开登录页
- 生态对接：生产事件经 ingest API（`/api/v1/ingest`，见 docs/ingest-guide.md）进管道

## 卸载

fleet 卸载会删除实例并撤销插件令牌；bell 的数据在实例盘内，随实例删除。
