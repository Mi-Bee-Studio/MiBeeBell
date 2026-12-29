# RC 验收清单（0.3.0 release candidate）

> 2026-12-29 owner 裁定方案 A：冻结 `release/0.3.0-rc`，只修阻塞缺陷；在干净数据库上按本清单系统性验收，全项通过后才由 owner 决定打 tag / 发版。测试构建版本串在 0.3 正式发布前沿用 `0.2.1-testN+<sha>` 口径（飞牛应用中心不允许降级时需先授权卸载重装）。

## 1. 干净环境首次安装

| # | 步骤 | 期望 |
|---|---|---|
| 1.1 | 全新数据库启动 | 首次进入显示「设置管理密码」；密码 ≥8 位；确认后直接免登录进入并弹出初始化向导 |
| 1.2 | 向导欢迎页 | 三步说明（渠道/规则/接入）；可跳过、可稍后从通知中心「初始化进度」重入 |
| 1.3 | 向导·渠道 | 类型网格完整；新建渠道保存后立刻显示「测试消息已送达」；已有渠道可点选沿用，且规则步骤自动预选该渠道 |
| 1.4 | 向导·规则 | 已存在 `setup-default` 时提示「保存将更新它」不重复建；保存后出现「规则已更新 ✓」 |
| 1.5 | 向导·接入 | 展示内置 `mibee` 令牌与「显示完整 URL」；可再建令牌并勾选协议 |
| 1.6 | 向导·完成 | 发送测试告警后提示「已收到！摄取 → 规则 → 渠道 → 通知中心全链路已通」，进入通知中心能看到通知与投递详情 |

## 2. 核心页面（五页）

| # | 页面 | 期望 |
|---|---|---|
| 2.1 | 通知中心 | 四张统计卡与 `/api/v1/overview` 一致；数据流图 2D/3D 同内容；来源计数与设置页入口令牌/来源数一致；历史无入口来源默认折叠可展开 |
| 2.2 | 通知详情 | 展开显示「原始输入 → 处理后输出（含 AI 增强）」双栏；AI 行仅在**本条**确实有 AI 摘要/降级标注时写「AI 已介入 / AI 降级」，其余写「本条未经过 AI 增强」；无 EventID 的引擎通知（如 AI 分析器熔断）可正常展开；投递明细与失败状态可读 |
| 2.3 | 通知列表体验 | 无感翻页（触底自动加载）、全部已读、未读筛选、收藏式搜索、错误态有重试按钮 |
| 2.4 | 路由规则页 | 规则卡显示白话条件/优先级顺序/命中与接管数；「为什么命中？」弹窗展示命中/接管/被接走与样本；实时命中卡片闪动；新建规则表单有本实例真实值 chips、字段说明、命中逻辑与实时条件句 |
| 2.5 | 按人订阅页 | 规则 vs 订阅分工文案清晰；新建订阅有真实值 chips 与当前条件句；渠道为空时有「去新建渠道」引导；保存后可启停/测试/编辑/删除 |
| 2.6 | 通知渠道页 | 渠道卡健康点、发送测试反馈、编辑/删除确认；导出/导入 URL；厂商字段带必填与订阅模板模式说明 |
| 2.7 | 设置页 | 四个分区（总览 / AI 与预算 / 接入与令牌 / 系统与留存）；无任何「重启后生效」文案；所有保存热生效 |

## 3. AI 与设置热生效

| # | 场景 | 期望 |
|---|---|---|
| 3.1 | 新增 L2 分析器（OpenAI 兼容） | 保存后 `/api/v1/ai/status` 立即出现该 analyzer；API Key 回显 `***`；有「显示密码」切换 |
| 3.2 | 启用本地决策模型 L1 | 勾选启用时默认选中「内嵌模型」；若后端收到 enabled 且既非 embedded 又无 base_url 必须 400 拒绝；`min_confidence` 有白话说明与 0.6/0.7/0.85 预设 |
| 3.3 | AI 正常介入 | 真实告警进入后通知正文前出现点明来源+对象+问题+排查方向的 AI 摘要；`ai_status` 为空；tier2_used_today +1 |
| 3.4 | AI 降级 / 熔断 | 上游超时/401 时通知保留原文并标注 `[AI增强降级]`，通知中心 AI 行显示「AI 降级：…」；连续失败触发熔断后生成「AI 分析器熔断」引擎通知并可在通知中心正常展开；管道照常投递 |
| 3.5 | 其余设置 | 遥测 / 摄取 / 渲染语言时区 / 留存 / 健康巡检 / 日报 保存均返回 `restart_required=false`，行为立即生效或下一 tick 生效 |

## 4. 回归防线（自动化）

| 测试 | 覆盖 |
|---|---|
| `go test ./internal/config -run TestDecisionEnabledRequiresEmbeddedOrBaseURL` | 启用决策模型却无模型时拒绝保存 |
| `go test ./internal/config -run TestLegacyDecisionEnabledWithoutModelRepairsToEmbedded` | 旧版误存的无模型配置升级后自动修复为内嵌，不阻断启动 |
| `go test ./internal/api -run TestSettingsAIRejectsDecisionWithoutModel` | 上述校验在 HTTP 层返回 400 |
| `go test ./internal/api -run TestOverviewAndFlowStatsEndpoints` | 全表计数与 flow/stats 端点 |
| `go test ./internal/api -run TestMarkAllReadEndpointClearsAuthoritativeUnread` | 全部已读与权威未读一致 |
| `go test ./internal/pipeline -run TestRunnerHotReloadAIAndLang` | AI 配置与语言热更新 |
| `go test ./cmd/mibee-bell -run TestAIRunnerConfigKeepsSelfAlertsAfterReloadShape` | 热更新 AI 配置后仍保留熔断自告警与预算熔断钩子（干净验收发现：热重载漏挂 `OnAnalyzerDegraded` 导致熔断通知消失） |
| `npx vitest run src/lib/notifFilter.test.js` | `pascal(undefined)` 安全；`aiStateOf/aiSummaryOf` 逐条 AI 真值 |
| `npx vitest run src/lib/uiRegression.test.js` | ToastHost 不得遮蔽 `t()`；History 使用共享 AI 真值；设置启用 L1 默认 embedded |
| `npx vitest run src/lib/matchGuide.test.js` | 选择器提示只来自本实例真实数据 |
| `npx vitest run src/lib/flowModel.test.js` | 来源层与入口配置一致、历史来源折叠、全量统计 |
| `scripts/install_test.py` / `tests/fnos-listen-bind.sh` | 安装脚本与飞牛 IPv4/IPv6 绑定 |

## 5. 发版前人工步骤（owner）

1. 在干净数据库实例按 §1–§3 走一遍并截图留档（已知测试告警与测试渠道不混入验收环境）。
2. CI 全绿：web（vitest + build + dist 新鲜度）、lint、test（覆盖率 ≥85% / 关键包 ≥80%）、交叉编译、docker。
3. owner 决定版本号并打 tag（agent 侧禁止打 tag / 建 Release）。