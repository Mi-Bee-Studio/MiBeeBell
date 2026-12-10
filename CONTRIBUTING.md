# Contributing to MiBeeBell

Thanks for wanting to help. This is a small, opinionated project — the fastest
way to get a change accepted is to keep it focused and to follow the rules
below. Read this before opening a PR.

## Ground rules (non-negotiable, they define the project)

1. **Truly self-hosted = zero cloud dependency.** No feature may require a
   service we operate. Credentials stay on the user's disk.
2. **One codebase; open source is the product.** No "community vs enterprise"
   split, no feature that only exists in a paid edition.
3. **Single static binary.** `CGO_ENABLED=0`, pure-Go SQLite
   (`modernc.org/sqlite`), Web UI embedded with `go:embed`. No new CGO deps.
4. **AI only augments, never gates by default.** L0 algorithms are always on;
   L1/L2 are optional, fail-open, and never raise severity on their own.
5. **Extend through the three axes** (`pkg/bellapi`: Channel / Processor /
   Analyzer), not by editing the pipeline core. Breaking those interfaces
   needs a version bump and an ADR.
6. **Small maintenance surface.** No monitoring, no probing, no on-call
   scheduling, no first-party mobile client. Scope creep gets declined.

## Development setup

Requirements: Go 1.27+, Node 20+ (only if you touch `web/`).

```bash
go build -o mibee-bell ./cmd/mibee-bell
./mibee-bell -listen 127.0.0.1:9080        # zero-config: SQLite in cwd
curl http://127.0.0.1:9080/healthz
```

The Web UI is prebuilt into `web/dist/` and committed, so `go build` works
without Node. If you change anything under `web/src/`, rebuild before
committing:

```bash
cd web && npm ci && npm run build && npm test
```

## Tests, lint, coverage

- **TDD**: write the failing test first; bug fixes start with a reproduction.
- Coverage gate: `internal/` ≥ 85% overall, and ≥ 80% for
  `pipeline` / `rule` / `dispatch` / `store` / `ingest` (CI enforces it).
- Run the full suite on Linux (or WSL). Service/process/socket behavior is
  Linux-first; Windows-only results are not representative.
- Lint before pushing: `golangci-lint run` + `gofmt -l .` (CI also runs
  `go vet`, `-race`, four-platform cross-builds and a Docker build).

## Design changes need an ADR

Behavioral or architectural changes go through `docs/decisions.md` (ADR).
Copy the format of an existing entry: decision, rationale, and the guardrails
that make it safe. Update the matching design doc in the same PR, in **both**
Chinese and English (`docs/` and `docs/en/`).

## Pull request etiquette

- One concern per PR. Unrelated refactors/reformats will be asked to split.
- Conventional commits (`feat(scope): …`, `fix(scope): …`); Chinese or English
  is fine.
- State how you verified it (commands, outputs, screenshots for UI changes).
- **AI-assisted PRs are welcome** — say so in the description. The human who
  opens the PR is responsible for understanding every line.
- Do **not** paste credentials, tokens, private hostnames, internal IPs, or
  customer data into issues/PRs/logs. Use `192.0.2.x` / `example.com` in
  examples and test fixtures.
- New channel? One file in `internal/channel/`, implement `Send` +
  `RateLimit`, register it, add mock-server tests, and document it in
  `docs/channels.md` (zh + en).

## Review and maintenance expectations

- Best-effort, single maintainer: no SLA on reviews, and stale issues may be
  closed with a note. A clear reproduction and a minimal patch move things
  fastest.
- Security reports: see [SECURITY.md](SECURITY.md) — never in a public issue.

## Licensing of contributions

MiBeeBell is dual-licensed (AGPL-3.0-only by default; closed-source/OEM
embedding is reserved to the copyright holder — see the License section of the
README). By submitting a contribution you agree that it is licensed under
**AGPL-3.0-only** and that the copyright holder may additionally relicense it
under those commercial terms. There is no separate CLA to sign; this file is
the record of that agreement.
