# Quality spec: TDD process and coverage/quality gates (ADR-027)

[中文](../quality.md) | **English**

> Owner requirement (2026-10-23): TDD development, coverage ≥85%, gating limits on code quality. This document is a hard spec — it feeds the CI hard gates and the development discipline in the repository's AGENTS.md.

## 1. TDD process (red-green-refactor)

1. **Red**: write the failing test first — table-driven cases covering the normal/boundary/error triple; a bug fix must start with a reproducing test (test-first is a PR review item).
2. **Green**: the minimal implementation that makes the tests pass (implementing functionality the tests never asked for is forbidden).
3. **Refactor**: refactor with all tests green; refactoring changes no behavior and adds nothing the tests do not cover.

The DoD of every task (one roadmap table row) = test-first + green + lint pass. Commit convention stays conventional commits; putting the test and the implementation in the same commit is recommended (easier to review side by side); large modules may use the `test: failing cases` + `feat: implementation` one-two punch.

## 2. Coverage gate (hard CI failure)

| Rule | Threshold | Scope |
|---|---|---|
| Total coverage | **≥ 85%** | all `internal/...` packages (`-covermode=atomic`) |
| Key packages, per package | **≥ 80%** | `internal/pipeline`, `internal/rule`, `internal/dispatch`, `internal/store`, `internal/ingest` |
| Exemptions | not counted | `cmd/` (thin assembly), `internal/ui` (embed), `web/` (frontend counted separately), generated files like `*_string.go` |
| Frontend (from M5) | ≥ 60% | Vitest component/logic tests (interaction logic of key components) |

CI implementation: `go test ./... -covermode=atomic -coverprofile=coverage.out` → `go tool cover -func` parses the total percentage and the key-package percentages; any value below its threshold **exits 1** (no third-party coverage service; the report is uploaded as an artifact). Writing assertion-free tests to pad the numbers is forbidden (review item; `stretchr/testify` assertions must be meaningful).

## 3. Quality gate (golangci-lint + vet, hard CI failure)

`.golangci.yml` (v2 config format, tighter rather than looser):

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

CI pipeline (GitHub Actions; order is the gate):

```mermaid
flowchart LR
    PUSH[push / PR] --> LINT[job1 lint\ngolangci-lint run]
    LINT -- reject on failure --> VET[job2 test\ngo vet → go test\n+ coverage gate §2]
    VET --> BUILD[job3 build\nlinux amd64/arm64/armv7 + windows amd64\ncross-compile smoke CGO_ENABLED=0]
    TAG[tag v*] --> REL[job4 release\ngoreleaser draft]
```

Branch protection (configured before going public): PRs must be fully CI green + squash merge (the same governance as mibee-docs).

## 4. Test strategy layers

| Layer | Means | Target |
|---|---|---|
| Unit (the bulk) | table-driven + testify; `httptest.Server` mocking channel APIs (success/rate-limit/4xx — all three cases required) | every Processor gate, channel adapters, rule matching, rendering |
| Storage | file-backed SQLite in a temp directory (not an in-memory DB — closer to real WAL behavior) + migration idempotence tests | repositories, migrations, retention cleanup |
| Integration | in-process assembly: in-memory MQTT broker / httptest ingest → in-memory channel assertions | the full ingest→pipeline→dispatch chain (a 30-events-in-30s convergence case) |
| e2e smoke | `e2e-tests/` scripts (the same idea as the NVR's): start the process → curl ingest → assert deliveries | pre-release + acceptance on Raspberry-Pi-class small hosts |
| Race | `-race` runs only on the Linux CI job (the local Windows box has no gcc; a known limitation in AGENTS) | everything |

## 5. Other engineering discipline

- Dependency admission: a new third-party library needs a justification in the PR description (license compatibility + active maintenance + necessity); the channel long tail goes only through nikoksr/notify (ADR decided); no more libraries of the same kind.
- Portable SQL (ADR-026): repositories write ANSI + `?` placeholders only; SQLite dialect functions are forbidden; a new migration must ship both directories (sqlite/postgres) in the same PR.
- Logging: structured slog with event_id on the critical path; fmt.Println inside adapters is forbidden.
- `make check`, one local command: fmt → lint → vet → test+coverage (the same as CI); always run it before committing.
