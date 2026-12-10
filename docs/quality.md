# 质量规范：TDD 流程与覆盖率/质量门禁（ADR-027）

**中文** | [English](en/quality.md)

> owner 要求（2026-10-23）：TDD 开发、覆盖率 ≥85%、代码质量有限制门禁。本文是硬规范，进 CI 硬门禁与仓库 AGENTS.md 开发纪律。

## 1. TDD 流程（红-绿-重构）

1. **红**：先写失败测试——表驱动用例覆盖正常/边界/异常三态；bug 修复必须先写复现测试（测试先行是 PR 审查项）。
2. **绿**：最小实现让测试通过（禁止顺手实现测试没要求的功能）。
3. **重构**：测试全绿下重构；重构不改行为不加测试外功能。

每任务（roadmap 表格一行）的 DoD = 测试先行 + 绿 + lint 过。提交规范沿用 conventional commits；建议测试与实现同 commit（方便 review 对照），大型模块可 `test: 红灯用例` 与 `feat: 实现` 两连击。

## 2. 覆盖率门禁（CI 硬失败）

| 规则 | 阈值 | 范围 |
|---|---|---|
| 总覆盖率 | **≥ 85%** | `internal/...` 全部包（`-covermode=atomic`） |
| 关键包单包 | **≥ 80%** | `internal/pipeline`、`internal/rule`、`internal/dispatch`、`internal/store`、`internal/ingest` |
| 豁免 | 不计入 | `cmd/`（薄装配）、`internal/ui`（embed）、`web/`（前端另计）、`*_string.go` 等生成物 |
| 前端（M5 起） | ≥ 60% | Vitest 组件/逻辑测试（关键组件交互逻辑） |

CI 实现：`go test ./... -covermode=atomic -coverprofile=coverage.out` → `go tool cover -func` 解析总百分比与关键包百分比，任一低于阈值 **exit 1**（不依赖第三方覆盖率服务；报告 artifact 上传）。禁止为凑数写无断言测试（评审项；`stretchr/testify` 断言必须有意义）。

## 3. 质量门禁（golangci-lint + vet，CI 硬失败）

`.golangci.yml`（v2 配置格式，宁紧勿松）：

```yaml
version: "2"
linters:
  enable: [errcheck, govet, staticcheck, revive, gofmt, goimports, misspell,
           unconvert, unparam, gocritic, gosec, bodyclose, rowserrcheck,
           durationcheck, errorlint, noctx, prealloc, wastedassign]
  settings:
    revive:
      rules:
        - name: exported
  exclusions:
    rules:
      - path: _test\.go
        linters: [gosec, errcheck]
run:
  timeout: 5m
```

CI 流水线（GitHub Actions，顺序即门禁）：

```mermaid
flowchart LR
    PUSH[push / PR] --> LINT[job1 lint\ngolangci-lint run]
    LINT -- 失败即拒 --> VET[job2 test\ngo vet → go test\n+ 覆盖率门禁 §2]
    VET --> BUILD[job3 build\nlinux amd64/arm64/armv7 + windows amd64\n交叉编译冒烟 CGO_ENABLED=0]
    TAG[tag v*] --> REL[job4 release\ngoreleaser draft]
```

分支保护（公开仓已可配置，待 owner 开启）：PR 必须 CI 全绿 + squash merge（mibee-docs 同款治理）。

## 4. 测试策略分层

| 层 | 手段 | 对象 |
|---|---|---|
| 单元（主体） | 表驱动 + testify；`httptest.Server` 模拟渠道 API（成功/限流/4xx 三例必备） | Processor 各闸、渠道适配器、规则匹配、渲染 |
| 存储 | 临时目录文件 SQLite（非内存库，贴近真实 WAL 行为）+ 迁移幂等测试 | 仓储、迁移、保留清理 |
| 集成 | 进程内装配：内存 MQTT broker / httptest 摄取 → 内存渠道断言 | 摄取→管道→分发全链路（30s/30 条收敛用例） |
| e2e 冒烟 | `e2e-tests/` 脚本（NVR 同款思路）：起进程 → curl 摄取 → 断言 deliveries | 发布前 + 树莓派级小主机验收 |
| 竞态 | `-race` 仅 Linux CI job 跑（Windows 本机无 gcc，AGENTS 已知限制） | 全量 |

## 5. 其他工程纪律

- 依赖准入：新增第三方库须在 PR 描述给理由（许可证兼容 + 维护活跃 + 必要性）；渠道长尾只经 nikoksr/notify（ADR 已定），不再引入同类库。
- SQL 可移植（ADR-026）：仓储只写 ANSI + `?` 占位符；禁 SQLite 方言函数；新增迁移必须双目录（sqlite/postgres）同 PR 提交。
- 日志：关键路径 slog 结构化带 event_id；禁止在适配器里 fmt.Println。
- `make check` 本地一键：fmt → lint → vet → test+coverage（CI 同款），提交前必跑。
