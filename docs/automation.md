# 自动化与迁移导入：CLI / MCP / 通用 URL（v0.3，#129）

**中文** | [English](en/automation.md)

## 1. 通用渠道 URL（Apprise / Shoutrrr / bell://）

管理 API 与 Channels 页面「导入 URL」接受每行一条 URL：

- Apprise/Shoutrrr 常见形式：`discord://id/token`、`slack://A/B/C`、`tgram://bot_token/chat_id`、`ntfy://host/topic?token=`、`bark://key@host`、`pushover://app@user`、`smtp://user:pass@host:587?from=&to=`、`webhook://host/path`、`feishu://token`、`wecom://key`、`dingtalk://token?secret=`、`line://token?to=`、`twilio://sid:secret@from/to`、`pagerduty://routing_key`、`opsgenie://api_key`。
- Bell 往返格式：`bell://<type>?k=v&...`（导出默认掩码凭据；`?include_secrets=1` 才导出完整配置）。
- 未支持的类型（如 `gotify://`、`matrix://`）**不会静默丢弃**：导入报告的 `unsupported` 列表逐条说明原因。
- API：
  - `POST /api/v1/channels/import`：body 为 JSON `{urls:[], items:[{url,name}], dry_run}` 或纯文本按行；默认直接应用，`dry_run:true` 仅预览。
  - `GET /api/v1/channels/export?include_secrets=0|1`：返回 `bell://` URL 清单。
  - `POST /api/v1/channels/{name}/notify`：以任意 `title/body/severity` 经指定渠道发送（CLI notify 使用）。
- 配置翻译只产生标准渠道配置，不绕过通道适配器与审计。

## 2. CLI 子命令（单二进制内）

```bash
# 发送任意通知（脚本 / CI）
mibee-bell notify --server http://127.0.0.1:9080 --token "$MIBEEBELL_TOKEN" \
  --channel feishu-ops --title "部署完成" --body "v0.3 ready" --severity info

# 迁移导入（默认 dry-run 报告；加 --apply 落库）
mibee-bell import apprise-urls.txt --format channels
mibee-bell import rules.json --format rules --apply
mibee-bell import alertmanager.yaml --format alertmanager
mibee-bell import oncall-export.json --format oncall
mibee-bell import opsgenie-export.json --format opsgenie

# 本地校验配置文件（不起服务）
mibee-bell check-config --config config.yaml
```

`import` 与 `notify` 通过管理 API 执行，token 取自 `--token` 或环境变量 `MIBEEBELL_TOKEN`（绝不写入仓库或命令历史偏好）；请求带 `X-Bell-Actor: cli/...` 审计标签。

## 3. MCP Server（受控只读/受审计）

```bash
MIBEEBELL_TOKEN=... mibee-bell mcp --server http://127.0.0.1:9080
```

stdio JSON-RPC（MCP 2024-11-05）：

- `initialize` / `tools/list` / `tools/call`。
- 工具集（**只读 + 受控，无管道/AI 配置修改，不能关闭任何闸门**）：
  `list_notifications`、`get_notification_trace`、`list_channels`、`list_rules`、`preview_rule`、`test_channel`、`list_silences`、`create_silence`（显式 match 或 global，审计）、`export_rules`、`get_overview`。
- 每次 `tools/call` 写结构化审计日志（`mcp tool call`，含 actor=`mcp/single-admin`、scope=full、tool、args）并带 `X-Bell-Actor` / `X-Bell-Scope` 头；不暴露 AI 管道介入或任何闸门/设置写接口（#123 AI 永不闸门 + #132 单管理员扩展位）。

## 4. 迁移导入器

- `rulepack`：版本化规则包（JSON/YAML，snake_case 稳定字段），API `GET /api/v1/rules/export` / `POST /api/v1/rules/import` 支持 dry-run 差异报告，导出再导入零差异；批量干跑 `POST /api/v1/rules/preview` 接受 `{rules:[...]}`。
- **Prometheus Alertmanager**：路由树 → 规则草稿（match/match_re 转 Bell 选择器；receiver 建占位 webhook 渠道草稿）；`group_by`/`continue`/`inhibit_rules`/`global.smtp` 进入可读 `unsupported`/`warnings` 清单。
- **Grafana OnCall / Opsgenie JSON**：integrations → 渠道草稿；escalation chains/policies → 带 `escalate_after_seconds` 的规则草稿；其他字段（teams/schedules 等）列入 unsupported 清单，不静默丢弃。
- 所有导入默认 dry-run（`POST /api/v1/import?format=auto`），`?apply=1` 应用；CLI 打印 JSON 报告。
